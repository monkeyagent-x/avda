package javdb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	javdbHost   = "javdb.com"
	profilePath = "/users/profile"
	searchPath  = "/search"
	// Browser-backed checks run inside a dedicated Chromium target whose own
	// CDP operation deadline is 30 seconds. Keep this HTTP client deadline
	// longer so a slow but healthy JavDB response is not cut off prematurely.
	defaultCheckTimeout = 45 * time.Second
	maxCheckTimeout     = 2 * time.Minute
	maxProfileBodyBytes = 1 << 20
	javDBUserAgent      = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/150.0.0.0 Safari/537.36"
)

var (
	errInvalidSession = errors.New("invalid JavDB session configuration")
	errBrowserClosed  = errors.New("JavDB browser session is closed")
)

// AuthMode identifies the source of one JavDB session.
type AuthMode string

const (
	ModeImportedCookie   AuthMode = "imported_cookie"
	ModeExclusiveBrowser AuthMode = "exclusive_browser"
)

// BrowserSession is the injected boundary for one interactive Chromium
// profile/session. An implementation must hold an OS-level exclusive lock on
// the persistent profile for its entire lifetime, preventing both other
// Chromium processes and other AVDA instances from opening it. The package
// serializes requests made through one BrowserSession object. RoundTrip must
// honor req.Context(); Close must release the profile lock and browser backend.
//
// RoundTrip implementations should only receive HTTPS requests for JavDB
// hosts; the package enforces that origin boundary before dispatch.
type BrowserSession interface {
	RoundTrip(req *http.Request) (*http.Response, error)
	Close() error
}

// SessionConfig is an in-memory authentication configuration. Its fields are
// private to prevent accidental credential export and its formatting is
// redacted. Close releases an exclusive browser session, if present.
type SessionConfig struct {
	mode            AuthMode
	originHost      string
	cookies         []http.Cookie
	importedHeaders http.Header
	browser         *serializedBrowserSession
	closeOnce       sync.Once
	closeErr        error
	mu              sync.RWMutex
	closed          bool
}

func (s *SessionConfig) String() string {
	if s == nil {
		return "JavDBSession{nil}"
	}
	return fmt.Sprintf("JavDBSession{mode:%s, credentials:redacted}", s.mode)
}

func (s *SessionConfig) GoString() string { return s.String() }

// Mode returns the configured authentication mode, never credential data.
func (s *SessionConfig) Mode() AuthMode {
	if s == nil {
		return ""
	}
	return s.mode
}

// NewCookieSession parses a raw JavDB Cookie header or copied cURL text. It
// keeps credentials only in memory and never writes or logs them.
func NewCookieSession(input string) (*SessionConfig, error) {
	parsed, err := parseCookieInput(input)
	if err != nil {
		return nil, err
	}
	return &SessionConfig{
		mode:            ModeImportedCookie,
		originHost:      parsed.originHost,
		cookies:         parsed.cookies,
		importedHeaders: parsed.headers,
	}, nil
}

// NewExclusiveBrowserSession wraps one injected persistent browser session.
// The backend must already own the profile's cross-process exclusive lock.
func NewExclusiveBrowserSession(backend BrowserSession) (*SessionConfig, error) {
	if backend == nil {
		return nil, errInvalidSession
	}
	return &SessionConfig{
		mode:       ModeExclusiveBrowser,
		originHost: javdbHost,
		browser:    &serializedBrowserSession{backend: backend},
	}, nil
}

// Close releases the injected exclusive browser backend. It is safe to call
// more than once. Imported Cookie sessions have no external resources.
func (s *SessionConfig) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		browser := s.browser
		for i := range s.cookies {
			s.cookies[i].Value = ""
		}
		s.cookies = nil
		s.importedHeaders = nil
		s.mu.Unlock()
		if browser != nil {
			s.closeErr = browser.Close()
		}
	})
	return s.closeErr
}

func (s *SessionConfig) snapshot() (AuthMode, string, []http.Cookie, *serializedBrowserSession, bool) {
	if s == nil {
		return "", "", nil, nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return "", "", nil, nil, false
	}
	cookies := append([]http.Cookie(nil), s.cookies...)
	return s.mode, s.originHost, cookies, s.browser, true
}

