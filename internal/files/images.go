package files

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"avda/internal/metadata"
	_ "golang.org/x/image/webp"
)

const (
	maxImageBytes      int64 = 12 << 20
	maxTotalImageBytes int64 = 32 << 20
	maxImageCount            = 5
)

type metadataImage struct {
	role     string
	fileBase string
	url      string
}

func metadataImages(md metadata.Metadata, output OutputOptions) ([]metadataImage, []string) {
	output = normalizeOutputOptions(output)
	number := metadata.NormalizeNumber(md.Number)
	imageName := func(value string) string { return strings.ReplaceAll(value, "<ID>", number) }
	out := make([]metadataImage, 0, maxImageCount)
	if output.DownloadCover && strings.TrimSpace(md.CoverURL) != "" {
		out = append(out, metadataImage{role: "landscape", fileBase: imageName(output.CoverFilename), url: md.CoverURL})
	}
	if output.DownloadPoster && strings.TrimSpace(md.PosterURL) != "" {
		out = append(out, metadataImage{role: "poster", fileBase: imageName(output.PosterFilename), url: md.PosterURL})
	}
	warnings := []string{}
	if !output.DownloadScreenshots {
		return out, warnings
	}
	usesIndex := strings.Contains(output.ScreenshotFormat, "<INDEX>") || strings.Contains(output.ScreenshotFormat, "<INDEX:2>")
	for i, raw := range md.Screenshots {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		if len(out) >= maxImageCount {
			warnings = append(warnings, "远端截图数量超过整理上限，剩余截图未下载。")
			break
		}
		fileBase := strings.ReplaceAll(output.ScreenshotFormat, "<INDEX>", strconv.Itoa(i+1))
		fileBase = strings.ReplaceAll(fileBase, "<INDEX:2>", fmt.Sprintf("%02d", i+1))
		fileBase = imageName(fileBase)
		if !usesIndex && i > 0 {
			fileBase += fmt.Sprintf("-%02d", i+1)
		}
		role := fmt.Sprintf("screenshot_%02d", i+1)
		if i == 0 {
			role = "backdrop"
		}
		out = append(out, metadataImage{role: role, fileBase: fileBase, url: raw})
	}
	return out, warnings
}

func imageWarning(role, reason string) string {
	return fmt.Sprintf("远端图片未保存（%s：%s）。", role, reason)
}

func totalImageBytes(files []ArchivedFile) int64 {
	var n int64
	for _, f := range files {
		if f.Kind == "metadata_image" {
			n += f.Size
		}
	}
	return n
}

func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

func declaredImageType(header string) (string, string) {
	header = strings.TrimSpace(header)
	if header == "" {
		return "", ""
	}
	mediaType, _, err := mime.ParseMediaType(header)
	if err != nil {
		return "", "unsupported_type"
	}
	switch strings.ToLower(mediaType) {
	case "", "application/octet-stream", "binary/octet-stream":
		return "", ""
	case "image/jpeg", "image/jpg":
		return "jpeg", ""
	case "image/png":
		return "png", ""
	case "image/gif":
		return "gif", ""
	case "image/webp":
		return "webp", ""
	default:
		return "", "unsupported_type"
	}
}

func unwrapImagePayload(data []byte) ([]byte, string, string) {
	if actual, ext := sniffImage(data); ext != "" {
		return data, actual, ext
	}
	if len(data) < 4 {
		return nil, "", ""
	}
	// JavDB image CDN prefixes the image with one XOR key byte.
	key := data[0]
	var header [12]byte
	n := min(len(data)-1, len(header))
	for i := range n {
		header[i] = data[i+1] ^ key
	}
	actual, ext := sniffImage(header[:n])
	if ext == "" {
		return nil, "", ""
	}
	payload := data[1:]
	for i := range payload {
		payload[i] ^= key
	}
	return payload, actual, ext
}

func sniffImage(data []byte) (string, string) {
	switch {
	case len(data) >= 3 && bytes.Equal(data[:3], []byte{0xff, 0xd8, 0xff}):
		return "jpeg", ".jpg"
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "png", ".png"
	case len(data) >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a"):
		return "gif", ".gif"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "webp", ".webp"
	default:
		return "", ""
	}
}

func imageReferer(u *url.URL) string {
	if u == nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	switch {
	case host == "javbus.com" || strings.HasSuffix(host, ".javbus.com"):
		return "https://www.javbus.com/"
	case host == "jdbstatic.com" || strings.HasSuffix(host, ".jdbstatic.com") || host == "javdb.com" || strings.HasSuffix(host, ".javdb.com"):
		return "https://javdb.com/"
	default:
		return ""
	}
}

