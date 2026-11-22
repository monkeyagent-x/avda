package files

import (
	"avda/internal/metadata"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func commitFixture(t *testing.T) (Config, Request, Plan, metadata.Metadata) {
	t.Helper()
	c, r := fixture(t)
	put(t, c.ImportRoot, "work/movie.mkv")
	put(t, c.ImportRoot, "work/movie.zh.srt")
	m := metadata.Metadata{Number: "IPX-535", Title: "Title < & >", Actors: []string{"A & B"}}
	r.MetadataDigest = MetadataDigest(m)
	p, e := Build(context.Background(), c, r)
	if e != nil {
		t.Fatal(e)
	}
	return c, r, p, m
}
func TestCommitAndReentry(t *testing.T) {
	c, r, p, m := commitFixture(t)
	receipt, e := Commit(context.Background(), c, r, p, "task1", m)
	if e != nil {
		t.Fatal(e)
	}
	if len(receipt.Files) != 3 {
		t.Fatal(receipt)
	}
	for _, f := range receipt.Files {
		i, e := os.Stat(filepath.Join(c.LibraryRoot, p.TargetDirectory, f.Path))
		if e != nil || i.Mode().Perm() != 0644 || i.Size() != f.Size {
			t.Fatalf("bad output %#v %v", i, e)
		}
	}
	b, e := os.ReadFile(filepath.Join(c.LibraryRoot, p.TargetDirectory, "IPX-535.nfo"))
	if e != nil || !strings.Contains(string(b), "&lt;") || !strings.Contains(string(b), "A &amp; B") {
		t.Fatalf("bad NFO %s %v", b, e)
	}
	if _, e = os.Stat(filepath.Join(c.ImportRoot, "work/movie.mkv")); !os.IsNotExist(e) {
		t.Fatal("source video was not moved")
	}
	if _, e = os.Stat(filepath.Join(c.ImportRoot, "work")); !os.IsNotExist(e) {
		t.Fatal("empty source directory was not removed")
	}
	again, e := Commit(context.Background(), c, r, p, "task1", m)
	if e != nil || again.CompletedAt != receipt.CompletedAt {
		t.Fatalf("reentry %v", e)
	}
	put(t, c.ImportRoot, "work/movie.mkv")
	put(t, c.ImportRoot, "work/movie.zh.srt")
	if _, e = Commit(context.Background(), c, r, p, "task2", m); !errors.Is(e, ErrStalePlan) {
		t.Fatalf("accepted a stale preview after the target changed: %v", e)
	}
	// A refreshed preview can safely skip matching destination files while
	// retaining the source files for a later manual decision.
	p, e = BuildWithMetadata(context.Background(), c, r, m)
	if e != nil || len(p.Blockers) != 0 {
		t.Fatalf("existing destination should be reviewable: plan=%+v err=%v", p, e)
	}
	receipt, e = Commit(context.Background(), c, r, p, "task2", m)
	if e != nil || len(receipt.Files) != 0 {
		t.Fatalf("skip policy should complete without copying conflicts: receipt=%+v err=%v", receipt, e)
	}
	os.WriteFile(filepath.Join(c.LibraryRoot, p.TargetDirectory, "IPX-535.mkv"), []byte("tamper"), 0644)
	if _, e = Commit(context.Background(), c, r, p, "task1", m); !errors.Is(e, ErrTargetExists) {
		t.Fatalf("accepted tamper %v", e)
	}
}

func TestCommitCopyKeepsSourceAndReentryDoesNotDeleteIt(t *testing.T) {
	c, r, _, m := commitFixture(t)
	r.TransferMode = "copy"
	p, err := BuildWithMetadata(context.Background(), c, r, m)
	if err != nil || len(p.Blockers) != 0 || p.TransferMode != "copy" {
		t.Fatalf("copy preview = %+v, err=%v", p, err)
	}
	if !strings.Contains(strings.Join(p.Warnings, " "), "确认后复制") {
		t.Fatalf("copy preview warning did not describe copy mode: %v", p.Warnings)
	}

	receipt, err := Commit(context.Background(), c, r, p, "copy-task", m)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.TransferMode != "copy" {
		t.Fatalf("receipt transfer mode = %q, want copy", receipt.TransferMode)
	}
	for _, source := range []string{"work/movie.mkv", "work/movie.zh.srt"} {
		if _, err = os.Stat(filepath.Join(c.ImportRoot, source)); err != nil {
			t.Fatalf("copy removed source %s: %v", source, err)
		}
	}
	if _, err = os.Stat(filepath.Join(c.LibraryRoot, p.TargetDirectory, "IPX-535.mkv")); err != nil {
		t.Fatalf("copy did not publish target video: %v", err)
	}

	if _, err = Commit(context.Background(), c, r, p, "copy-task", m); err != nil {
		t.Fatalf("copy reentry failed: %v", err)
	}
	if _, err = os.Stat(filepath.Join(c.ImportRoot, "work/movie.mkv")); err != nil {
		t.Fatalf("copy reentry removed source: %v", err)
	}
}

func TestBuildRejectsUnknownTransferMode(t *testing.T) {
	c, r := fixture(t)
	put(t, c.ImportRoot, "work/movie.mkv")
	r.TransferMode = "link"
	if _, err := Build(context.Background(), c, r); err == nil || !strings.Contains(err.Error(), "move 或 copy") {
		t.Fatalf("unknown transfer mode was not rejected: %v", err)
	}
}

func TestCommitOverwriteMergesAndPreservesUnrelatedFiles(t *testing.T) {
	c, r, _, m := commitFixture(t)
	firstPlan, err := BuildWithMetadata(context.Background(), c, r, m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Commit(context.Background(), c, r, firstPlan, "first", m); err != nil {
		t.Fatal(err)
	}
	put(t, c.ImportRoot, "work/movie.mkv")
	put(t, c.ImportRoot, "work/movie.zh.srt")
	targetDir := filepath.Join(c.LibraryRoot, firstPlan.TargetDirectory)
	if err = os.WriteFile(filepath.Join(targetDir, "keep.txt"), []byte("unrelated"), 0644); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(targetDir, "IPX-535.mkv"), []byte("old target"), 0644); err != nil {
		t.Fatal(err)
	}
	r.ConflictPolicy = "overwrite"
	plan, err := BuildWithMetadata(context.Background(), c, r, m)
	if err != nil || len(plan.Blockers) != 0 {
		t.Fatalf("overwrite preview should be valid: plan=%+v err=%v", plan, err)
	}
	if len(plan.Entries) == 0 || plan.Entries[0].ConflictAction != "overwrite" {
		t.Fatalf("overwrite choice missing from plan: %+v", plan.Entries)
	}
	if _, err = Commit(context.Background(), c, r, plan, "second", m); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(targetDir, "IPX-535.mkv"))
	if err != nil || string(got) != "fixture" {
		t.Fatalf("target file was not overwritten: %q, %v", got, err)
	}
	got, err = os.ReadFile(filepath.Join(targetDir, "keep.txt"))
	if err != nil || string(got) != "unrelated" {
		t.Fatalf("unrelated destination file was not preserved: %q, %v", got, err)
	}
}
func TestPublishCrashRecovery(t *testing.T) {
	c, r, p, m := commitFixture(t)
	crash := errors.New("fault")
	_, e := commit(context.Background(), c, r, p, "task", m, func(at string) error {
		if at == "published" {
			return crash
		}
		return nil
	})
	if !errors.Is(e, crash) {
		t.Fatal(e)
	}
	receipt, e := Commit(context.Background(), c, r, p, "task", m)
	if e != nil || len(receipt.Files) != 3 {
		t.Fatalf("not recovered %v", e)
	}
}