func (s *SessionConfig) applyImportedHeaders(header http.Header) {
	if s == nil || header == nil {
		return
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, name := range importedBrowserHeaderNames {
		if value := s.importedHeaders.Get(name); value != "" {
			header.Set(name, value)
		}
	}
}

type serializedBrowserSession struct {
	backend BrowserSession
	mu      sync.Mutex
	closed  bool
}

func (s *serializedBrowserSession) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || !isAllowedJavDBURL(req.URL) {
		return nil, errInvalidSession
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errBrowserClosed
	}
	resp, err := s.backend.RoundTrip(req)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if resp == nil {
		s.mu.Unlock()
		return nil, errInvalidSession
	}
	if resp.Body == nil || resp.Body == http.NoBody {
		s.mu.Unlock()
		return resp, nil
	}
	resp.Body = &serializedResponseBody{ReadCloser: resp.Body, unlock: s.mu.Unlock}
	return resp, nil
}

// serializedResponseBody keeps the browser-session lock until the response is
// fully consumed or closed. RoundTripper normally returns after headers arrive;
// releasing its lock at that point would still allow overlapping browser calls
// while the first response body is being read.
type serializedResponseBody struct {
	io.ReadCloser
	once   sync.Once
	unlock func()
}

func (b *serializedResponseBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if errors.Is(err, io.EOF) {
		b.release()
	}
	return n, err
}

func (b *serializedResponseBody) Close() error {
	err := b.ReadCloser.Close()
	b.release()
	return err
}

func (b *serializedResponseBody) release() {
	b.once.Do(b.unlock)
}

func (s *serializedBrowserSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	return s.backend.Close()
}

// CheckStatus is a non-sensitive classification of the read-only session
// check. No HTTP response body, location, token, or raw transport error is
// returned.
type CheckStatus string

const (
	StatusAuthenticated   CheckStatus = "authenticated"
	StatusUnauthenticated CheckStatus = "unauthenticated"
	StatusAgeVerification CheckStatus = "age_verification"
	StatusChallenge       CheckStatus = "challenge"
	StatusForbidden       CheckStatus = "forbidden"
	StatusRateLimited     CheckStatus = "rate_limited"
	StatusUnavailable     CheckStatus = "unavailable"
	StatusTimeout         CheckStatus = "timeout"
	StatusCancelled       CheckStatus = "cancelled"
	StatusNetworkError    CheckStatus = "network_error"
	StatusUnexpected      CheckStatus = "unexpected_response"
)

// CheckResult deliberately contains only a status type.
type CheckResult struct {
	Status CheckStatus
}

// SessionCheckClient performs bounded, read-only requests through an active
// JavDB session. The HTTP transport is injected; this package never installs
// a default transport or silently makes network calls on its own.
type SessionCheckClient struct {
	session    *SessionConfig
	httpClient *http.Client
}

// NewSessionCheckClient creates a session request client. Imported-Cookie
// mode requires a caller-supplied transport. Exclusive-browser mode uses its
// serialized injected backend and requires transport to be nil. A zero
// timeout selects the bounded default; larger values are rejected.
func NewSessionCheckClient(session *SessionConfig, transport http.RoundTripper, timeout time.Duration) (*SessionCheckClient, error) {
	mode, originHost, cookies, browser, open := session.snapshot()
	if !open || mode != ModeImportedCookie && mode != ModeExclusiveBrowser {
		return nil, errInvalidSession
	}
	if timeout == 0 {
		timeout = defaultCheckTimeout
	}
	if timeout < 0 || timeout > maxCheckTimeout {
		return nil, errInvalidSession
	}
	if mode == ModeImportedCookie {
		if transport == nil || len(cookies) == 0 || !isJavDBHost(originHost) {
			return nil, errInvalidSession
		}
	} else {
		if transport != nil || browser == nil {
			return nil, errInvalidSession
		}
		transport = browser
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &SessionCheckClient{session: session, httpClient: client}, nil
}

// CheckSession performs one GET to /users/profile and returns only a
// classification. Caller cancellation, the configured timeout, network errors,
// login redirects, access challenges, and unexpected markup remain distinct.
func (c *SessionCheckClient) CheckSession(ctx context.Context) CheckResult {
	if c == nil || c.session == nil || c.httpClient == nil {
		return CheckResult{Status: StatusUnexpected}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return CheckResult{Status: statusForContextError(err)}
	}
	mode, originHost, cookies, _, open := c.session.snapshot()
	if !open {
		return CheckResult{Status: StatusUnexpected}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+originHost+profilePath, nil)
	if err != nil {
		return CheckResult{Status: StatusUnexpected}
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	setJavDBBrowserHeaders(req.Header)
	c.session.applyImportedHeaders(req.Header)
	if mode == ModeImportedCookie {
		for i := range cookies {
			req.AddCookie(&cookies[i])
		}
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return CheckResult{Status: statusForContextError(ctxErr)}
		}
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr) && netErr.Timeout() {
			return CheckResult{Status: StatusTimeout}
		}
		if errors.Is(err, context.Canceled) {
			return CheckResult{Status: StatusCancelled}
		}
		return CheckResult{Status: StatusNetworkError}
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxProfileBodyBytes))
	if readErr != nil {
		return CheckResult{Status: StatusNetworkError}
	}
	return CheckResult{Status: classifyResponse(resp, body)}
}

