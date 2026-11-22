package javdb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewCookieSessionAcceptsRawHeaderAndRedactsCredentials(t *testing.T) {
	const secret = "super-secret-session-value"
	session, err := NewCookieSession("Cookie: _session=" + secret + "; preference=dark")
	if err != nil {
		t.Fatal("NewCookieSession rejected a valid Cookie header")
	}
	if got := session.Mode(); got != ModeImportedCookie {
		t.Fatalf("mode = %q", got)
	}
	if got := fmt.Sprintf("%v %#v %+v", session, session, session); strings.Contains(got, secret) {
		t.Fatal("session formatting exposed a Cookie value")
	}
}

func TestCookieInputParsesJavDBCurlWithoutExecutingIt(t *testing.T) {
	const secret = "session-value"
	input := `curl 'https://www.javdb.com/users/profile' \
  -H 'accept: text/html' \
  -H 'Cookie: _session=` + secret + `; pref=blue' \
  --compressed`
	session, err := NewCookieSession(input)
	if err != nil {
		t.Fatal("NewCookieSession rejected copied cURL text")
	}
	if session.originHost != "www.javdb.com" {
		t.Fatalf("origin host = %q", session.originHost)
	}
	if len(session.cookies) != 2 {
		t.Fatalf("cookie count = %d", len(session.cookies))
	}
	if got := fmt.Sprintf("%+v", session); strings.Contains(got, secret) {
		t.Fatal("session formatting exposed a Cookie value")
	}
}

func TestCookieInputRejectsNonJavDBOrUnsafeInput(t *testing.T) {
	tests := []string{
		"not-a-cookie",
		"curl https://eviljavdb.com/users/profile -b 'session=value'",
		"curl https://javdb.com.evil.test/users/profile -b 'session=value'",
		"curl http://javdb.com/users/profile -b 'session=value'",
		"curl https://javdb.com:8443/users/profile -b 'session=value'",
		"curl https://javdb.com/users/profile -b @cookies.txt",
		"curl https://javdb.com/users/profile -b 'session=value'; echo unsafe",
		"curl https://javdb.com/users/profile -H 'Cookie: session=value' https://javdb.com/other",
		"session=value\r\nX-Injected: yes",
		"session=one; session=two",
		"session=bad value",
	}
	for i, input := range tests {
		t.Run(fmt.Sprintf("case_%d", i), func(t *testing.T) {
			if _, err := NewCookieSession(input); err == nil {
				t.Fatal("expected input to be rejected")
			} else if strings.Contains(err.Error(), "session=value") || strings.Contains(err.Error(), "unsafe") {
				t.Fatal("error echoed input credentials or command text")
			}
		})
	}
}

func TestCookieCheckUsesInjectedTransportAndOnlyReturnsStatus(t *testing.T) {
	const secret = "session-secret"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != profilePath {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.Header.Get("Cookie"); got != "_session="+secret+"; preference=dark" {
			t.Errorf("Cookie header = %q", got)
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, `<a href="/users/sign_out">Sign out</a>`)
	}))
	defer server.Close()

	session, err := NewCookieSession("_session=" + secret + "; preference=dark")
	if err != nil {
		t.Fatal("NewCookieSession rejected a valid raw Cookie header")
	}
	client, err := NewSessionCheckClient(session, rewriteTransport{target: server}, time.Second)
	if err != nil {
		t.Fatal("NewSessionCheckClient returned error")
	}
	result := client.CheckSession(context.Background())
	if result.Status != StatusAuthenticated {
		t.Fatalf("status = %q", result.Status)
	}
	if got := fmt.Sprintf("%+v", result); strings.Contains(got, secret) || strings.Contains(got, "Sign out") {
		t.Fatal("result exposed credentials or response content")
	}
}

