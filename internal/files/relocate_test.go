package files

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"avda/internal/metadata"
)

func TestLibraryRelocateMovesWorkAndCleansOnlyEmptyParents(t *testing.T) {
	library := t.TempDir()
	src := filepath.Join(library, "_failed", "no-metadata", "STAR-886")
	other := filepath.Join(library, "_failed", "no-metadata", "KEEP-001")
	if err := os.MkdirAll(src, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(other, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "STAR-886.mp4"), []byte("video"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "STAR-886.nfo"), []byte("<movie/>"), 0644); err != nil {
		t.Fatal(err)
	}

	cfg := Config{LibraryRoot: library, FileMode: 0644, DirMode: 0755}
	target, _, err := ComputeLibraryWorkTarget(cfg, Request{
		Identity:        "STAR-886",
		DirectoryLayout: "actor",
		Output:          OutputOptions{FolderTemplate: "<ID>"},
	}, metadata.Metadata{Number: "STAR-886", Title: "Title", Actors: []string{"小倉由菜"}})
	if err != nil {
		t.Fatalf("ComputeLibraryWorkTarget error = %v", err)
	}
	if target != "小倉由菜/STAR-886" {
		t.Fatalf("target = %q, want 小倉由菜/STAR-886", target)
	}

	plan, err := BuildLibraryRelocatePlan(context.Background(), cfg, "_failed/no-metadata/STAR-886", target)
	if err != nil {
		t.Fatalf("BuildLibraryRelocatePlan error = %v", err)
	}
	if len(plan.Blockers) != 0 || len(plan.Files) != 2 {
		t.Fatalf("unexpected plan: %+v", plan)
	}

	receipt, err := ApplyLibraryRelocate(context.Background(), cfg, plan)
	if err != nil {
		t.Fatalf("ApplyLibraryRelocate error = %v", err)
	}
	if receipt.TargetDirectory != "小倉由菜/STAR-886" || receipt.FileCount != 2 {
		t.Fatalf("unexpected receipt: %+v", receipt)
	}
	if _, err := os.Stat(filepath.Join(library, "小倉由菜", "STAR-886", "STAR-886.mp4")); err != nil {
		t.Fatalf("moved video missing: %v", err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("source directory should be gone, err=%v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("sibling directory should remain: %v", err)
	}
}

func TestLibraryRelocateBlocksExistingTargetAndDetectsStale(t *testing.T) {
	library := t.TempDir()
	src := filepath.Join(library, "_failed", "STAR-886")
	dst := filepath.Join(library, "小倉由菜", "STAR-886")
	if err := os.MkdirAll(src, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "STAR-886.strm"), []byte("https://example.invalid\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg := Config{LibraryRoot: library, FileMode: 0644, DirMode: 0755}

	plan, err := BuildLibraryRelocatePlan(context.Background(), cfg, "_failed/STAR-886", "小倉由菜/STAR-886")
	if err != nil {
		t.Fatal(err)
	}
	// Mutate source directory -> stale plan rejected.
	if err := os.WriteFile(filepath.Join(src, "extra.txt"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyLibraryRelocate(context.Background(), cfg, plan); !errors.Is(err, ErrStalePlan) {
		t.Fatalf("expected ErrStalePlan, got %v", err)
	}

	// Existing target -> blocked.
	if err := os.MkdirAll(dst, 0755); err != nil {
		t.Fatal(err)
	}
	blocked, err := BuildLibraryRelocatePlan(context.Background(), cfg, "_failed/STAR-886", "小倉由菜/STAR-886")
	if err != nil {
		t.Fatal(err)
	}
	if len(blocked.Blockers) == 0 {
		t.Fatalf("expected blocker for existing target, got %+v", blocked)
	}
}
