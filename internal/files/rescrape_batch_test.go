package files

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"avda/internal/metadata"
)

func TestBatchRescrapeApplyPreservesSTRMAndVideoBytes(t *testing.T) {
	libraryRoot := t.TempDir()
	cfg := Config{LibraryRoot: libraryRoot}

	strmDir := filepath.Join(libraryRoot, "Actor A", "IPX-535")
	videoDir := filepath.Join(libraryRoot, "Actor B", "ABF-017")
	for _, dir := range []string{strmDir, videoDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	strmBytes := []byte("https://cdn.example/stream/ipx-535.m3u8\n")
	videoBytes := []byte("exact-video-file-bytes-0123456789abcdef")
	if err := os.WriteFile(filepath.Join(strmDir, "IPX-535.strm"), strmBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(videoDir, "ABF-017.mp4"), videoBytes, 0o644); err != nil {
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
	downloader := func(ctx context.Context, rawURL string, limit int64, timeout time.Duration, progress ProgressFunc, role string) ([]byte, string, string, error) {
		if role == "poster" {
			return posterBytes, ".png", "", nil
		}
		return coverBytes, ".jpg", "", nil
	}

	cases := []struct {
		rel      string
		identity string
		title    string
	}{
		{"Actor A/IPX-535", "IPX-535", "Batch Work One"},
		{"Actor B/ABF-017", "ABF-017", "Batch Work Two"},
	}

	for _, tc := range cases {
		opts := RescrapeOptions{
			TargetPath:    tc.rel,
			Identity:      tc.identity,
			IncludeNFO:    true,
			IncludePoster: true,
			IncludeCover:  true,
		}
		md := metadata.Metadata{
			Number:    tc.identity,
			Title:     tc.title,
			PosterURL: "https://img.example/poster.png",
			CoverURL:  "https://img.example/cover.jpg",
		}
		plan, err := BuildLibraryRescrapePlan(context.Background(), cfg, opts, md)
		if err != nil {
			t.Fatalf("BuildLibraryRescrapePlan(%s): %v", tc.rel, err)
		}
		if _, err := ApplyLibraryRescrape(context.Background(), cfg, opts, plan, "batch-test-"+tc.identity, md, downloader); err != nil {
			t.Fatalf("ApplyLibraryRescrape(%s): %v", tc.rel, err)
		}
	}

	gotStrm, err := os.ReadFile(filepath.Join(strmDir, "IPX-535.strm"))
	if err != nil || !bytes.Equal(gotStrm, strmBytes) {
		t.Fatalf("STRM bytes changed: err=%v", err)
	}
	gotVideo, err := os.ReadFile(filepath.Join(videoDir, "ABF-017.mp4"))
	if err != nil || !bytes.Equal(gotVideo, videoBytes) {
		t.Fatalf("Video bytes changed: err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(strmDir, "IPX-535.nfo")); err != nil {
		t.Fatalf("expected NFO written in strmDir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(videoDir, "ABF-017.nfo")); err != nil {
		t.Fatalf("expected NFO written in videoDir: %v", err)
	}
}
