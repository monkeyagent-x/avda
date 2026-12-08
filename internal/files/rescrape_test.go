package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"avda/internal/metadata"
)

func testJPEGBytes() []byte {
	return []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F'}
}

func testWEBPBytes() []byte {
	return []byte{'R', 'I', 'F', 'F', 0x10, 0x00, 0x00, 0x00, 'W', 'E', 'B', 'P', 'V', 'P', '8', ' '}
}

func fileDigest(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func setupLibraryWorkFixture(t *testing.T) (Config, string) {
	t.Helper()
	root := t.TempDir()
	library := filepath.Join(root, "library")
	workRel := filepath.Join("Actor", "IPX-535")
	workDir := filepath.Join(library, workRel)
	if err := os.MkdirAll(workDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "IPX-535.mp4"), []byte("original-video-bytes-0123456789"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "IPX-535.strm"), []byte("https://example.invalid/stream/ipx535\r\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "IPX-535.nfo"), []byte("<movie><title>Old Title</title><uniqueid type=\"jav\" default=\"true\">IPX-535</uniqueid></movie>"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "IPX-535-poster.jpg"), []byte("old-poster-bytes"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "IPX-535-landscape.jpg"), []byte("old-landscape-bytes"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		ImportRoot:  filepath.Join(root, "import"),
		LibraryRoot: library,
		FileMode:    0644,
		DirMode:     0755,
	}
	if err := os.MkdirAll(cfg.ImportRoot, 0755); err != nil {
		t.Fatal(err)
	}
	return cfg, filepath.ToSlash(workRel)
}

func TestLibraryRescrapePlanAndApplyPreservesVideoAndSTRM(t *testing.T) {
	cfg, workRel := setupLibraryWorkFixture(t)
	workDir := filepath.Join(cfg.LibraryRoot, filepath.FromSlash(workRel))
	mp4HashBefore := fileDigest(t, filepath.Join(workDir, "IPX-535.mp4"))
	strmHashBefore := fileDigest(t, filepath.Join(workDir, "IPX-535.strm"))

	md := metadata.Metadata{
		Number:      "IPX-535",
		Title:       "New Rescraped Title",
		ReleaseDate: "2020-09-13",
		Runtime:     120,
		Maker:       "IDEA POCKET",
		Actors:      []string{"Actor"},
		CoverURL:    "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
		PosterURL:   "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.webp",
	}
	opts := RescrapeOptions{
		TargetPath:    workRel,
		Identity:      "IPX-535",
		IncludeNFO:    true,
		IncludePoster: true,
		IncludeCover:  true,
	}

	plan, err := BuildLibraryRescrapePlan(context.Background(), cfg, opts, md)
	if err != nil {
		t.Fatalf("BuildLibraryRescrapePlan: %v", err)
	}
	if len(plan.Blockers) != 0 {
		t.Fatalf("unexpected blockers: %v", plan.Blockers)
	}
	if plan.NFODiff.Status != "update" || !strings.Contains(plan.NFODiff.BeforeContent, "Old Title") || !strings.Contains(plan.NFODiff.AfterContent, "New Rescraped Title") {
		t.Fatalf("unexpected NFO diff: %+v", plan.NFODiff)
	}
	if len(plan.PreservedMedia) != 2 {
		t.Fatalf("expected 2 preserved media files, got %+v", plan.PreservedMedia)
	}

	// Verify preview did not touch any files on disk.
	if got, _ := os.ReadFile(filepath.Join(workDir, "IPX-535-poster.jpg")); string(got) != "old-poster-bytes" {
		t.Fatalf("preview modified poster on disk")
	}

	downloader := func(_ context.Context, rawURL string, _ int64, _ time.Duration, _ ProgressFunc, role string) ([]byte, string, string, error) {
		switch role {
		case "poster":
			return testWEBPBytes(), ".webp", "", nil
		case "landscape":
			return testJPEGBytes(), ".jpg", "", nil
		default:
			return nil, "", "unexpected_role", nil
		}
	}

	receipt, err := ApplyLibraryRescrape(context.Background(), cfg, opts, plan, "task-rescrape-1", md, downloader)
	if err != nil {
		t.Fatalf("ApplyLibraryRescrape: %v", err)
	}
	if receipt.Partial {
		t.Fatalf("expected full success, got partial: %+v", receipt)
	}

	// Old .jpg poster replaced by .webp; video & strm untouched.
	if _, statErr := os.Stat(filepath.Join(workDir, "IPX-535-poster.jpg")); !os.IsNotExist(statErr) {
		t.Fatalf("expected old poster jpg to be removed after webp replacement, got err=%v", statErr)
	}
	if got, err := os.ReadFile(filepath.Join(workDir, "IPX-535-poster.webp")); err != nil || !bytes.Equal(got, testWEBPBytes()) {
		t.Fatalf("poster webp mismatch: err=%v", err)
	}
	if got, err := os.ReadFile(filepath.Join(workDir, "IPX-535-landscape.jpg")); err != nil || !bytes.Equal(got, testJPEGBytes()) {
		t.Fatalf("landscape jpg mismatch: err=%v", err)
	}
	nfoBytes, err := os.ReadFile(filepath.Join(workDir, "IPX-535.nfo"))
	if err != nil || !strings.Contains(string(nfoBytes), "New Rescraped Title") || !strings.Contains(string(nfoBytes), "IPX-535-poster.webp") {
		t.Fatalf("updated NFO mismatch: err=%v body=%s", err, string(nfoBytes))
	}
	if got := fileDigest(t, filepath.Join(workDir, "IPX-535.mp4")); got != mp4HashBefore {
		t.Fatalf("mp4 bytes changed: got %s want %s", got, mp4HashBefore)
	}
	if got := fileDigest(t, filepath.Join(workDir, "IPX-535.strm")); got != strmHashBefore {
		t.Fatalf("strm bytes changed: got %s want %s", got, strmHashBefore)
	}
}

func TestLibraryRescrapeValidationErrors(t *testing.T) {
	cfg, workRel := setupLibraryWorkFixture(t)
	md := metadata.Metadata{Number: "IPX-535", Title: "Title"}

	if _, err := BuildLibraryRescrapePlan(context.Background(), cfg, RescrapeOptions{TargetPath: "Actor/MISSING", Identity: "IPX-535"}, md); !errors.Is(err, ErrLibraryDirNotFound) {
		t.Fatalf("missing dir err = %v, want ErrLibraryDirNotFound", err)
	}
	for _, bad := range []string{"", ".", "../import/IPX-535", "/abs/path", filepath.ToSlash(filepath.Join(workRel, "IPX-535.mp4"))} {
		if _, err := BuildLibraryRescrapePlan(context.Background(), cfg, RescrapeOptions{TargetPath: bad, Identity: "IPX-535"}, md); !errors.Is(err, ErrNonLibraryPath) {
			t.Fatalf("bad path %q err = %v, want ErrNonLibraryPath", bad, err)
		}
	}
}

func TestLibraryRescrapeConcurrentModificationAborts(t *testing.T) {
	cfg, workRel := setupLibraryWorkFixture(t)
	workDir := filepath.Join(cfg.LibraryRoot, filepath.FromSlash(workRel))
	md := metadata.Metadata{
		Number:    "IPX-535",
		Title:     "New Title",
		CoverURL:  "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
		PosterURL: "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.webp",
	}
	opts := RescrapeOptions{TargetPath: workRel, Identity: "IPX-535", IncludeNFO: true, IncludePoster: true, IncludeCover: true}

	plan, err := BuildLibraryRescrapePlan(context.Background(), cfg, opts, md)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate concurrent edit during image download.
	downloader := func(_ context.Context, _ string, _ int64, _ time.Duration, _ ProgressFunc, role string) ([]byte, string, string, error) {
		if role == "poster" {
			_ = os.WriteFile(filepath.Join(workDir, "IPX-535.nfo"), []byte("<movie><title>Concurrent Edit</title></movie>"), 0644)
			return testWEBPBytes(), ".webp", "", nil
		}
		return testJPEGBytes(), ".jpg", "", nil
	}

	_, err = ApplyLibraryRescrape(context.Background(), cfg, opts, plan, "task-concurrent", md, downloader)
	if !errors.Is(err, ErrStalePlan) {
		t.Fatalf("expected ErrStalePlan on concurrent modification, got %v", err)
	}
	// Concurrent NFO edit must NOT be overwritten, and old poster must remain.
	if got, _ := os.ReadFile(filepath.Join(workDir, "IPX-535.nfo")); !strings.Contains(string(got), "Concurrent Edit") {
		t.Fatalf("concurrent NFO edit was clobbered: %s", string(got))
	}
	if _, statErr := os.Stat(filepath.Join(workDir, "IPX-535-poster.webp")); !os.IsNotExist(statErr) {
		t.Fatalf("new poster should not be written when stale")
	}
}

func TestLibraryRescrapeDownloadFailureAndPartialSuccess(t *testing.T) {
	cfg, workRel := setupLibraryWorkFixture(t)
	workDir := filepath.Join(cfg.LibraryRoot, filepath.FromSlash(workRel))
	strmHash := fileDigest(t, filepath.Join(workDir, "IPX-535.strm"))
	md := metadata.Metadata{
		Number:    "IPX-535",
		Title:     "Partial Title",
		CoverURL:  "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
		PosterURL: "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.webp",
	}

	// 1. All selected downloads fail (NFO disabled) -> returns error, keeps old poster/landscape.
	optsImgsOnly := RescrapeOptions{TargetPath: workRel, Identity: "IPX-535", IncludeNFO: false, IncludePoster: true, IncludeCover: true}
	plan1, err := BuildLibraryRescrapePlan(context.Background(), cfg, optsImgsOnly, md)
	if err != nil {
		t.Fatal(err)
	}
	failAll := func(_ context.Context, _ string, _ int64, _ time.Duration, _ ProgressFunc, _ string) ([]byte, string, string, error) {
		return nil, "", "http_status", nil
	}
	if _, err := ApplyLibraryRescrape(context.Background(), cfg, optsImgsOnly, plan1, "task-fail-all", md, failAll); err == nil {
		t.Fatal("expected error when all updates fail")
	}
	if got, _ := os.ReadFile(filepath.Join(workDir, "IPX-535-poster.jpg")); string(got) != "old-poster-bytes" {
		t.Fatalf("old poster was lost on download failure")
	}

	// 2. Partial success: poster succeeds, landscape fails, NFO updates referencing new poster and kept old landscape.
	optsAll := RescrapeOptions{TargetPath: workRel, Identity: "IPX-535", IncludeNFO: true, IncludePoster: true, IncludeCover: true}
	plan2, err := BuildLibraryRescrapePlan(context.Background(), cfg, optsAll, md)
	if err != nil {
		t.Fatal(err)
	}
	partialDownloader := func(_ context.Context, _ string, _ int64, _ time.Duration, _ ProgressFunc, role string) ([]byte, string, string, error) {
		if role == "poster" {
			return testWEBPBytes(), ".webp", "", nil
		}
		return nil, "", "request_failed", nil
	}
	receipt, err := ApplyLibraryRescrape(context.Background(), cfg, optsAll, plan2, "task-partial", md, partialDownloader)
	if err != nil {
		t.Fatalf("partial ApplyLibraryRescrape unexpected err: %v", err)
	}
	if !receipt.Partial {
		t.Fatalf("expected receipt.Partial=true, got %+v", receipt)
	}
	if got, _ := os.ReadFile(filepath.Join(workDir, "IPX-535-landscape.jpg")); string(got) != "old-landscape-bytes" {
		t.Fatalf("failed landscape download did not preserve existing landscape.jpg")
	}
	nfoBytes, _ := os.ReadFile(filepath.Join(workDir, "IPX-535.nfo"))
	if !strings.Contains(string(nfoBytes), "IPX-535-poster.webp") || !strings.Contains(string(nfoBytes), "IPX-535-landscape.jpg") {
		t.Fatalf("partial NFO did not reference saved poster and preserved landscape: %s", string(nfoBytes))
	}
	if got := fileDigest(t, filepath.Join(workDir, "IPX-535.strm")); got != strmHash {
		t.Fatalf("strm bytes modified during partial rescrape")
	}
}
