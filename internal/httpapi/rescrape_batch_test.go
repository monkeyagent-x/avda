package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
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
	"avda/internal/store"
)

func waitForBatchOperation(t *testing.T, call func(string, string, string) *httptest.ResponseRecorder, id string) (domain.Operation, []domain.RescrapeBatchItem) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		w := call(http.MethodGet, "/api/v1/operations/"+id, "")
		if w.Code != http.StatusOK {
			t.Fatalf("get operation %s: status=%d body=%s", id, w.Code, w.Body.String())
		}
		var detail struct {
			Operation  domain.Operation           `json:"operation"`
			BatchItems []domain.RescrapeBatchItem `json:"batch_items"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
			t.Fatal(err)
		}
		if detail.Operation.Status != "pending" && detail.Operation.Status != "running" {
			return detail.Operation, detail.BatchItems
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for batch operation %s", id)
	return domain.Operation{}, nil
}

func TestLibraryRescrapeBatchValidationAndLimit(t *testing.T) {
	libraryRoot := t.TempDir()
	h := testServer(t, Options{
		FileConfig: files.Config{LibraryRoot: libraryRoot},
		Metadata: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			write(w, http.StatusNotFound, map[string]any{"error": map[string]string{"code": "not_found", "message": "not found"}})
		}),
	})

	if w := req(h, http.MethodPost, "/api/v1/operations/library-rescrape-batch-preview", `{"root":"import","items":[{"target_path":"Actor/IPX-535","number":"IPX-535"}]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-library root, got %d %s", w.Code, w.Body.String())
	}
	if w := req(h, http.MethodPost, "/api/v1/operations/library-rescrape-batch-preview", `{"root":"library","items":[]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty items, got %d %s", w.Code, w.Body.String())
	}

	tooMany := make([]map[string]string, 501)
	for i := range tooMany {
		tooMany[i] = map[string]string{
			"target_path": fmt.Sprintf("Actor/IPX-%03d", i+1),
			"number":      fmt.Sprintf("IPX-%03d", i+1),
		}
	}
	payload, _ := json.Marshal(map[string]any{
		"root":     "library",
		"items":    tooMany,
		"adapters": []string{"r18dev"},
	})
	w := req(h, http.MethodPost, "/api/v1/operations/library-rescrape-batch-preview", string(payload))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "batch_limit_exceeded") {
		t.Fatalf("expected 400 batch_limit_exceeded for 501 items, got %d %s", w.Code, w.Body.String())
	}
}

func TestLibraryRescrapeBatchPartialFailureConflictAndIdempotentApply(t *testing.T) {
	libraryRoot := t.TempDir()
	workOK := filepath.Join(libraryRoot, "Actor A", "IPX-535")
	workNoMeta := filepath.Join(libraryRoot, "Actor B", "NOPE-001")
	workConflict := filepath.Join(libraryRoot, "Actor C", "ABF-017")
	for _, dir := range []string{workOK, workNoMeta, workConflict} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	strmBytes := []byte("https://115cdn.example/video/ipx535\n")
	mp4Bytes := []byte("fake-mp4-binary-payload-unchanged")
	if err := os.WriteFile(filepath.Join(workOK, "IPX-535.strm"), strmBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workOK, "IPX-535.nfo"), []byte("<movie><title>Old</title></movie>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workNoMeta, "NOPE-001.mp4"), mp4Bytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workNoMeta, "NOPE-001.nfo"), []byte("<movie><title>Keep Me</title></movie>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workConflict, "ABF-017.strm"), []byte("https://115cdn.example/video/abf017\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var pngBuf, jpgBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 100, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 100; x++ {
			img.Set(x, y, color.RGBA{R: uint8((x * 7) % 256), G: uint8((y * 11) % 256), B: uint8(((x + y) * 13) % 256), A: 255})
		}
	}
	_ = png.Encode(&pngBuf, img)
	_ = jpeg.Encode(&jpgBuf, img, nil)
	posterBytes := pngBuf.Bytes()
	coverBytes := jpgBuf.Bytes()

	var currentInFlight, peakInFlight atomic.Int32
	metaHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := currentInFlight.Add(1)
		for {
			prev := peakInFlight.Load()
			if n <= prev || peakInFlight.CompareAndSwap(prev, n) {
				break
			}
		}
		defer currentInFlight.Add(-1)
		time.Sleep(20 * time.Millisecond)

		var q struct {
			Number string `json:"number"`
		}
		_ = json.NewDecoder(r.Body).Decode(&q)
		switch q.Number {
		case "IPX-535":
			write(w, http.StatusOK, map[string]any{
				"metadata": metadata.Metadata{
					Number: "IPX-535", Title: "New Title IPX-535", ReleaseDate: "2020-09-13",
					Actors: []string{"Actor A"}, PosterURL: "https://img.example/ipx-poster.png", CoverURL: "https://img.example/ipx-cover.jpg",
				},
			})
		case "ABF-017":
			write(w, http.StatusOK, map[string]any{
				"metadata": metadata.Metadata{
					Number: "ABF-017", Title: "Title ABF-017", ReleaseDate: "2023-05-01",
					Actors: []string{"Actor C"}, PosterURL: "https://img.example/abf-poster.png", CoverURL: "https://img.example/abf-cover.jpg",
				},
			})
		default:
			fail(w, http.StatusNotFound, "metadata_not_found", "未找到该番号的元数据")
		}
	})

	h := testServer(t, Options{
		FileConfig: files.Config{LibraryRoot: libraryRoot},
		Metadata:   metaHandler,
		RescrapeImageDownloader: func(ctx context.Context, rawURL string, limit int64, timeout time.Duration, progress files.ProgressFunc, role string) ([]byte, string, string, error) {
			if role == "poster" {
				return posterBytes, ".png", "", nil
			}
			return coverBytes, ".jpg", "", nil
		},
	})
	call := func(method, path, body string) *httptest.ResponseRecorder {
		return req(h, method, path, body)
	}

	// Request concurrency=10, verify it is clamped to <= 3.
	previewResp := call(http.MethodPost, "/api/v1/operations/library-rescrape-batch-preview", `{
		"root": "library",
		"items": [
			{"target_path": "Actor A/IPX-535", "number": "IPX-535"},
			{"target_path": "Actor B/NOPE-001", "number": "NOPE-001"},
			{"target_path": "Actor C/ABF-017", "number": "ABF-017"}
		],
		"adapters": ["r18dev"],
		"concurrency": 10
	}`)
	if previewResp.Code != http.StatusAccepted {
		t.Fatalf("batch preview start failed: %d %s", previewResp.Code, previewResp.Body.String())
	}
	var created struct {
		Operation domain.Operation `json:"operation"`
	}
	_ = json.Unmarshal(previewResp.Body.Bytes(), &created)

	previewOp, previewItems := waitForBatchOperation(t, call, created.Operation.ID)
	if previewOp.Status != "needs_review" {
		t.Fatalf("expected partial batch preview status needs_review, got %s (%s)", previewOp.Status, previewOp.ErrorMessage)
	}
	if peak := peakInFlight.Load(); peak > 3 {
		t.Fatalf("concurrency exceeded cap of 3: peak=%d", peak)
	}
	if len(previewItems) != 3 {
		t.Fatalf("expected 3 batch items, got %d", len(previewItems))
	}
	if previewItems[0].Status != "succeeded" || previewItems[1].Status != "failed" || previewItems[2].Status != "succeeded" {
		t.Fatalf("unexpected item statuses: %+v", []string{previewItems[0].Status, previewItems[1].Status, previewItems[2].Status})
	}

	// Mutate workConflict after preview to simulate snapshot conflict before apply.
	if err := os.WriteFile(filepath.Join(workConflict, "extra.txt"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Apply whole batch (NOPE-001 should be skipped, IPX-535 should succeed, ABF-017 should fail stale_plan).
	applyResp := call(http.MethodPost, "/api/v1/operations/"+created.Operation.ID+"/apply", `{"confirmed":true}`)
	if applyResp.Code != http.StatusAccepted {
		t.Fatalf("batch apply start failed: %d %s", applyResp.Code, applyResp.Body.String())
	}
	var applyCreated struct {
		Operation domain.Operation `json:"operation"`
	}
	_ = json.Unmarshal(applyResp.Body.Bytes(), &applyCreated)

	applyOp, applyItems := waitForBatchOperation(t, call, applyCreated.Operation.ID)
	if applyOp.Status != "needs_review" {
		t.Fatalf("expected partial batch apply status needs_review, got %s", applyOp.Status)
	}
	if applyItems[0].Status != "succeeded" || applyItems[0].ApplyStatus != "saved" {
		t.Fatalf("expected item 0 saved, got status=%s apply_status=%s err=%s receipt=%s", applyItems[0].Status, applyItems[0].ApplyStatus, applyItems[0].ApplyErrorMessage, string(applyItems[0].ApplyResult))
	}
	if applyItems[1].Status != "skipped" || applyItems[1].ApplyStatus != "skipped" {
		t.Fatalf("expected item 1 skipped, got status=%s apply_status=%s", applyItems[1].Status, applyItems[1].ApplyStatus)
	}
	if applyItems[2].Status != "failed" || applyItems[2].ApplyErrorCode != "stale_plan" {
		t.Fatalf("expected item 2 stale_plan failure, got status=%s code=%s", applyItems[2].Status, applyItems[2].ApplyErrorCode)
	}

	// Verify IPX-535 NFO updated and .strm bytes unchanged.
	nfoData, err := os.ReadFile(filepath.Join(workOK, "IPX-535.nfo"))
	if err != nil || !strings.Contains(string(nfoData), "New Title IPX-535") {
		t.Fatalf("expected updated NFO for IPX-535, got err=%v content=%s", err, string(nfoData))
	}
	gotStrm, err := os.ReadFile(filepath.Join(workOK, "IPX-535.strm"))
	if err != nil || !bytes.Equal(gotStrm, strmBytes) {
		t.Fatalf("expected .strm bytes unchanged")
	}
	// Verify NOPE-001 NFO and .mp4 untouched.
	keptNFO, err := os.ReadFile(filepath.Join(workNoMeta, "NOPE-001.nfo"))
	if err != nil || !strings.Contains(string(keptNFO), "Keep Me") {
		t.Fatalf("expected NOPE-001 NFO untouched, got %s", string(keptNFO))
	}
	gotMP4, err := os.ReadFile(filepath.Join(workNoMeta, "NOPE-001.mp4"))
	if err != nil || !bytes.Equal(gotMP4, mp4Bytes) {
		t.Fatalf("expected .mp4 bytes unchanged")
	}

	// Repeated apply with same selection must be idempotent (return the same operation ID).
	repeatApply := call(http.MethodPost, "/api/v1/operations/"+created.Operation.ID+"/apply", `{"confirmed":true}`)
	if repeatApply.Code != http.StatusAccepted {
		t.Fatalf("repeat apply failed: %d %s", repeatApply.Code, repeatApply.Body.String())
	}
	var repeatCreated struct {
		Operation domain.Operation `json:"operation"`
	}
	_ = json.Unmarshal(repeatApply.Body.Bytes(), &repeatCreated)
	if repeatCreated.Operation.ID != applyCreated.Operation.ID {
		t.Fatalf("repeat apply must be idempotent: got %s want %s", repeatCreated.Operation.ID, applyCreated.Operation.ID)
	}
}

func TestLibraryRescrapeBatchStartupRecoveryAndRetry(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "db.sqlite")
	libraryRoot := t.TempDir()
	for _, rel := range []string{"Actor A/IPX-535", "Actor B/IPX-536"} {
		dir := filepath.Join(libraryRoot, rel)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, filepath.Base(rel)+".strm"), []byte("https://115.example/1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	inputJSON, _ := json.Marshal(libraryRescrapeBatchPreviewInput{
		Root: "library",
		Items: []libraryRescrapeBatchItemRequest{
			{TargetPath: "Actor A/IPX-535", Number: "IPX-535"},
			{TargetPath: "Actor B/IPX-536", Number: "IPX-536"},
		},
		Adapters:      []string{"r18dev"},
		IncludeNFO:    true,
		IncludePoster: true,
		IncludeCover:  true,
		Concurrency:   2,
	})
	op, err := st.CreateRescrapeBatchOperation(store.NewOperation{
		Kind:        "library.rescrape_batch_preview",
		MediaKey:    "batch:2",
		Input:       inputJSON,
		MaxAttempts: 1,
	}, []store.NewRescrapeBatchItem{
		{ItemIndex: 0, TargetPath: "Actor A/IPX-535", Number: "IPX-535", Status: "succeeded", PlanVersion: strings.Repeat("a", 64)},
		{ItemIndex: 1, TargetPath: "Actor B/IPX-536", Number: "IPX-536", Status: "running"},
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.StartOperation(op.ID); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	// Reopen store to trigger startup recovery.
	reopened, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	recoveredOp, err := reopened.GetOperation(op.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recoveredOp.Status != "needs_review" || recoveredOp.ErrorCode != "interrupted" {
		t.Fatalf("expected recovered batch operation needs_review/interrupted, got %s/%s", recoveredOp.Status, recoveredOp.ErrorCode)
	}
	recoveredItems, err := reopened.ListRescrapeBatchItems(op.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recoveredItems[0].Status != "succeeded" || recoveredItems[1].Status != "failed" || recoveredItems[1].ErrorCode != "interrupted" {
		t.Fatalf("unexpected recovered item states: %+v", recoveredItems)
	}

	var metaLookups atomic.Int32
	h := New(reopened, Options{
		FileConfig: files.Config{LibraryRoot: libraryRoot},
		Metadata: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			metaLookups.Add(1)
			var q struct {
				Number string `json:"number"`
			}
			_ = json.NewDecoder(r.Body).Decode(&q)
			write(w, http.StatusOK, map[string]any{
				"metadata": metadata.Metadata{Number: q.Number, Title: "Recovered " + q.Number},
			})
		}),
	})

	retryResp := req(h, http.MethodPost, "/api/v1/operations/"+op.ID+"/retry", "")
	if retryResp.Code != http.StatusAccepted {
		t.Fatalf("batch retry failed: %d %s", retryResp.Code, retryResp.Body.String())
	}
	var retried struct {
		Operation domain.Operation `json:"operation"`
	}
	_ = json.Unmarshal(retryResp.Body.Bytes(), &retried)

	finalOp, finalItems := waitForBatchOperation(t, func(m, p, b string) *httptest.ResponseRecorder { return req(h, m, p, b) }, retried.Operation.ID)
	if finalOp.Status != "succeeded" {
		t.Fatalf("expected retried batch to succeed, got %s (%s)", finalOp.Status, finalOp.ErrorMessage)
	}
	if metaLookups.Load() != 1 {
		t.Fatalf("expected retry to only process 1 unfinished item, got %d lookups", metaLookups.Load())
	}
	if finalItems[0].Status != "succeeded" || finalItems[1].Status != "succeeded" {
		t.Fatalf("expected both items succeeded after retry, got %s, %s", finalItems[0].Status, finalItems[1].Status)
	}
}
