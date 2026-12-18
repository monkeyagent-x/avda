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
	"sync/atomic"
	"testing"
	"time"

	"avda/internal/domain"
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
		result := metadata.Result{
			Metadata:   cs[0].Metadata,
			Provenance: map[string]metadata.Source{"title": cs[0].Source},
		}
		if len(input.Adapters) == 2 {
			result.Differences = map[string][]metadata.FieldAlternative{"title": {
				{Value: cs[0].Metadata.Title, Source: cs[0].Source},
				{Value: "Alternate source title", Source: metadata.Source{Adapter: "dmm", Upstream: "FANZA"}},
			}}
		}
		write(w, http.StatusOK, result)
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

func rescrapeHTTP(h http.Handler, method, path, body, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer test-secret")
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func rescrapeResponse(t *testing.T, w *httptest.ResponseRecorder, status int) domain.Operation {
	t.Helper()
	var response struct{ Operation domain.Operation }
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Operation.ID == "" {
		t.Fatalf("operation response = %d %s, want %d", w.Code, w.Body.String(), status)
	}
	return response.Operation
}

func waitRescrape(t *testing.T, h http.Handler, id string) domain.Operation {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(15 * time.Millisecond) {
		op := rescrapeResponse(t, rescrapeHTTP(h, http.MethodGet, "/api/v1/operations/"+id, "", ""), http.StatusOK)
		if op.Status != "pending" && op.Status != "running" {
			return op
		}
	}
	t.Fatalf("operation %s timed out", id)
	return domain.Operation{}
}

func TestLibraryRescrapeAPIPartialSuccessAndConcurrentStale(t *testing.T) {
	jacketJPG := makeHTTPTestJacketJPEG(t)
	var coverAttempts, posterAttempts atomic.Int32
	download := func(_ context.Context, _ string, _ int64, _ time.Duration, _ files.ProgressFunc, role string) ([]byte, string, string, error) {
		if role == "poster" {
			posterAttempts.Add(1)
		} else if coverAttempts.Add(1) <= 2 {
			return nil, "", "http_status", nil
		}
		return jacketJPG, ".jpg", "", nil
	}
	h, workDir, targetRel := rescrapeTestServer(t, download)
	create := func(route, body, key string) domain.Operation {
		return rescrapeResponse(t, rescrapeHTTP(h, http.MethodPost, "/api/v1/operations/"+route, body, key), http.StatusAccepted)
	}
	plan := func(op domain.Operation) libraryRescrapePreviewResult {
		t.Helper()
		var result libraryRescrapePreviewResult
		if op.Status != "succeeded" || json.Unmarshal(op.Result, &result) != nil || result.Version == "" {
			t.Fatalf("invalid preview operation: %s %s %s", op.Status, op.ErrorCode, op.Result)
		}
		return result
	}
	apply := func(id, version string) domain.Operation {
		op := create(id+"/apply", `{"plan_version":"`+version+`","confirmed":true}`, "")
		return waitRescrape(t, h, op.ID)
	}

	preview := create("library-rescrape-preview", `{"root":"library","target_path":"`+targetRel+`","number":"IPX-535","adapters":["r18dev","dmm"]}`, "")
	original := plan(waitRescrape(t, h, preview.ID))
	if len(original.Warnings) == 0 || !strings.Contains(string(original.MetadataResult), "Alternate source title") {
		t.Fatalf("source conflict evidence missing: %s %v", original.MetadataResult, original.Warnings)
	}
	nfo := filepath.Join(workDir, "IPX-535.nfo")
	if err := os.WriteFile(nfo, []byte("<movie><title>Changed Externally</title></movie>"), 0644); err != nil {
		t.Fatal(err)
	}
	stale := apply(preview.ID, original.Version)
	if stale.Status != "failed" || stale.ErrorCode != "stale_plan" || posterAttempts.Load() != 0 || coverAttempts.Load() != 0 {
		t.Fatalf("expected stale plan before downloading, got %s %s", stale.Status, stale.ErrorCode)
	}

	fresh := create(stale.ID+"/retry", "", "recover-stale")
	freshPlan := plan(waitRescrape(t, h, fresh.ID))
	if fresh.Kind != "library.rescrape_preview" || fresh.RetryOf != stale.ID || freshPlan.Version == original.Version || !strings.Contains(freshPlan.NFODiff.BeforeContent, "Changed Externally") {
		t.Fatalf("stale recovery did not preview current files: %s %s %+v", fresh.Kind, fresh.RetryOf, freshPlan.NFODiff)
	}
	partial := apply(fresh.ID, freshPlan.Version)
	if partial.Status != "needs_review" || partial.ErrorCode != "partial_success" || posterAttempts.Load() != 1 {
		t.Fatalf("expected partial success, got %s %s %s", partial.Status, partial.ErrorCode, partial.Result)
	}

	landscape := filepath.Join(workDir, "IPX-535-landscape.jpg")
	if old, _ := os.ReadFile(landscape); string(old) != "old-landscape" {
		t.Fatal("failed landscape did not keep the existing file")
	}
	if err := os.WriteFile(landscape, []byte("externally replaced landscape"), 0644); err != nil {
		t.Fatal(err)
	}
	posterDigest := sha256File(t, filepath.Join(workDir, "IPX-535-poster.jpg"))
	nfoDigest := sha256File(t, nfo)
	mediaDigest := sha256File(t, filepath.Join(workDir, "IPX-535.strm"))

	recovery := create(partial.ID+"/retry", "", "recover-landscape")
	if replay := create(partial.ID+"/retry", "", "recover-landscape"); replay.ID != recovery.ID {
		t.Fatalf("recovery request replay created %s and %s", recovery.ID, replay.ID)
	}
	conflict := rescrapeHTTP(h, http.MethodPost, "/api/v1/operations/"+stale.ID+"/retry", "", "recover-landscape")
	if conflict.Code != http.StatusConflict || !strings.Contains(conflict.Body.String(), "idempotency_conflict") {
		t.Fatalf("recovery key accepted a different apply: %d %s", conflict.Code, conflict.Body.String())
	}
	recoveryPlan := plan(waitRescrape(t, h, recovery.ID))
	if recovery.Kind != "library.rescrape_preview" || recovery.RetryOf != partial.ID || recoveryPlan.Version == freshPlan.Version || recoveryPlan.NFODiff.Status != "skip" ||
		len(recoveryPlan.Images) != 2 || recoveryPlan.Images[0].Status != "skip" || recoveryPlan.Images[1].Status != "update" || recoveryPlan.Images[1].ExistingSize != int64(len("externally replaced landscape")) {
		t.Fatalf("partial recovery did not preview only current landscape: %s %s %+v", recovery.Kind, recovery.RetryOf, recoveryPlan.Images)
	}
	if data, _ := os.ReadFile(landscape); string(data) != "externally replaced landscape" || coverAttempts.Load() != 1 {
		t.Fatal("recovery preview modified the existing landscape or downloaded artwork")
	}
	oldVersion := rescrapeHTTP(h, http.MethodPost, "/api/v1/operations/"+recovery.ID+"/apply", `{"plan_version":"`+freshPlan.Version+`","confirmed":true}`, "")
	if oldVersion.Code != http.StatusConflict || !strings.Contains(oldVersion.Body.String(), "stale_plan") {
		t.Fatalf("recovery accepted an older confirmation: %d %s", oldVersion.Code, oldVersion.Body.String())
	}
	failed := apply(recovery.ID, recoveryPlan.Version)
	if failed.Status != "failed" || failed.ErrorCode != "rescrape_apply_failed" {
		t.Fatalf("single failed role should keep recovery evidence: %s %s %s", failed.Status, failed.ErrorCode, failed.Result)
	}
	finalPreview := create(failed.ID+"/retry", "", "recover-landscape-again")
	finalPlan := plan(waitRescrape(t, h, finalPreview.ID))
	final := apply(finalPreview.ID, finalPlan.Version)
	var receipt files.RescrapeReceipt
	if final.Status != "succeeded" || json.Unmarshal(final.Result, &receipt) != nil || len(receipt.Results) != 3 || coverAttempts.Load() != 3 || posterAttempts.Load() != 1 {
		t.Fatalf("unexpected recovery result: %s %s, cover downloads %d, poster downloads %d", final.Status, final.Result, coverAttempts.Load(), posterAttempts.Load())
	}
	for _, result := range receipt.Results {
		want := "skipped"
		if result.Role == "landscape" {
			want = "saved"
			if result.SHA256 != sha256File(t, landscape) {
				t.Fatalf("saved landscape digest does not match disk: %+v", result)
			}
		}
		if result.Status != want {
			t.Fatalf("unexpected asset outcome: %+v", result)
		}
	}
	if sha256File(t, filepath.Join(workDir, "IPX-535-poster.jpg")) != posterDigest || sha256File(t, nfo) != nfoDigest || sha256File(t, filepath.Join(workDir, "IPX-535.strm")) != mediaDigest {
		t.Fatal("recovery changed an already applied or preserved file")
	}
}

func TestLibraryRescrapePreviewIdempotency(t *testing.T) {
	h, workDir, targetRel := rescrapeTestServer(t, nil)
	const route = "/api/v1/operations/library-rescrape-preview"
	body := `{"root":"library","target_path":"` + targetRel + `","number":"IPX-535","adapters":["r18dev"]}`
	results := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { results <- rescrapeHTTP(h, http.MethodPost, route, body, "one-preview") }()
	}
	first := <-results
	op := rescrapeResponse(t, first, http.StatusAccepted)
	if second := rescrapeResponse(t, <-results, http.StatusAccepted); second.ID != op.ID {
		t.Fatalf("concurrent submissions created %s and %s", op.ID, second.ID)
	}
	if finished := waitRescrape(t, h, op.ID); finished.Status != "succeeded" || finished.Attempts != 1 {
		t.Fatalf("preview did not run once: %s, attempts %d", finished.Status, finished.Attempts)
	}
	if err := os.Rename(workDir, workDir+"-moved"); err != nil {
		t.Fatal(err)
	}
	canonical := `{"root":"library","target_path":"` + targetRel + `/.","number":" ipx-535 ","adapters":["r18dev"],"include_nfo":true}`
	replay := rescrapeHTTP(h, http.MethodPost, route, canonical, "one-preview")
	if item := rescrapeResponse(t, replay, http.StatusAccepted); item.ID != op.ID || replay.Header().Get("Location") != first.Header().Get("Location") {
		t.Fatalf("replay did not return the stored preview: %s %s", item.ID, replay.Header().Get("Location"))
	}
	for _, tc := range []struct {
		key, body, code string
		status          int
	}{
		{"one-preview", strings.Replace(body, "r18dev", "dmm", 1), "idempotency_conflict", http.StatusConflict},
		{strings.Repeat("x", 257), body, "invalid_idempotency_key", http.StatusBadRequest},
	} {
		w := rescrapeHTTP(h, http.MethodPost, route, tc.body, tc.key)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) {
			t.Fatalf("request = %d %s, want %d %s", w.Code, w.Body.String(), tc.status, tc.code)
		}
	}
}

