package files

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"testing"
)

type imageRoundTripFunc func(*http.Request) (*http.Response, error)

func (f imageRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func encodeTestJPEG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return buf.Bytes()
}

func encodeTestPNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

// makeDMMJacketFixture builds an 800x538 landscape cover where the left half
// (back cover) is mostly cool teal/slate and the right half (front cover) is
// colorful warm magenta/gold photography.
func makeDMMJacketFixture(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	mid := w / 2
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x < mid {
				img.SetNRGBA(x, y, color.NRGBA{
					R: uint8(30 + (x % 40)),
					G: uint8(90 + (y % 60)),
					B: uint8(150 + ((x + y) % 50)),
					A: 255,
				})
			} else {
				img.SetNRGBA(x, y, color.NRGBA{
					R: uint8(210 + ((x - mid) % 45)),
					G: uint8(70 + (y % 110)),
					B: uint8(45 + ((x + y) % 40)),
					A: 255,
				})
			}
		}
	}
	return img
}

// makeNowPrintingFixture renders a DMM-style flat light-gray card with dark
// centered block text representing "NOW PRINTING".
func makeNowPrintingFixture(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	bg := color.NRGBA{R: 238, G: 238, B: 238, A: 255}
	fg := color.NRGBA{R: 72, G: 72, B: 72, A: 255}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, bg)
		}
	}
	// Centered dark band & letter blocks occupying ~6% of center area.
	y0, y1 := h*44/100, h*56/100
	x0, x1 := w*22/100, w*78/100
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if ((x-x0)/14)%2 == 0 && ((y-y0)/10)%2 == 0 {
				img.SetNRGBA(x, y, fg)
			}
		}
	}
	return img
}

// makeWhiteBackdropPortraitFixture renders a vertical portrait with white margins
// and a colorful foreground subject reaching the lower edge (must NOT trigger
// NOW PRINTING false positive).
func makeWhiteBackdropPortraitFixture(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	white := color.NRGBA{R: 250, G: 250, B: 250, A: 255}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, white)
		}
	}
	// Subject figure with warm skin tones & clothing down to the bottom edge.
	for y := h * 15 / 100; y < h; y++ {
		for x := w * 28 / 100; x < w*72/100; x++ {
			if y < h*42/100 {
				img.SetNRGBA(x, y, color.NRGBA{R: 235, G: 185, B: 155, A: 255})
			} else {
				img.SetNRGBA(x, y, color.NRGBA{R: 195, G: 45, B: 90, A: 255})
			}
		}
	}
	return img
}

