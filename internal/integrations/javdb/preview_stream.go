package javdb

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var regexpJavDBVideoDetailPath = regexp.MustCompile(`^/v/[A-Za-z0-9]{1,64}$`)

// OpenPreviewResource opens one JavDB-hosted HLS playlist or segment through
// the active imported-cookie session. The caller must close the response body.
// Media bytes are streamed from the upstream response and are never persisted.
func (m *SessionManager) OpenPreviewResource(ctx context.Context, rawURL, detailURL, rangeHeader string) (*http.Response, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil || strings.TrimSpace(rawURL) != rawURL || !validJavDBPreviewPlaybackURL(u) {
		return nil, errors.New("unsupported JavDB preview resource URL")
	}
	referer, err := url.Parse(strings.TrimSpace(detailURL))
	if err != nil || referer == nil || referer.Scheme != "https" || !isJavDBHost(referer.Hostname()) ||
		!regexpJavDBVideoDetailPath.MatchString(referer.Path) || referer.RawQuery != "" || referer.Fragment != "" {
		return nil, errors.New("invalid JavDB preview referer")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	// Keep the active session stable until request headers arrive. Concurrent
	// HLS segment requests are allowed; crawling remains throttled separately.
	m.mu.RLock()
	if m.closed || m.active == nil {
		m.mu.RUnlock()
		return nil, ErrPageSessionUnavailable
	}
	active := m.active
	mode, originHost, cookies, _, open := active.snapshot()
	transport := m.cookieTransport
	if !open || mode != ModeImportedCookie || transport == nil || !isJavDBHost(originHost) {
		m.mu.RUnlock()
		return nil, ErrPageSessionUnavailable
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if len(via) > 5 || !IsAllowedPreviewResourceURL(request.URL.String()) {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		m.mu.RUnlock()
		return nil, errors.New("JavDB preview resource request is invalid")
	}
	setJavDBBrowserHeaders(req.Header)
	if isJavDBHost(u.Hostname()) {
		active.applyImportedHeaders(req.Header)
		for i := range cookies {
			req.AddCookie(&cookies[i])
		}
	}
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Referer", referer.String())
	req.Header.Set("Origin", "https://"+originHost)
	if safeRangeHeader(rangeHeader) {
		req.Header.Set("Range", rangeHeader)
	}
	resp, err := client.Do(req)
	m.mu.RUnlock()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("JavDB preview resource request failed")
	}
	return resp, nil
}

func safeRangeHeader(value string) bool {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, "bytes=") || len(value) > 128 {
		return false
	}
	for _, r := range value[6:] {
		if r < '0' || r > '9' {
			if r != ',' && r != '-' && r != ' ' {
				return false
			}
		}
	}
	return true
}
