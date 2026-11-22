package javdb

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSessionManagerValidatesCookieBeforeReplacingActiveSession(t *testing.T) {
	const oldSecret = "old-cookie-secret"
	const candidateSecret = "candidate-cookie-secret"
	var mu sync.Mutex
	var seenCookies []string
	transport := managerTransportFunc(func(req *http.Request) *http.Response {
		cookie := req.Header.Get("Cookie")
		mu.Lock()
		seenCookies = append(seenCookies, cookie)
		mu.Unlock()
		if strings.Contains(cookie, "_session="+candidateSecret) {
			return managerResponse(req, http.StatusOK, `<form action="/users/sign_in">Sign in</form>`)
		}
		return managerResponse(req, http.StatusOK, `<a href="/users/sign_out">Sign out</a>`)
	})
	manager := newTestSessionManager(t, transport)
	defer manager.Close()

	if got := manager.ReplaceCookie(context.Background(), "_session="+oldSecret); got.Status != StatusAuthenticated {
		t.Fatalf("initial cookie status = %q", got.Status)
	}
	if got := manager.ReplaceCookie(context.Background(), "_session="+candidateSecret); got.Status != StatusUnauthenticated {
		t.Fatalf("candidate cookie status = %q", got.Status)
	}
	status := manager.Status()
	if !status.Configured || status.Mode != ModeImportedCookie || status.LastCheck != StatusAuthenticated || status.LastCheckedAt.IsZero() {
		t.Fatalf("active session changed after rejected candidate: %+v", status)
	}
	if got := manager.CheckActive(context.Background()); got.Status != StatusAuthenticated {
		t.Fatalf("active session check = %q", got.Status)
	}

	mu.Lock()
	lastCookie := seenCookies[len(seenCookies)-1]
	mu.Unlock()
	if lastCookie != "_session="+oldSecret {
		t.Fatal("rejected candidate replaced the active Cookie")
	}
	formatted := fmt.Sprintf("%v %#v %+v %+v", manager, manager, manager.Status(), CheckResult{Status: StatusAuthenticated})
	if strings.Contains(formatted, oldSecret) || strings.Contains(formatted, candidateSecret) {
		t.Fatal("manager diagnostics exposed Cookie credentials")
	}
}

func TestSessionManagerReplacesAndClosesBrowserSession(t *testing.T) {
	manager := newTestSessionManager(t, managerTransportFunc(func(req *http.Request) *http.Response {
		return managerResponse(req, http.StatusOK, `<a href="/users/sign_out">Sign out</a>`)
	}))
	defer manager.Close()

	backend := &managerBrowserSession{}
	if got := manager.ReplaceBrowserSession(context.Background(), backend); got.Status != StatusAuthenticated {
		t.Fatalf("browser session status = %q", got.Status)
	}
	if manager.Status().Mode != ModeExclusiveBrowser {
		t.Fatal("browser session was not installed")
	}

	if got := manager.ReplaceCookie(context.Background(), "_session=next"); got.Status != StatusAuthenticated {
		t.Fatalf("Cookie session status = %q", got.Status)
	}
	if got := backend.closeCount.Load(); got != 1 {
		t.Fatalf("replaced browser backend close count = %d, want 1", got)
	}
	if manager.Status().Mode != ModeImportedCookie {
		t.Fatal("new Cookie session was not installed")
	}
}

func TestSessionManagerClosesRejectedBrowserAndKeepsActiveSession(t *testing.T) {
	manager := newTestSessionManager(t, managerTransportFunc(func(req *http.Request) *http.Response {
		return managerResponse(req, http.StatusOK, `<a href="/users/sign_out">Sign out</a>`)
	}))
	defer manager.Close()
	if got := manager.ReplaceCookie(context.Background(), "_session=active"); got.Status != StatusAuthenticated {
		t.Fatalf("Cookie session status = %q", got.Status)
	}

	backend := &managerBrowserSession{status: http.StatusOK, body: `<form action="/users/sign_in">Sign in</form>`}
	if got := manager.ReplaceBrowserSession(context.Background(), backend); got.Status != StatusUnauthenticated {
		t.Fatalf("rejected browser status = %q", got.Status)
	}
	if got := backend.closeCount.Load(); got != 1 {
		t.Fatalf("rejected browser close count = %d, want 1", got)
	}
	if status := manager.Status(); !status.Configured || status.Mode != ModeImportedCookie {
		t.Fatalf("active Cookie session was lost: %+v", status)
	}
	if got := manager.CheckActive(context.Background()); got.Status != StatusAuthenticated {
		t.Fatalf("active session check = %q", got.Status)
	}
}

func TestSessionManagerClearAndCloseAreIdempotent(t *testing.T) {
	manager := newTestSessionManager(t, nil)
	backend := &managerBrowserSession{}
	if got := manager.ReplaceBrowserSession(context.Background(), backend); got.Status != StatusAuthenticated {
		t.Fatalf("browser session status = %q", got.Status)
	}
	manager.Clear()
	manager.Clear()
	if got := backend.closeCount.Load(); got != 1 {
		t.Fatalf("cleared browser backend close count = %d, want 1", got)
	}
	if status := manager.Status(); status.Configured || status.Mode != "" || status.LastCheck != "" || !status.LastCheckedAt.IsZero() {
		t.Fatalf("Clear did not reset manager status: %+v", status)
	}

	secondBackend := &managerBrowserSession{}
	if got := manager.ReplaceBrowserSession(context.Background(), secondBackend); got.Status != StatusAuthenticated {
		t.Fatalf("manager did not remain reusable after Clear: %q", got.Status)
	}
	manager.Close()
	manager.Close()
	if got := secondBackend.closeCount.Load(); got != 1 {
		t.Fatalf("closed browser backend count = %d, want 1", got)
	}
	if status := manager.Status(); !status.Closed || status.Configured {
		t.Fatalf("manager did not become closed: %+v", status)
	}
	if got := manager.CheckActive(context.Background()); got.Status != StatusUnexpected {
		t.Fatalf("check after Close = %q", got.Status)
	}
	if got := manager.ReplaceCookie(context.Background(), "_session=after-close"); got.Status != StatusUnexpected {
		t.Fatalf("replacement after Close = %q", got.Status)
	}
}

