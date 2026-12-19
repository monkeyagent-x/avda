package httpapi

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"avda/internal/store"
)

const (
	sessionCookieName  = "avda_session"
	defaultSessionTTL  = 30 * 24 * time.Hour
	shortSessionTTL    = 24 * time.Hour
	loginFailureWindow = 5 * time.Minute
	maxLoginFailures   = 10
)

type authPrincipalKey struct{}

type authPrincipal struct {
	Method  string // "session", "api_key", "admin_token", "open"
	User    *store.AuthUser
	Session *store.AuthSession
	APIKey  *store.APIKey
}

type loginRateLimiter struct {
	mu       sync.Mutex
	failures map[string][]time.Time
}

func newLoginRateLimiter() *loginRateLimiter {
	return &loginRateLimiter{failures: make(map[string][]time.Time)}
}

func (l *loginRateLimiter) allow(ip string) bool {
	if l == nil || ip == "" {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := time.Now().Add(-loginFailureWindow)
	entries := l.failures[ip]
	kept := entries[:0]
	for _, ts := range entries {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) == 0 {
		delete(l.failures, ip)
		return true
	}
	l.failures[ip] = kept
	return len(kept) < maxLoginFailures
}

func (l *loginRateLimiter) recordFailure(ip string) {
	if l == nil || ip == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.failures[ip] = append(l.failures[ip], time.Now())
}

func (l *loginRateLimiter) reset(ip string) {
	if l == nil || ip == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.failures, ip)
}

func principalFromContext(ctx context.Context) (authPrincipal, bool) {
	p, ok := ctx.Value(authPrincipalKey{}).(authPrincipal)
	return p, ok
}

func clientIPAddress(r *http.Request) string {
	if trustedProxyRequest(r) {
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			if first, _, ok := strings.Cut(xff, ","); ok {
				return strings.TrimSpace(first)
			}
			return xff
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func isHTTPSRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") && trustedProxyRequest(r)
}

func (s *server) isPublicAPIPath(r *http.Request) bool {
	if r.Method == http.MethodGet && s.isPreviewStreamPath(r.URL.Path) {
		return true
	}
	switch r.URL.Path {
	case "/api/v1/health",
		"/api/v1/auth/status",
		"/api/v1/auth/setup",
		"/api/v1/auth/login",
		"/api/v1/auth/logout":
		return true
	}
	return false
}

func extractHeaderSecret(r *http.Request) (secret string, supplied bool) {
	if apiKey := strings.TrimSpace(r.Header.Get("X-API-Key")); apiKey != "" {
		return apiKey, true
	}
	authorization := strings.TrimSpace(r.Header.Get("Authorization"))
	if authorization == "" {
		return "", false
	}
	if strings.HasPrefix(authorization, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(authorization, "Bearer ")), true
	}
	return "", true
}

func (s *server) matchesAdminToken(provided string) bool {
	if s.opts.AdminToken == "" || provided == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(s.opts.AdminToken)) == 1
}

// resolvePrincipal inspects request credentials without enforcing auth.
// Returns (principal, authenticated, explicitCredentialRejected).
func (s *server) resolvePrincipal(r *http.Request) (authPrincipal, bool, bool) {
	if secret, supplied := extractHeaderSecret(r); supplied {
		if s.matchesAdminToken(secret) {
			return authPrincipal{Method: "admin_token"}, true, false
		}
		if key, err := s.store.AuthenticateAPIKey(secret); err == nil {
			k := key
			return authPrincipal{Method: "api_key", APIKey: &k}, true, false
		}
		return authPrincipal{}, false, true
	}
	if cookie, err := r.Cookie(sessionCookieName); err == nil && strings.TrimSpace(cookie.Value) != "" {
		if ses, user, err := s.store.AuthenticateSession(cookie.Value); err == nil {
			sesCopy := ses
			userCopy := user
			return authPrincipal{Method: "session", User: &userCopy, Session: &sesCopy}, true, false
		}
	}
	return authPrincipal{}, false, false
}

func (s *server) authRequired() (bool, bool) {
	hasUsers, err := s.store.HasAuthUsers()
	if err != nil {
		// Fail closed if database check errors while admin token is absent.
		return true, false
	}
	return s.opts.AdminToken != "" || hasUsers, hasUsers
}

func (s *server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPSRequest(r),
		MaxAge:   int(ttl.Seconds()),
	})
}

func (s *server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPSRequest(r),
		MaxAge:   -1,
	})
}

