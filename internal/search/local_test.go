package search

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalSearchReturnsOnlyConfiguredVideoFilesAndRelativePaths(t *testing.T) {
	root := t.TempDir()
	mediaDirectory := filepath.Join(root, "Actors", "Example")
	if err := os.MkdirAll(mediaDirectory, 0755); err != nil {
		t.Fatal(err)
	}
	video := filepath.Join(mediaDirectory, "ABC-123 Sample.mkv")
	if err := os.WriteFile(video, []byte("video"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mediaDirectory, "ABC-123 Sample.nfo"), []byte("metadata"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "ABC-123 Secret.mkv")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(mediaDirectory, "ABC-123 Link.mkv")); err != nil {
		t.Fatal(err)
	}

	adapter := NewLocalAdapterWithLabels([]string{root}, "导入目录")
	items, err := adapter.Search(context.Background(), "abc-123", ResultLimit)
	if err != nil || len(items) != 1 {
		t.Fatalf("Search() = %#v, %v", items, err)
	}
	item := items[0]
	if item.Title != "ABC-123 Sample" || item.Kind != "本地视频" || item.RootLabel != "导入目录" || item.SourcePath != "Actors/Example/ABC-123 Sample.mkv" || !strings.Contains(item.Summary, "Actors/Example/ABC-123 Sample.mkv") {
		t.Fatalf("local result = %#v", item)
	}
	for _, private := range []string{root, outside, "ABC-123 Secret", "ABC-123 Link"} {
		if strings.Contains(item.Summary, private) || strings.Contains(item.Title, private) {
			t.Fatalf("local result leaked or included %q: %#v", private, item)
		}
	}
}

func TestLocalSearchIsOptionalAndReportsUnavailableRoots(t *testing.T) {
	if _, err := NewLocalAdapter(nil).Search(context.Background(), "title", ResultLimit); err != ErrNotConfigured {
		t.Fatalf("unconfigured local search error = %v", err)
	}
	adapter := NewLocalAdapter([]string{filepath.Join(t.TempDir(), "missing")})
	_, err := adapter.Search(context.Background(), "title", ResultLimit)
	var adapterError *AdapterError
	if err == nil || !errors.As(err, &adapterError) || adapterError.Status != "unavailable" {
		t.Fatalf("missing local root error = %v", err)
	}
}
