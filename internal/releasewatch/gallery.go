package releasewatch

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"avda/internal/domain"
	"avda/internal/integrations/javdb"
	xhtml "golang.org/x/net/html"
)

const maxReleaseGalleryPageBytes = 4 << 20

var (
	dmmContentIDPattern      = regexp.MustCompile(`(?i)/digital/video/([a-z0-9_-]{5,32})/`)
	videoContentIDPattern    = regexp.MustCompile(`(?i)^[a-z0-9_-]{5,32}$`)
	javDBPreviewResolverPath = regexp.MustCompile(`^/v/[A-Za-z0-9]{1,64}/preview_url$`)
)

type PreviewAssets struct {
	Images []domain.ReleasePreviewImage
	Videos []domain.ReleaseMediaLink
}

// PreviewGallery reads the detail page attached to a release discovery source.
// It is deliberately a provider adapter: adding another discovery site does not
// change the metadata adapter chain or make the gallery depend on JavDB.
func (f *Fetcher) PreviewGallery(ctx context.Context, source domain.ReleaseSourceLink) (PreviewAssets, error) {
	provider := strings.ToLower(strings.TrimSpace(source.Provider))
	pageURL := strings.TrimSpace(source.DetailURL)
	if provider != "javdb" && provider != "javbus" {
		return PreviewAssets{}, nil
	}
	if !knownDirectHost(provider, pageURL) {
		return PreviewAssets{}, errors.New("unsupported source detail URL")
	}
	if provider == "javdb" && f != nil && f.JavDB != nil && f.JavDB.Status().Configured {
		if videoID, _, err := javdb.ParseVideoDetailURL(pageURL); err == nil {
			if detail, err := f.JavDB.LookupAppMovieDetail(ctx, videoID); err == nil {
				assets := PreviewAssets{Images: []domain.ReleasePreviewImage{}, Videos: []domain.ReleaseMediaLink{}}
				if base, parseErr := url.Parse(pageURL); parseErr == nil {
					for _, shot := range detail.Screenshots {
						if normalized := normalizeGalleryImageURL(base, shot); normalized != "" {
							assets.Images = append(assets.Images, domain.ReleasePreviewImage{URL: normalized})
						}
					}
					if detail.PreviewVideoURL != "" {
						if videoURL := normalizePreviewVideoURL(base, detail.PreviewVideoURL); videoURL != "" {
							assets.Videos = append(assets.Videos, domain.ReleaseMediaLink{Label: "JavDB 预览", URL: videoURL, Kind: "video"})
						}
					}
				}
				return assets, nil
			}
		}
	}
	body, err := f.readGalleryPage(ctx, provider, pageURL)
	if err != nil {
		return PreviewAssets{}, err
	}
	if looksLikeChallenge(string(body)) || isAgeVerificationPage(string(body)) {
		return PreviewAssets{}, errors.New("source detail page requires verification")
	}
	doc, err := xhtml.Parse(strings.NewReader(string(body)))
	if err != nil {
		return PreviewAssets{}, errors.New("source detail page could not be parsed")
	}
	base, err := url.Parse(pageURL)
	if err != nil {
		return PreviewAssets{}, errors.New("source detail URL is invalid")
	}
	assets := PreviewAssets{Images: []domain.ReleasePreviewImage{}, Videos: []domain.ReleaseMediaLink{}}
	var rawURLs []string
	switch provider {
	case "javdb":
		collectJavDBPreviewURLs(doc, &rawURLs)
		assets.Videos = collectJavDBPreviewVideos(doc, base)
	case "javbus":
		collectJavBusPreviewURLs(doc, &rawURLs)
		if contentID := collectJavBusDMMContentID(doc); contentID != "" {
			if videoURL := f.probeJavBusSampleVideo(ctx, contentID); videoURL != "" {
				assets.Videos = append(assets.Videos, domain.ReleaseMediaLink{Kind: "preview_video", Label: "预览视频", URL: videoURL, Provider: provider})
			}
		}
	}
	assets.Images = make([]domain.ReleasePreviewImage, 0, len(rawURLs))
	seen := map[string]bool{}
	for _, raw := range rawURLs {
		imageURL := normalizeGalleryImageURL(base, raw)
		if imageURL == "" || seen[strings.ToLower(imageURL)] {
			continue
		}
		seen[strings.ToLower(imageURL)] = true
		assets.Images = append(assets.Images, domain.ReleasePreviewImage{URL: imageURL, Provider: provider})
		if len(assets.Images) >= 20 {
			break
		}
	}
	return assets, nil
}