func TestSessionManagerCloseWaitsForActiveBrowserCheck(t *testing.T) {
	backend := &managerBrowserSession{
		requestStarted: make(chan struct{}, 1),
		releaseRequest: make(chan struct{}),
	}
	manager := newTestSessionManager(t, nil)
	if got := manager.ReplaceBrowserSession(context.Background(), backend); got.Status != StatusAuthenticated {
		t.Fatalf("browser session status = %q", got.Status)
	}

	backend.block.Store(true)
	checkDone := make(chan CheckResult, 1)
	go func() { checkDone <- manager.CheckActive(context.Background()) }()
	select {
	case <-backend.requestStarted:
	case <-time.After(time.Second):
		t.Fatal("active browser request did not start")
	}

	closeDone := make(chan struct{})
	go func() {
		manager.Clear()
		close(closeDone)
	}()
	select {
	case <-closeDone:
		t.Fatal("Clear returned while the active browser response was still being consumed")
	case <-time.After(30 * time.Millisecond):
	}
	if got := backend.closeCount.Load(); got != 0 {
		t.Fatalf("browser backend closed during active check (count %d)", got)
	}

	close(backend.releaseRequest)
	select {
	case result := <-checkDone:
		if result.Status != StatusAuthenticated {
			t.Fatalf("active browser check = %q", result.Status)
		}
	case <-time.After(time.Second):
		t.Fatal("browser check did not finish after release")
	}
	select {
	case <-closeDone:
	case <-time.After(time.Second):
		t.Fatal("Clear did not finish after the active browser check")
	}
	if got := backend.closeCount.Load(); got != 1 {
		t.Fatalf("browser backend close count = %d, want 1", got)
	}
}

func TestSessionManagerCancelledWaitDoesNotMutateSession(t *testing.T) {
	transport := &managerBlockingTransport{started: make(chan struct{}, 1), release: make(chan struct{})}
	manager := newTestSessionManager(t, transport)
	defer manager.Close()
	if got := manager.ReplaceCookie(context.Background(), "_session=active"); got.Status != StatusAuthenticated {
		t.Fatalf("initial cookie status = %q", got.Status)
	}

	// Hold the operation gate with a blocking check, then cancel a queued
	// replacement. The active session remains available after the first check.
	transport.block.Store(true)
	firstDone := make(chan CheckResult, 1)
	go func() { firstDone <- manager.CheckActive(context.Background()) }()
	select {
	case <-transport.started:
	case <-time.After(time.Second):
		t.Fatal("blocking active check did not start")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := manager.ReplaceCookie(ctx, "_session=replacement"); got.Status != StatusCancelled {
		t.Fatalf("cancelled replacement status = %q", got.Status)
	}
	close(transport.release)
	if got := <-firstDone; got.Status != StatusAuthenticated {
		t.Fatalf("active check status = %q", got.Status)
	}
	if status := manager.Status(); !status.Configured || status.Mode != ModeImportedCookie {
		t.Fatalf("cancelled replacement changed active session: %+v", status)
	}
}

func newTestSessionManager(t *testing.T, transport http.RoundTripper) *SessionManager {
	t.Helper()
	manager, err := NewSessionManager(transport, time.Second)
	if err != nil {
		t.Fatal("NewSessionManager returned error")
	}
	return manager
}

type managerTransportFunc func(*http.Request) *http.Response

func (f managerTransportFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req), nil
}

type managerBlockingTransport struct {
	block   atomic.Bool
	started chan struct{}
	release chan struct{}
}

func (t *managerBlockingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.block.Load() {
		select {
		case t.started <- struct{}{}:
		default:
		}
		select {
		case <-t.release:
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	}
	return managerResponse(req, http.StatusOK, `<a href="/users/sign_out">Sign out</a>`), nil
}

func managerResponse(req *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

type managerBrowserSession struct {
	status         int
	body           string
	closeCount     atomic.Int32
	block          atomic.Bool
	requestStarted chan struct{}
	releaseRequest chan struct{}
}

func (s *managerBrowserSession) RoundTrip(req *http.Request) (*http.Response, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	if s.body == "" {
		s.body = `<a href="/users/sign_out">Sign out</a>`
	}
	if s.block.Load() {
		if s.requestStarted != nil {
			select {
			case s.requestStarted <- struct{}{}:
			default:
			}
		}
		if s.releaseRequest != nil {
			select {
			case <-s.releaseRequest:
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		}
	}
	return managerResponse(req, s.status, s.body), nil
}

func (s *managerBrowserSession) Close() error {
	s.closeCount.Add(1)
	return nil
}

var _ BrowserSession = (*managerBrowserSession)(nil)
