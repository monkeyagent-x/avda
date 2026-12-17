// Package adapters implements bounded HTTP clients for metadata services.
package adapters

import (
	"avda/internal/metadata"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Config is server-owned configuration; Token must never be exposed by an API.
type Config struct {
	Endpoint         string
	Token            string
	Client           *http.Client
	Timeout          time.Duration
	MaxResponseBytes int64
	Upstreams        []string
}
type transport struct {
	endpoint  *url.URL
	token     string
	client    *http.Client
	timeout   time.Duration
	max       int64
	upstreams []string
}

func newTransport(c Config) (transport, error) {
	u, err := url.Parse(c.Endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return transport{}, metadata.NewError(metadata.InvalidQuery, "invalid metadata service endpoint", false)
	}
	client := http.Client{}
	if c.Client != nil {
		client = *c.Client
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }
	if c.Timeout <= 0 {
		c.Timeout = 30 * time.Second
	}
	if c.MaxResponseBytes <= 0 {
		c.MaxResponseBytes = 2 << 20
	}
	if c.MaxResponseBytes > 8<<20 {
		c.MaxResponseBytes = 8 << 20
	}
	return transport{endpoint: u, token: c.Token, client: &client, timeout: c.Timeout, max: c.MaxResponseBytes, upstreams: append([]string(nil), c.Upstreams...)}, nil
}
func (t transport) request(ctx context.Context, method, path string, query url.Values, body any, target any) error {
	ctx, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()
	u := *t.endpoint
	u.RawPath = strings.TrimRight(u.EscapedPath(), "/") + path
	u.Path, _ = url.PathUnescape(u.RawPath)
	u.RawQuery = query.Encode()
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			return metadata.NewError(metadata.InvalidQuery, "invalid lookup payload", false)
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(data))
	if err != nil {
		return metadata.NewError(metadata.InvalidQuery, "invalid service request", false)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if t.token != "" {
		req.Header.Set("Authorization", "Bearer "+t.token)
	}
	resp, err := t.client.Do(req)
	if err != nil {
		if ctx.Err() == context.Canceled {
			return metadata.NewError(metadata.Cancelled, "request cancelled", false)
		}
		return metadata.NewError(metadata.Unavailable, "metadata service request failed or timed out", true)
	}
	defer resp.Body.Close()
	data, err = io.ReadAll(io.LimitReader(resp.Body, t.max+1))
	if err != nil {
		return metadata.NewError(metadata.Unavailable, "metadata response interrupted", true)
	}
	if int64(len(data)) > t.max {
		return metadata.NewError(metadata.Protocol, "metadata response exceeds size limit", false)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return classify(resp.StatusCode, resp.Header.Get("Retry-After"), data)
	}
	if err = json.Unmarshal(data, target); err != nil {
		return metadata.NewError(metadata.Protocol, "metadata service returned invalid JSON", false)
	}
	return nil
}

// Remote text is inspected only for classification and never retained in errors.
func classify(status int, retry string, body []byte) *metadata.Error {
	e := metadata.NewError(metadata.Protocol, "unexpected metadata service response", false)
	e.Status = status
	var payload struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	_ = json.Unmarshal(body, &payload)
	var remoteMessage string
	_ = json.Unmarshal(payload.Error, &remoteMessage)
	if remoteMessage == "" {
		var nested struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(payload.Error, &nested)
		remoteMessage = nested.Message
	}
	msg := strings.ToLower(remoteMessage + " " + payload.Message)
	switch {
	case strings.Contains(msg, "content id conflicts") || strings.Contains(msg, "content_id conflict") || strings.Contains(msg, "identity conflict"):
		e.Kind = metadata.IdentityConflict
		e.Message = "upstream content identity conflicts with an existing record"
	case status == 401 || status == 403:
		e.Kind = metadata.Authentication
		e.Message = "metadata service authentication failed"
	case status == 429:
		e.Kind = metadata.RateLimited
		e.Message = "metadata service rate limit reached"
		e.Retryable = true
	case status == 404 && (strings.Contains(msg, "movie not found") || strings.Contains(msg, "no results") || strings.Contains(msg, "no movie") || strings.Contains(msg, "no matching") || strings.Contains(msg, "no scrape results")):
		e.Kind = metadata.NotFound
		e.Message = "no matching movie found"
	case status >= 500:
		e.Kind = metadata.Unavailable
		e.Message = "metadata service is temporarily unavailable"
		e.Retryable = true
	}
	if e.Kind == metadata.Protocol {
		if summary := summarizeRemoteResponse(remoteMessage, payload.Message, body); summary != "" {
			e.Message = fmt.Sprintf("unexpected metadata service response (HTTP %d: %s)", status, summary)
		} else {
			e.Message = fmt.Sprintf("unexpected metadata service response (HTTP %d)", status)
		}
	}
	if e.Kind == metadata.RateLimited {
		if n, err := strconv.Atoi(retry); err == nil && n >= 0 {
			e.RetryAfter = time.Duration(n) * time.Second
		} else if when, err := http.ParseTime(retry); err == nil {
			e.RetryAfter = time.Until(when)
		}
		if e.RetryAfter < 0 {
			e.RetryAfter = 0
		}
		if e.RetryAfter > 5*time.Minute {
			e.RetryAfter = 5 * time.Minute
		}
	}
	return e
}

func summarizeRemoteResponse(remoteMessage, payloadMessage string, body []byte) string {
	candidates := []string{remoteMessage, payloadMessage, string(body)}
	for _, raw := range candidates {
		cleaned := sanitizeSummary(raw, 160)
		if cleaned != "" {
			return cleaned
		}
	}
	return ""
}

func sanitizeSummary(raw string, maxRunes int) string {
	var b strings.Builder
	b.Grow(len(raw))
	spacePending := false
	runes := 0
	for _, r := range strings.TrimSpace(raw) {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			if b.Len() > 0 {
				spacePending = true
			}
			continue
		}
		if spacePending {
			if runes+1 > maxRunes {
				break
			}
			b.WriteByte(' ')
			runes++
			spacePending = false
		}
		if runes+1 > maxRunes {
			break
		}
		b.WriteRune(r)
		runes++
	}
	return strings.TrimSpace(b.String())
}
func queryContext(ctx context.Context, q metadata.MetadataQuery) (context.Context, context.CancelFunc) {
	if q.Timeout > 0 {
		return context.WithTimeout(ctx, q.Timeout)
	}
	return context.WithCancel(ctx)
}
func upstreams(q metadata.MetadataQuery, t transport) []string {
	if len(q.Upstreams) > 0 {
		return q.Upstreams
	}
	return t.upstreams
}
