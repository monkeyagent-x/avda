package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"avda/internal/integrations/javdb"
)

const (
	previewTokenTTL     = 15 * time.Minute
	maxPreviewTokens    = 128
	maxPreviewResources = 1024
	maxPlaylistBytes    = 4 << 20
)

var (
	previewTokenPattern    = regexp.MustCompile(`^[a-f0-9]{64}$`)
	previewResourcePattern = regexp.MustCompile(`^[0-9a-z]{1,8}$`)
	hlsURIAttributePattern = regexp.MustCompile(`URI="([^"]+)"`)
)

// previewStreamGrant is an in-memory, short-lived capability for one preview.
// It stores URLs only; playlist and video bytes pass through and are not cached.
type previewStreamGrant struct {
	provider    string
	number      string
	resolverURL string
	upstreamURL string
	detailURL   string
	streamPath  string
	expiresAt   time.Time
	resources   map[string]string
	nextID      uint64
}

func (s *server) createPreviewStreamGrant(provider, number, resolverURL, upstreamURL, detailURL, streamBase string) (string, error) {
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	token := hex.EncodeToString(random[:])
	now := time.Now()
	s.previewGrantMu.Lock()
	defer s.previewGrantMu.Unlock()
	for key, grant := range s.previewGrants {
		if grant == nil || !now.Before(grant.expiresAt) {
			delete(s.previewGrants, key)
		}
	}
	if len(s.previewGrants) >= maxPreviewTokens {
		return "", errors.New("too many active previews")
	}
	s.previewGrants[token] = &previewStreamGrant{
		provider:    provider,
		number:      number,
		resolverURL: resolverURL,
		upstreamURL: upstreamURL,
		detailURL:   detailURL,
		streamPath:  strings.TrimSuffix(streamBase, "/") + "/" + token,
		expiresAt:   now.Add(previewTokenTTL),
		resources:   make(map[string]string),
	}
	return token, nil
}

func (s *server) previewStreamGrant(token string) (*previewStreamGrant, bool) {
	if !previewTokenPattern.MatchString(token) {
		return nil, false
	}
	s.previewGrantMu.Lock()
	defer s.previewGrantMu.Unlock()
	grant := s.previewGrants[token]
	if grant == nil || !time.Now().Before(grant.expiresAt) {
		delete(s.previewGrants, token)
		return nil, false
	}
	return grant, true
}

func (s *server) previewStreamResource(token, resourceID string) (string, *previewStreamGrant, bool) {
	if !previewResourcePattern.MatchString(resourceID) {
		return "", nil, false
	}
	grant, ok := s.previewStreamGrant(token)
	if !ok {
		return "", nil, false
	}
	s.previewGrantMu.Lock()
	defer s.previewGrantMu.Unlock()
	if s.previewGrants[token] != grant || !time.Now().Before(grant.expiresAt) {
		return "", nil, false
	}
	rawURL, ok := grant.resources[resourceID]
	return rawURL, grant, ok
}

func (s *server) registerPreviewResource(token string, grant *previewStreamGrant, parentURL *url.URL, rawURI string) (string, error) {
	child, err := parentURL.Parse(strings.TrimSpace(rawURI))
	if err != nil || !validPreviewResourceURL(child) {
		return "", errors.New("preview playlist contains an unsupported media URL")
	}
	s.previewGrantMu.Lock()
	defer s.previewGrantMu.Unlock()
	if s.previewGrants[token] != grant || !time.Now().Before(grant.expiresAt) {
		return "", errors.New("preview session expired")
	}
	if len(grant.resources) >= maxPreviewResources {
		return "", errors.New("preview playlist has too many resources")
	}
	grant.nextID++
	resourceID := strconv.FormatUint(grant.nextID, 36)
	grant.resources[resourceID] = child.String()
	return grant.streamPath + "/resource/" + resourceID, nil
}

func validPreviewResourceURL(u *url.URL) bool {
	return u != nil && javdb.IsAllowedPreviewResourceURL(u.String())
}

func (s *server) isPreviewStreamPath(requestPath string) bool {
	const (
		javdbPrefix   = "/api/v1/integrations/javdb/preview-stream/"
		releasePrefix = "/api/v1/release/preview-stream/"
	)
	prefix := ""
	if strings.HasPrefix(requestPath, javdbPrefix) {
		prefix = javdbPrefix
	} else if strings.HasPrefix(requestPath, releasePrefix) {
		prefix = releasePrefix
	} else {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(requestPath, prefix), "/")
	if len(parts) != 1 && len(parts) != 3 {
		return false
	}
	if !previewTokenPattern.MatchString(parts[0]) {
		return false
	}
	return len(parts) == 1 || parts[1] == "resource" && previewResourcePattern.MatchString(parts[2])
}

func (s *server) servePreviewPlaylist(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	grant, ok := s.previewStreamGrant(token)
	if !ok {
		http.NotFound(w, r)
		return
	}
	rawURL := grant.upstreamURL
	if grant.provider == "javdb" {
		if s.opts.JavDB == nil {
			http.Error(w, "JavDB preview session is unavailable", http.StatusServiceUnavailable)
			return
		}
		resolved, err := s.opts.JavDB.ResolvePreviewURL(r.Context(), grant.resolverURL)
		if err != nil {
			log.Printf("JavDB preview stream URL resolution failed: %v", err)
			http.Error(w, "JavDB preview is temporarily unavailable", http.StatusBadGateway)
			return
		}
		rawURL = resolved
	}
	s.servePreviewResource(w, r, token, grant, rawURL, "")
}

