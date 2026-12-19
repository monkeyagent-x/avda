package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"avda/internal/files"
	"avda/internal/store"
)

// This end-to-end acceptance test keeps all media and state in temporary roots.
// It exercises the same API paths used by the workbench and media browser.
func TestIsolatedMediaWorkflowAcceptance(t *testing.T) {
	importRoot, libraryRoot := t.TempDir(), t.TempDir()
	workDir := filepath.Join(importRoot, "incoming")
	if err := os.MkdirAll(workDir, 0755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"video-a.mp4":         "fixture-a",
		"video-b.mp4":         "fixture-b",
		"SNOS-315-CUSTOM.mkv": "variant fixture",
		"ABCD-999.mp4":        "wrong identity fixture",
		"video-a.zh.srt":      "subtitle a",
		"loose.zh.srt":        "subtitle b",
		"details.nfo":         "<movie><title>Fixture title</title></movie>",
		"broken.nfo":          "<movie><title>broken",
		"conflict.nfo":        "<movie><num>ABCD-999</num></movie>",
	} {
		if err := os.WriteFile(filepath.Join(workDir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	var outboundHits atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		outboundHits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer remote.Close()
	validSTRM := strings.TrimRight(remote.URL, "/") + "/fixture"
	if err := os.WriteFile(filepath.Join(workDir, "remote.strm"), []byte(validSTRM+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "invalid.strm"), []byte("file:///etc/passwd"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "large.strm"), []byte(strings.Repeat("x", (64<<10)+1)), 0644); err != nil {
		t.Fatal(err)
	}
	h := testServer(t, Options{FileConfig: files.Config{ImportRoot: importRoot, LibraryRoot: libraryRoot}})
	call := func(method, target, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		h.ServeHTTP(w, r)
		return w
	}
	processing := store.DefaultProcessingSettings()
	processing.IncludeSidecars = true
	processing.WriteNFO = false
	settingsBody, err := json.Marshal(map[string]any{"processing": processing})
	if err != nil {
		t.Fatal(err)
	}
	if response := call(http.MethodPatch, "/api/v1/settings", string(settingsBody)); response.Code != http.StatusOK {
		t.Fatalf("configure isolated sidecar processing: %d %s", response.Code, response.Body.String())
	}

	// Resolve a work context, then assign ambiguous sidecars to explicit videos.
	resolved := call(http.MethodPost, "/api/v1/work-contexts/resolve", `{"identity":"SNOS-315","root":"import","path":"incoming","path_kind":"directory"}`)
	if resolved.Code != http.StatusOK {
		t.Fatalf("resolve work: %d %s", resolved.Code, resolved.Body.String())
	}
	var contextResponse struct {
		Work struct {
			ID string `json:"work_id"`
		} `json:"work"`
	}
	if err := json.Unmarshal(resolved.Body.Bytes(), &contextResponse); err != nil || contextResponse.Work.ID == "" {
		t.Fatalf("decode work context: %v %s", err, resolved.Body.String())
	}
	workID := contextResponse.Work.ID
	link := func(sidecar, video string) *httptest.ResponseRecorder {
		kind := "subtitle"
		if strings.HasSuffix(sidecar, ".nfo") {
			kind = "nfo"
		}
		body := fmt.Sprintf(`{"root":"import","path":"incoming/%s","path_kind":"%s","video_path":"incoming/%s"}`, sidecar, kind, video)
		return call(http.MethodPost, "/api/v1/work-contexts/"+workID+"/references", body)
	}
	if w := link("loose.zh.srt", "video-b.mp4"); w.Code != http.StatusNoContent {
		t.Fatalf("link sidecar: %d %s", w.Code, w.Body.String())
	}
	if w := link("details.nfo", "video-b.mp4"); w.Code != http.StatusNoContent {
		t.Fatalf("link nfo: %d %s", w.Code, w.Body.String())
	}
	if w := link("loose.zh.srt", "video-a.mp4"); w.Code != http.StatusNoContent {
		t.Fatalf("reassign sidecar: %d %s", w.Code, w.Body.String())
	}
	references := call(http.MethodGet, "/api/v1/work-contexts/"+workID+"/references", "")
	var referenceResponse struct {
		Sidecars []struct {
			Path      string `json:"path"`
			VideoPath string `json:"video_path"`
		} `json:"sidecars"`
	}
	if references.Code != http.StatusOK || json.Unmarshal(references.Body.Bytes(), &referenceResponse) != nil {
		t.Fatalf("reassignment must replace prior owner: %d %s", references.Code, references.Body.String())
	}
	owners := map[string]string{}
	for _, sidecar := range referenceResponse.Sidecars {
		owners[sidecar.Path] = sidecar.VideoPath
	}
	if len(owners) != 2 || owners["incoming/loose.zh.srt"] != "incoming/video-a.mp4" {
		t.Fatalf("reassignment must replace prior owner: %s", references.Body.String())
	}

	// A folder plan consumes persisted associations and reports the owner per entry.
	planBody := `{"work_context_id":"` + workID + `","source_root":"import","source_path":"incoming","identity":"SNOS-315","metadata":{"number":"SNOS-315","title":"Fixture"},"directory_layout":"identity","include_sidecars":true}`
	created := call(http.MethodPost, "/api/v1/operations/folder-preview", planBody)
	if created.Code != http.StatusAccepted {
		t.Fatalf("create folder plan: %d %s", created.Code, created.Body.String())
	}
	var operationResponse struct {
		Operation struct {
			ID string `json:"id"`
		} `json:"operation"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &operationResponse); err != nil || operationResponse.Operation.ID == "" {
		t.Fatalf("decode operation: %v %s", err, created.Body.String())
	}
	var plan struct {
		Entries []struct {
			Source          string `json:"source"`
			Target          string `json:"target"`
			AssociatedVideo string `json:"associated_video"`
		} `json:"entries"`
		Blockers []string `json:"blockers"`
		Warnings []string `json:"warnings"`
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		detail := call(http.MethodGet, "/api/v1/operations/"+operationResponse.Operation.ID, "")
		if detail.Code != http.StatusOK {
			t.Fatalf("operation detail: %d %s", detail.Code, detail.Body.String())
		}
		var result struct {
			Operation struct {
				Status string          `json:"status"`
				Result json.RawMessage `json:"result"`
			} `json:"operation"`
		}
		if err := json.Unmarshal(detail.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.Operation.Status == "succeeded" || result.Operation.Status == "needs_review" {
			if err := json.Unmarshal(result.Operation.Result, &plan); err != nil {
				t.Fatalf("decode plan: %v %s", err, result.Operation.Result)
			}
			break
		}
		if result.Operation.Status == "failed" || time.Now().After(deadline) {
			t.Fatalf("folder plan did not complete: %s", detail.Body.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	wantOwners := map[string]string{
		"video-a.zh.srt": "video-a.mp4", // filename-based unique match
		"loose.zh.srt":   "video-a.mp4", // explicit reassignment
		"details.nfo":    "video-b.mp4", // explicit association
	}
	for _, entry := range plan.Entries {
		for source, owner := range wantOwners {
			if entry.Source == source || strings.HasSuffix(entry.Source, "/"+source) {
				if entry.AssociatedVideo == "" || !strings.HasSuffix(entry.AssociatedVideo, owner) {
					t.Fatalf("wrong owner for %s: %+v", source, entry)
				}
				delete(wantOwners, source)
			}
		}
	}
	if len(wantOwners) != 0 {
		t.Fatalf("plan omitted expected sidecars: %v; entries=%+v", wantOwners, plan.Entries)
	}
	if !containsAcceptanceMessage(plan.Blockers, "文件名番号与本次作品编号不一致：incoming/ABCD-999.mp4") {
		t.Fatalf("filename identity conflict must block the plan: %v", plan.Blockers)
	}
	if !containsAcceptanceMessage(plan.Warnings, "待核后缀") {
		t.Fatalf("unknown suffix should be preserved with a review warning: %v", plan.Warnings)
	}
	for _, name := range []string{"video-a.mp4", "video-b.mp4", "SNOS-315-CUSTOM.mkv", "ABCD-999.mp4", "loose.zh.srt", "details.nfo", "remote.strm", "invalid.strm", "large.strm"} {
		if _, err := os.Stat(filepath.Join(workDir, name)); err != nil {
			t.Fatalf("preview modified source fixture %s: %v", name, err)
		}
	}
	if entries, err := os.ReadDir(libraryRoot); err != nil || len(entries) != 0 {
		t.Fatalf("read-only plan wrote into library root: entries=%v err=%v", entries, err)
	}

	readSTRM := func(name string) *httptest.ResponseRecorder {
		query := url.Values{"root": {"import"}, "path": {"incoming/" + name}}
		return call(http.MethodGet, "/api/v1/media/strm?"+query.Encode(), "")
	}
	var strm struct {
		Content string `json:"content"`
		Valid   bool   `json:"valid"`
		Target  string `json:"target"`
		Warning string `json:"warning"`
	}
	valid := readSTRM("remote.strm")
	if valid.Code != http.StatusOK || json.Unmarshal(valid.Body.Bytes(), &strm) != nil || !strm.Valid || strm.Target != validSTRM {
		t.Fatalf("valid STRM preview: %d %s", valid.Code, valid.Body.String())
	}
	if outboundHits.Load() != 0 {
		t.Fatalf("STRM preview unexpectedly accessed target %d times", outboundHits.Load())
	}
	invalid := readSTRM("invalid.strm")
	if invalid.Code != http.StatusOK || json.Unmarshal(invalid.Body.Bytes(), &strm) != nil || strm.Valid || strm.Warning == "" {
		t.Fatalf("invalid STRM handling: %d %s", invalid.Code, invalid.Body.String())
	}
	large := readSTRM("large.strm")
	if large.Code < 400 {
		t.Fatalf("oversized STRM should be rejected: %d %s", large.Code, large.Body.String())
	}
	traversal := readSTRM("../outside.strm")
	if traversal.Code != http.StatusBadRequest {
		t.Fatalf("STRM path traversal accepted: %d %s", traversal.Code, traversal.Body.String())
	}

	readNFO := func(name string) *httptest.ResponseRecorder {
		query := url.Values{"root": {"import"}, "path": {"incoming/" + name}}
		return call(http.MethodGet, "/api/v1/media/nfo?"+query.Encode(), "")
	}
	for name, wantWarning := range map[string]string{"broken.nfo": "XML", "conflict.nfo": ""} {
		response := readNFO(name)
		var result struct {
			Content  string `json:"content"`
			Evidence struct {
				Number  string `json:"number"`
				Valid   bool   `json:"valid"`
				Warning string `json:"warning"`
			} `json:"evidence"`
		}
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil {
			t.Fatalf("NFO %s: %d %s", name, response.Code, response.Body.String())
		}
		if name == "broken.nfo" && (result.Evidence.Valid || !strings.Contains(result.Evidence.Warning, wantWarning) || result.Content != "<movie><title>broken") {
			t.Fatalf("invalid NFO evidence/content: %+v %q", result.Evidence, result.Content)
		}
		if name == "conflict.nfo" && (!result.Evidence.Valid || result.Evidence.Number != "ABCD-999") {
			t.Fatalf("NFO identity not preserved for review: %+v", result.Evidence)
		}
	}
}

func containsAcceptanceMessage(values []string, substring string) bool {
	for _, value := range values {
		if strings.Contains(value, substring) {
			return true
		}
	}
	return false
}