func TestSourceCleanupCrashRecovery(t *testing.T) {
	c, r, p, m := commitFixture(t)
	crash := errors.New("interrupted during source cleanup")
	moved := 0
	_, err := commit(context.Background(), c, r, p, "task", m, func(at string) error {
		if at == "source_moved" {
			moved++
			if moved == 1 {
				return crash
			}
		}
		return nil
	})
	if !errors.Is(err, crash) {
		t.Fatalf("expected cleanup interruption, got %v", err)
	}
	if _, err = os.Stat(filepath.Join(c.ImportRoot, "work/movie.mkv")); !os.IsNotExist(err) {
		t.Fatalf("first planned source was not removed before interruption: %v", err)
	}
	if _, err = os.Stat(filepath.Join(c.ImportRoot, "work/movie.zh.srt")); err != nil {
		t.Fatalf("remaining source was unexpectedly removed: %v", err)
	}

	if _, err = Commit(context.Background(), c, r, p, "task", m); err != nil {
		t.Fatalf("retry did not finish source cleanup: %v", err)
	}
	for _, source := range []string{"work/movie.mkv", "work/movie.zh.srt"} {
		if _, err = os.Stat(filepath.Join(c.ImportRoot, source)); !os.IsNotExist(err) {
			t.Fatalf("source remains after recovery (%s): %v", source, err)
		}
	}
	if _, err = os.Stat(filepath.Join(c.ImportRoot, "work")); !os.IsNotExist(err) {
		t.Fatalf("empty source directory remains after recovery: %v", err)
	}
}

