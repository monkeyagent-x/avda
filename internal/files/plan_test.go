package files

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"avda/internal/metadata"
)

func fixture(t *testing.T) (Config, Request) {
	t.Helper()
	return Config{ImportRoot: t.TempDir(), LibraryRoot: t.TempDir()}, Request{SourcePath: "work", Identity: "ipx-535", DirectoryLayout: "identity"}
}
func put(t *testing.T, root, path string) {
	t.Helper()
	full := filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte("fixture"), 0644); err != nil {
		t.Fatal(err)
	}
}
func TestBuildReadonly(t *testing.T) {
	c, r := fixture(t)
	put(t, c.ImportRoot, "work/movie.mkv")
	put(t, c.ImportRoot, "work/movie.zh.srt")
	put(t, c.ImportRoot, "work/poster.jpg")
	p, err := Build(context.Background(), c, r)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Entries) != 4 || len(p.Blockers) != 0 || p.Version == "" {
		t.Fatalf("unexpected plan %#v", p)
	}
	if p.TransferMode != "move" {
		t.Fatalf("default transfer mode = %q, want move", p.TransferMode)
	}
	if p.Entries[1].Target != "IPX-535/IPX-535.zh.srt" {
		t.Fatalf("subtitle suffix lost: %#v", p.Entries)
	}
	if _, err := os.Stat(filepath.Join(c.LibraryRoot, "IPX-535")); !os.IsNotExist(err) {
		t.Fatal("preview created target")
	}
	if _, err := os.Stat(filepath.Join(c.ImportRoot, "work/movie.mkv")); err != nil {
		t.Fatal("source changed")
	}
	p2, err := Build(context.Background(), c, r)
	if err != nil || p.Version != p2.Version {
		t.Fatal("plan not stable")
	}
	put(t, c.ImportRoot, "work/movie.mkv")
	f, err := os.OpenFile(filepath.Join(c.ImportRoot, "work/movie.mkv"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("changed")
	f.Close()
	p2, err = Build(context.Background(), c, r)
	if err != nil || p.Version == p2.Version {
		t.Fatal("stat change not fingerprinted")
	}
}

func TestBuildWithMetadataPlansStandardImageRolesAndNames(t *testing.T) {
	c, r := fixture(t)
	put(t, c.ImportRoot, "work/IPX-535.mp4")
	md := metadata.Metadata{
		Number:      "ipx-535",
		Title:       "A title",
		CoverURL:    "https://images.example/cover.jpg",
		PosterURL:   "https://images.example/poster.jpg",
		Screenshots: []string{"https://images.example/scene-1.jpg", "https://images.example/scene-2.jpg"},
	}
	r.MetadataDigest = MetadataDigest(md)
	plan, err := BuildWithMetadata(context.Background(), c, r, md)
	if err != nil || len(plan.Blockers) != 0 {
		t.Fatalf("metadata image plan failed: plan=%+v err=%v", plan, err)
	}
	want := []PlannedImage{
		{Role: "landscape", TargetBase: "IPX-535-landscape"},
		{Role: "poster", TargetBase: "IPX-535-poster"},
		{Role: "backdrop", TargetBase: "IPX-535-backdrop"},
		{Role: "screenshot_02", TargetBase: "IPX-535-backdrop-02"},
	}
	if len(plan.Images) != len(want) {
		t.Fatalf("planned images = %+v, want %+v", plan.Images, want)
	}
	for index, expected := range want {
		if plan.Images[index] != expected {
			t.Errorf("planned image %d = %+v, want %+v", index, plan.Images[index], expected)
		}
	}
	if !strings.Contains(strings.Join(plan.Warnings, " "), "远端图片") {
		t.Fatalf("plan should explain that remote images are downloaded at commit time: %v", plan.Warnings)
	}
}

func TestSingleVideoPreviewAssociatesOnlyUnambiguousSidecars(t *testing.T) {
	c, r := fixture(t)
	put(t, c.ImportRoot, "work/ABP-123.mkv")
	put(t, c.ImportRoot, "work/OTHER-456.mp4")
	put(t, c.ImportRoot, "work/ABP-123.zh.srt")
	put(t, c.ImportRoot, "work/ABP-123.nfo")
	put(t, c.ImportRoot, "work/ABP-123.cover.jpg")
	put(t, c.ImportRoot, "work/poster.jpg")
	put(t, c.ImportRoot, "work/unrelated.srt")
	r.SourcePath = "work/ABP-123.mkv"
	r.Identity = "ABP-123"
	r.IncludeSidecars = true

	plan, err := Build(context.Background(), c, r)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Blockers) != 0 {
		t.Fatalf("unassociated sibling sidecars should not block preview: %v", plan.Blockers)
	}
	want := map[string]struct {
		owner  string
		target string
	}{
		"work/ABP-123.mkv":       {target: "ABP-123/ABP-123.mkv"},
		"work/ABP-123.zh.srt":    {owner: "work/ABP-123.mkv", target: "ABP-123/ABP-123.zh.srt"},
		"work/ABP-123.nfo":       {owner: "work/ABP-123.mkv", target: "ABP-123/ABP-123.nfo"},
		"work/ABP-123.cover.jpg": {owner: "work/ABP-123.mkv", target: "ABP-123/ABP-123-cover.jpg"},
	}
	for _, entry := range plan.Entries {
		if entry.Source == "" {
			continue
		}
		expected, exists := want[entry.Source]
		if !exists {
			t.Errorf("unassociated file was included: %+v", entry)
			continue
		}
		if entry.AssociatedVideo != expected.owner || entry.Target != expected.target {
			t.Errorf("entry %q owner/target = %q/%q, want %q/%q", entry.Source, entry.AssociatedVideo, entry.Target, expected.owner, expected.target)
		}
		delete(want, entry.Source)
	}
	if len(want) != 0 {
		t.Errorf("associated entries missing: %v", want)
	}
	if len(plan.Warnings) == 0 || !strings.Contains(strings.Join(plan.Warnings, " "), "unrelated.srt") {
		t.Errorf("plan should explain excluded sidecars: %v", plan.Warnings)
	}
}

