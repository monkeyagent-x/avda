package javdb

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

const (
	javdbHost           = "javdb.com"
	defaultCheckTimeout = 45 * time.Second
	maxCheckTimeout     = 2 * time.Minute
)

var errInvalidSession = errors.New("invalid JavDB session configuration")

// AuthMode identifies the source of one JavDB session.
type AuthMode string

const (
	ModeAppToken AuthMode = "app_token"
)

// SessionConfig is an in-memory authentication configuration. Its fields are
// private to prevent accidental credential export and its formatting is
// redacted.
type SessionConfig struct {
	mode      AuthMode
	appToken  string
	appHost   string
	appClient appSDKClient
	closeOnce sync.Once
	mu        sync.RWMutex
	closed    bool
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

// Close clears the in-memory App token and SDK client. It is safe to call more
// than once.
func (s *SessionConfig) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.appToken = ""
		s.appHost = ""
		s.appClient = nil
		s.mu.Unlock()
	})
	return nil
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

func statusForContextError(err error) CheckStatus {
	if errors.Is(err, context.DeadlineExceeded) {
		return StatusTimeout
	}
	if errors.Is(err, context.Canceled) {
		return StatusCancelled
	}
	return StatusUnexpected
}

func isJavDBHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	return host == javdbHost || strings.HasSuffix(host, "."+javdbHost)
}