func collectJavDBPreviewVideos(root *xhtml.Node, base *url.URL) []domain.ReleaseMediaLink {
	var links []domain.ReleaseMediaLink
	hasPreviewAnchor := false
	seen := map[string]bool{}
	add := func(raw string, isResolver bool) {
		if isResolver {
			resolverURL := normalizeJavDBPreviewResolverURL(base, raw)
			if resolverURL == "" || seen[resolverURL] {
				return
			}
			seen[resolverURL] = true
			links = append(links, domain.ReleaseMediaLink{Kind: "preview_video", Label: "预览视频", URL: canonicalJavDBDetailURL(base), Provider: "javdb", ResolveURL: resolverURL})
			return
		}
		resolved := normalizePreviewVideoURL(base, raw)
		if resolved == "" || seen[resolved] {
			return
		}
		seen[resolved] = true
		links = append(links, domain.ReleaseMediaLink{Kind: "preview_video", Label: "预览视频", URL: resolved, Provider: "javdb"})
	}
	var walk func(*xhtml.Node, bool)
	walk = func(node *xhtml.Node, inPreviewVideo bool) {
		if node.Type == xhtml.ElementNode && strings.EqualFold(node.Data, "a") &&
			(hasHTMLClass(node, "preview-video-container") || strings.Contains(strings.ToLower(attr(node, "data-action")), "loadpreview")) {
			hasPreviewAnchor = true
		}
		if node.Type == xhtml.ElementNode && (strings.EqualFold(attr(node, "id"), "preview-video-box") || hasHTMLClass(node, "preview-video-box")) {
			inPreviewVideo = true
		}
		if node.Type == xhtml.ElementNode && strings.EqualFold(node.Data, "video") {
			inPreviewVideo = inPreviewVideo || strings.EqualFold(attr(node, "id"), "preview-video") || hasHTMLClass(node, "preview-video") ||
				strings.EqualFold(attr(node, "data-movie-detail-target"), "previewVideo") || normalizeJavDBPreviewResolverURL(base, attr(node, "data-url")) != ""
		}
		if inPreviewVideo && node.Type == xhtml.ElementNode {
			resolver := ""
			raw := ""
			switch strings.ToLower(node.Data) {
			case "video":
				resolver = attr(node, "data-url")
				raw = firstNonEmpty(attr(node, "src"), attr(node, "data-src"))
			case "source":
				resolver = attr(node, "data-url")
				raw = firstNonEmpty(attr(node, "src"), attr(node, "data-src"))
			}
			if strings.TrimSpace(resolver) != "" {
				add(resolver, true)
			} else {
				add(raw, false)
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child, inPreviewVideo)
		}
	}
	walk(root, false)
	if len(links) == 0 && hasPreviewAnchor {
		if resolverURL := javDBPreviewResolverForDetail(base); resolverURL != "" {
			links = append(links, domain.ReleaseMediaLink{Kind: "preview_video", Label: "预览视频", URL: canonicalJavDBDetailURL(base), Provider: "javdb", ResolveURL: resolverURL})
		}
	}
	return links
}

func javDBPreviewResolverForDetail(base *url.URL) string {
	if base == nil || !strings.EqualFold(base.Scheme, "https") || !isHostOrSubdomain(base.Hostname(), "javdb.com") {
		return ""
	}
	parts := strings.Split(base.Path, "/")
	if len(parts) != 3 || parts[0] != "" || parts[1] != "v" || len(parts[2]) < 1 || len(parts[2]) > 64 || base.EscapedPath() != base.Path {
		return ""
	}
	for _, r := range parts[2] {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return ""
		}
	}
	return normalizeJavDBPreviewResolverURL(base, "/v/"+parts[2]+"/preview_url")
}

func normalizeJavDBPreviewResolverURL(base *url.URL, raw string) string {
	if base == nil || strings.TrimSpace(raw) == "" {
		return ""
	}
	ref, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || ref == nil {
		return ""
	}
	u := base.ResolveReference(ref)
	if !strings.EqualFold(u.Scheme, "https") || !isHostOrSubdomain(u.Hostname(), "javdb.com") || (u.Port() != "" && u.Port() != "443") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawFragment != "" || !javDBPreviewResolverPath.MatchString(u.Path) || u.EscapedPath() != u.Path || len(u.String()) > 4096 {
		return ""
	}
	return "https://javdb.com" + u.Path
}