func downloadMetadataImage(ctx context.Context, raw string, limit int64, timeout time.Duration, progress ProgressFunc, role string) ([]byte, string, string, error) {
	if limit <= 0 {
		return nil, "", "total_size_limit", nil
	}
	if limit > maxImageBytes {
		limit = maxImageBytes
	}
	startURL, reason := parseImageURL(raw)
	if reason != "" {
		return nil, "", reason, nil
	}
	if isPlaceholderImageURL(role, startURL.String()) {
		return nil, "", "placeholder_image", nil
	}
	if timeout <= 0 || timeout > 5*time.Minute {
		timeout = 15 * time.Second
	}
	transport := imageDownloadTransport(timeout)
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many redirects")
			}
			if _, why := parseImageURL(req.URL.String()); why != "" {
				return errors.New("unsafe redirect")
			}
			if isPlaceholderImageURL(role, req.URL.String()) {
				return errors.New("placeholder redirect")
			}
			// The transport resolves and pins the address again for every hop.
			return nil
		},
	}
	return downloadMetadataImageWithClient(ctx, client, startURL, limit, progress, role)
}

func imageDownloadTransport(timeout time.Duration) *http.Transport {
	resolver := net.DefaultResolver
	return &http.Transport{
		Proxy:                  nil,
		DisableCompression:     true,
		TLSHandshakeTimeout:    5 * time.Second,
		ResponseHeaderTimeout:  timeout,
		MaxResponseHeaderBytes: 64 << 10,
		IdleConnTimeout:        5 * time.Second,
		MaxIdleConnsPerHost:    1,
		DialContext: func(dialCtx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			ips, err := resolvePublicIPs(dialCtx, resolver, host)
			if err != nil {
				return nil, errors.New("image host is not public")
			}
			d := net.Dialer{Timeout: 4 * time.Second, KeepAlive: 15 * time.Second}
			var last error
			for _, ip := range ips {
				conn, dialErr := d.DialContext(dialCtx, network, net.JoinHostPort(ip.String(), port))
				if dialErr == nil {
					return conn, nil
				}
				last = dialErr
			}
			if last == nil {
				last = errors.New("no public image address")
			}
			return nil, last
		},
	}
}
func downloadMetadataImageWithClient(ctx context.Context, client *http.Client, startURL *url.URL, limit int64, progress ProgressFunc, role string) ([]byte, string, string, error) {
	if limit <= 0 {
		return nil, "", "total_size_limit", nil
	}
	if limit > maxImageBytes {
		limit = maxImageBytes
	}
	if startURL == nil {
		return nil, "", "invalid_url", nil
	}
	if isPlaceholderImageURL(role, startURL.String()) {
		return nil, "", "placeholder_image", nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, startURL.String(), nil)
	if err != nil {
		return nil, "", "invalid_url", nil
	}
	req.Header.Set("Accept", "image/jpeg,image/png,image/webp,image/gif")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	if referer := imageReferer(startURL); referer != "" {
		req.Header.Set("Referer", referer)
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", "", ctx.Err()
		}
		if strings.Contains(err.Error(), "placeholder redirect") {
			return nil, "", "placeholder_image", nil
		}
		return nil, "", "request_failed", nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", "http_status", nil
	}
	finalURL := startURL.String()
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	if isPlaceholderImageURL(role, finalURL) {
		return nil, "", "placeholder_image", nil
	}
	declared, typeReason := declaredImageType(resp.Header.Get("Content-Type"))
	if typeReason != "" {
		return nil, "", typeReason, nil
	}
	if resp.ContentLength > limit {
		return nil, "", "size_limit", nil
	}
	contentLength := resp.ContentLength
	if contentLength < 0 {
		contentLength = 0
	}
	var buf bytes.Buffer
	if contentLength > 0 {
		buf.Grow(int(min64(contentLength, limit)))
	}
	chunk := make([]byte, 32*1024)
	lastReport := time.Now()
	lastReported := int64(0)
	var copied int64
	for {
		if err := ctx.Err(); err != nil {
			return nil, "", "", err
		}
		n, readErr := resp.Body.Read(chunk)
		if n > 0 {
			copied += int64(n)
			if copied > limit {
				return nil, "", "size_limit", nil
			}
			_, _ = buf.Write(chunk[:n])
			if progress != nil && (copied-lastReported >= 4<<20 || time.Since(lastReport) >= time.Second) {
				if err := progress(Progress{Phase: "images", CurrentFile: role, BytesDone: copied, BytesTotal: contentLength}); err != nil {
					return nil, "", "", err
				}
				lastReported = copied
				lastReport = time.Now()
			}
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				if ctx.Err() != nil {
					return nil, "", "", ctx.Err()
				}
				return nil, "", "request_failed", nil
			}
			break
		}
	}
	payload, actual, ext := unwrapImagePayload(buf.Bytes())
	if actual == "" || (declared != "" && actual != declared) {
		return nil, "", "unsupported_type", nil
	}
	processed, processedExt, procReason := prepareDownloadedArtwork(role, finalURL, payload, ext, true)
	if procReason != "" {
		return nil, "", procReason, nil
	}
	if progress != nil {
		if err := progress(Progress{Phase: "images", CurrentFile: role, BytesDone: copied, BytesTotal: copied}); err != nil {
			return nil, "", "", err
		}
	}
	return processed, processedExt, "", nil
}