func TestDownloadMetadataImageCropsLandscapeCoverForPoster(t *testing.T) {
	jacket := encodeTestJPEG(t, makeDMMJacketFixture(800, 538))
	thumb := encodeTestJPEG(t, makeWhiteBackdropPortraitFixture(147, 200))

	client := &http.Client{
		Transport: imageRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			body := jacket
			if req.URL.Path == "/digital/video/ipx00535/ipx00535ps.jpg" {
				body = thumb
			}
			return &http.Response{
				StatusCode:    http.StatusOK,
				Header:        http.Header{"Content-Type": []string{"image/jpeg"}},
				ContentLength: int64(len(body)),
				Body:          io.NopCloser(bytes.NewReader(body)),
				Request:       req,
			}, nil
		}),
	}

	plURL, _ := url.Parse("https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg")
	psURL, _ := url.Parse("https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535ps.jpg")

	// 1. Poster role on 800x538 pl.jpg crops right half (~400x538).
	posterBytes, posterExt, reason, err := downloadMetadataImageWithClient(context.Background(), client, plURL, maxImageBytes, nil, "poster")
	if err != nil || reason != "" || posterExt != ".jpg" {
		t.Fatalf("poster download = (ext=%q, reason=%q, err=%v)", posterExt, reason, err)
	}
	cropped, _, decErr := image.Decode(bytes.NewReader(posterBytes))
	if decErr != nil {
		t.Fatalf("decode cropped poster: %v", decErr)
	}
	if cropped.Bounds().Dx() != 400 || cropped.Bounds().Dy() != 538 {
		t.Fatalf("cropped poster dimensions = %dx%d, want 400x538", cropped.Bounds().Dx(), cropped.Bounds().Dy())
	}
	sample := color.NRGBAModel.Convert(cropped.At(200, 250)).(color.NRGBA)
	if sample.R < 170 || sample.B > 120 {
		t.Fatalf("cropped poster did not capture right-half front cover colors: %+v", sample)
	}

	// 2. Landscape role on 800x538 pl.jpg stays uncropped full landscape.
	landBytes, landExt, reason, err := downloadMetadataImageWithClient(context.Background(), client, plURL, maxImageBytes, nil, "landscape")
	if err != nil || reason != "" || landExt != ".jpg" {
		t.Fatalf("landscape download = (ext=%q, reason=%q, err=%v)", landExt, reason, err)
	}
	full, _, decErr := image.Decode(bytes.NewReader(landBytes))
	if decErr != nil {
		t.Fatalf("decode landscape: %v", decErr)
	}
	if full.Bounds().Dx() != 800 || full.Bounds().Dy() != 538 {
		t.Fatalf("landscape dimensions = %dx%d, want 800x538", full.Bounds().Dx(), full.Bounds().Dy())
	}

	// 3. Fallback vertical ps.jpg for poster stays 147x200 uncropped.
	fallbackBytes, fbExt, reason, err := downloadMetadataImageWithClient(context.Background(), client, psURL, maxImageBytes, nil, "poster")
	if err != nil || reason != "" || fbExt != ".jpg" {
		t.Fatalf("fallback poster download = (ext=%q, reason=%q, err=%v)", fbExt, reason, err)
	}
	fbImg, _, decErr := image.Decode(bytes.NewReader(fallbackBytes))
	if decErr != nil || fbImg.Bounds().Dx() != 147 || fbImg.Bounds().Dy() != 200 {
		t.Fatalf("fallback portrait dimensions mismatch: err=%v bounds=%v", decErr, fbImg.Bounds())
	}
}

func TestDownloadMetadataImageUnwrapsJavDBPayload(t *testing.T) {
	imageBytes := encodeTestJPEG(t, makeWhiteBackdropPortraitFixture(80, 120))
	landscapeBytes := encodeTestJPEG(t, makeDMMJacketFixture(800, 538))
	xorWrap := func(raw []byte, key byte) []byte {
		out := make([]byte, len(raw)+1)
		out[0] = key
		for i, value := range raw {
			out[i+1] = value ^ key
		}
		return out
	}
	wrapped := xorWrap(imageBytes, 0x3B)
	wrappedLandscape := xorWrap(landscapeBytes, 0x3B)
	cases := []struct {
		name      string
		payload   []byte
		header    string
		wantWidth int
		wantH     int
	}{
		{name: "plain jpeg", payload: imageBytes, header: "image/jpeg", wantWidth: 80, wantH: 120},
		{name: "xor wrapped without type", payload: wrapped, header: "", wantWidth: 80, wantH: 120},
		{name: "xor wrapped octet stream", payload: wrapped, header: "application/octet-stream", wantWidth: 80, wantH: 120},
		{name: "xor wrapped landscape cropped for poster", payload: wrappedLandscape, header: "", wantWidth: 400, wantH: 538},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: imageRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				header := http.Header{}
				if tc.header != "" {
					header.Set("Content-Type", tc.header)
				}
				return &http.Response{
					StatusCode:    http.StatusOK,
					Header:        header,
					ContentLength: int64(len(tc.payload)),
					Body:          io.NopCloser(bytes.NewReader(tc.payload)),
					Request:       req,
				}, nil
			})}
			source, err := url.Parse("https://tp.mllsh.com/covers/test.jpg")
			if err != nil {
				t.Fatal(err)
			}
			data, ext, reason, err := downloadMetadataImageWithClient(context.Background(), client, source, maxImageBytes, nil, "poster")
			if err != nil || reason != "" || ext != ".jpg" || len(data) == 0 {
				t.Fatalf("download = (%d, %q, %q, %v)", len(data), ext, reason, err)
			}
			decoded, _, decodeErr := image.Decode(bytes.NewReader(data))
			if decodeErr != nil || decoded.Bounds().Dx() != tc.wantWidth || decoded.Bounds().Dy() != tc.wantH {
				t.Fatalf("decoded image = %v %v (want %dx%d)", decoded, decodeErr, tc.wantWidth, tc.wantH)
			}
		})
	}
}

