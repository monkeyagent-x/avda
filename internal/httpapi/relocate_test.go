package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"avda/internal/files"
	"avda/internal/store"
)

func TestLibraryRelocateEndpointsPreviewAndApply(t *testing.T) {
	root := t.TempDir()
	importDir := filepath.Join(root, "import")
	libraryDir := filepath.Join(root, "library")
	workDir := filepath.Join(libraryDir, "_failed", "no-metadata", "STAR-886")
	siblingDir := filepath.Join(libraryDir, "_failed", "no-metadata", "KEEP-001")
	if err := os.MkdirAll(importDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(siblingDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "STAR-886.mp4"), []byte("video"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "STAR-886.nfo"), []byte(`<movie><title>Title</title><num>STAR-886</num><actor><name>小倉由菜</name></actor></movie>`), 0644); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(filepath.Join(root, "avda.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	settings, err := st.Settings()
	if err != nil {
		t.Fatal(err)
	}
	settings.Processing.MultiActorPolicy = "first"
	if err := st.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}

	h := New(st, Options{
		FileConfig: files.Config{
			ImportRoot:  importDir,
			LibraryRoot: libraryDir,
			FileMode:    0644,
			DirMode:     0755,
		},
		AdminToken: "test-secret",
	})

	call := func(route, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, route, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer test-secret")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	previewRec := call("/api/v1/media/library-relocate-preview", `{"source_path":"_failed/no-metadata/STAR-886","number":"STAR-886"}`)
	if previewRec.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s", previewRec.Code, previewRec.Body.String())
	}
	var previewResp struct {
		Plan            files.LibraryRelocatePlan `json:"plan"`
		SuggestedTarget string                    `json:"suggested_target_directory"`
	}
	if err := json.Unmarshal(previewRec.Body.Bytes(), &previewResp); err != nil {
		t.Fatal(err)
	}
	if previewResp.SuggestedTarget != "小倉由菜/STAR-886" || previewResp.Plan.TargetDirectory != "小倉由菜/STAR-886" || len(previewResp.Plan.Blockers) != 0 {
		t.Fatalf("unexpected preview: %+v", previewResp)
	}

	applyBody, _ := json.Marshal(map[string]any{
		"source_path":  previewResp.Plan.SourceDirectory,
		"target_path":  previewResp.Plan.TargetDirectory,
		"plan_version": previewResp.Plan.Version,
		"confirmed":    true,
	})
	applyRec := call("/api/v1/media/library-relocate-apply", string(applyBody))
	if applyRec.Code != http.StatusOK {
		t.Fatalf("apply status = %d body = %s", applyRec.Code, applyRec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(libraryDir, "小倉由菜", "STAR-886", "STAR-886.mp4")); err != nil {
		t.Fatalf("expected moved file at target: %v", err)
	}
	if _, err := os.Stat(siblingDir); err != nil {
		t.Fatalf("expected sibling directory untouched: %v", err)
	}
}
