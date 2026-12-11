package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"avda/internal/metadata"
)

func testLandscapeCoverJPEG(t *testing.T) []byte {
	t.Helper()
	return encodeTestJPEG(t, makeDMMJacketFixture(800, 538))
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
	if err := os.WriteFile(filepath.Join(workDir, "poster.jpg"), []byte("old-generic-poster-bytes"), 0644); err != nil {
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

func assertPosterCroppedToRightHalf(t *testing.T, data []byte) {
	t.Helper()
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("decode poster: %v", err)
	}
	if img.Bounds().Dx() != 400 || img.Bounds().Dy() != 538 {
		t.Fatalf("poster dimensions = %dx%d, want 400x538", img.Bounds().Dx(), img.Bounds().Dy())
	}
	c := color.NRGBAModel.Convert(img.At(200, 260)).(color.NRGBA)
	if c.R < 170 || c.B > 120 {
		t.Fatalf("poster did not preserve right-half front cover colors: %+v", c)
	}
}

func TestLibraryRescrapePlanAndApplyPreservesVideoAndSTRM(t *testing.T) {
	cfg, workRel := setupLibraryWorkFixture(t)
	workDir := filepath.Join(cfg.LibraryRoot, filepath.FromSlash(workRel))
	mp4HashBefore := fileDigest(t, filepath.Join(workDir, "IPX-535.mp4"))
	strmHashBefore := fileDigest(t, filepath.Join(workDir, "IPX-535.strm"))
	jacketBytes := testLandscapeCoverJPEG(t)

	md := metadata.Metadata{
		Number:      "IPX-535",
		Title:       "New Rescraped Title",
		ReleaseDate: "2020-09-13",
		Runtime:     120,
		Maker:       "IDEA POCKET",
		Actors:      []string{"Actor"},
		CoverURL:    "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
		PosterURL:   "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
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
	if len(plan.Images) != 2 || len(plan.Images[0].SiblingNames) != 1 || plan.Images[0].SiblingNames[0] != "poster.jpg" {
		t.Fatalf("expected sibling poster.jpg in plan, got %+v", plan.Images)
	}
	if len(plan.PreservedMedia) != 2 {
		t.Fatalf("expected 2 preserved media files, got %+v", plan.PreservedMedia)
	}

	// Verify preview did not touch any files on disk.
	if got, _ := os.ReadFile(filepath.Join(workDir, "IPX-535-poster.jpg")); string(got) != "old-poster-bytes" {
		t.Fatalf("preview modified IPX-535-poster.jpg on disk")
	}
	if got, _ := os.ReadFile(filepath.Join(workDir, "poster.jpg")); string(got) != "old-generic-poster-bytes" {
		t.Fatalf("preview modified poster.jpg on disk")
	}

	downloader := func(_ context.Context, rawURL string, _ int64, _ time.Duration, _ ProgressFunc, role string) ([]byte, string, string, error) {
		switch role {
		case "poster", "landscape":
			return jacketBytes, ".jpg", "", nil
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

	// Both IPX-535-poster.jpg and poster.jpg must be fixed with cropped 400x538 JPEG;
	// landscape stays full 800x538; mp4 & strm remain byte-for-byte untouched.
	for _, posterName := range []string{"IPX-535-poster.jpg", "poster.jpg"} {
		got, readErr := os.ReadFile(filepath.Join(workDir, posterName))
		if readErr != nil {
			t.Fatalf("read %s: %v", posterName, readErr)
		}
		assertPosterCroppedToRightHalf(t, got)
	}
	landBytes, err := os.ReadFile(filepath.Join(workDir, "IPX-535-landscape.jpg"))
	if err != nil {
		t.Fatalf("read landscape: %v", err)
	}
	landImg, _, decErr := image.Decode(bytes.NewReader(landBytes))
	if decErr != nil || landImg.Bounds().Dx() != 800 || landImg.Bounds().Dy() != 538 {
		t.Fatalf("landscape mismatch: err=%v bounds=%v", decErr, landImg.Bounds())
	}
	nfoBytes, err := os.ReadFile(filepath.Join(workDir, "IPX-535.nfo"))
	if err != nil || !strings.Contains(string(nfoBytes), "New Rescraped Title") || !strings.Contains(string(nfoBytes), "IPX-535-poster.jpg") {
		t.Fatalf("updated NFO mismatch: err=%v body=%s", err, string(nfoBytes))
	}
	if got := fileDigest(t, filepath.Join(workDir, "IPX-535.mp4")); got != mp4HashBefore {
		t.Fatalf("mp4 bytes changed: got %s want %s", got, mp4HashBefore)
	}
	if got := fileDigest(t, filepath.Join(workDir, "IPX-535.strm")); got != strmHashBefore {
		t.Fatalf("strm bytes changed: got %s want %s", got, strmHashBefore)
	}
}

func TestLibraryRescrapeEmbyDirectoryOutput(t *testing.T) {
	cfg, workRel := setupLibraryWorkFixture(t)
	workDir := filepath.Join(cfg.LibraryRoot, workRel)
	strm := filepath.Join(workDir, "IPX-535-LTX.strm")
	if err := os.Rename(filepath.Join(workDir, "IPX-535.strm"), strm); err != nil {
		t.Fatal(err)
	}
	strmBefore := fileDigest(t, strm)
	legacyNFO := filepath.Join(workDir, "IPX-535.nfo")
	legacyBefore := fileDigest(t, legacyNFO)
	md := metadata.Metadata{Number: "IPX-535", Title: "New title", PosterURL: "https://example.invalid/poster.png", CoverURL: "https://example.invalid/cover.png"}
	opts := RescrapeOptions{
		TargetPath: workRel, Identity: md.Number, IncludeNFO: true, IncludePoster: true, IncludeCover: true,
		Output: OutputOptions{NFOFilename: "movie.nfo", PosterFilename: "poster", CoverFilename: "fanart"},
	}
	ctx := context.Background()
	plan, err := BuildLibraryRescrapePlan(ctx, cfg, opts, md)
	if err != nil {
		t.Fatal(err)
	}
	if plan.NFODiff.ExistingName != "IPX-535.nfo" || plan.NFODiff.TargetName != "movie.nfo" {
		t.Fatalf("unexpected NFO preview: %+v", plan.NFODiff)
	}
	art := encodeTestPNG(t, makeDMMJacketFixture(800, 538))
	download := func(context.Context, string, int64, time.Duration, ProgressFunc, string) ([]byte, string, string, error) {
		return art, ".png", "", nil
	}
	receipt, err := ApplyLibraryRescrape(ctx, cfg, opts, plan, "emby-output", md, download)
	if err != nil || receipt.Partial {
		t.Fatalf("apply: %+v, %v", receipt, err)
	}
	nfo, err := os.ReadFile(filepath.Join(workDir, "movie.nfo"))
	if err != nil || !strings.Contains(string(nfo), `<thumb aspect="poster">poster.jpg</thumb>`) || !strings.Contains(string(nfo), `<thumb>fanart.jpg</thumb>`) {
		t.Fatalf("wrong NFO artwork references: %s, %v", nfo, err)
	}
	for _, name := range []string{"poster.jpg", "fanart.jpg"} {
		data, err := os.ReadFile(filepath.Join(workDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if _, format, err := image.Decode(bytes.NewReader(data)); err != nil || format != "jpeg" {
			t.Fatalf("%s is not a JPEG: %s, %v", name, format, err)
		}
	}
	if fileDigest(t, strm) != strmBefore || fileDigest(t, legacyNFO) != legacyBefore {
		t.Fatal("rescrape modified the STRM or legacy NFO")
	}
}

func TestLibraryRescrapeReplacesStaleWebPAndFixesSinglePosterJPG(t *testing.T) {
	jacketBytes := testLandscapeCoverJPEG(t)
	downloader := func(_ context.Context, _ string, _ int64, _ time.Duration, _ ProgressFunc, _ string) ([]byte, string, string, error) {
		return jacketBytes, ".jpg", "", nil
	}

	// Case A: stale IPX-535-poster.webp + poster.jpg -> unlinks .webp, updates IPX-535-poster.jpg and poster.jpg.
	cfgA, workRelA := setupLibraryWorkFixture(t)
	workDirA := filepath.Join(cfgA.LibraryRoot, filepath.FromSlash(workRelA))
	_ = os.Remove(filepath.Join(workDirA, "IPX-535-poster.jpg"))
	if err := os.WriteFile(filepath.Join(workDirA, "IPX-535-poster.webp"), []byte("stale-now-printing-webp"), 0644); err != nil {
		t.Fatal(err)
	}
	mp4HashA := fileDigest(t, filepath.Join(workDirA, "IPX-535.mp4"))
	strmHashA := fileDigest(t, filepath.Join(workDirA, "IPX-535.strm"))

	md := metadata.Metadata{
		Number:    "IPX-535",
		Title:     "Fixed Title",
		CoverURL:  "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
		PosterURL: "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
	}
	optsA := RescrapeOptions{TargetPath: workRelA, Identity: "IPX-535", IncludeNFO: true, IncludePoster: true, IncludeCover: true}
	planA, err := BuildLibraryRescrapePlan(context.Background(), cfgA, optsA, md)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyLibraryRescrape(context.Background(), cfgA, optsA, planA, "task-webp-cleanup", md, downloader); err != nil {
		t.Fatalf("ApplyLibraryRescrape: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(workDirA, "IPX-535-poster.webp")); !os.IsNotExist(statErr) {
		t.Fatalf("expected stale IPX-535-poster.webp to be removed, err=%v", statErr)
	}
	for _, posterName := range []string{"IPX-535-poster.jpg", "poster.jpg"} {
		b, readErr := os.ReadFile(filepath.Join(workDirA, posterName))
		if readErr != nil {
			t.Fatalf("read %s: %v", posterName, readErr)
		}
		assertPosterCroppedToRightHalf(t, b)
	}
	if got := fileDigest(t, filepath.Join(workDirA, "IPX-535.mp4")); got != mp4HashA {
		t.Fatalf("mp4 altered")
	}
	if got := fileDigest(t, filepath.Join(workDirA, "IPX-535.strm")); got != strmHashA {
		t.Fatalf("strm altered")
	}

	// Case B: directory has ONLY poster.jpg -> updates poster.jpg in place rather than deleting it.
	cfgB, workRelB := setupLibraryWorkFixture(t)
	workDirB := filepath.Join(cfgB.LibraryRoot, filepath.FromSlash(workRelB))
	_ = os.Remove(filepath.Join(workDirB, "IPX-535-poster.jpg"))
	optsB := RescrapeOptions{TargetPath: workRelB, Identity: "IPX-535", IncludeNFO: true, IncludePoster: true, IncludeCover: false}
	planB, err := BuildLibraryRescrapePlan(context.Background(), cfgB, optsB, md)
	if err != nil {
		t.Fatal(err)
	}
	if planB.Images[0].TargetBase != "poster" || planB.Images[0].PlannedName != "poster.jpg" {
		t.Fatalf("expected in-place poster.jpg plan, got %+v", planB.Images[0])
	}
	if _, err := ApplyLibraryRescrape(context.Background(), cfgB, optsB, planB, "task-single-poster", md, downloader); err != nil {
		t.Fatalf("ApplyLibraryRescrape single poster: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(workDirB, "poster.jpg"))
	if err != nil {
		t.Fatalf("read poster.jpg: %v", err)
	}
	assertPosterCroppedToRightHalf(t, b)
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
	jacketBytes := testLandscapeCoverJPEG(t)
	md := metadata.Metadata{
		Number:    "IPX-535",
		Title:     "New Title",
		CoverURL:  "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
		PosterURL: "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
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
		}
		return jacketBytes, ".jpg", "", nil
	}

	_, err = ApplyLibraryRescrape(context.Background(), cfg, opts, plan, "task-concurrent", md, downloader)
	if !errors.Is(err, ErrStalePlan) {
		t.Fatalf("expected ErrStalePlan on concurrent modification, got %v", err)
	}
	// Concurrent NFO edit must NOT be overwritten, and old posters must remain untouched.
	if got, _ := os.ReadFile(filepath.Join(workDir, "IPX-535.nfo")); !strings.Contains(string(got), "Concurrent Edit") {
		t.Fatalf("concurrent NFO edit was clobbered: %s", string(got))
	}
	if got, _ := os.ReadFile(filepath.Join(workDir, "IPX-535-poster.jpg")); string(got) != "old-poster-bytes" {
		t.Fatalf("IPX-535-poster.jpg should not be overwritten when stale")
	}
	if got, _ := os.ReadFile(filepath.Join(workDir, "poster.jpg")); string(got) != "old-generic-poster-bytes" {
		t.Fatalf("poster.jpg should not be overwritten when stale")
	}
}

func TestLibraryRescrapeDownloadFailurePlaceholderAndPartialSuccess(t *testing.T) {
	cfg, workRel := setupLibraryWorkFixture(t)
	workDir := filepath.Join(cfg.LibraryRoot, filepath.FromSlash(workRel))
	strmHash := fileDigest(t, filepath.Join(workDir, "IPX-535.strm"))
	jacketBytes := testLandscapeCoverJPEG(t)
	nowPrintingBytes := encodeTestJPEG(t, makeNowPrintingFixture(590, 800))

	md := metadata.Metadata{
		Number:    "IPX-535",
		Title:     "Partial Title",
		CoverURL:  "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
		PosterURL: "https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
	}

	// 1. Placeholder image returned for poster & HTTP error for cover -> error, keeps old posters & landscape.
	optsImgsOnly := RescrapeOptions{TargetPath: workRel, Identity: "IPX-535", IncludeNFO: false, IncludePoster: true, IncludeCover: true}
	plan1, err := BuildLibraryRescrapePlan(context.Background(), cfg, optsImgsOnly, md)
	if err != nil {
		t.Fatal(err)
	}
	rejectPlaceholder := func(_ context.Context, _ string, _ int64, _ time.Duration, _ ProgressFunc, role string) ([]byte, string, string, error) {
		if role == "poster" {
			return nowPrintingBytes, ".jpg", "", nil
		}
		return nil, "", "http_status", nil
	}
	if _, err := ApplyLibraryRescrape(context.Background(), cfg, optsImgsOnly, plan1, "task-fail-all", md, rejectPlaceholder); err == nil {
		t.Fatal("expected error when poster is NOW PRINTING placeholder and cover fails")
	}
	if got, _ := os.ReadFile(filepath.Join(workDir, "IPX-535-poster.jpg")); string(got) != "old-poster-bytes" {
		t.Fatalf("old IPX-535-poster.jpg was lost on placeholder rejection")
	}
	if got, _ := os.ReadFile(filepath.Join(workDir, "poster.jpg")); string(got) != "old-generic-poster-bytes" {
		t.Fatalf("old poster.jpg was lost on placeholder rejection")
	}

	// 2. Partial success: poster succeeds (updates both poster files), landscape fails, NFO updates referencing poster and kept old landscape.
	optsAll := RescrapeOptions{TargetPath: workRel, Identity: "IPX-535", IncludeNFO: true, IncludePoster: true, IncludeCover: true}
	plan2, err := BuildLibraryRescrapePlan(context.Background(), cfg, optsAll, md)
	if err != nil {
		t.Fatal(err)
	}
	partialDownloader := func(_ context.Context, _ string, _ int64, _ time.Duration, _ ProgressFunc, role string) ([]byte, string, string, error) {
		if role == "poster" {
			return jacketBytes, ".jpg", "", nil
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
	for _, posterName := range []string{"IPX-535-poster.jpg", "poster.jpg"} {
		b, readErr := os.ReadFile(filepath.Join(workDir, posterName))
		if readErr != nil {
			t.Fatalf("read %s: %v", posterName, readErr)
		}
		assertPosterCroppedToRightHalf(t, b)
	}
	if got, _ := os.ReadFile(filepath.Join(workDir, "IPX-535-landscape.jpg")); string(got) != "old-landscape-bytes" {
		t.Fatalf("failed landscape download did not preserve existing landscape.jpg")
	}
	nfoBytes, _ := os.ReadFile(filepath.Join(workDir, "IPX-535.nfo"))
	if !strings.Contains(string(nfoBytes), "IPX-535-poster.jpg") || !strings.Contains(string(nfoBytes), "IPX-535-landscape.jpg") {
		t.Fatalf("partial NFO did not reference saved poster and preserved landscape: %s", string(nfoBytes))
	}
	if got := fileDigest(t, filepath.Join(workDir, "IPX-535.strm")); got != strmHash {
		t.Fatalf("strm bytes changed on partial rescrape")
	}
}
