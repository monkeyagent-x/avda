package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"avda/internal/store"
)

func doJSONRequest(t *testing.T, handler http.Handler, method, path string, body any, headers map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestAuthSetupSessionPasswordAndAPIKeys(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "auth-http.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	handler := New(st, Options{})

	// 1. Empty database must require first-run setup and must not report authenticated=true.
	rec := doJSONRequest(t, handler, http.MethodGet, "/api/v1/auth/status", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var statusResp struct {
		AuthRequired  bool   `json:"auth_required"`
		SetupRequired bool   `json:"setup_required"`
		HasUsers      bool   `json:"has_users"`
		Authenticated bool   `json:"authenticated"`
		AuthMethod    string `json:"auth_method"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &statusResp); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if statusResp.AuthRequired || !statusResp.SetupRequired || statusResp.HasUsers || statusResp.Authenticated {
		t.Fatalf("unexpected uninitialized auth status: %+v", statusResp)
	}

	// 2. First-run setup creates admin and sets HttpOnly session cookie.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"username":     "admin",
		"display_name": "站长",
		"password":     "pass-word-123",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("setup status=%d body=%s", rec.Code, rec.Body.String())
	}
	var sessionCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookieName {
			sessionCookie = c
		}
	}
	if sessionCookie == nil || !sessionCookie.HttpOnly {
		t.Fatalf("expected HttpOnly session cookie, got %+v", sessionCookie)
	}

	// After setup, /api/v1/auth/status must clear setup_required and authenticate the session.
	rec = doJSONRequest(t, handler, http.MethodGet, "/api/v1/auth/status", nil, nil, sessionCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("post-setup status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &statusResp); err != nil {
		t.Fatalf("unmarshal post-setup status: %v", err)
	}
	if !statusResp.AuthRequired || statusResp.SetupRequired || !statusResp.HasUsers || !statusResp.Authenticated || statusResp.AuthMethod != "session" {
		t.Fatalf("unexpected post-setup auth status: %+v", statusResp)
	}

	// Second setup must be rejected.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"username": "second",
		"password": "pass-word-456",
	}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on second setup, got %d", rec.Code)
	}

	// Unauthenticated request to protected route must now fail with 401.
	rec = doJSONRequest(t, handler, http.MethodGet, "/api/v1/settings", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without credentials, got %d", rec.Code)
	}

	// Session cookie accesses protected route and /auth/me.
	rec = doJSONRequest(t, handler, http.MethodGet, "/api/v1/auth/me", nil, nil, sessionCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("auth/me status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 3. Create API key and authenticate with both Bearer and X-API-Key.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/v1/auth/api-keys", map[string]any{
		"name":            "media-agent",
		"expires_in_days": 30,
	}, nil, sessionCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create api key status=%d body=%s", rec.Code, rec.Body.String())
	}
	var createdKeyResp struct {
		APIKey store.CreatedAPIKey `json:"api_key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createdKeyResp); err != nil {
		t.Fatalf("unmarshal api key: %v", err)
	}
	secret := createdKeyResp.APIKey.Secret
	if !strings.HasPrefix(secret, "avdak_") {
		t.Fatalf("unexpected api key secret: %q", secret)
	}

	// Bearer header works.
	rec = doJSONRequest(t, handler, http.MethodGet, "/api/v1/settings", nil, map[string]string{
		"Authorization": "Bearer " + secret,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("Bearer API key failed: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// X-API-Key header works.
	rec = doJSONRequest(t, handler, http.MethodGet, "/api/v1/settings", nil, map[string]string{
		"X-API-Key": secret,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("X-API-Key failed: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Revoke API key -> immediately rejected.
	rec = doJSONRequest(t, handler, http.MethodDelete, "/api/v1/auth/api-keys/"+createdKeyResp.APIKey.ID, nil, nil, sessionCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke api key status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = doJSONRequest(t, handler, http.MethodGet, "/api/v1/settings", nil, map[string]string{
		"X-API-Key": secret,
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after API key revoke, got %d", rec.Code)
	}

	// 4. Logout invalidates session cookie; login issues a new one.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/v1/auth/logout", nil, nil, sessionCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("logout status=%d", rec.Code)
	}
	rec = doJSONRequest(t, handler, http.MethodGet, "/api/v1/settings", nil, nil, sessionCookie)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout, got %d", rec.Code)
	}

	rec = doJSONRequest(t, handler, http.MethodPost, "/api/v1/auth/login", map[string]any{
		"username": "admin",
		"password": "pass-word-123",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("login status=%d body=%s", rec.Code, rec.Body.String())
	}
	var newCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookieName {
			newCookie = c
		}
	}
	if newCookie == nil {
		t.Fatal("expected session cookie on login")
	}

	// 5. Password change works.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/v1/auth/password", map[string]any{
		"current_password":      "pass-word-123",
		"new_password":          "new-pass-word-789",
		"revoke_other_sessions": true,
	}, nil, newCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("password change status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/v1/auth/login", map[string]any{
		"username": "admin",
		"password": "new-pass-word-789",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("login with new password failed: status=%d", rec.Code)
	}
}

func TestLegacyAdminTokenCompatibilityAndSetupGuard(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "auth-legacy.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	handler := New(st, Options{AdminToken: "legacy-secret-token"})

	// Protected route rejects without token.
	rec := doJSONRequest(t, handler, http.MethodGet, "/api/v1/settings", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}
	// Legacy Bearer token works.
	rec = doJSONRequest(t, handler, http.MethodGet, "/api/v1/settings", nil, map[string]string{
		"Authorization": "Bearer legacy-secret-token",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with legacy admin token, got %d", rec.Code)
	}
	// First-run setup without admin_token is rejected when AdminToken is configured.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"username": "admin",
		"password": "pass-word-123",
	}, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on setup without admin_token, got %d", rec.Code)
	}
	// First-run setup with valid admin_token succeeds.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"username":    "admin",
		"password":    "pass-word-123",
		"admin_token": "legacy-secret-token",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on setup with admin_token, got %d body=%s", rec.Code, rec.Body.String())
	}
}
