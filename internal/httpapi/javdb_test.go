package httpapi

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"avda/internal/integrations/javdb"
	"avda/internal/store"
)

type javdbRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn javdbRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func javdbResponse(req *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"text/html"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func TestSecureCredentialTransportTrustsForwardedHTTPSOnlyFromConfiguredProxy(t *testing.T) {
	t.Setenv("AVDA_TRUSTED_PROXY_CIDRS", "172.29.10.0/29")
	proxied := httptest.NewRequest(http.MethodPost, "https://avda.example.com/api/v1/integrations/javdb/cookie", nil)
	proxied.TLS = nil // NPM terminates TLS; the application connection is HTTP.
	proxied.RemoteAddr = "172.29.10.2:42000"
	proxied.Header.Set("X-Forwarded-Proto", "https")
	if !secureCredentialTransport(proxied) {
		t.Fatal("trusted NPM request with forwarded HTTPS scheme was rejected")
	}

	spoofed := httptest.NewRequest(http.MethodPost, "http://avda.example.com/api/v1/integrations/javdb/cookie", nil)
	spoofed.RemoteAddr = "192.0.2.8:42000"
	spoofed.Header.Set("X-Forwarded-Proto", "https")
	if secureCredentialTransport(spoofed) {
		t.Fatal("untrusted client was allowed to spoof forwarded HTTPS")
	}

	plain := httptest.NewRequest(http.MethodPost, "http://avda.example.com/api/v1/integrations/javdb/cookie", nil)
	plain.RemoteAddr = "172.29.10.2:42000"
	if secureCredentialTransport(plain) {
		t.Fatal("trusted proxy request without forwarded HTTPS was accepted")
	}
}

func TestJavDBCookieImportIsTLSOrLoopbackOnlyAndRedacted(t *testing.T) {
	t.Setenv("AVDA_ALLOW_HTTP_COOKIE_IMPORT", "false")
	const secret = "secret-cookie-value"
	var calls atomic.Int32
	transport := javdbRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		if req.URL.Scheme != "https" || req.URL.Host != "javdb.com" || req.URL.Path != "/users/profile" {
			t.Errorf("unexpected JavDB request target: %s", req.URL.Redacted())
		}
		if got := req.Header.Get("Cookie"); got != "session="+secret {
			t.Error("session Cookie did not reach the injected fake transport")
		}
		return javdbResponse(req, http.StatusOK, `<a href="/users/sign_out">Sign out</a>`), nil
	})
	manager, err := javdb.NewSessionManager(transport, time.Second)
	if err != nil {
		t.Fatal("could not create JavDB session manager")
	}
	t.Cleanup(manager.Close)
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal("could not open test database")
	}
	t.Cleanup(func() { _ = st.Close() })
	h := New(st, Options{JavDB: manager, JavDBEncryptionKey: make([]byte, 32), JavDBPersistenceAvailable: true})
	body := `{"cookie":"session=` + secret + `"}`

	remote := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/javdb/cookie", strings.NewReader(body))
	remote.RemoteAddr = "192.0.2.9:43100"
	blocked := httptest.NewRecorder()
	h.ServeHTTP(blocked, remote)
	if blocked.Code != http.StatusUpgradeRequired || calls.Load() != 0 {
		t.Fatalf("remote HTTP import status=%d, calls=%d", blocked.Code, calls.Load())
	}
	if strings.Contains(blocked.Body.String(), secret) {
		t.Fatal("Cookie request body was echoed to the response")
	}

	local := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/javdb/cookie", strings.NewReader(body))
	local.RemoteAddr = "127.0.0.1:43100"
	local.Host = "127.0.0.1:8787"
	imported := httptest.NewRecorder()
	h.ServeHTTP(imported, local)
	if imported.Code != http.StatusOK || calls.Load() != 1 {
		t.Fatalf("localhost import status=%d calls=%d", imported.Code, calls.Load())
	}
	if strings.Contains(imported.Body.String(), secret) {
		t.Fatal("Cookie response exposed the credential")
	}
	if !strings.Contains(imported.Body.String(), `"status":"authenticated"`) || !strings.Contains(imported.Body.String(), `"configured":true`) {
		t.Fatalf("successful import response omitted redacted status: %s", imported.Body.String())
	}
	ciphertext, err := st.LoadIntegrationCredential("javdb_cookie")
	if err != nil {
		t.Fatal("authenticated Cookie was not persisted")
	}
	if strings.Contains(string(ciphertext), secret) {
		t.Fatal("SQLite credential blob contains the plaintext Cookie")
	}

	restoredManager, err := javdb.NewSessionManager(transport, time.Second)
	if err != nil {
		t.Fatal("could not create restart session manager")
	}
	t.Cleanup(restoredManager.Close)
	restored, err := restoredManager.RestoreCookie(context.Background(), ciphertext, make([]byte, 32))
	if err != nil || restored.Status != javdb.StatusAuthenticated {
		t.Fatalf("persisted Cookie did not restore after restart: status=%s err=%v", restored.Status, err)
	}

	status := req(h, http.MethodGet, "/api/v1/integrations/javdb", "")
	if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), `"mode":"imported_cookie"`) || strings.Contains(status.Body.String(), secret) {
		t.Fatalf("unexpected redacted session status: %d %s", status.Code, status.Body.String())
	}

	cleared := req(h, http.MethodDelete, "/api/v1/integrations/javdb", "")
	if cleared.Code != http.StatusOK || !strings.Contains(cleared.Body.String(), `"configured":false`) {
		t.Fatalf("clear status=%d body=%s", cleared.Code, cleared.Body.String())
	}
	if _, err := st.LoadIntegrationCredential("javdb_cookie"); err != sql.ErrNoRows {
		t.Fatalf("clear did not remove stored ciphertext: %v", err)
	}
	if got := manager.Status(); got.Configured || got.Closed {
		t.Fatalf("clear must leave a reusable empty manager: %#v", got)
	}
}

