package files

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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

func imageContentType(header string) string {
	mediaType, _, err := mime.ParseMediaType(header)
	if err != nil {
		return ""
	}
	switch strings.ToLower(mediaType) {
	case "image/jpeg", "image/jpg":
		return "jpeg"
	case "image/png":
		return "png"
	case "image/gif":
		return "gif"
	case "image/webp":
		return "webp"
	default:
		return ""
	}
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
	resolver := net.DefaultResolver
	transport := &http.Transport{
		Proxy:                  nil,
		DisableCompression:     true,
		TLSHandshakeTimeout:    5 * time.Second,
		ResponseHeaderTimeout:  6 * time.Second,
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
	defer transport.CloseIdleConnections()
	if timeout <= 0 || timeout > 5*time.Minute {
		timeout = 15 * time.Second
	}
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
			// The transport resolves and pins the address again for every hop.
			return nil
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, startURL.String(), nil)
	if err != nil {
		return nil, "", "invalid_url", nil
	}
	req.Header.Set("Accept", "image/jpeg,image/png,image/webp,image/gif")
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", "", ctx.Err()
		}
		return nil, "", "request_failed", nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", "http_status", nil
	}
	declared := imageContentType(resp.Header.Get("Content-Type"))
	if declared == "" {
		return nil, "", "unsupported_type", nil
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
	actual, ext := sniffImage(buf.Bytes())
	if actual == "" || actual != declared {
		return nil, "", "unsupported_type", nil
	}
	if progress != nil {
		if err := progress(Progress{Phase: "images", CurrentFile: role, BytesDone: copied, BytesTotal: copied}); err != nil {
			return nil, "", "", err
		}
	}
	return buf.Bytes(), ext, "", nil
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