func (s *server) authStatus(w http.ResponseWriter, r *http.Request) {
	authRequired, hasUsers := s.authRequired()
	principal, authed, _ := s.resolvePrincipal(r)
	if !authed && !authRequired && hasUsers {
		principal = authPrincipal{Method: "open"}
		authed = true
	}
	payload := map[string]any{
		"auth_required":           authRequired,
		"setup_required":          !hasUsers,
		"has_users":               hasUsers,
		"legacy_token_configured": s.opts.AdminToken != "",
		"authenticated":           authed,
		"auth_method":             principal.Method,
	}
	if principal.User != nil {
		payload["user"] = principal.User
	}
	if principal.APIKey != nil {
		payload["api_key"] = principal.APIKey
	}
	write(w, http.StatusOK, payload)
}

func (s *server) authSetup(w http.ResponseWriter, r *http.Request) {
	hasUsers, err := s.store.HasAuthUsers()
	if err != nil {
		problem(w, err)
		return
	}
	if hasUsers {
		fail(w, http.StatusConflict, "already_initialized", "管理员账号已初始化，请直接登录。")
		return
	}
	var req struct {
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Password    string `json:"password"`
		AdminToken  string `json:"admin_token"`
	}
	if !decode(w, r, &req) {
		return
	}
	if s.opts.AdminToken != "" {
		headerSecret, _ := extractHeaderSecret(r)
		if !s.matchesAdminToken(headerSecret) && !s.matchesAdminToken(strings.TrimSpace(req.AdminToken)) {
			log.Printf("auth setup failed (ip=%s username=%q): admin token mismatch", clientIPAddress(r), strings.TrimSpace(req.Username))
			fail(w, http.StatusUnauthorized, "unauthorized", "当前实例已配置管理令牌，初始化管理员账号需验证管理令牌。")
			return
		}
	}
	user, err := s.store.CreateInitialAdmin(req.Username, req.DisplayName, req.Password)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			log.Printf("auth setup failed (ip=%s username=%q): already initialized", clientIPAddress(r), strings.TrimSpace(req.Username))
			fail(w, http.StatusConflict, "already_initialized", "管理员账号已初始化，请直接登录。")
			return
		}
		log.Printf("auth setup failed (ip=%s username=%q): %v", clientIPAddress(r), strings.TrimSpace(req.Username), err)
		fail(w, http.StatusBadRequest, "invalid_setup", err.Error())
		return
	}
	token, session, err := s.store.CreateSession(user.ID, r.UserAgent(), clientIPAddress(r), defaultSessionTTL)
	if err != nil {
		log.Printf("auth setup session creation failed (username=%q): %v", user.Username, err)
		problem(w, err)
		return
	}
	log.Printf("auth setup succeeded (ip=%s username=%q)", clientIPAddress(r), user.Username)
	s.setSessionCookie(w, r, token, defaultSessionTTL)
	session.Current = true
	write(w, http.StatusCreated, map[string]any{
		"user":    user,
		"session": session,
	})
}

func (s *server) authLogin(w http.ResponseWriter, r *http.Request) {
	ip := clientIPAddress(r)
	if !s.loginLimiter.allow(ip) {
		log.Printf("auth login blocked (ip=%s): rate_limited", ip)
		fail(w, http.StatusTooManyRequests, "rate_limited", "登录失败次数过多，请 5 分钟后再试。")
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Remember *bool  `json:"remember"`
	}
	if !decode(w, r, &req) {
		return
	}
	user, err := s.store.AuthenticateUser(req.Username, req.Password)
	if err != nil {
		if errors.Is(err, store.ErrInvalidCredentials) {
			s.loginLimiter.recordFailure(ip)
			log.Printf("auth login failed (ip=%s username=%q): invalid_credentials", ip, strings.TrimSpace(req.Username))
			fail(w, http.StatusUnauthorized, "invalid_credentials", "用户名或密码错误。")
			return
		}
		log.Printf("auth login failed (ip=%s username=%q): %v", ip, strings.TrimSpace(req.Username), err)
		problem(w, err)
		return
	}
	s.loginLimiter.reset(ip)
	ttl := defaultSessionTTL
	if req.Remember != nil && !*req.Remember {
		ttl = shortSessionTTL
	}
	token, session, err := s.store.CreateSession(user.ID, r.UserAgent(), ip, ttl)
	if err != nil {
		log.Printf("auth login session creation failed (ip=%s username=%q): %v", ip, user.Username, err)
		problem(w, err)
		return
	}
	log.Printf("auth login succeeded (ip=%s username=%q session=%s)", ip, user.Username, session.ID)
	s.setSessionCookie(w, r, token, ttl)
	session.Current = true
	write(w, http.StatusOK, map[string]any{
		"user":    user,
		"session": session,
	})
}