func setJavDBBrowserHeaders(header http.Header) {
	header.Set("User-Agent", javDBUserAgent)
	header.Set("Accept-Language", "zh-CN,zh;q=0.9,zh-TW;q=0.8,en;q=0.7")
	header.Set("DNT", "1")
	header.Set("Sec-CH-UA", `"Not(A:Brand";v="8", "Chromium";v="150", "Google Chrome";v="150"`)
	header.Set("Sec-CH-UA-Mobile", "?0")
	header.Set("Sec-CH-UA-Platform", `"macOS"`)
}

func statusForContextError(err error) CheckStatus {
	if errors.Is(err, context.DeadlineExceeded) {
		return StatusTimeout
	}
	if errors.Is(err, context.Canceled) {
		return StatusCancelled
	}
	return StatusUnexpected
}

func classifyResponse(resp *http.Response, body []byte) CheckStatus {
	if resp == nil {
		return StatusUnexpected
	}
	bodyText := strings.ToLower(string(body))
	if isChallenge(resp.Header, bodyText) {
		return StatusChallenge
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return StatusUnauthenticated
	case http.StatusForbidden:
		return StatusForbidden
	case http.StatusTooManyRequests:
		return StatusRateLimited
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return StatusTimeout
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable:
		return StatusUnavailable
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		location, err := url.Parse(resp.Header.Get("Location"))
		if err == nil && strings.Contains(strings.ToLower(location.Path), "sign_in") || err == nil && strings.Contains(strings.ToLower(location.Path), "login") {
			return StatusUnauthenticated
		}
		return StatusUnexpected
	case http.StatusOK:
		if hasLoginMarker(bodyText) {
			return StatusUnauthenticated
		}
		if hasAuthenticatedMarker(bodyText) {
			return StatusAuthenticated
		}
		return StatusUnexpected
	default:
		return StatusUnexpected
	}
}

func hasAuthenticatedMarker(body string) bool {
	return strings.Contains(body, "sign_out") || strings.Contains(body, "登出") || strings.Contains(body, "/users/profile") ||
		strings.Contains(body, "user-panel") || strings.Contains(body, "navbar-user") || strings.Contains(body, "nav-menu-user")
}

func hasLoginMarker(body string) bool {
	body = strings.ToLower(body)
	if strings.Contains(body, "此内容需要登录才能查看或操作") || strings.Contains(body, "此內容需要登入才能查看或操作") {
		return true
	}
	if !strings.Contains(body, "<form") {
		return false
	}
	return strings.Contains(body, "sign_in") || strings.Contains(body, "login")
}

func isChallenge(headers http.Header, body string) bool {
	if strings.EqualFold(headers.Get("CF-Mitigated"), "challenge") {
		return true
	}
	return strings.Contains(body, "cf-challenge") || strings.Contains(body, "just a moment") || strings.Contains(body, "attention required")
}

func isJavDBHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	return host == javdbHost || strings.HasSuffix(host, "."+javdbHost)
}

func isAllowedJavDBURL(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || !isJavDBHost(u.Hostname()) {
		return false
	}
	port := u.Port()
	return port == "" || port == "443"
}