func canonicalJavDBDetailURL(base *url.URL) string {
	if base == nil || !strings.EqualFold(base.Scheme, "https") || !isHostOrSubdomain(base.Hostname(), "javdb.com") {
		return ""
	}
	return "https://javdb.com" + base.EscapedPath()
}

func collectJavBusDMMContentID(root *xhtml.Node) string {
	var contentID string
	var walk func(*xhtml.Node, bool)
	walk = func(node *xhtml.Node, inGallery bool) {
		if node.Type == xhtml.ElementNode && (strings.EqualFold(attr(node, "id"), "sample-waterfall") || hasHTMLClass(node, "sample-waterfall")) {
			inGallery = true
		}
		if inGallery && node.Type == xhtml.ElementNode {
			for _, candidate := range []string{attr(node, "href"), attr(node, "src"), attr(node, "data-src"), attr(node, "data-original")} {
				if match := dmmContentIDPattern.FindStringSubmatch(candidate); len(match) == 2 {
					contentID = strings.ToLower(match[1])
					return
				}
			}
		}
		for child := node.FirstChild; child != nil && contentID == ""; child = child.NextSibling {
			walk(child, inGallery)
		}
	}
	walk(root, false)
	return contentID
}

func (f *Fetcher) probeJavBusSampleVideo(ctx context.Context, contentID string) string {
	if !videoContentIDPattern.MatchString(contentID) {
		return ""
	}
	base := "https://cc3001.dmm.co.jp/litevideo/freepv/" + contentID[:1] + "/" + contentID[:3] + "/" + contentID + "/" + contentID
	for _, suffix := range []string{"_dmb_w.mp4", "_mhb_w.mp4", "_sm_w.mp4"} {
		rawURL := base + suffix
		for _, method := range []string{http.MethodHead, http.MethodGet} {
			request, err := http.NewRequestWithContext(ctx, method, rawURL, nil)
			if err != nil {
				break
			}
			request.Header.Set("User-Agent", "Mozilla/5.0 (compatible; AVDA/1.0)")
			request.Header.Set("Referer", "https://www.javbus.com/")
			if method == http.MethodGet {
				request.Header.Set("Range", "bytes=0-0")
			}
			client := *f.client()
			client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
				if len(via) >= 2 || req.URL.Scheme != "https" || !isHostOrSubdomain(req.URL.Hostname(), "dmm.co.jp") {
					return http.ErrUseLastResponse
				}
				return nil
			}
			response, err := client.Do(request)
			if err != nil {
				continue
			}
			contentType := strings.ToLower(response.Header.Get("Content-Type"))
			available := response.StatusCode >= 200 && response.StatusCode < 300 && (strings.HasPrefix(contentType, "video/") || strings.Contains(contentType, "octet-stream") || contentType == "")
			response.Body.Close()
			if available {
				return rawURL
			}
			if method == http.MethodHead && response.StatusCode != http.StatusMethodNotAllowed && response.StatusCode != http.StatusNotImplemented {
				break
			}
		}
	}
	return ""
}

// OpenMediaPreviewResource safely fetches one video or HLS resource on behalf
// of the preview player. It preserves byte ranges and streams without caching.
func (f *Fetcher) OpenMediaPreviewResource(ctx context.Context, provider, rawURL, referer, rangeHeader string) (*http.Response, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider != "javbus" && provider != "r18dev" && provider != "metatube" && provider != "dmm" {
		return nil, errors.New("unsupported preview provider")
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil || strings.TrimSpace(rawURL) != rawURL || !javdb.IsAllowedPreviewResourceURL(u.String()) {
		return nil, errors.New("unsupported preview media URL")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	client := *f.client()
	client.Timeout = 0 // Video playback may outlast the short metadata request timeout.
	client.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !javdb.IsAllowedPreviewResourceURL(request.URL.String()) {
			return http.ErrUseLastResponse
		}
		return nil
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("preview media request is invalid")
	}
	request.Header.Set("Accept", "*/*")
	request.Header.Set("User-Agent", "Mozilla/5.0 (compatible; AVDA/1.0)")
	if safePreviewRangeHeader(rangeHeader) {
		request.Header.Set("Range", strings.TrimSpace(rangeHeader))
	}
	if provider == "javbus" {
		ref, parseErr := url.Parse(strings.TrimSpace(referer))
		if parseErr != nil || ref == nil || ref.Scheme != "https" || !knownDirectHost("javbus", ref.String()) || ref.RawQuery != "" || ref.Fragment != "" {
			return nil, errors.New("invalid JavBus preview referer")
		}
		request.Header.Set("Referer", ref.String())
	}
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("preview media request failed")
	}
	return response, nil
}