func TestLibraryRescrapeSelectsChosenCandidate(t *testing.T) {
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
	if err := os.WriteFile(filepath.Join(workDir, "IPX-535.strm"), []byte("https://example.invalid/ipx535.m3u8\n"), 0644); err != nil {
		t.Fatal(err)
	}

	metaMux := http.NewServeMux()
	metaMux.HandleFunc("POST /api/v1/metadata/lookup", func(w http.ResponseWriter, r *http.Request) {
		first := metadata.Candidate{
			RequestedIdentity: "IPX-535",
			ReportedIdentity:  "IPX-535",
			Source:            metadata.Source{Adapter: "metatube", Upstream: "JavBus", UpstreamID: "javbus-1"},
			Metadata:          metadata.Metadata{Number: "IPX-535", Title: "JavBus Title"},
		}
		second := metadata.Candidate{
			RequestedIdentity: "IPX-535",
			ReportedIdentity:  "IPX-535",
			Source:            metadata.Source{Adapter: "metatube", Upstream: "JAV321", UpstreamID: "jav321-2"},
			Metadata:          metadata.Metadata{Number: "IPX-535", Title: "JAV321 Chosen Title"},
		}
		write(w, http.StatusOK, metadata.Result{
			Metadata:   first.Metadata,
			Provenance: map[string]metadata.Source{"title": first.Source},
			Outcomes: []metadata.Outcome{{
				Adapter:    "metatube",
				Candidates: []metadata.Candidate{first, second},
			}},
		})
	})

	h := testServer(t, Options{
		FileConfig: files.Config{ImportRoot: importDir, LibraryRoot: libraryDir, FileMode: 0644, DirMode: 0755},
		AdminToken: "test-secret",
		Metadata:   metaMux,
	})

	body := `{"root":"library","target_path":"Actor/IPX-535","number":"IPX-535","adapters":["metatube"],"metatube_upstream":"JAV321","selected_candidate":{"adapter":"metatube","upstream":"JAV321","upstream_id":"jav321-2","number":"IPX-535"}}`
	op := rescrapeResponse(t, rescrapeHTTP(h, http.MethodPost, "/api/v1/operations/library-rescrape-preview", body, ""), http.StatusAccepted)
	done := waitRescrape(t, h, op.ID)
	var result libraryRescrapePreviewResult
	if done.Status != "succeeded" || json.Unmarshal(done.Result, &result) != nil {
		t.Fatalf("unexpected rescrape result: %s %s %s", done.Status, done.ErrorCode, done.Result)
	}
	if result.Metadata.Title != "JAV321 Chosen Title" || !strings.Contains(result.NFODiff.AfterContent, "JAV321 Chosen Title") {
		t.Fatalf("expected chosen candidate title in metadata and NFO diff, got %+v", result.Metadata)
	}
}
