package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"avda/internal/files"
	"avda/internal/metadata"
)

func TestMediaPreviewEndpointsAreScopedAndReadOnly(t *testing.T) {
	importRoot, libraryRoot := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(importRoot, "SNOS-315"), 0755); err != nil {
		t.Fatal(err)
	}
	image := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00}
	if err := os.WriteFile(filepath.Join(importRoot, "SNOS-315", "cover.png"), image, 0644); err != nil {
		t.Fatal(err)
	}
	nfo := "<movie><title>SNOS-315</title></movie>"
	if err := os.WriteFile(filepath.Join(importRoot, "SNOS-315", "movie.nfo"), []byte(nfo), 0644); err != nil {
		t.Fatal(err)
	}
	h := testServer(t, Options{
		FileConfig: files.Config{ImportRoot: importRoot, LibraryRoot: libraryRoot},
		AdminToken: "reader-secret",
	})
	call := func(method, target, body string, authorized bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		if authorized {
			r.Header.Set("Authorization", "Bearer reader-secret")
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	pathQuery := url.Values{"root": {"import"}, "path": {"SNOS-315"}}
	w := call(http.MethodGet, "/api/v1/media/directory?"+pathQuery.Encode(), "", true)
	if w.Code != http.StatusOK {
		t.Fatalf("directory: %d %s", w.Code, w.Body.String())
	}
	var listing files.MediaDirectoryListing
	if err := json.Unmarshal(w.Body.Bytes(), &listing); err != nil {
		t.Fatal(err)
	}
	if len(listing.Entries) != 2 || strings.Contains(w.Body.String(), importRoot) || strings.Contains(w.Body.String(), libraryRoot) {
		t.Fatalf("unexpected listing or absolute root leak: %s", w.Body.String())
	}

	imageQuery := url.Values{"root": {"import"}, "path": {"SNOS-315/cover.png"}}
	w = call(http.MethodGet, "/api/v1/media/image?"+imageQuery.Encode(), "", true)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("X-Content-Type-Options") != "nosniff" || string(w.Body.Bytes()) != string(image) {
		t.Fatalf("image: %d %s %s", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}

	nfoQuery := url.Values{"root": {"import"}, "path": {"SNOS-315/movie.nfo"}}
	w = call(http.MethodGet, "/api/v1/media/nfo?"+nfoQuery.Encode(), "", true)
	var nfoResponse struct {
		Content string `json:"content"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &nfoResponse) != nil || nfoResponse.Content != nfo {
		t.Fatalf("NFO: %d %s", w.Code, w.Body.String())
	}

	w = call(http.MethodGet, "/api/v1/media/directory?root=import&path=..%2F..", "", true)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("traversal status = %d: %s", w.Code, w.Body.String())
	}
	w = call(http.MethodGet, "/api/v1/media/directory?root=import", "", false)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d", w.Code)
	}

	metadataBody, err := json.Marshal(struct {
		Metadata metadata.Metadata `json:"metadata"`
	}{Metadata: metadata.Metadata{Number: "SNOS-315", Title: "测试 <标题>"}})
	if err != nil {
		t.Fatal(err)
	}
	w = call(http.MethodPost, "/api/v1/nfo-preview", string(metadataBody), true)
	var generated struct {
		Content string `json:"content"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &generated) != nil || !strings.Contains(generated.Content, "<originaltitle>测试 &lt;标题&gt;</originaltitle>") {
		t.Fatalf("generated NFO preview: %d %s", w.Code, w.Body.String())
	}
}

func TestMetadataImagePreviewRejectsPrivateAddress(t *testing.T) {
	h := testServer(t, Options{})
	w := req(h, http.MethodPost, "/api/v1/media/image-preview", `{"url":"http://127.0.0.1/image.png"}`)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("private image URL status = %d: %s", w.Code, w.Body.String())
	}
}