func TestChangedSourceIsPreservedAfterPublish(t *testing.T) {
	c, r, p, m := commitFixture(t)
	source := filepath.Join(c.ImportRoot, "work/movie.mkv")
	changed := []byte("source changed after target publication")
	_, err := commit(context.Background(), c, r, p, "task", m, func(at string) error {
		if at == "published" {
			return os.WriteFile(source, changed, 0644)
		}
		return nil
	})
	if !errors.Is(err, ErrStalePlan) {
		t.Fatalf("changed source was not rejected: %v", err)
	}
	got, err := os.ReadFile(source)
	if err != nil || !bytes.Equal(got, changed) {
		t.Fatalf("changed source was not preserved: %q, %v", got, err)
	}
	if _, err = os.Stat(filepath.Join(c.LibraryRoot, p.TargetDirectory, "IPX-535.mkv")); err != nil {
		t.Fatalf("published target is missing: %v", err)
	}
}

func TestCopyFailureNoPartialPublish(t *testing.T) {
	c, r, p, m := commitFixture(t)
	_, e := commit(context.Background(), c, r, p, "task", m, func(at string) error { return errors.New("copy failure") })
	if e == nil {
		t.Fatal("missing fault")
	}
	if _, e = os.Stat(filepath.Join(c.LibraryRoot, p.TargetDirectory)); !os.IsNotExist(e) {
		t.Fatal("partially published")
	}
	if _, e = Commit(context.Background(), c, r, p, "task", m); e != nil {
		t.Fatal(e)
	}
}
func TestStaleAndExistingEmptyDirectory(t *testing.T) {
	c, r, p, m := commitFixture(t)
	os.Mkdir(filepath.Join(c.LibraryRoot, p.TargetDirectory), 0755)
	if _, e := Commit(context.Background(), c, r, p, "task", m); !errors.Is(e, ErrStalePlan) {
		t.Fatalf("accepted a stale preview after an empty target directory appeared: %v", e)
	}
	p, e := BuildWithMetadata(context.Background(), c, r, m)
	if e != nil || len(p.Blockers) != 0 {
		t.Fatalf("empty directory should allow a refreshed preview: plan=%+v err=%v", p, e)
	}
	if _, e = Commit(context.Background(), c, r, p, "task", m); e != nil {
		t.Fatalf("refreshed preview could not merge into empty target: %v", e)
	}
	put(t, c.ImportRoot, "work/new.jpg")
	if _, e := Commit(context.Background(), c, r, p, "task2", m); !errors.Is(e, ErrStalePlan) {
		t.Fatalf("stale accepted %v", e)
	}
}
func TestCommitMetadataAndConfigVersion(t *testing.T) {
	c, r, p, m := commitFixture(t)
	m.Title = "changed"
	if _, e := Commit(context.Background(), c, r, p, "task", m); !errors.Is(e, ErrStalePlan) {
		t.Fatal(e)
	}
	m.Title = "Title < & >"
	c.FileMode = 0600
	if _, e := Commit(context.Background(), c, r, p, "task", m); !errors.Is(e, ErrStalePlan) {
		t.Fatal(e)
	}
	r.MetadataDigest = MetadataDigest(m)
	p, _ = Build(context.Background(), c, r)
	c.DirMode = 0700
	p, _ = Build(context.Background(), c, r)
	receipt, e := Commit(context.Background(), c, r, p, "task", m)
	if e != nil {
		t.Fatal(e)
	}
	for _, f := range receipt.Files {
		i, _ := os.Stat(filepath.Join(c.LibraryRoot, p.TargetDirectory, f.Path))
		if i.Mode().Perm() != 0600 {
			t.Fatal("mode")
		}
	}
}
func TestCommitRejectSymlinkRace(t *testing.T) {
	c, r, p, m := commitFixture(t)
	outside := t.TempDir()
	put(t, outside, "movie.mkv")
	_, e := commit(context.Background(), c, r, p, "task", m, func(at string) error {
		if at == "copied" {
			os.Remove(filepath.Join(c.ImportRoot, "work/movie.mkv"))
			os.Symlink(filepath.Join(outside, "movie.mkv"), filepath.Join(c.ImportRoot, "work/movie.mkv"))
		}
		return nil
	})
	if e == nil {
		t.Fatal("accepted source replaced with symlink")
	}
	if _, e = os.Stat(filepath.Join(c.LibraryRoot, p.TargetDirectory)); !os.IsNotExist(e) {
		t.Fatal("published")
	}
}
func TestNFOReferencesOnlySuccessfullySavedLocalImages(t *testing.T) {
	md := metadata.Metadata{Number: "ABP-123", Title: "A title"}
	results := []ImageResult{
		{Role: "poster", Status: "saved", Path: "ABP-123-poster.jpg"},
		{Role: "landscape", Status: "saved", Path: "ABP-123-landscape.jpg"},
		{Role: "backdrop", Status: "failed", Reason: "download_failed"},
	}
	nfo, err := makeNFOWithImages(md, results)
	if err != nil {
		t.Fatal(err)
	}
	text := string(nfo)
	for _, expected := range []string{
		`<thumb aspect="poster">ABP-123-poster.jpg</thumb>`,
		`<thumb>ABP-123-landscape.jpg</thumb>`,
	} {
		if !strings.Contains(text, expected) {
			t.Fatalf("NFO missing local image reference %q: %s", expected, text)
		}
	}
	if strings.Contains(text, "backdrop") {
		t.Fatalf("NFO references an image that did not save: %s", text)
	}
	if _, err = makeNFOWithImages(md, []ImageResult{{Role: "poster", Status: "saved", Path: "../outside.jpg"}}); err == nil {
		t.Fatal("NFO accepted an image reference outside the work directory")
	}
}

