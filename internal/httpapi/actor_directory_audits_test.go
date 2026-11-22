package httpapi

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"avda/internal/domain"
	"avda/internal/files"
	"avda/internal/integrationconfig"
	"avda/internal/metadata"
	"avda/internal/store"
)

type actorIdentityTestAdapter struct {
	results map[string][]metadata.ActorIdentity
}

func (a *actorIdentityTestAdapter) Capabilities() metadata.Capabilities {
	return metadata.Capabilities{ID: "metatube"}
}
func (a *actorIdentityTestAdapter) Check(context.Context) error { return nil }
func (a *actorIdentityTestAdapter) Lookup(context.Context, metadata.MetadataQuery) ([]metadata.Candidate, error) {
	return nil, nil
}
func (a *actorIdentityTestAdapter) Configured() bool { return true }
func (a *actorIdentityTestAdapter) LookupActorIdentities(_ context.Context, name string) ([]metadata.ActorIdentity, error) {
	return a.results[name], nil
}

type actorIdentityTestRuntime struct {
	adapters map[string]metadata.Adapter
}

func (r *actorIdentityTestRuntime) Configure(integrationconfig.Config) error { return nil }
func (r *actorIdentityTestRuntime) Adapters() map[string]metadata.Adapter    { return r.adapters }

func TestResolveActorDirectoryIdentityUsesSharedMetaTubeProfile(t *testing.T) {
	profile := metadata.ActorIdentity{Name: "坂道みる", Aliases: []string{"miru"}, Provider: "JAVDB", ID: "actor-42"}
	adapter := &actorIdentityTestAdapter{results: map[string][]metadata.ActorIdentity{
		"miru": {profile},
		"坂道みる": {profile},
	}}
	runtime := &actorIdentityTestRuntime{adapters: map[string]metadata.Adapter{"metatube": adapter}}
	service := &server{opts: Options{MetadataRuntime: runtime}}

	status, evidence, aliases := service.resolveActorDirectoryIdentity(context.Background(), domain.ActorDirectoryAuditTask{}, "new-group", []string{"miru", "坂道みる"})
	if status != "confirmed" {
		t.Fatalf("identity status = %q, want confirmed; evidence=%+v", status, evidence)
	}
	if len(evidence) != 2 || !evidence[0].Matched || !evidence[1].Matched {
		t.Fatalf("identity evidence did not tie both directories to one profile: %+v", evidence)
	}
	if len(aliases) != 2 || aliases[0] != "坂道みる" || aliases[1] != "miru" {
		t.Fatalf("profile aliases = %v", aliases)
	}
}

func TestResolveActorDirectoryIdentityDoesNotMergeDifferentProviderIDs(t *testing.T) {
	adapter := &actorIdentityTestAdapter{results: map[string][]metadata.ActorIdentity{
		"miru": {{Name: "miru", Aliases: []string{"みる"}, Provider: "R18", ID: "1069632"}},
		"坂道みる": {{Name: "坂道みる", Aliases: []string{"さかみちみる"}, Provider: "R18", ID: "1047128"}},
	}}
	runtime := &actorIdentityTestRuntime{adapters: map[string]metadata.Adapter{"metatube": adapter}}
	service := &server{opts: Options{MetadataRuntime: runtime}}

	status, evidence, aliases := service.resolveActorDirectoryIdentity(context.Background(), domain.ActorDirectoryAuditTask{}, "new-group", []string{"miru", "坂道みる"})
	if status != "needs_review" || len(aliases) != 0 {
		t.Fatalf("distinct identities were treated as one actor: status=%q aliases=%v evidence=%+v", status, aliases, evidence)
	}
	for _, item := range evidence {
		if item.Matched {
			t.Fatalf("unmatched provider profile was marked as identity evidence: %+v", item)
		}
	}
}

func TestActorDirectoryPreviewUsesMetaTubeIdentityAndSelectedWorkFolders(t *testing.T) {
	library := t.TempDir()
	for _, relative := range []string{
		"miru/ABP-123/ABP-123.mp4",
		"坂道みる/SSNI-289/SSNI-289.mp4",
	} {
		fullPath := filepath.Join(library, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, []byte(relative), 0644); err != nil {
			t.Fatal(err)
		}
	}

	st, err := store.Open(filepath.Join(t.TempDir(), "actor-audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.EnsureActorDirectoryAuditWorkflow(); err != nil {
		t.Fatal(err)
	}
	st.SetActiveDirectoryConfig(domain.DirectoryConfig{LibraryRoot: library, Configured: true})
	profile := metadata.ActorIdentity{Name: "坂道みる", Aliases: []string{"miru"}, Provider: "JAVDB", ID: "actor-42"}
	adapter := &actorIdentityTestAdapter{results: map[string][]metadata.ActorIdentity{"miru": {profile}, "坂道みる": {profile}}}
	runtime := &actorIdentityTestRuntime{adapters: map[string]metadata.Adapter{"metatube": adapter}}
	service := &server{store: st, opts: Options{MetadataRuntime: runtime, FileConfig: files.Config{LibraryRoot: library}}}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	task := domain.ActorDirectoryAuditTask{ID: "audit_0123456789abcdef0123456789abcdef", Root: "library", Status: "scanning", CreatedAt: now, UpdatedAt: now}
	if err := st.CreateActorDirectoryAudit(task); err != nil {
		t.Fatal(err)
	}
	task.Status = "ready"
	task.Directories = []domain.ActorDirectoryAuditEntry{{Path: "miru", Name: "miru"}, {Path: "坂道みる", Name: "坂道みる"}}
	if err := st.SaveActorDirectoryAudit(task); err != nil {
		t.Fatal(err)
	}
	selected := []string{"miru/ABP-123"}
	group, err := service.buildActorDirectoryAuditGroup(context.Background(), task, "group_test", actorDirectoryGroupInput{
		DirectoryPaths: []string{"miru", "坂道みる"}, SelectedWorkPaths: &selected,
	})
	if err != nil {
		t.Fatal(err)
	}
	if group.IdentityStatus != "confirmed" || group.CanonicalName != "坂道みる" {
		t.Fatalf("metadata-backed canonical identity = %q / %q", group.CanonicalName, group.IdentityStatus)
	}
	if len(group.SelectedWorkPaths) != 1 || group.SelectedWorkPaths[0] != selected[0] || group.MoveCount != 1 {
		t.Fatalf("selected work preview = %+v, moves=%d", group.SelectedWorkPaths, group.MoveCount)
	}
	for _, item := range group.WorkPreview {
		if item.SourcePath == "坂道みる/SSNI-289" && item.Selected {
			t.Fatal("work already in the target directory was unexpectedly selected")
		}
	}
}
