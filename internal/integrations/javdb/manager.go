package javdb

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// SessionStatus is a redacted snapshot of the manager. It intentionally has no
// fields for token values, response content, or errors.
type SessionStatus struct {
	Configured    bool        `json:"configured"`
	Mode          AuthMode    `json:"mode,omitempty"`
	LastCheck     CheckStatus `json:"last_check,omitempty"`
	LastCheckedAt time.Time   `json:"last_checked_at,omitempty"`
	Closed        bool        `json:"closed"`
}

// SessionManager owns at most one in-memory JavDB App API session.
type SessionManager struct {
	operations    chan struct{}
	mu            sync.RWMutex
	rateMu        sync.Mutex
	active        *SessionConfig
	closed        bool
	lastCheck     CheckStatus
	checkedAt     time.Time
	lastRequestAt time.Time

	timeout    time.Duration
	appFactory func(host, token string) (appSDKClient, error)
}

// NewSessionManager creates an in-memory manager. A zero timeout selects the
// bounded default.
func NewSessionManager(timeout time.Duration) (*SessionManager, error) {
	if timeout < 0 || timeout > maxCheckTimeout {
		return nil, errInvalidSession
	}
	return &SessionManager{
		operations: make(chan struct{}, 1),
		timeout:    timeout,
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

// Clear removes the active session. It is safe to call repeatedly and does not
// permanently close the manager.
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

// Close permanently closes the manager and clears credentials. It is
// idempotent; later replacement attempts return StatusUnexpected.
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
	if !m.closed && m.active == active {
		m.lastCheck = result.Status
		m.checkedAt = time.Now().UTC()
	}
	m.mu.Unlock()
	return result
}

func (m *SessionManager) check(ctx context.Context, candidate *SessionConfig) CheckResult {
	return checkAppTokenSession(ctx, candidate)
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
