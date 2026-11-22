package javdb

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sync"
	"time"
)

// SessionStatus is a redacted snapshot of the manager. It intentionally has no
// fields for Cookie values, browser details, response content, or errors.
type SessionStatus struct {
	Configured    bool        `json:"configured"`
	Mode          AuthMode    `json:"mode,omitempty"`
	LastCheck     CheckStatus `json:"last_check,omitempty"`
	LastCheckedAt time.Time   `json:"last_checked_at,omitempty"`
	Closed        bool        `json:"closed"`
}

// SessionManager owns at most one in-memory JavDB session. Every check and
// mutation is serialized so that replacing or clearing a browser session
// cannot close it while a request is still consuming its response. Cookie and
// browser candidates are checked before they replace the current session.
//
// A successful ReplaceBrowserSession or ReplaceBrowserSessionPersisted call
// transfers ownership of backend to the manager. The Cookie transport is
// injected by the caller; the manager never creates a default network
// transport.
type SessionManager struct {
	operations    chan struct{}
	mu            sync.RWMutex
	rateMu        sync.Mutex
	active        *SessionConfig
	closed        bool
	lastCheck     CheckStatus
	checkedAt     time.Time
	lastRequestAt time.Time

	cookieTransport http.RoundTripper
	timeout         time.Duration
}

// NewSessionManager creates an in-memory manager. A nil Cookie transport is
// allowed when only exclusive-browser sessions will be used. A zero timeout
// selects the same bounded default as SessionCheckClient.
func NewSessionManager(cookieTransport http.RoundTripper, timeout time.Duration) (*SessionManager, error) {
	if timeout < 0 || timeout > maxCheckTimeout {
		return nil, errInvalidSession
	}
	return &SessionManager{
		operations:      make(chan struct{}, 1),
		cookieTransport: cookieTransport,
		timeout:         timeout,
	}, nil
}

// String and GoString keep accidental diagnostic formatting redacted.
func (m *SessionManager) String() string {
	if m == nil {
		return "JavDBSessionManager{nil}"
	}
	s := m.Status()
	return fmt.Sprintf("JavDBSessionManager{configured:%t, mode:%s, check:%s, credentials:redacted}", s.Configured, s.Mode, s.LastCheck)
}

func (m *SessionManager) GoString() string { return m.String() }