func TestNFOAssociationAndRejectControls(t *testing.T) {
	c, r, _, m := commitFixture(t)
	r.IncludeSidecars = true
	put(t, c.ImportRoot, "work/movie.nfo")
	p, e := Build(context.Background(), c, r)
	if e != nil || len(p.Blockers) != 0 {
		t.Fatal(e, p)
	}
	associatedNFO := false
	for _, entry := range p.Entries {
		if entry.Kind == "generated_nfo" && entry.Source == "work/movie.nfo" && entry.AssociatedVideo == "work/movie.mkv" && entry.Target == "IPX-535/IPX-535.nfo" {
			associatedNFO = true
		}
	}
	if !associatedNFO {
		t.Fatalf("matching NFO was not associated with its video: %+v", p.Entries)
	}
	m.Title = "invalid\x01"
	r.MetadataDigest = MetadataDigest(m)
	p, _ = Build(context.Background(), c, r)
	if _, e = Commit(context.Background(), c, r, p, "task", m); e == nil {
		t.Fatal("accepted invalid XML")
	}
}
func TestCommitContextAndOverlap(t *testing.T) {
	c, r, p, m := commitFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := Commit(ctx, c, r, p, "task", m); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	c.LibraryRoot = c.ImportRoot
	if _, e := Build(context.Background(), c, r); e == nil {
		t.Fatal("accepted overlap")
	}
}
func TestPublishRaceMergesIntoNewEmptyTarget(t *testing.T) {
	c, r, p, m := commitFixture(t)
	_, e := commit(context.Background(), c, r, p, "task", m, func(at string) error {
		if at == "before_publish" {
			return os.Mkdir(filepath.Join(c.LibraryRoot, p.TargetDirectory), 0755)
		}
		return nil
	})
	if e != nil {
		t.Fatalf("race-created empty directory should be merged safely: %v", e)
	}
	entries, e := os.ReadDir(filepath.Join(c.LibraryRoot, p.TargetDirectory))
	if e != nil || len(entries) != 4 {
		t.Fatalf("race target should contain three planned files and a receipt: entries=%v err=%v", entries, e)
	}
}
func TestActorDirectoryAndCancelledCopy(t *testing.T) {
	c, r, _, m := commitFixture(t)
	r.DirectoryLayout = "actor"
	r.Actors = m.Actors
	p, e := Build(context.Background(), c, r)
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	_, e = commit(ctx, c, r, p, "task", m, func(at string) error {
		if at == "copied" {
			cancel()
		}
		return nil
	})
	if !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e = Commit(context.Background(), c, r, p, "task", m); e != nil {
		t.Fatal(e)
	}
	i, _ := os.Stat(filepath.Join(c.LibraryRoot, p.TargetDirectory))
	if i.Mode().Perm() != 0755 {
		t.Fatal("directory mode")
	}
}
func TestSymlinkStagingAndTarget(t *testing.T) {
	c, r, p, m := commitFixture(t)
	os.Symlink(t.TempDir(), filepath.Join(c.LibraryRoot, ".avda-staging"))
	if _, e := Commit(context.Background(), c, r, p, "task", m); e == nil {
		t.Fatal("accepted staging symlink")
	}
	os.Remove(filepath.Join(c.LibraryRoot, ".avda-staging"))
	os.Symlink(t.TempDir(), filepath.Join(c.LibraryRoot, p.TargetDirectory))
	if _, e := Commit(context.Background(), c, r, p, "task", m); e == nil {
		t.Fatal("accepted target symlink")
	}
}
func TestSameStatDifferentInodeStale(t *testing.T) {
	c, r, p, m := commitFixture(t)
	path := filepath.Join(c.ImportRoot, "work/movie.mkv")
	info, _ := os.Stat(path)
	replacement := path + ".replacement"
	if e := os.WriteFile(replacement, []byte("fixture"), info.Mode().Perm()); e != nil {
		t.Fatal(e)
	}
	if e := os.Chtimes(replacement, info.ModTime(), info.ModTime()); e != nil {
		t.Fatal(e)
	}
	if e := os.Rename(replacement, path); e != nil {
		t.Fatal(e)
	}
	if _, e := Commit(context.Background(), c, r, p, "task", m); !errors.Is(e, ErrStalePlan) {
		t.Fatalf("inode replacement accepted: %v", e)
	}
}
func TestReceiptRejectsPermissionChanges(t *testing.T) {
	for _, name := range []string{"IPX-535.mkv", "IPX-535.nfo", receiptName("task"), "."} {
		t.Run(name, func(t *testing.T) {
			c, r, p, m := commitFixture(t)
			if _, e := Commit(context.Background(), c, r, p, "task", m); e != nil {
				t.Fatal(e)
			}
			if e := os.Chmod(filepath.Join(c.LibraryRoot, p.TargetDirectory, name), 0700); e != nil {
				t.Fatal(e)
			}
			if _, e := Commit(context.Background(), c, r, p, "task", m); !errors.Is(e, ErrTargetExists) {
				t.Fatalf("permission tamper accepted: %v", e)
			}
		})
	}
}
func TestAbandonedOwnedStageCleanup(t *testing.T) {
	c, r, p, m := commitFixture(t)
	stages := filepath.Join(c.LibraryRoot, ".avda-staging")
	os.Mkdir(stages, 0700)
	key := digest("task")
	owned := filepath.Join(stages, key+"-old")
	unknown := filepath.Join(stages, key+"-unowned")
	os.Mkdir(owned, 0700)
	os.Mkdir(unknown, 0700)
	src, _ := rootPath(c.ImportRoot)
	dst, _ := rootPath(c.LibraryRoot)
	b, _ := json.Marshal(stageOwner{TaskID: "task", Version: p.Version, Roots: rootDigest(src, dst)})
	os.WriteFile(filepath.Join(owned, stageOwnerName), b, 0600)
	os.WriteFile(filepath.Join(owned, "partial.mkv"), []byte("partial"), 0600)
	os.WriteFile(filepath.Join(unknown, "someone-elses-data"), []byte("keep"), 0600)
	if _, e := Commit(context.Background(), c, r, p, "task", m); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(owned); !os.IsNotExist(e) {
		t.Fatal("old owned stage retained")
	}
	if _, e := os.Stat(filepath.Join(unknown, "someone-elses-data")); e != nil {
		t.Fatal("unowned stage touched")
	}
}
func TestReentrySyncFailureStillRecoverable(t *testing.T) {
	c, r, p, m := commitFixture(t)
	if _, e := Commit(context.Background(), c, r, p, "task", m); e != nil {
		t.Fatal(e)
	}
	fault := errors.New("sync failure")
	if _, e := commit(context.Background(), c, r, p, "task", m, func(at string) error {
		if at == "receipt_sync" {
			return fault
		}
		return nil
	}); !errors.Is(e, fault) {
		t.Fatal("reentry sync path not run", e)
	}
	if _, e := Commit(context.Background(), c, r, p, "task", m); e != nil {
		t.Fatal(e)
	}
}