func (s *server) servePreviewResourcePath(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	rawURL, grant, ok := s.previewStreamResource(token, r.PathValue("resource"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.servePreviewResource(w, r, token, grant, rawURL, r.Header.Get("Range"))
}

func (s *server) servePreviewResource(w http.ResponseWriter, r *http.Request, token string, grant *previewStreamGrant, rawURL, rangeHeader string) {
	select {
	case s.previewStreamSlots <- struct{}{}:
		defer func() { <-s.previewStreamSlots }()
	case <-r.Context().Done():
		return
	}
	var (
		response *http.Response
		err      error
	)
	if grant.provider == "javdb" {
		if s.opts.JavDB == nil {
			http.Error(w, "JavDB preview session is unavailable", http.StatusServiceUnavailable)
			return
		}
		response, err = s.opts.JavDB.OpenPreviewResource(r.Context(), rawURL, grant.detailURL, rangeHeader)
	} else if opener, ok := s.opts.ReleaseWatch.(interface {
		OpenMediaPreviewResource(context.Context, string, string, string, string) (*http.Response, error)
	}); ok {
		response, err = opener.OpenMediaPreviewResource(r.Context(), grant.provider, rawURL, grant.detailURL, rangeHeader)
	} else {
		err = errors.New("preview source is unavailable")
	}
	if err != nil {
		log.Printf("%s preview media request failed: %v", grant.provider, err)
		http.Error(w, "Preview media is temporarily unavailable", http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusPartialContent {
		log.Printf("%s preview media returned HTTP %d", grant.provider, response.StatusCode)
		http.Error(w, "Preview media is temporarily unavailable", http.StatusBadGateway)
		return
	}
	if isHLSResource(rawURL, response.Header.Get("Content-Type")) {
		body, readErr := io.ReadAll(io.LimitReader(response.Body, maxPlaylistBytes+1))
		if readErr != nil || len(body) > maxPlaylistBytes || looksLikeHTML(response.Header.Get("Content-Type"), body) {
			log.Printf("%s preview playlist was not readable as HLS", grant.provider)
			http.Error(w, "Preview playlist is temporarily unavailable", http.StatusBadGateway)
			return
		}
		playlist, rewriteErr := s.rewriteHLSPlaylist(token, grant, rawURL, body)
		if rewriteErr != nil {
			log.Printf("%s preview playlist rewrite failed: %v", grant.provider, rewriteErr)
			http.Error(w, "Preview playlist is unsupported", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Content-Length", strconv.Itoa(len(playlist)))
		setPreviewResponseHeaders(w)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(playlist)
		return
	}
	copyPreviewMediaHeaders(w.Header(), response.Header)
	setPreviewResponseHeaders(w)
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}

func (s *server) rewriteHLSPlaylist(token string, grant *previewStreamGrant, rawURL string, body []byte) ([]byte, error) {
	parent, err := url.Parse(rawURL)
	if err != nil || !validPreviewResourceURL(parent) {
		return nil, errors.New("invalid preview playlist URL")
	}
	text := string(body)
	if !strings.Contains(text, "#EXTM3U") {
		return nil, errors.New("response is not an HLS playlist")
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			var rewriteErr error
			lines[i] = hlsURIAttributePattern.ReplaceAllStringFunc(line, func(attribute string) string {
				if rewriteErr != nil {
					return attribute
				}
				match := hlsURIAttributePattern.FindStringSubmatch(attribute)
				if len(match) != 2 {
					return attribute
				}
				proxied, err := s.registerPreviewResource(token, grant, parent, match[1])
				if err != nil {
					rewriteErr = err
					return attribute
				}
				return `URI="` + proxied + `"`
			})
			if rewriteErr != nil {
				return nil, rewriteErr
			}
			continue
		}
		proxied, err := s.registerPreviewResource(token, grant, parent, trimmed)
		if err != nil {
			return nil, err
		}
		left := line[:strings.Index(line, trimmed)]
		right := line[strings.Index(line, trimmed)+len(trimmed):]
		lines[i] = left + proxied + right
	}
	return []byte(strings.Join(lines, "\n")), nil
}

func isHLSResource(rawURL, contentType string) bool {
	u, err := url.Parse(rawURL)
	return err == nil && (strings.EqualFold(path.Ext(u.Path), ".m3u8") || strings.Contains(strings.ToLower(contentType), "mpegurl"))
}

func looksLikeHTML(contentType string, body []byte) bool {
	if strings.Contains(strings.ToLower(contentType), "text/html") {
		return true
	}
	prefix := strings.ToLower(strings.TrimSpace(string(body[:min(len(body), 512)])))
	return strings.HasPrefix(prefix, "<!doctype html") || strings.HasPrefix(prefix, "<html")
}

func copyPreviewMediaHeaders(dst, src http.Header) {
	for _, name := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Last-Modified"} {
		if value := src.Get(name); value != "" {
			dst.Set(name, value)
		}
	}
}

func setPreviewResponseHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
}
