package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"avda/internal/files"
	"avda/internal/metadata"
	"avda/internal/metadatapi"
)

type stubRescrapeAdapter struct {
	md metadata.Metadata
}

func (s stubRescrapeAdapter) Capabilities() metadata.Capabilities {
	return metadata.Capabilities{ID: "r18dev", Lookup: true, MediaTypes: []string{"jav"}}
}

func (s stubRescrapeAdapter) Check(context.Context) error { return nil }

func (s stubRescrapeAdapter) Lookup(_ context.Context, q metadata.MetadataQuery) ([]metadata.Candidate, error) {
	return []metadata.Candidate{{
		RequestedIdentity: metadata.NormalizeNumber(q.Number),
		ReportedIdentity:  metadata.NormalizeNumber(q.Number),
		Source:            metadata.Source{Adapter: "r18dev", Upstream: "r18.dev", UpstreamID: "ipx00535"},
		Metadata:          s.md,
	}}, nil
}

func rescrapeTestServer(t *testing.T, downloader files.ImageDownloader) (http.Handler, string, string) {
	t.Helper()
	root := t.TempDir()
	importDir := filepath.Join(root, "import")
	libraryDir := filepath.Join(root, "library")
	workDir := filepath.Join(libraryDir, "Actor", "IPX-535")
	if err := os.MkdirAll(importDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "IPX-535.mp4"), []byte("video-payload"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "IPX-535.strm"), []byte("https://example.invalid/ipx535.m3u8\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "IPX-535.nfo"), []byte("<movie><title>Old</title></movie>"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "IPX-535-poster.jpg"), []byte("old-poster"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "poster.jpg"), []byte("old-generic-poster"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "IPX-535-landscape.jpg"), []byte("old-landscape"), 0644); err != nil {
		t.Fatal(err)
	}

	md := metadata.Metadata{
		Number:      "IPX-535",
		Title:       "Updated Rescraped Title",
		ReleaseDate: "2020-09-13",
		Maker:       "IDEA POCKET",
		Actors:      []string{"Actor"},
		CoverURL:    "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
		PosterURL:   "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
	}
	registry := map[string]metadata.Adapter{"r18dev": stubRescrapeAdapter{md: md}}
	infos := []struct {
		ID         string   `json:"id"`
		Configured bool     `json:"configured"`
		Upstreams  []string `json:"upstreams"`
	}{{ID: "r18dev", Configured: true, Upstreams: []string{"r18.dev"}}}
	_ = infos

	metaHandler, err := metadatapi.NewFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	_ = metaHandler
	// Build metadata handler via RegistryFromConfig-compatible stub adapter handler.
	metaMux := http.NewServeMux()
	metaMux.HandleFunc("POST /api/v1/metadata/lookup", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Adapters  []string                    `json:"adapters"`
			Selection []metadata.AdapterSelection `json:"selection"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(input.Adapters) == 1 && input.Adapters[0] == "metatube" {
			if len(input.Selection) != 1 || input.Selection[0].Adapter != "metatube" || len(input.Selection[0].Upstreams) != 1 || input.Selection[0].Upstreams[0] != "JavBus" {
				w.WriteHeader(http.StatusConflict)
				return
			}
		}
		cs, _ := registry["r18dev"].Lookup(r.Context(), metadata.MetadataQuery{MediaType: "jav", Number: "IPX-535"})
		write(w, http.StatusOK, map[string]any{"metadata": cs[0].Metadata, "needs_review": false})
	})

	h := testServer(t, Options{
		FileConfig: files.Config{
			ImportRoot:  importDir,
			LibraryRoot: libraryDir,
			FileMode:    0644,
			DirMode:     0755,
		},
		AdminToken:              "test-secret",
		Metadata:                metaMux,
		RescrapeImageDownloader: downloader,
	})
	return h, workDir, "Actor/IPX-535"
}

func sha256File(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func makeHTTPTestJacketJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 800, 538))
	for y := 0; y < 538; y++ {
		for x := 0; x < 800; x++ {
			if x < 400 {
				img.SetNRGBA(x, y, color.NRGBA{R: uint8(35 + (x % 40)), G: uint8(110 + (y % 60)), B: uint8(185 + ((x + y) % 50)), A: 255})
			} else {
				img.SetNRGBA(x, y, color.NRGBA{R: uint8(190 + ((x - 400) % 60)), G: uint8(60 + (y % 120)), B: uint8(45 + ((x + y) % 80)), A: 255})
			}
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 92}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestLibraryRescrapeAPIValidationAndEndToEnd(t *testing.T) {
	jacketJPG := makeHTTPTestJacketJPEG(t)
	dl := func(_ context.Context, _ string, _ int64, _ time.Duration, _ files.ProgressFunc, _ string) ([]byte, string, string, error) {
		return jacketJPG, ".jpg", "", nil
	}
	h, workDir, targetRel := rescrapeTestServer(t, dl)
	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer test-secret")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	waitOp := func(id string) map[string]any {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			w := call(http.MethodGet, "/api/v1/operations/"+id, "")
			var payload map[string]any
			_ = json.Unmarshal(w.Body.Bytes(), &payload)
			op := payload["operation"].(map[string]any)
			st := op["status"].(string)
			if st != "pending" && st != "running" {
				return op
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("operation %s timed out", id)
		return nil
	}

	// 1. Reject non-library root & missing directory.
	w := call(http.MethodPost, "/api/v1/operations/library-rescrape-preview", `{"root":"import","target_path":"Actor/IPX-535","number":"IPX-535","adapters":["r18dev"]}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "non_library_path") {
		t.Fatalf("expected non_library_path 400, got %d %s", w.Code, w.Body.String())
	}
	w = call(http.MethodPost, "/api/v1/operations/library-rescrape-preview", `{"root":"library","target_path":"Actor/NOPE-001","number":"NOPE-001","adapters":["r18dev"]}`)
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "library_directory_not_found") {
		t.Fatalf("expected library_directory_not_found 404, got %d %s", w.Code, w.Body.String())
	}

	// 2. Preview rescrape; verify disk untouched before confirmation.
	mp4Hash := sha256File(t, filepath.Join(workDir, "IPX-535.mp4"))
	strmHash := sha256File(t, filepath.Join(workDir, "IPX-535.strm"))
	w = call(http.MethodPost, "/api/v1/operations/library-rescrape-preview", `{"root":"library","target_path":"`+targetRel+`","number":"IPX-535","adapters":["metatube"],"metatube_upstream":"JavBus"}`)
	if w.Code != http.StatusAccepted {
		t.Fatalf("preview create = %d %s", w.Code, w.Body.String())
	}
	var created struct {
		Operation struct {
			ID string `json:"id"`
		} `json:"operation"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	previewOp := waitOp(created.Operation.ID)
	if previewOp["status"] != "succeeded" {
		t.Fatalf("preview status = %v", previewOp)
	}
	res := previewOp["result"].(map[string]any)
	planVersion := res["version"].(string)

	// Unconfirmed or stale version must be rejected.
	w = call(http.MethodPost, "/api/v1/operations/"+created.Operation.ID+"/apply", `{"plan_version":"`+planVersion+`","confirmed":false}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unconfirmed apply = %d", w.Code)
	}
	w = call(http.MethodPost, "/api/v1/operations/"+created.Operation.ID+"/apply", `{"plan_version":"`+strings.Repeat("0", 64)+`","confirmed":true}`)
	if w.Code != http.StatusConflict {
		t.Fatalf("wrong plan_version apply = %d", w.Code)
	}
	if oldNFO, _ := os.ReadFile(filepath.Join(workDir, "IPX-535.nfo")); !strings.Contains(string(oldNFO), "<title>Old</title>") {
		t.Fatalf("preview/rejected apply mutated NFO")
	}

	// 3. Confirmed apply updates NFO/poster/landscape while preserving mp4 and strm bytes.
	w = call(http.MethodPost, "/api/v1/operations/"+created.Operation.ID+"/apply", `{"plan_version":"`+planVersion+`","confirmed":true}`)
	if w.Code != http.StatusAccepted {
		t.Fatalf("apply create = %d %s", w.Code, w.Body.String())
	}
	var applyCreated struct {
		Operation struct {
			ID string `json:"id"`
		} `json:"operation"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &applyCreated)
	applyOp := waitOp(applyCreated.Operation.ID)
	if applyOp["status"] != "succeeded" {
		t.Fatalf("apply op = %v", applyOp)
	}
	for _, posterName := range []string{"IPX-535-poster.jpg", "poster.jpg"} {
		got, err := os.ReadFile(filepath.Join(workDir, posterName))
		if err != nil {
			t.Fatalf("%s not written: %v", posterName, err)
		}
		decoded, _, decErr := image.Decode(bytes.NewReader(got))
		if decErr != nil || decoded.Bounds().Dx() != 400 || decoded.Bounds().Dy() != 538 {
			t.Fatalf("%s cropped dimensions mismatch: err=%v bounds=%v", posterName, decErr, decoded.Bounds())
		}
	}
	if got := sha256File(t, filepath.Join(workDir, "IPX-535.mp4")); got != mp4Hash {
		t.Fatalf("mp4 altered")
	}
	if got := sha256File(t, filepath.Join(workDir, "IPX-535.strm")); got != strmHash {
		t.Fatalf("strm altered")
	}
}

func TestLibraryRescrapeAPIPartialSuccessAndConcurrentStale(t *testing.T) {
	jacketJPG := makeHTTPTestJacketJPEG(t)
	dl := func(_ context.Context, _ string, _ int64, _ time.Duration, _ files.ProgressFunc, role string) ([]byte, string, string, error) {
		if role == "poster" {
			return jacketJPG, ".jpg", "", nil
		}
		return nil, "", "http_status", nil
	}
	h, workDir, targetRel := rescrapeTestServer(t, dl)
	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer test-secret")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	waitOp := func(id string) map[string]any {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			w := call(http.MethodGet, "/api/v1/operations/"+id, "")
			var payload map[string]any
			_ = json.Unmarshal(w.Body.Bytes(), &payload)
			op := payload["operation"].(map[string]any)
			st := op["status"].(string)
			if st != "pending" && st != "running" {
				return op
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("operation %s timed out", id)
		return nil
	}

	// Preview 1 -> concurrent modification before apply -> fails with stale_plan.
	w := call(http.MethodPost, "/api/v1/operations/library-rescrape-preview", `{"root":"library","target_path":"`+targetRel+`","number":"IPX-535","adapters":["r18dev"]}`)
	var c1 struct{ Operation struct{ ID string } }
	_ = json.Unmarshal(w.Body.Bytes(), &c1)
	p1 := waitOp(c1.Operation.ID)
	v1 := p1["result"].(map[string]any)["version"].(string)

	_ = os.WriteFile(filepath.Join(workDir, "IPX-535.nfo"), []byte("<movie><title>Changed Externally</title></movie>"), 0644)
	w = call(http.MethodPost, "/api/v1/operations/"+c1.Operation.ID+"/apply", `{"plan_version":"`+v1+`","confirmed":true}`)
	var a1 struct{ Operation struct{ ID string } }
	_ = json.Unmarshal(w.Body.Bytes(), &a1)
	a1Done := waitOp(a1.Operation.ID)
	if a1Done["status"] != "failed" || a1Done["error_code"] != "stale_plan" {
		t.Fatalf("expected stale_plan failure, got %v", a1Done)
	}

	// Fresh preview -> partial success apply (poster + NFO succeed, landscape fails -> needs_review partial_success).
	w = call(http.MethodPost, "/api/v1/operations/library-rescrape-preview", `{"root":"library","target_path":"`+targetRel+`","number":"IPX-535","adapters":["r18dev"]}`)
	var c2 struct{ Operation struct{ ID string } }
	_ = json.Unmarshal(w.Body.Bytes(), &c2)
	p2 := waitOp(c2.Operation.ID)
	v2 := p2["result"].(map[string]any)["version"].(string)

	w = call(http.MethodPost, "/api/v1/operations/"+c2.Operation.ID+"/apply", `{"plan_version":"`+v2+`","confirmed":true}`)
	var a2 struct{ Operation struct{ ID string } }
	_ = json.Unmarshal(w.Body.Bytes(), &a2)
	a2Done := waitOp(a2.Operation.ID)
	if a2Done["status"] != "needs_review" || a2Done["error_code"] != "partial_success" {
		t.Fatalf("expected partial_success needs_review, got %v", a2Done)
	}
	if oldLandscape, _ := os.ReadFile(filepath.Join(workDir, "IPX-535-landscape.jpg")); string(oldLandscape) != "old-landscape" {
		t.Fatalf("failed landscape did not keep existing file")
	}
}