func safePreviewRangeHeader(value string) bool {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, "bytes=") || len(value) > 128 {
		return false
	}
	for _, r := range value[6:] {
		if (r < '0' || r > '9') && r != ',' && r != '-' && r != ' ' {
			return false
		}
	}
	return true
}

func isHostOrSubdomain(host, domain string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	domain = strings.ToLower(strings.TrimSpace(domain))
	return host == domain || strings.HasSuffix(host, "."+domain)
}

func normalizePreviewVideoURL(base *url.URL, raw string) string {
	ref, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || ref == nil || strings.TrimSpace(raw) == "" {
		return ""
	}
	u := base.ResolveReference(ref)
	if u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || len(u.String()) > 4096 {
		return ""
	}
	if !(isHostOrSubdomain(u.Hostname(), "javdb.com") || isHostOrSubdomain(u.Hostname(), "dmm.co.jp") || isHostOrSubdomain(u.Hostname(), "dmm.com")) {
		return ""
	}
	return u.String()
}

func (f *Fetcher) readGalleryPage(ctx context.Context, provider, rawURL string) ([]byte, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u == nil || u.Scheme != "https" || !knownDirectHost(provider, rawURL) {
		return nil, errors.New("unsupported source detail URL")
	}
	client := *f.client()
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 || req.URL.Scheme != "https" || !knownDirectHost(provider, req.URL.String()) {
			return http.ErrUseLastResponse
		}
		return nil
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("source detail request is invalid")
	}
	request.Header.Set("Accept", "text/html,application/xhtml+xml")
	request.Header.Set("User-Agent", "Mozilla/5.0 (compatible; AVDA/1.0)")
	if provider == "javbus" {
		request.Header.Set("Referer", "https://www.javbus.com/")
	}
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("source detail request failed")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, errors.New("source detail request was not successful")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxReleaseGalleryPageBytes+1))
	if err != nil || len(body) > maxReleaseGalleryPageBytes {
		return nil, errors.New("source detail page is unavailable or too large")
	}
	return body, nil
}

func collectJavDBPreviewURLs(root *xhtml.Node, out *[]string) {
	var walk func(*xhtml.Node, bool)
	walk = func(node *xhtml.Node, inGallery bool) {
		if node.Type == xhtml.ElementNode && node.Data == "div" && hasHTMLClass(node, "preview-images") {
			inGallery = true
		}
		if inGallery && node.Type == xhtml.ElementNode {
			switch strings.ToLower(node.Data) {
			case "a":
				if href := attr(node, "href"); isJavDBSampleURL(href) {
					*out = append(*out, href)
					return
				}
			case "img":
				image := firstNonEmpty(attr(node, "data-src"), attr(node, "data-original"), attr(node, "src"))
				if isJavDBSampleURL(image) {
					*out = append(*out, image)
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child, inGallery)
		}
	}
	walk(root, false)
}

func isJavDBSampleURL(raw string) bool {
	return strings.Contains(strings.ToLower(strings.TrimSpace(raw)), "/samples/")
}

func collectJavBusPreviewURLs(root *xhtml.Node, out *[]string) {
	var walk func(*xhtml.Node, bool)
	walk = func(node *xhtml.Node, inGallery bool) {
		if node.Type == xhtml.ElementNode && (strings.EqualFold(attr(node, "id"), "sample-waterfall") || hasHTMLClass(node, "sample-waterfall")) {
			inGallery = true
		}
		if inGallery && node.Type == xhtml.ElementNode && node.Data == "a" {
			if href := attr(node, "href"); href != "" {
				*out = append(*out, href)
			} else if image := findImage(node); image != "" {
				*out = append(*out, image)
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child, inGallery)
		}
	}
	walk(root, false)
}

func hasHTMLClass(node *xhtml.Node, value string) bool {
	for _, class := range strings.Fields(attr(node, "class")) {
		if strings.EqualFold(class, value) {
			return true
		}
	}
	return false
}

func normalizeGalleryImageURL(base *url.URL, raw string) string {
	ref, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || ref == nil {
		return ""
	}
	u := base.ResolveReference(ref)
	if u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" || len(u.String()) > 4096 {
		return ""
	}
	return u.String()
}