func (s *server) authLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookieName); err == nil && cookie.Value != "" {
		_ = s.store.DeleteSessionByToken(cookie.Value)
	}
	s.clearSessionCookie(w, r)
	write(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *server) authMe(w http.ResponseWriter, r *http.Request) {
	principal, _ := principalFromContext(r.Context())
	authRequired, hasUsers := s.authRequired()
	payload := map[string]any{
		"auth_required":           authRequired,
		"has_users":               hasUsers,
		"legacy_token_configured": s.opts.AdminToken != "",
		"auth_method":             principal.Method,
	}
	if principal.User != nil {
		payload["user"] = principal.User
	}
	if principal.Session != nil {
		ses := *principal.Session
		ses.Current = true
		payload["session"] = ses
	}
	if principal.APIKey != nil {
		payload["api_key"] = principal.APIKey
	}
	write(w, http.StatusOK, payload)
}

func (s *server) authChangePassword(w http.ResponseWriter, r *http.Request) {
	principal, _ := principalFromContext(r.Context())
	if principal.User == nil {
		fail(w, http.StatusForbidden, "session_required", "修改密码需要以账号会话登录。")
		return
	}
	var req struct {
		CurrentPassword     string `json:"current_password"`
		NewPassword         string `json:"new_password"`
		RevokeOtherSessions bool   `json:"revoke_other_sessions"`
	}
	if !decode(w, r, &req) {
		return
	}
	if err := s.store.UpdateUserPassword(principal.User.ID, req.CurrentPassword, req.NewPassword); err != nil {
		if errors.Is(err, store.ErrInvalidCredentials) {
			log.Printf("auth password change failed (username=%q): invalid_credentials", principal.User.Username)
			fail(w, http.StatusUnauthorized, "invalid_credentials", "当前密码不正确。")
			return
		}
		log.Printf("auth password change failed (username=%q): %v", principal.User.Username, err)
		fail(w, http.StatusBadRequest, "invalid_password", err.Error())
		return
	}
	if req.RevokeOtherSessions && principal.Session != nil {
		_ = s.store.DeleteOtherSessions(principal.User.ID, principal.Session.ID)
	}
	log.Printf("auth password changed (username=%q revoke_others=%t)", principal.User.Username, req.RevokeOtherSessions)
	write(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *server) listAuthSessions(w http.ResponseWriter, r *http.Request) {
	principal, _ := principalFromContext(r.Context())
	if principal.User == nil {
		write(w, http.StatusOK, map[string]any{"sessions": []store.AuthSession{}})
		return
	}
	sessions, err := s.store.ListUserSessions(principal.User.ID)
	if err != nil {
		problem(w, err)
		return
	}
	currentID := ""
	if principal.Session != nil {
		currentID = principal.Session.ID
	}
	for i := range sessions {
		if sessions[i].ID == currentID {
			sessions[i].Current = true
		}
	}
	write(w, http.StatusOK, map[string]any{"sessions": sessions})
}

func (s *server) deleteAuthSession(w http.ResponseWriter, r *http.Request) {
	principal, _ := principalFromContext(r.Context())
	if principal.User == nil {
		fail(w, http.StatusForbidden, "session_required", "需要以账号会话登录。")
		return
	}
	sessionID := strings.TrimSpace(r.PathValue("id"))
	if sessionID == "" {
		fail(w, http.StatusBadRequest, "invalid_session_id", "会话 ID 无效。")
		return
	}
	if err := s.store.DeleteSessionByID(principal.User.ID, sessionID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			fail(w, http.StatusNotFound, "not_found", "会话不存在。")
			return
		}
		problem(w, err)
		return
	}
	if principal.Session != nil && principal.Session.ID == sessionID {
		s.clearSessionCookie(w, r)
	}
	write(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *server) listAPIKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.store.ListAPIKeys()
	if err != nil {
		problem(w, err)
		return
	}
	write(w, http.StatusOK, map[string]any{"api_keys": keys})
}

func (s *server) createAPIKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name          string `json:"name"`
		ExpiresInDays int    `json:"expires_in_days"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.ExpiresInDays < 0 || req.ExpiresInDays > 3650 {
		fail(w, http.StatusBadRequest, "invalid_expiry", "有效期天数必须在 0 到 3650 之间（0 表示永不过期）。")
		return
	}
	var expiresAt *time.Time
	if req.ExpiresInDays > 0 {
		t := time.Now().UTC().Add(time.Duration(req.ExpiresInDays) * 24 * time.Hour)
		expiresAt = &t
	}
	userID := ""
	if principal, ok := principalFromContext(r.Context()); ok && principal.User != nil {
		userID = principal.User.ID
	}
	created, err := s.store.CreateAPIKey(req.Name, userID, expiresAt)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_api_key", err.Error())
		return
	}
	write(w, http.StatusCreated, map[string]any{"api_key": created})
}

func (s *server) revokeAPIKey(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		fail(w, http.StatusBadRequest, "invalid_api_key_id", "API Key ID 无效。")
		return
	}
	if err := s.store.RevokeAPIKey(id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			fail(w, http.StatusNotFound, "not_found", "API Key 不存在或已吊销。")
			return
		}
		problem(w, err)
		return
	}
	write(w, http.StatusOK, map[string]any{"ok": true})
}