func TestSessionCheckClassifiesReadOnlyResponses(t *testing.T) {
	tests := []struct {
		name   string
		status int
		header http.Header
		body   string
		want   CheckStatus
	}{
		{name: "authenticated", status: 200, body: `<a href="/users/sign_out">logout</a>`, want: StatusAuthenticated},
		{name: "unauthenticated body", status: 200, body: `<form action="/users/sign_in">login</form>`, want: StatusUnauthenticated},
		{name: "unauthenticated redirect", status: 302, header: http.Header{"Location": []string{"/users/sign_in"}}, want: StatusUnauthenticated},
		{name: "unauthorized", status: 401, want: StatusUnauthenticated},
		{name: "challenge", status: 403, body: "Just a moment... cf-challenge", want: StatusChallenge},
		{name: "forbidden", status: 403, body: "access denied", want: StatusForbidden},
		{name: "rate limited", status: 429, want: StatusRateLimited},
		{name: "unavailable", status: 503, want: StatusUnavailable},
		{name: "unknown markup", status: 200, body: "page layout changed", want: StatusUnexpected},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				for key, values := range tt.header {
					for _, value := range values {
						w.Header().Add(key, value)
					}
				}
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer server.Close()
			got := checkWithTransport(t, newDiscardCookieSession(t), rewriteTransport{target: server}, time.Second).CheckSession(context.Background())
			if got.Status != tt.want {
				t.Fatalf("status = %q, want %q", got.Status, tt.want)
			}
		})
	}
}

func TestSessionCheckHonorsCancellationAndTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(100 * time.Millisecond)
		_, _ = io.WriteString(w, `<a href="/users/profile">profile</a>`)
	}))
	defer server.Close()
	client := checkWithTransport(t, newDiscardCookieSession(t), rewriteTransport{target: server}, 20*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := client.CheckSession(ctx).Status; got != StatusCancelled {
		t.Fatalf("cancel status = %q", got)
	}
	if got := client.CheckSession(context.Background()).Status; got != StatusTimeout {
		t.Fatalf("timeout status = %q", got)
	}
}

func TestSessionCheckMapsTransportErrorWithoutLeakingIt(t *testing.T) {
	const secret = "backend-secret-error"
	session := newDiscardCookieSession(t)
	client, err := NewSessionCheckClient(session, errorTransport{err: errors.New(secret)}, time.Second)
	if err != nil {
		t.Fatal("NewSessionCheckClient returned error")
	}
	result := client.CheckSession(context.Background())
	if result.Status != StatusNetworkError {
		t.Fatalf("status = %q", result.Status)
	}
	if strings.Contains(fmt.Sprintf("%+v", result), secret) {
		t.Fatal("result exposed transport error")
	}
}

func TestBrowserSessionSerializesRequestsAndClosesBackend(t *testing.T) {
	var active atomic.Int32
	var maximum atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		current := active.Add(1)
		for {
			prior := maximum.Load()
			if current <= prior || maximum.CompareAndSwap(prior, current) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		active.Add(-1)
		_, _ = io.WriteString(w, `<a href="/users/profile">profile</a>`)
	}))
	defer server.Close()

	backend := &testBrowserSession{target: server}
	session, err := NewExclusiveBrowserSession(backend)
	if err != nil {
		t.Fatal("NewExclusiveBrowserSession returned error")
	}
	client, err := NewSessionCheckClient(session, nil, time.Second)
	if err != nil {
		t.Fatal("NewSessionCheckClient returned error")
	}
	const workers = 6
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := client.CheckSession(context.Background()).Status; got != StatusAuthenticated {
				t.Errorf("browser session status = %q", got)
			}
		}()
	}
	wg.Wait()
	if got := maximum.Load(); got != 1 {
		t.Fatalf("concurrent backend requests = %d, want 1", got)
	}
	if err := session.Close(); err != nil {
		t.Fatal("session close failed")
	}
	if !backend.closed.Load() {
		t.Fatal("backend Close was not called")
	}
}

