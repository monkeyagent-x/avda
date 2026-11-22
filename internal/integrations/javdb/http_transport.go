package javdb

import (
	"errors"
	"net/http"
	"strings"
	"time"
)

const httpClientUserAgent = "curl/8.14.1"

// NewHTTPTransport sends imported JavDB sessions with a normal HTTP client.
// It does not impersonate Chrome. cf_clearance is omitted because that cookie
// is bound to the browser that received it; the session cookie is what JavDB
// uses to recognize a logged-in user.
func NewHTTPTransport() (http.RoundTripper, func(), error) {
	base := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		ForceAttemptHTTP2:     true,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	return &httpTransport{base: base}, base.CloseIdleConnections, nil
}

type httpTransport struct {
	base http.RoundTripper
}

func (t *httpTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, errors.New("missing JavDB request")
	}
	clone := req.Clone(req.Context())
	if clone.Header == nil {
		clone.Header = make(http.Header)
	}
	rewriteHTTPHeaders(clone.Header)
	return t.base.RoundTrip(clone)
}

func rewriteHTTPHeaders(header http.Header) {
	for name := range header {
		if strings.HasPrefix(strings.ToLower(name), "sec-ch-ua") {
			header.Del(name)
		}
	}
	header.Set("User-Agent", httpClientUserAgent)
	omitCookie(header, "cf_clearance")
}

func omitCookie(header http.Header, name string) {
	var kept []string
	for _, value := range header.Values("Cookie") {
		for _, part := range strings.Split(value, ";") {
			part = strings.TrimSpace(part)
			cookieName, _, ok := strings.Cut(part, "=")
			if !ok || strings.EqualFold(strings.TrimSpace(cookieName), name) {
				continue
			}
			kept = append(kept, part)
		}
	}
	header.Del("Cookie")
	if len(kept) > 0 {
		header.Set("Cookie", strings.Join(kept, "; "))
	}
}
