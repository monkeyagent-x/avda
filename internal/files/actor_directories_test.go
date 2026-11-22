package files

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestActorDirectoryAuditGroupsAndMovesOnlySelectedWorkFolders(t *testing.T) {
	cfg := Config{LibraryRoot: t.TempDir(), FileMode: 0644, DirMode: 0755}
	put(t, cfg.LibraryRoot, "miru/ABP-123/ABP-123.mp4")
	put(t, cfg.LibraryRoot, "miru/ABP-123/ABP-123.nfo")
	put(t, cfg.LibraryRoot, "坂道みる/SSNI-289/SSNI-289.mp4")
	put(t, cfg.LibraryRoot, "坂道みる/SSNI-289/SSNI-289.nfo")

	preview, blockers, err := BuildActorDirectoryMergePreview(context.Background(), cfg, []string{"miru", "坂道みる"}, "坂道みる")
	if err != nil || len(blockers) != 0 {
		t.Fatalf("build preview: blockers=%v error=%v", blockers, err)
	}
	workPreview := GroupActorDirectoryMovePreview(preview)
	var selectedWork string
	for _, item := range workPreview {
		if item.SourcePath == "miru/ABP-123" {
			selectedWork = item.SourcePath
		}
		if item.SourcePath == "坂道みる/SSNI-289" && item.Selected {
			t.Fatal("work already in the target actor folder should not be selected for moving")
		}
	}
	if selectedWork == "" {
		t.Fatalf("missing source work folder in preview: %+v", workPreview)
	}

	moved, movedBytes, err := ApplyActorDirectoryMergeSelected(context.Background(), cfg, []string{"miru", "坂道みる"}, "坂道みる", []string{selectedWork}, preview)
	if err != nil {
		t.Fatalf("move selected work folder: %v", err)
	}
	if moved != 2 || movedBytes == 0 {
		t.Fatalf("moved files/bytes = %d/%d", moved, movedBytes)
	}
	for _, path := range []string{"坂道みる/ABP-123/ABP-123.mp4", "坂道みる/ABP-123/ABP-123.nfo", "坂道みる/SSNI-289/SSNI-289.mp4", "坂道みる/SSNI-289/SSNI-289.nfo"} {
		if _, err := os.Stat(filepath.Join(cfg.LibraryRoot, filepath.FromSlash(path))); err != nil {
			t.Errorf("expected work file %q to remain or arrive in the target: %v", path, err)
		}
	}
	if _, err := os.Stat(filepath.Join(cfg.LibraryRoot, "miru")); !os.IsNotExist(err) {
		t.Errorf("empty source actor directory was not removed: %v", err)
	}
}

func TestActorDirectoryAuditRejectsUnselectedOrForeignWorkPath(t *testing.T) {
	cfg := Config{LibraryRoot: t.TempDir(), FileMode: 0644, DirMode: 0755}
	put(t, cfg.LibraryRoot, "miru/ABP-123/ABP-123.mp4")
	preview, _, err := BuildActorDirectoryMergePreview(context.Background(), cfg, []string{"miru"}, "坂道みる")
	if err != nil {
		t.Fatal(err)
	}
	for _, workPath := range []string{"../outside", "other/ABP-123", "miru/_根目录"} {
		if _, _, err := ApplyActorDirectoryMergeSelected(context.Background(), cfg, []string{"miru"}, "坂道みる", []string{workPath}, preview); err == nil {
			t.Errorf("accepted unsafe or foreign work path %q", workPath)
		}
	}
	if _, err := os.Stat(filepath.Join(cfg.LibraryRoot, "miru/ABP-123/ABP-123.mp4")); err != nil {
		t.Fatalf("rejected preview changed source file: %v", err)
	}
}