func TestBrowserSessionSerializesUntilResponseBodyIsConsumed(t *testing.T) {
	var active atomic.Int32
	var maximum atomic.Int32
	var requestCount atomic.Int32
	firstHeaders := make(chan struct{})
	secondStarted := make(chan struct{}, 1)
	releaseFirst := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		current := active.Add(1)
		for {
			prior := maximum.Load()
			if current <= prior || maximum.CompareAndSwap(prior, current) {
				break
			}
		}
		defer active.Add(-1)

		request := requestCount.Add(1)
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		if request == 1 {
			close(firstHeaders)
			<-releaseFirst
		} else {
			secondStarted <- struct{}{}
		}
		_, _ = io.WriteString(w, `<a href="/users/profile">profile</a>`)
	}))
	defer server.Close()

	backend := &testBrowserSession{target: server}
	session, err := NewExclusiveBrowserSession(backend)
	if err != nil {
		t.Fatal("NewExclusiveBrowserSession returned error")
	}
	client, err := NewSessionCheckClient(session, nil, time.Second)
	if err != nil {
		t.Fatal("NewSessionCheckClient returned error")
	}

	firstDone := make(chan CheckStatus, 1)
	go func() { firstDone <- client.CheckSession(context.Background()).Status }()
	select {
	case <-firstHeaders:
	case <-time.After(time.Second):
		close(releaseFirst)
		t.Fatal("first browser response headers were not returned")
	}

	secondDone := make(chan CheckStatus, 1)
	go func() { secondDone <- client.CheckSession(context.Background()).Status }()
	select {
	case <-secondStarted:
		close(releaseFirst)
		<-firstDone
		<-secondDone
		t.Fatal("second browser request started before first response body was consumed")
	case <-time.After(30 * time.Millisecond):
	}

	close(releaseFirst)
	select {
	case status := <-firstDone:
		if status != StatusAuthenticated {
			t.Fatalf("first browser status = %q", status)
		}
	case <-time.After(time.Second):
		t.Fatal("first browser response did not finish")
	}
	select {
	case status := <-secondDone:
		if status != StatusAuthenticated {
			t.Fatalf("second browser status = %q", status)
		}
	case <-time.After(time.Second):
		t.Fatal("second browser request did not finish")
	}
	if got := maximum.Load(); got != 1 {
		t.Fatalf("overlapping browser requests = %d, want 1", got)
	}
	_ = session.Close()
}

func TestBrowserTransportRejectsNonJavDBOrigins(t *testing.T) {
	backend := &testBrowserSession{}
	session, err := NewExclusiveBrowserSession(backend)
	if err != nil {
		t.Fatal("NewExclusiveBrowserSession returned error")
	}
	transport := session.browser
	for _, rawURL := range []string{"http://javdb.com/", "https://javdb.com.evil.test/", "https://javdb.com:444/"} {
		// Construct directly to exercise the package's origin boundary.
		req, _ := http.NewRequest(http.MethodGet, rawURL, nil)
		if _, err := transport.RoundTrip(req); err == nil {
			t.Fatalf("accepted non-JavDB origin %q", rawURL)
		}
	}
	if backend.calls.Load() != 0 {
		t.Fatal("invalid-origin request reached browser backend")
	}
}

func checkWithTransport(t *testing.T, session *SessionConfig, transport http.RoundTripper, timeout time.Duration) *SessionCheckClient {
	t.Helper()
	client, err := NewSessionCheckClient(session, transport, timeout)
	if err != nil {
		t.Fatal("NewSessionCheckClient returned error")
	}
	return client
}

func newDiscardCookieSession(t *testing.T) *SessionConfig {
	t.Helper()
	session, err := NewCookieSession("session=test-value")
	if err != nil {
		t.Fatal("NewCookieSession returned error")
	}
	return session
}

type rewriteTransport struct {
	target *httptest.Server
}

func (rt rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if rt.target == nil {
		return nil, errors.New("missing test server")
	}
	clone := req.Clone(req.Context())
	clone.URL.Scheme = "http"
	clone.URL.Host = strings.TrimPrefix(rt.target.URL, "http://")
	clone.Host = clone.URL.Host
	return http.DefaultTransport.RoundTrip(clone)
}

type errorTransport struct{ err error }

func (t errorTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, t.err }

type testBrowserSession struct {
	target *httptest.Server
	calls  atomic.Int32
	closed atomic.Bool
}

func (s *testBrowserSession) RoundTrip(req *http.Request) (*http.Response, error) {
	s.calls.Add(1)
	if s.target == nil {
		return nil, errors.New("no test server")
	}
	return rewriteTransport{target: s.target}.RoundTrip(req)
}

func (s *testBrowserSession) Close() error {
	s.closed.Store(true)
	return nil
}
