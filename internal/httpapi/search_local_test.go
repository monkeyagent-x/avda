package httpapi

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnifiedSearchLocalSourceUsesConfiguredRootAndHidesAbsolutePath(t *testing.T) {
	root := t.TempDir()
	importRoot := filepath.Join(root, "incoming", "porn")
	libraryRoot := filepath.Join(root, "library", "porn")
	if err := os.MkdirAll(importRoot, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(libraryRoot, 0755); err != nil {
		t.Fatal(err)
	}
	mediaPath := filepath.Join(importRoot, "Actor", "XYZ-91 Sample.mp4")
	if err := os.MkdirAll(filepath.Dir(mediaPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mediaPath, []byte("video"), 0600); err != nil {
		t.Fatal(err)
	}
	libraryPath := filepath.Join(libraryRoot, "Actor", "XYZ-91 Sample.mp4")
	if err := os.MkdirAll(filepath.Dir(libraryPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(libraryPath, []byte("video"), 0600); err != nil {
		t.Fatal(err)
	}
	h := testServer(t, Options{
		LocalSearchRoots:      []string{importRoot, libraryRoot},
		LocalSearchRootLabels: []string{"导入目录", "媒体库"},
	})
	w := req(h, http.MethodPost, "/api/v1/search", `{"query":"XYZ-91","sources":["local"]}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"source":"local"`) || !strings.Contains(w.Body.String(), "XYZ-91 Sample") {
		t.Fatalf("local search returned %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"root_label":"导入目录"`) || !strings.Contains(w.Body.String(), `"root_label":"媒体库"`) || !strings.Contains(w.Body.String(), `"source_path":"Actor/XYZ-91 Sample.mp4"`) {
		t.Fatalf("local search omitted root provenance or relative source path: %s", w.Body.String())
	}
	if strings.Contains(w.Body.String(), root) || strings.Contains(w.Body.String(), "video") {
		t.Fatalf("local search exposed absolute path or file contents: %s", w.Body.String())
	}
}