func TestDownloadMetadataImageRejectsNonImageType(t *testing.T) {
	imageBytes := encodeTestJPEG(t, makeWhiteBackdropPortraitFixture(80, 120))
	wrappedJPEG := make([]byte, len(imageBytes)+1)
	wrappedJPEG[0] = 0x3B
	for i, value := range imageBytes {
		wrappedJPEG[i+1] = value ^ 0x3B
	}
	cases := []struct {
		name    string
		header  string
		payload []byte
	}{
		{name: "html with text/html", header: "text/html", payload: []byte("<html>not an image</html>")},
		{name: "non-image without content type", header: "", payload: []byte("not-an-image-payload")},
		{name: "mismatched declared png for xor jpeg", header: "image/png", payload: wrappedJPEG},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: imageRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				header := http.Header{}
				if tc.header != "" {
					header.Set("Content-Type", tc.header)
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     header,
					Body:       io.NopCloser(bytes.NewReader(tc.payload)),
					Request:    req,
				}, nil
			})}
			source, err := url.Parse("https://tp.mllsh.com/covers/test.jpg")
			if err != nil {
				t.Fatal(err)
			}
			data, ext, reason, downloadErr := downloadMetadataImageWithClient(context.Background(), client, source, maxImageBytes, nil, "poster")
			if downloadErr != nil || reason != "unsupported_type" || len(data) != 0 || ext != "" {
				t.Fatalf("download = (%d, %q, %q, %v)", len(data), ext, reason, downloadErr)
			}
		})
	}
}

func TestDownloadMetadataImageAllowsBinaryOctetStreamXORJPEG(t *testing.T) {
	imageBytes := encodeTestJPEG(t, makeWhiteBackdropPortraitFixture(80, 120))
	wrappedJPEG := make([]byte, len(imageBytes)+1)
	wrappedJPEG[0] = 0x9B
	for i, value := range imageBytes {
		wrappedJPEG[i+1] = value ^ 0x9B
	}
	client := &http.Client{Transport: imageRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		header := http.Header{}
		header.Set("Content-Type", "binary/octet-stream")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     header,
			Body:       io.NopCloser(bytes.NewReader(wrappedJPEG)),
			Request:    req,
		}, nil
	})}
	source, err := url.Parse("https://tp.mllsh.com/covers/test.jpg")
	if err != nil {
		t.Fatal(err)
	}
	data, ext, reason, downloadErr := downloadMetadataImageWithClient(context.Background(), client, source, maxImageBytes, nil, "poster")
	if downloadErr != nil || reason != "" || ext != ".jpg" || len(data) == 0 {
		t.Fatalf("download = (%d, %q, %q, %v), want decoded .jpg", len(data), ext, reason, downloadErr)
	}
}