func isDMMHostname(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	return host == "dmm.co.jp" || strings.HasSuffix(host, ".dmm.co.jp") ||
		host == "dmm.com" || strings.HasSuffix(host, ".dmm.com")
}

// isPlaceholderImageURL rejects known placeholder image URLs such as DMM's
// .../pl.webp "NOW PRINTING" graphic and common now_printing/noimage paths.
func isPlaceholderImageURL(role, raw string) bool {
	if role == "preview" {
		return false
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	lowerPath := strings.ToLower(u.Path)
	for _, marker := range []string{"now_printing", "nowprinting", "now-printing", "noimage", "no_image"} {
		if strings.Contains(lowerPath, marker) {
			return true
		}
	}
	if isDMMHostname(u.Hostname()) && strings.HasSuffix(lowerPath, "pl.webp") {
		return true
	}
	return false
}

func prepareDownloadedArtwork(role, sourceURL string, data []byte, ext string, requireDecode bool) ([]byte, string, string) {
	if isPlaceholderImageURL(role, sourceURL) {
		return nil, "", "placeholder_image"
	}
	if role == "preview" {
		return data, ext, ""
	}
	if ext == ".webp" {
		return data, ext, ""
	}
	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		if !requireDecode {
			return data, ext, ""
		}
		return nil, "", "invalid_image"
	}
	if isPlaceholderImage(img) {
		return nil, "", "placeholder_image"
	}
	if role != "poster" {
		return data, ext, ""
	}
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= h {
		return data, ext, ""
	}
	cropped := cropPosterRightHalf(img)
	if isPlaceholderImage(cropped) {
		return nil, "", "placeholder_image"
	}
	var out bytes.Buffer
	if format == "png" {
		if encodeErr := png.Encode(&out, cropped); encodeErr != nil {
			return nil, "", "invalid_image"
		}
		return out.Bytes(), ".png", ""
	}
	if encodeErr := jpeg.Encode(&out, cropped, &jpeg.Options{Quality: 92}); encodeErr != nil {
		return nil, "", "invalid_image"
	}
	return out.Bytes(), ".jpg", ""
}

func encodeEmbyArtwork(role string, data []byte, ext string, limit int64) ([]byte, string, string) {
	if ext == ".jpg" {
		return data, ext, ""
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 40_000_000 {
		return nil, "", "invalid_image"
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", "invalid_image"
	}
	if role == "poster" && img.Bounds().Dx() > img.Bounds().Dy() {
		img = cropPosterRightHalf(img)
	}
	if isPlaceholderImage(img) {
		return nil, "", "placeholder_image"
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 92}); err != nil {
		return nil, "", "invalid_image"
	}
	if int64(out.Len()) > limit {
		return nil, "", "size_limit"
	}
	return out.Bytes(), ".jpg", ""
}

// cropPosterRightHalf extracts the front-cover vertical right half from a
// landscape package jacket (such as DMM's 800x538 .../pl.jpg -> 400x538).
func cropPosterRightHalf(img image.Image) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	cropW := w / 2
	if maxW := (h * 3) / 4; maxW > 0 && cropW > maxW {
		cropW = maxW
	}
	if cropW < 1 {
		cropW = 1
	}
	srcRect := image.Rect(b.Max.X-cropW, b.Min.Y, b.Max.X, b.Max.Y)
	dst := image.NewNRGBA(image.Rect(0, 0, cropW, h))
	draw.Draw(dst, dst.Bounds(), img, srcRect.Min, draw.Src)
	return dst
}

