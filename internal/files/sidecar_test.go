package files

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sidecarFixture(t *testing.T) (Config, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "nested"), 0755); err != nil {
		t.Fatal(err)
	}
	video := filepath.Join(root, "nested", "IPX-535.mkv")
	if err := os.WriteFile(video, []byte("video fixture"), 0644); err != nil {
		t.Fatal(err)
	}
	return Config{ImportRoot: root, FileMode: 0644}, "nested/IPX-535.mkv"
}

func TestWriteSubtitleSidecarCreatesSameDirectoryAndIsIdempotent(t *testing.T) {
	cfg, relative := sidecarFixture(t)
	content := []byte("1\n00:00:01,000 --> 00:00:02,000\nhello\n")
	if err := ValidateVideoPath(cfg, "import", relative); err != nil {
		t.Fatal(err)
	}
	receipt, err := WriteSubtitleSidecar(context.Background(), cfg, "import", relative, "zh-CN", "operation-1", content)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.SubtitlePath != "nested/IPX-535.zh-CN.srt" || receipt.AlreadyPresent {
		t.Fatalf("unexpected receipt: %+v", receipt)
	}
	stored, err := os.ReadFile(filepath.Join(cfg.ImportRoot, filepath.FromSlash(receipt.SubtitlePath)))
	if err != nil || string(stored) != string(content) {
		t.Fatalf("subtitle was not published: %q, %v", stored, err)
	}
	retry, err := WriteSubtitleSidecar(context.Background(), cfg, "import", relative, "zh-CN", "operation-2", content)
	if err != nil || !retry.AlreadyPresent {
		t.Fatalf("identical repeat was not idempotent: %+v, %v", retry, err)
	}
}

func TestWriteSubtitleSidecarNeverOverwritesDifferentSubtitle(t *testing.T) {
	cfg, relative := sidecarFixture(t)
	path := filepath.Join(cfg.ImportRoot, "nested", "IPX-535.zh-TW.srt")
	if err := os.WriteFile(path, []byte("user subtitle"), 0644); err != nil {
		t.Fatal(err)
	}
	_, err := WriteSubtitleSidecar(context.Background(), cfg, "import", relative, "zh-TW", "operation-1", []byte("downloaded subtitle"))
	if !errors.Is(err, ErrSidecarExists) {
		t.Fatalf("expected no-overwrite error, got %v", err)
	}
	stored, readErr := os.ReadFile(path)
	if readErr != nil || string(stored) != "user subtitle" {
		t.Fatalf("existing subtitle changed: %q, %v", stored, readErr)
	}
}

func TestSubtitleSidecarRejectsUnsafeOrNonVideoPaths(t *testing.T) {
	cfg, relative := sidecarFixture(t)
	if err := os.Symlink(filepath.Join(cfg.ImportRoot, "nested", "IPX-535.mkv"), filepath.Join(cfg.ImportRoot, "nested", "link.mkv")); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"../outside.mkv", filepath.Join(cfg.ImportRoot, relative), "nested/link.mkv", "nested/readme.txt"} {
		if err := ValidateVideoPath(cfg, "import", value); err == nil {
			t.Fatalf("unsafe video path accepted: %q", value)
		}
		if _, err := WriteSubtitleSidecar(context.Background(), cfg, "import", value, "zh-CN", "operation-1", []byte("caption")); err == nil {
			t.Fatalf("unsafe sidecar path accepted: %q", value)
		}
	}
	if _, err := WriteSubtitleSidecar(context.Background(), cfg, "import", relative, "../../x", "operation-1", []byte("caption")); err == nil {
		t.Fatal("unsafe language accepted")
	}
	if _, err := WriteSubtitleSidecar(context.Background(), cfg, "import", relative, "zh-CN", "", []byte("caption")); err == nil {
		t.Fatal("empty operation ID accepted")
	}
	if strings.Contains(relative, "\\") {
		t.Fatalf("test path unexpectedly has a backslash: %q", relative)
	}
}

func TestWriteSubtitleSidecarSupportsConfiguredLibraryRoot(t *testing.T) {
	cfg, relative := sidecarFixture(t)
	library := t.TempDir()
	if err := os.WriteFile(filepath.Join(library, "IPX-535.mp4"), []byte("video fixture"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg.LibraryRoot = library
	if err := ValidateVideoPath(cfg, "library", "IPX-535.mp4"); err != nil {
		t.Fatal(err)
	}
	receipt, err := WriteSubtitleSidecar(context.Background(), cfg, "library", "IPX-535.mp4", "zh", "operation-1", []byte("subtitle"))
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Root != "library" || receipt.SubtitlePath != "IPX-535.zh.srt" {
		t.Fatalf("unexpected library sidecar result: %+v (fixture %s)", receipt, relative)
	}
}