func TestJavDBCookieImportCanBeExplicitlyEnabledForTrustedLAN(t *testing.T) {
	t.Setenv("AVDA_ALLOW_HTTP_COOKIE_IMPORT", "true")
	t.Setenv("AVDA_HTTP_BROWSER_CONTROL_CIDRS", "192.168.1.0/24")
	for _, tc := range []struct {
		name string
		addr string
		want bool
	}{
		{name: "trusted LAN", addr: "192.168.1.42:43100", want: true},
		{name: "outside LAN", addr: "192.0.2.9:43100", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "http://192.168.1.100/api/v1/integrations/javdb/cookie", nil)
			r.RemoteAddr = tc.addr
			if got := javdbCookieImportTransport(r); got != tc.want {
				t.Fatalf("javdbCookieImportTransport() = %v, want %v", got, tc.want)
			}
		})
	}
	t.Setenv("AVDA_ALLOW_HTTP_COOKIE_IMPORT", "false")
	r := httptest.NewRequest(http.MethodPost, "http://192.168.1.100/api/v1/integrations/javdb/cookie", nil)
	r.RemoteAddr = "192.168.1.42:43100"
	if javdbCookieImportTransport(r) {
		t.Fatal("LAN Cookie import was allowed without the explicit opt-in")
	}
}

func TestJavDBCookieImportRejectsLoopbackProxyWithRemoteHost(t *testing.T) {
	var calls atomic.Int32
	manager, err := javdb.NewSessionManager(javdbRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		return javdbResponse(req, http.StatusOK, `<a href="/users/sign_out">Sign out</a>`), nil
	}), time.Second)
	if err != nil {
		t.Fatal("could not create JavDB session manager")
	}
	t.Cleanup(manager.Close)
	h := testServer(t, Options{JavDB: manager, JavDBEncryptionKey: make([]byte, 32), JavDBPersistenceAvailable: true})
	request := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/javdb/cookie", strings.NewReader(`{"cookie":"session=secret"}`))
	request.RemoteAddr = "127.0.0.1:43100"
	request.Host = "media.example.com"
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	if response.Code != http.StatusUpgradeRequired || calls.Load() != 0 {
		t.Fatalf("loopback proxy must not make remote HTTP look local: status=%d calls=%d", response.Code, calls.Load())
	}
}

func TestJavDBCookieImportMapsMalformedInputToClientError(t *testing.T) {
	manager, err := javdb.NewSessionManager(javdbRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return javdbResponse(req, http.StatusOK, `<a href="/users/sign_out">Sign out</a>`), nil
	}), time.Second)
	if err != nil {
		t.Fatal("could not create JavDB session manager")
	}
	t.Cleanup(manager.Close)
	h := testServer(t, Options{JavDB: manager, JavDBEncryptionKey: make([]byte, 32), JavDBPersistenceAvailable: true})
	request := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/javdb/cookie", strings.NewReader(`{"cookie":"session=bad value"}`))
	request.RemoteAddr = "127.0.0.1:43100"
	request.Host = "127.0.0.1:8787"
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"invalid_javdb_cookie"`) || strings.Contains(response.Body.String(), "bad value") {
		t.Fatalf("malformed Cookie should return a sanitized 400: %d %s", response.Code, response.Body.String())
	}
}

func TestJavDBImportedCookieRejectsInvalidCandidateWithoutLeakingInput(t *testing.T) {
	const secret = "bad-secret-value"
	manager, err := javdb.NewSessionManager(javdbRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return javdbResponse(req, http.StatusOK, `<form action="/users/sign_in">Sign in</form>`), nil
	}), time.Second)
	if err != nil {
		t.Fatal("could not create JavDB session manager")
	}
	t.Cleanup(manager.Close)
	h := testServer(t, Options{JavDB: manager, JavDBEncryptionKey: make([]byte, 32), JavDBPersistenceAvailable: true})
	request := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/javdb/cookie", strings.NewReader(`{"cookie":"session=`+secret+`"}`))
	request.RemoteAddr = "127.0.0.1:43100"
	request.Host = "127.0.0.1:8787"
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"status":"unauthenticated"`) {
		t.Fatalf("invalid-cookie result=%d %s", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), secret) || manager.Status().Configured {
		t.Fatal("invalid Cookie leaked or became the active session")
	}
}