func TestDirectoryPreviewLeavesUnmatchedSubtitleInSource(t *testing.T) {
	c, r := fixture(t)
	put(t, c.ImportRoot, "work/ABP-123.mkv")
	put(t, c.ImportRoot, "work/unrelated.srt")
	r.Identity = "ABP-123"

	plan, err := Build(context.Background(), c, r)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Blockers) != 0 {
		t.Fatalf("unmatched subtitle blocked a conservative preview: %v", plan.Blockers)
	}
	for _, entry := range plan.Entries {
		if entry.Source == "work/unrelated.srt" {
			t.Fatalf("unmatched subtitle should remain in the import directory: %+v", entry)
		}
	}
	if !strings.Contains(strings.Join(plan.Warnings, " "), "unrelated.srt") {
		t.Fatalf("missing warning for unmatched subtitle: %v", plan.Warnings)
	}
}
func TestInvalidSources(t *testing.T) {
	for _, source := range []string{"../escape", "/absolute", "work/../escape", ".", "work//movie.mkv", "work\\movie.mkv"} {
		t.Run(source, func(t *testing.T) {
			c, r := fixture(t)
			r.SourcePath = source
			if _, err := Build(context.Background(), c, r); err == nil {
				t.Fatal("accepted unsafe path")
			}
		})
	}
}
func TestSymlinks(t *testing.T) {
	for _, nested := range []bool{false, true} {
		t.Run(map[bool]string{false: "source", true: "nested"}[nested], func(t *testing.T) {
			c, r := fixture(t)
			outside := t.TempDir()
			put(t, outside, "movie.mkv")
			if nested {
				put(t, c.ImportRoot, "work/movie.mkv")
				if err := os.Symlink(outside, filepath.Join(c.ImportRoot, "work/link")); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Symlink(outside, filepath.Join(c.ImportRoot, "work")); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := Build(context.Background(), c, r); err == nil {
				t.Fatal("accepted source symlink")
			}
		})
	}
}
func TestActorAndConflict(t *testing.T) {
	c, r := fixture(t)
	put(t, c.ImportRoot, "work/movie.mp4")
	r.DirectoryLayout = "actor"
	r.Actors = []string{"../../evil\\name"}
	p, err := Build(context.Background(), c, r)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(p.TargetDirectory, "..") || strings.Contains(p.TargetDirectory, "\\") || !strings.HasSuffix(p.TargetDirectory, "/IPX-535") {
		t.Fatalf("unsafe target %q", p.TargetDirectory)
	}
	r.Actors = []string{"演员甲", "演员乙"}
	p, err = Build(context.Background(), c, r)
	if err != nil || p.TargetDirectory != "_多人/IPX-535" {
		t.Fatalf("multi-actor %#v %v", p, err)
	}
	r.MultiActorPolicy = "first"
	p, err = Build(context.Background(), c, r)
	if err != nil || p.TargetDirectory != "演员甲/IPX-535" {
		t.Fatal("first actor layout failed")
	}
	put(t, c.LibraryRoot, p.Entries[0].Target)
	p2, err := Build(context.Background(), c, r)
	if err != nil || len(p2.Blockers) != 0 || p.Version == p2.Version || p2.Entries[0].ConflictAction != "skip" {
		t.Fatalf("existing file should be selectable for skip/overwrite: plan=%+v err=%v", p2, err)
	}
}
func TestDuplicateUnknownAndMultipleVideos(t *testing.T) {
	c, r := fixture(t)
	put(t, c.ImportRoot, "work/a/movie.mkv")
	put(t, c.ImportRoot, "work/b/movie.mkv")
	put(t, c.ImportRoot, "work/readme.exe")
	put(t, c.ImportRoot, "work/unrelated.srt")
	p, err := Build(context.Background(), c, r)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Entries) != 3 || len(p.Blockers) != 2 {
		t.Fatalf("missing blockers %#v", p)
	}
}
func TestTargetSymlink(t *testing.T) {
	c, r := fixture(t)
	put(t, c.ImportRoot, "work/movie.mkv")
	if err := os.Symlink(t.TempDir(), filepath.Join(c.LibraryRoot, "IPX-535")); err != nil {
		t.Fatal(err)
	}
	p, err := Build(context.Background(), c, r)
	if err != nil || len(p.Blockers) == 0 {
		t.Fatal("accepted target symlink")
	}
}
func TestLimitsAndCancellation(t *testing.T) {
	c, r := fixture(t)
	put(t, c.ImportRoot, "work/a.mkv")
	put(t, c.ImportRoot, "work/b.mkv")
	c.MaxFiles = 1
	if _, err := Build(context.Background(), c, r); err == nil {
		t.Fatal("file limit missing")
	}
	c.MaxFiles = 10
	c.MaxDepth = 1
	put(t, c.ImportRoot, "work/sub/c.mkv")
	if _, err := Build(context.Background(), c, r); err == nil {
		t.Fatal("depth limit missing")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Build(ctx, c, r); err != context.Canceled {
		t.Fatal("cancellation ignored")
	}
}