func TestDownloadMetadataImageRejectsPlaceholders(t *testing.T) {
	nowPrintingJPEG := encodeTestJPEG(t, makeNowPrintingFixture(800, 538))
	nowPrintingPNG := encodeTestPNG(t, makeNowPrintingFixture(590, 800))
	blankPNG := encodeTestPNG(t, image.NewNRGBA(image.Rect(0, 0, 400, 600)))

	// 1. Direct DMM pl.webp URL is rejected before hitting the network.
	networkCalled := false
	client := &http.Client{
		Transport: imageRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			networkCalled = true
			if req.URL.Path == "/redirect-to-placeholder" {
				redirected := *req.URL
				redirected.Path = "/digital/video/ipx00535/now_printing.jpg"
				req = req.Clone(req.Context())
				req.URL = &redirected
			}
			body := nowPrintingJPEG
			ct := "image/jpeg"
			if req.URL.Path == "/png-placeholder" {
				body = nowPrintingPNG
				ct = "image/png"
			} else if req.URL.Path == "/blank-placeholder" {
				body = blankPNG
				ct = "image/png"
			}
			return &http.Response{
				StatusCode:    http.StatusOK,
				Header:        http.Header{"Content-Type": []string{ct}},
				ContentLength: int64(len(body)),
				Body:          io.NopCloser(bytes.NewReader(body)),
				Request:       req,
			}, nil
		}),
	}

	webpURL, _ := url.Parse("https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.webp")
	if _, _, reason, err := downloadMetadataImageWithClient(context.Background(), client, webpURL, maxImageBytes, nil, "poster"); err != nil || reason != "placeholder_image" {
		t.Fatalf("pl.webp got (reason=%q, err=%v), want placeholder_image", reason, err)
	}
	if networkCalled {
		t.Fatal("pl.webp URL should be rejected without making an HTTP request")
	}

	// 2. Redirect ending at now_printing.jpg is rejected.
	redirURL, _ := url.Parse("https://pics.dmm.co.jp/redirect-to-placeholder")
	if _, _, reason, err := downloadMetadataImageWithClient(context.Background(), client, redirURL, maxImageBytes, nil, "poster"); err != nil || reason != "placeholder_image" {
		t.Fatalf("redirected placeholder got (reason=%q, err=%v), want placeholder_image", reason, err)
	}

	// 3. Content-level NOW PRINTING graphic (landscape & portrait) and blank image are rejected.
	for _, raw := range []string{
		"https://pics.dmm.co.jp/digital/video/ipx00535/ipx00535pl.jpg",
		"https://pics.dmm.co.jp/png-placeholder",
		"https://pics.dmm.co.jp/blank-placeholder",
	} {
		u, _ := url.Parse(raw)
		if _, _, reason, err := downloadMetadataImageWithClient(context.Background(), client, u, maxImageBytes, nil, "poster"); err != nil || reason != "placeholder_image" {
			t.Fatalf("%s got (reason=%q, err=%v), want placeholder_image", raw, reason, err)
		}
	}

	// 4. White-backdrop colorful portrait cover is NOT falsely rejected.
	if isPlaceholderImage(makeWhiteBackdropPortraitFixture(400, 538)) {
		t.Fatal("white-backdrop colorful cover was falsely flagged as placeholder")
	}
}

func TestDownloadMetadataImageSetsUserAgentAndReferer(t *testing.T) {
	imgBytes := encodeTestPNG(t, makeWhiteBackdropPortraitFixture(100, 140))
	cases := []struct {
		rawURL      string
		wantReferer string
	}{
		{rawURL: "https://www.javbus.com/pics/cover/5612_b.jpg", wantReferer: "https://www.javbus.com/"},
		{rawURL: "https://c0.jdbstatic.com/thumbs/12/1234.jpg", wantReferer: "https://javdb.com/"},
		{rawURL: "https://pics.dmm.co.jp/digital/video/mide00312/mide00312pl.jpg", wantReferer: ""},
	}
	for _, tc := range cases {
		var gotUA, gotReferer string
		client := &http.Client{
			Transport: imageRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				gotUA = req.Header.Get("User-Agent")
				gotReferer = req.Header.Get("Referer")
				return &http.Response{
					StatusCode:    http.StatusOK,
					Header:        http.Header{"Content-Type": []string{"image/png"}},
					ContentLength: int64(len(imgBytes)),
					Body:          io.NopCloser(bytes.NewReader(imgBytes)),
					Request:       req,
				}, nil
			}),
		}
		u, err := url.Parse(tc.rawURL)
		if err != nil {
			t.Fatal(err)
		}
		data, ext, reason, err := downloadMetadataImageWithClient(context.Background(), client, u, maxImageBytes, nil, "preview")
		if err != nil || reason != "" || ext != ".png" || len(data) == 0 {
			t.Fatalf("%s failed: data=%d ext=%q reason=%q err=%v", tc.rawURL, len(data), ext, reason, err)
		}
		if gotUA == "" {
			t.Fatalf("%s missing User-Agent", tc.rawURL)
		}
		if gotReferer != tc.wantReferer {
			t.Fatalf("%s Referer=%q, want %q", tc.rawURL, gotReferer, tc.wantReferer)
		}
	}
}