// isPlaceholderImage detects solid/blank images and DMM-style "NOW PRINTING"
// placeholder cards (flat light/gray card background, uniform outer margins,
// and near-achromatic centered text).
func isPlaceholderImage(img image.Image) bool {
	if img == nil {
		return true
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 32 || h < 32 {
		return true
	}
	const grid = 64
	type sample struct {
		r, g, b uint8
		border  bool
	}
	samples := make([]sample, 0, grid*grid)
	var borderBuckets [4096]int
	var bucketSumR, bucketSumG, bucketSumB [4096]int
	bestBucket := 0
	bestBucketCount := -1
	for gy := 0; gy < grid; gy++ {
		y := b.Min.Y + (gy*h)/grid
		for gx := 0; gx < grid; gx++ {
			x := b.Min.X + (gx*w)/grid
			c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			isBorder := gx < 4 || gx >= grid-4 || gy < 4 || gy >= grid-4
			samples = append(samples, sample{r: c.R, g: c.G, b: c.B, border: isBorder})
			if isBorder {
				key := (int(c.R>>4) << 8) | (int(c.G>>4) << 4) | int(c.B>>4)
				borderBuckets[key]++
				bucketSumR[key] += int(c.R)
				bucketSumG[key] += int(c.G)
				bucketSumB[key] += int(c.B)
				if borderBuckets[key] > bestBucketCount {
					bestBucketCount = borderBuckets[key]
					bestBucket = key
				}
			}
		}
	}
	if bestBucketCount <= 0 {
		return true
	}
	bgR := uint8(bucketSumR[bestBucket] / bestBucketCount)
	bgG := uint8(bucketSumG[bestBucket] / bestBucketCount)
	bgB := uint8(bucketSumB[bestBucket] / bestBucketCount)

	total := len(samples)
	bgCount := 0
	borderTotal := 0
	borderBgCount := 0
	chromaCount := 0
	for _, s := range samples {
		nearBG := absDiffU8(s.r, bgR) <= 18 && absDiffU8(s.g, bgG) <= 18 && absDiffU8(s.b, bgB) <= 18
		if nearBG {
			bgCount++
		}
		if s.border {
			borderTotal++
			if nearBG {
				borderBgCount++
			}
		}
		maxC := maxU8(s.r, maxU8(s.g, s.b))
		minC := minU8(s.r, minU8(s.g, s.b))
		if int(maxC)-int(minC) > 28 {
			chromaCount++
		}
	}
	bgRatio := float64(bgCount) / float64(total)
	borderRatio := float64(borderBgCount) / float64(borderTotal)
	chromaRatio := float64(chromaCount) / float64(total)

	if bgRatio >= 0.97 {
		return true
	}
	return bgRatio >= 0.84 && borderRatio >= 0.88 && chromaRatio <= 0.03
}

func absDiffU8(a, b uint8) uint8 {
	if a > b {
		return a - b
	}
	return b - a
}

func maxU8(a, b uint8) uint8 {
	if a > b {
		return a
	}
	return b
}

func minU8(a, b uint8) uint8 {
	if a < b {
		return a
	}
	return b
}

// ValidateRemoteImageURL checks the URL syntax accepted by the remote image
// reader without making a network request. Cached responses still pass through
// this check before they can be served.
func ValidateRemoteImageURL(raw string) error {
	if _, reason := parseImageURL(raw); reason != "" {
		return ErrRemoteImageUnavailable
	}
	return nil
}

func parseImageURL(raw string) (*url.URL, string) {
	if len(raw) == 0 || len(raw) > 4096 || strings.TrimSpace(raw) != raw {
		return nil, "invalid_url"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || u.Hostname() == "" || u.Fragment != "" {
		return nil, "invalid_url"
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, "invalid_url"
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if strings.HasSuffix(u.Host, ":") {
		return nil, "invalid_url"
	}
	port := u.Port()
	if port != "" {
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 || (u.Scheme == "http" && p != 80) || (u.Scheme == "https" && p != 443) {
			return nil, "invalid_url"
		}
	}
	return u, ""
}

func resolvePublicIPs(ctx context.Context, resolver *net.Resolver, host string) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		ip = ip.Unmap()
		if !publicAddress(ip) {
			return nil, errors.New("non-public image address")
		}
		return []netip.Addr{ip}, nil
	}
	if strings.HasSuffix(strings.ToLower(host), ".localhost") || strings.HasSuffix(strings.ToLower(host), ".local") || strings.HasSuffix(strings.ToLower(host), ".internal") {
		return nil, errors.New("local image hostname")
	}
	ips, err := resolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return nil, errors.New("image host lookup failed")
	}
	out := make([]netip.Addr, 0, len(ips))
	for _, ip := range ips {
		ip = ip.Unmap()
		if !publicAddress(ip) {
			return nil, errors.New("mixed or non-public image addresses")
		}
		out = append(out, ip)
	}
	return out, nil
}

var deniedImagePrefixes = func() []netip.Prefix {
	values := []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
		"172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "192.168.0.0/16",
		"198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
		"64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20",
	}
	out := make([]netip.Prefix, 0, len(values))
	for _, value := range values {
		out = append(out, netip.MustParsePrefix(value))
	}
	return out
}()

func publicAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	for _, prefix := range deniedImagePrefixes {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}