// Status returns only whether a session is configured, its authentication
// mode, the last check classification and timestamp, and the manager's closed
// state. It never returns credentials or raw errors.
func (m *SessionManager) Status() SessionStatus {
	if m == nil {
		return SessionStatus{Closed: true}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := SessionStatus{Closed: m.closed, LastCheck: m.lastCheck, LastCheckedAt: m.checkedAt}
	if m.active != nil && !m.closed {
		s.Configured = true
		s.Mode = m.active.Mode()
	}
	return s
}

// ReplaceCookie validates raw Cookie header or copied cURL text, checks the
// candidate through the injected transport, and installs it only when JavDB
// classifies it as authenticated. A rejected candidate is cleared from memory
// and the existing active session remains untouched.
func (m *SessionManager) ReplaceCookie(ctx context.Context, input string) CheckResult {
	if m == nil {
		return CheckResult{Status: StatusUnexpected}
	}
	if !m.acquire(ctx) {
		return CheckResult{Status: statusForContextError(ctxErr(ctx))}
	}
	defer m.release()

	if m.isClosed() {
		return CheckResult{Status: StatusUnexpected}
	}
	candidate, err := NewCookieSession(input)
	if err != nil {
		return CheckResult{Status: StatusUnexpected}
	}
	result := m.check(ctx, candidate)
	if result.Status != StatusAuthenticated {
		_ = candidate.Close()
		return result
	}
	m.install(candidate, result.Status)
	return result
}

// ReplaceBrowserSession validates and installs an exclusive browser candidate
// only when the read-only profile check succeeds. Once the operation acquires
// the manager, ownership of backend transfers to it; rejected candidates are
// closed. Each replacement should use a fresh backend object/profile lock.
func (m *SessionManager) ReplaceBrowserSession(ctx context.Context, backend BrowserSession) CheckResult {
	result, _ := m.ReplaceBrowserSessionPersisted(ctx, backend, nil)
	return result
}

// ReplaceBrowserSessionPersisted checks backend and invokes persist only after
// JavDB confirms authentication, but before the manager takes ownership or
// closes its current session. If persistence fails, the candidate remains
// caller-owned and the current active session stays intact. The callback runs
// while the manager serializes session changes; keep it short and do not call
// back into this manager from the callback.
func (m *SessionManager) ReplaceBrowserSessionPersisted(ctx context.Context, backend BrowserSession, persist func() error) (CheckResult, error) {
	if m == nil || isNilBrowserBackend(backend) {
		return CheckResult{Status: StatusUnexpected}, errors.New("invalid browser session")
	}
	if !m.acquire(ctx) {
		err := ctxErr(ctx)
		return CheckResult{Status: statusForContextError(err)}, err
	}
	defer m.release()

	if m.isClosed() {
		_ = backend.Close()
		return CheckResult{Status: StatusUnexpected}, errors.New("JavDB session manager is closed")
	}
	if m.activeUsesBackend(backend) {
		// Rechecking an already-managed backend avoids wrapping the same resource
		// twice and then closing it as the "replaced" session.
		result := m.checkActiveLocked(ctx)
		if result.Status == StatusAuthenticated && persist != nil {
			if err := persist(); err != nil {
				return result, err
			}
		}
		return result, nil
	}
	candidate, err := NewExclusiveBrowserSession(backend)
	if err != nil {
		_ = backend.Close()
		return CheckResult{Status: StatusUnexpected}, err
	}
	result := m.check(ctx, candidate)
	if result.Status != StatusAuthenticated {
		_ = candidate.Close()
		return result, nil
	}
	if persist != nil {
		if err := persist(); err != nil {
			return result, err
		}
	}
	m.install(candidate, result.Status)
	return result, nil
}

// CheckBrowserCandidate performs the bounded, read-only JavDB profile check
// without installing or closing backend. The caller retains ownership until
// it explicitly passes the same backend to ReplaceBrowserSession.
func (m *SessionManager) CheckBrowserCandidate(ctx context.Context, backend BrowserSession) CheckResult {
	if m == nil || isNilBrowserBackend(backend) {
		return CheckResult{Status: StatusUnexpected}
	}
	if !m.acquire(ctx) {
		return CheckResult{Status: statusForContextError(ctxErr(ctx))}
	}
	defer m.release()
	if m.isClosed() {
		return CheckResult{Status: StatusUnexpected}
	}
	candidate, err := NewExclusiveBrowserSession(backend)
	if err != nil {
		return CheckResult{Status: StatusUnexpected}
	}
	return m.check(ctx, candidate)
}

// CheckActive checks the current session without exposing its credentials or
// response. Concurrent checks and session mutations are serialized.
func (m *SessionManager) CheckActive(ctx context.Context) CheckResult {
	if m == nil {
		return CheckResult{Status: StatusUnexpected}
	}
	if !m.acquire(ctx) {
		return CheckResult{Status: statusForContextError(ctxErr(ctx))}
	}
	defer m.release()
	return m.checkActiveLocked(ctx)
}

// Clear removes the active session and closes its browser backend, if any.
// It is safe to call repeatedly and does not permanently close the manager.
func (m *SessionManager) Clear() {
	if m == nil {
		return
	}
	m.acquireUnconditionally()
	defer m.release()

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	old := m.active
	m.active = nil
	m.lastCheck = ""
	m.checkedAt = time.Time{}
	m.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
}

// Close permanently closes the manager, clears credentials and closes the
// active browser backend. It is idempotent; later replacement attempts return
// StatusUnexpected.
func (m *SessionManager) Close() {
	if m == nil {
		return
	}
	m.acquireUnconditionally()
	defer m.release()

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	old := m.active
	m.active = nil
	m.closed = true
	m.lastCheck = ""
	m.checkedAt = time.Time{}
	m.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
}

func (m *SessionManager) checkActiveLocked(ctx context.Context) CheckResult {
	m.mu.RLock()
	closed := m.closed
	active := m.active
	m.mu.RUnlock()
	if closed || active == nil {
		return CheckResult{Status: StatusUnexpected}
	}
	result := m.check(ctx, active)
	m.mu.Lock()
	// The operation gate guarantees active still refers to the same session.
	if !m.closed && m.active == active {
		m.lastCheck = result.Status
		m.checkedAt = time.Now().UTC()
	}
	m.mu.Unlock()
	return result
}

func (m *SessionManager) check(ctx context.Context, candidate *SessionConfig) CheckResult {
	transport := m.cookieTransport
	if candidate != nil && candidate.Mode() == ModeExclusiveBrowser {
		transport = nil
	}
	client, err := NewSessionCheckClient(candidate, transport, m.timeout)
	if err != nil {
		return CheckResult{Status: StatusUnexpected}
	}
	return client.CheckSession(ctx)
}

func (m *SessionManager) install(candidate *SessionConfig, status CheckStatus) {
	m.mu.Lock()
	old := m.active
	m.active = candidate
	m.lastCheck = status
	m.checkedAt = time.Now().UTC()
	m.mu.Unlock()
	if old != nil && old != candidate {
		_ = old.Close()
	}
}

func (m *SessionManager) isClosed() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.closed
}

func (m *SessionManager) activeUsesBackend(backend BrowserSession) bool {
	m.mu.RLock()
	active := m.active
	m.mu.RUnlock()
	if active == nil {
		return false
	}
	_, _, _, browser, open := active.snapshot()
	return open && browser != nil && sameBrowserBackend(browser.backend, backend)
}

func (m *SessionManager) acquire(ctx context.Context) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return false
	}
	select {
	case m.operations <- struct{}{}:
	case <-ctx.Done():
		return false
	}
	const minimumInterval = 900 * time.Millisecond
	m.rateMu.Lock()
	wait := time.Until(m.lastRequestAt.Add(minimumInterval))
	m.rateMu.Unlock()
	if wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			m.release()
			return false
		}
	}
	m.rateMu.Lock()
	m.lastRequestAt = time.Now()
	m.rateMu.Unlock()
	return true
}

func (m *SessionManager) acquireUnconditionally() { m.operations <- struct{}{} }
func (m *SessionManager) release()                { <-m.operations }

func ctxErr(ctx context.Context) error {
	if ctx == nil {
		return context.Canceled
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return context.Canceled
}

func isNilBrowserBackend(backend BrowserSession) bool {
	if backend == nil {
		return true
	}
	v := reflect.ValueOf(backend)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}

func sameBrowserBackend(a, b BrowserSession) bool {
	if isNilBrowserBackend(a) || isNilBrowserBackend(b) {
		return isNilBrowserBackend(a) && isNilBrowserBackend(b)
	}
	ta := reflect.TypeOf(a)
	if ta != reflect.TypeOf(b) || !ta.Comparable() {
		return false
	}
	return reflect.ValueOf(a).Interface() == reflect.ValueOf(b).Interface()
}
