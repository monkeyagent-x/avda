package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"avda/internal/integrations/javdb"
	"avda/internal/integrations/javdb/chromium"
	"avda/internal/store"
)

type fakeInteractiveBrowser struct {
	closed     atomic.Bool
	navigated  atomic.Int32
	screens    atomic.Int32
	inputs     atomic.Int32
	requests   atomic.Int32
	inputValue atomic.Value
	navErr     error
}

func (b *fakeInteractiveBrowser) RoundTrip(req *http.Request) (*http.Response, error) {
	b.requests.Add(1)
	if b.closed.Load() {
		return nil, context.Canceled
	}
	return javdbResponse(req, http.StatusOK, `<a href="/users/sign_out">Sign out</a>`), nil
}

func (b *fakeInteractiveBrowser) Close() error {
	b.closed.Store(true)
	return nil
}

func (b *fakeInteractiveBrowser) NavigateLogin(context.Context) error {
	b.navigated.Add(1)
	return b.navErr
}

func (b *fakeInteractiveBrowser) Screenshot(context.Context) ([]byte, error) {
	b.screens.Add(1)
	return []byte("png-test"), nil
}

func (b *fakeInteractiveBrowser) Input(_ context.Context, input javdb.BrowserInput) error {
	b.inputs.Add(1)
	b.inputValue.Store(input)
	return nil
}

func TestJavDBExclusiveBrowserLifecycleAndInputValidation(t *testing.T) {
	manager, err := javdb.NewSessionManager(nil, time.Second)
	if err != nil {
		t.Fatal("could not create JavDB manager")
	}
	t.Cleanup(manager.Close)
	st, err := store.Open(t.TempDir() + "/db.sqlite")
	if err != nil {
		t.Fatal("could not open test database")
	}
	t.Cleanup(func() { _ = st.Close() })
	browser := &fakeInteractiveBrowser{}
	var factoryCalls atomic.Int32
	profileCleared := false
	h := New(st, Options{
		JavDB: manager,
		JavDBBrowserFactory: func(context.Context) (javdb.InteractiveBrowserSession, error) {
			factoryCalls.Add(1)
			return browser, nil
		},
		JavDBBrowserRestoreFailed: true,
		JavDBBrowserClearProfile:  func() error { profileCleared = true; return nil },
	})

	started := localJavDBRequest(h, http.MethodPost, "/api/v1/integrations/javdb/browser/start", "")
	if started.Code != http.StatusOK || !strings.Contains(started.Body.String(), `"running":true`) || !strings.Contains(started.Body.String(), `"state":"login_pending"`) || browser.navigated.Load() != 1 {
		t.Fatalf("browser start status=%d body=%s navigations=%d", started.Code, started.Body.String(), browser.navigated.Load())
	}
	status := localJavDBRequest(h, http.MethodGet, "/api/v1/integrations/javdb/browser", "")
	if status.Code != http.StatusOK || strings.Contains(status.Body.String(), `"state":"error"`) {
		t.Fatalf("browser recovery status=%d body=%s", status.Code, status.Body.String())
	}
	if factoryCalls.Load() != 1 {
		t.Fatalf("expected exactly one browser process, got %d", factoryCalls.Load())
	}

	screenshot := localJavDBRequest(h, http.MethodGet, "/api/v1/integrations/javdb/browser/screenshot", "")
	if screenshot.Code != http.StatusOK || screenshot.Header().Get("Content-Type") != "image/jpeg" || browser.screens.Load() != 1 {
		t.Fatalf("screenshot status=%d content-type=%q", screenshot.Code, screenshot.Header().Get("Content-Type"))
	}
	validInput := localJavDBRequest(h, http.MethodPost, "/api/v1/integrations/javdb/browser/input", `{"type":"text","text":"private-pass"}`)
	if validInput.Code != http.StatusNoContent || browser.inputs.Load() != 1 {
		t.Fatalf("valid browser input status=%d body=%s", validInput.Code, validInput.Body.String())
	}
	validScroll := localJavDBRequest(h, http.MethodPost, "/api/v1/integrations/javdb/browser/input", `{"type":"scroll","y":250}`)
	if validScroll.Code != http.StatusNoContent || browser.inputs.Load() != 2 {
		t.Fatalf("valid browser scroll status=%d body=%s", validScroll.Code, validScroll.Body.String())
	}
	invalidInput := localJavDBRequest(h, http.MethodPost, "/api/v1/integrations/javdb/browser/input", `{"type":"key","key":"F12"}`)
	if invalidInput.Code != http.StatusBadRequest || browser.inputs.Load() != 2 || strings.Contains(invalidInput.Body.String(), "F12") {
		t.Fatalf("unsafe key should be rejected without forwarding it: %d %s", invalidInput.Code, invalidInput.Body.String())
	}

	completed := localJavDBRequest(h, http.MethodPost, "/api/v1/integrations/javdb/browser/complete", "")
	if completed.Code != http.StatusOK || !strings.Contains(completed.Body.String(), `"status":"authenticated"`) || manager.Status().Mode != javdb.ModeExclusiveBrowser {
		t.Fatalf("browser completion status=%d body=%s session=%#v", completed.Code, completed.Body.String(), manager.Status())
	}
	if preference, err := st.IntegrationPreference("javdb_auth_mode"); err != nil || preference != string(javdb.ModeExclusiveBrowser) {
		t.Fatalf("exclusive-browser mode was not persisted: mode=%q err=%v", preference, err)
	}
	if browser.requests.Load() != 1 {
		t.Fatalf("complete should verify the browser once before takeover, requests=%d", browser.requests.Load())
	}

	cancelled := localJavDBRequest(h, http.MethodPost, "/api/v1/integrations/javdb/browser/cancel", "")
	if cancelled.Code != http.StatusOK || !strings.Contains(cancelled.Body.String(), `"state":"authenticated"`) || strings.Contains(cancelled.Body.String(), `"running":true`) || browser.closed.Load() || !manager.Status().Configured {
		t.Fatalf("closing panel must keep active browser session: %d %s", cancelled.Code, cancelled.Body.String())
	}

	cleared := localJavDBRequest(h, http.MethodDelete, "/api/v1/integrations/javdb", "")
	if cleared.Code != http.StatusOK || !profileCleared || !browser.closed.Load() || manager.Status().Configured {
		t.Fatalf("clear should close session and remove profile: %d %s", cleared.Code, cleared.Body.String())
	}
}

func TestJavDBClearWorksBeforeChromiumProfileExists(t *testing.T) {
	manager, err := javdb.NewSessionManager(nil, time.Second)
	if err != nil {
		t.Fatal("could not create JavDB manager")
	}
	t.Cleanup(manager.Close)
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal("could not open test database")
	}
	t.Cleanup(func() { _ = st.Close() })
	profile := filepath.Join(t.TempDir(), "not-created")
	h := New(st, Options{
		JavDB:                        manager,
		JavDBCredentialStored:        true,
		JavDBCredentialRestoreFailed: true,
		JavDBBrowserClearProfile:     func() error { return chromium.ClearProfile(profile) },
	})

	cleared := localJavDBRequest(h, http.MethodDelete, "/api/v1/integrations/javdb", "")
	if cleared.Code != http.StatusOK || !strings.Contains(cleared.Body.String(), `"credential_stored":false`) || strings.Contains(cleared.Body.String(), `"credential_restore_failed":true`) {
		t.Fatalf("clear without an existing browser profile should be idempotent: status=%d body=%s", cleared.Code, cleared.Body.String())
	}
}

func TestJavDBClearFailureStillReportsClearedSessionState(t *testing.T) {
	manager, err := javdb.NewSessionManager(nil, time.Second)
	if err != nil {
		t.Fatal("could not create JavDB manager")
	}
	t.Cleanup(manager.Close)
	h := testServer(t, Options{
		JavDB:                        manager,
		JavDBCredentialStored:        true,
		JavDBCredentialRestoreFailed: true,
		JavDBBrowserRestoreFailed:    true,
		JavDBBrowserClearProfile:     func() error { return errors.New("profile is in use") },
	})

	cleared := localJavDBRequest(h, http.MethodDelete, "/api/v1/integrations/javdb", "")
	if cleared.Code != http.StatusInternalServerError {
		t.Fatalf("profile clear error status=%d body=%s", cleared.Code, cleared.Body.String())
	}
	status := localJavDBRequest(h, http.MethodGet, "/api/v1/integrations/javdb", "")
	if !strings.Contains(status.Body.String(), `"credential_stored":false`) || strings.Contains(status.Body.String(), `"credential_restore_failed":true`) {
		t.Fatalf("session flags stayed stale after profile-only cleanup failure: %s", status.Body.String())
	}
	browserStatus := localJavDBRequest(h, http.MethodGet, "/api/v1/integrations/javdb/browser", "")
	if strings.Contains(browserStatus.Body.String(), `"state":"error"`) {
		t.Fatalf("browser restore error stayed stale after clear: %s", browserStatus.Body.String())
	}
}

func TestJavDBBrowserStartCanRecoverAfterNavigationFailure(t *testing.T) {
	manager, err := javdb.NewSessionManager(nil, time.Second)
	if err != nil {
		t.Fatal("could not create JavDB manager")
	}
	t.Cleanup(manager.Close)
	first := &fakeInteractiveBrowser{navErr: io.ErrUnexpectedEOF}
	second := &fakeInteractiveBrowser{}
	var factories atomic.Int32
	h := testServer(t, Options{
		JavDB: manager,
		JavDBBrowserFactory: func(context.Context) (javdb.InteractiveBrowserSession, error) {
			if factories.Add(1) == 1 {
				return first, nil
			}
			return second, nil
		},
	})

	failed := localJavDBRequest(h, http.MethodPost, "/api/v1/integrations/javdb/browser/start", "")
	if failed.Code != http.StatusServiceUnavailable || !first.closed.Load() {
		t.Fatalf("failed navigation did not discard the broken browser: %d %s closed=%t", failed.Code, failed.Body.String(), first.closed.Load())
	}
	recovered := localJavDBRequest(h, http.MethodPost, "/api/v1/integrations/javdb/browser/start", "")
	if recovered.Code != http.StatusOK || !strings.Contains(recovered.Body.String(), `"state":"login_pending"`) || factories.Load() != 2 || second.navigated.Load() != 1 {
		t.Fatalf("start could not recover with a fresh browser: %d %s factories=%d navigations=%d", recovered.Code, recovered.Body.String(), factories.Load(), second.navigated.Load())
	}
	cancelled := localJavDBRequest(h, http.MethodPost, "/api/v1/integrations/javdb/browser/cancel", "")
	if cancelled.Code != http.StatusOK || !second.closed.Load() {
		t.Fatalf("failed to release recovered candidate: %d %s", cancelled.Code, cancelled.Body.String())
	}
}

func TestJavDBBrowserPreferenceFailureDoesNotTakeOverSession(t *testing.T) {
	manager, err := javdb.NewSessionManager(nil, time.Second)
	if err != nil {
		t.Fatal("could not create JavDB manager")
	}
	t.Cleanup(manager.Close)
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal("could not open test database")
	}
	browser := &fakeInteractiveBrowser{}
	h := New(st, Options{
		AdminToken: "test-secret",
		JavDB:      manager,
		JavDBBrowserFactory: func(context.Context) (javdb.InteractiveBrowserSession, error) {
			return browser, nil
		},
	})
	started := localJavDBRequestWithToken(h, http.MethodPost, "/api/v1/integrations/javdb/browser/start", "", "test-secret")
	if started.Code != http.StatusOK {
		t.Fatalf("browser start status=%d body=%s", started.Code, started.Body.String())
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	completed := localJavDBRequestWithToken(h, http.MethodPost, "/api/v1/integrations/javdb/browser/complete", "", "test-secret")
	if completed.Code != http.StatusInternalServerError || browser.closed.Load() || manager.Status().Configured || browser.requests.Load() != 1 {
		t.Fatalf("failed mode persistence must leave the candidate available and current session unchanged: status=%d closed=%t session=%#v requests=%d body=%s", completed.Code, browser.closed.Load(), manager.Status(), browser.requests.Load(), completed.Body.String())
	}
	_ = browser.Close()
}

func TestJavDBBrowserControlsRequireSecureTransportAndRedactFailure(t *testing.T) {
	t.Setenv("AVDA_ALLOW_HTTP_BROWSER_CONTROL", "false")
	t.Setenv("AVDA_TRUSTED_PROXY_CIDRS", "")
	manager, err := javdb.NewSessionManager(nil, time.Second)
	if err != nil {
		t.Fatal("could not create JavDB manager")
	}
	t.Cleanup(manager.Close)
	var factories atomic.Int32
	h := testServer(t, Options{
		JavDB: manager,
		JavDBBrowserFactory: func(context.Context) (javdb.InteractiveBrowserSession, error) {
			factories.Add(1)
			return nil, io.ErrUnexpectedEOF
		},
	})
	remote := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/javdb/browser/start", strings.NewReader(""))
	remote.RemoteAddr = "192.0.2.3:43100"
	remote.Host = "media.example.com"
	blocked := httptest.NewRecorder()
	h.ServeHTTP(blocked, remote)
	if blocked.Code != http.StatusUpgradeRequired || factories.Load() != 0 {
		t.Fatalf("insecure remote browser start status=%d calls=%d", blocked.Code, factories.Load())
	}

	failed := localJavDBRequest(h, http.MethodPost, "/api/v1/integrations/javdb/browser/start", "")
	if failed.Code != http.StatusServiceUnavailable || strings.Contains(failed.Body.String(), "unexpected EOF") {
		t.Fatalf("browser startup failure was not redacted: %d %s", failed.Code, failed.Body.String())
	}
}

func TestJavDBBrowserControlCanUseExplicitTrustedHTTPProxy(t *testing.T) {
	t.Setenv("AVDA_ALLOW_HTTP_BROWSER_CONTROL", "true")
	t.Setenv("AVDA_TRUSTED_PROXY_CIDRS", "172.29.10.0/29")
	manager, err := javdb.NewSessionManager(nil, time.Second)
	if err != nil {
		t.Fatal("could not create JavDB manager")
	}
	t.Cleanup(manager.Close)
	browser := &fakeInteractiveBrowser{}
	h := testServer(t, Options{
		JavDB: manager,
		JavDBBrowserFactory: func(context.Context) (javdb.InteractiveBrowserSession, error) {
			return browser, nil
		},
	})

	spoofed := httptest.NewRequest(http.MethodPost, "http://192.168.1.100/api/v1/integrations/javdb/browser/start", strings.NewReader(""))
	spoofed.RemoteAddr = "192.0.2.3:43100"
	spoofed.Header.Set("X-Forwarded-Proto", "https")
	spoofedResponse := httptest.NewRecorder()
	h.ServeHTTP(spoofedResponse, spoofed)
	if spoofedResponse.Code != http.StatusUpgradeRequired {
		t.Fatalf("untrusted client spoofed secure proxy headers: %d %s", spoofedResponse.Code, spoofedResponse.Body.String())
	}

	status := trustedProxyJavDBRequest(h, http.MethodGet, "/api/v1/integrations/javdb", "")
	if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), `"secure_transport":false`) || !strings.Contains(status.Body.String(), `"browser_control_allowed":true`) {
		t.Fatalf("LAN transport status=%d body=%s", status.Code, status.Body.String())
	}
	started := trustedProxyJavDBRequest(h, http.MethodPost, "/api/v1/integrations/javdb/browser/start", "")
	if started.Code != http.StatusOK || !strings.Contains(started.Body.String(), `"running":true`) {
		t.Fatalf("trusted LAN browser start status=%d body=%s", started.Code, started.Body.String())
	}
	screenshot := trustedProxyJavDBRequest(h, http.MethodGet, "/api/v1/integrations/javdb/browser/screenshot", "")
	if screenshot.Code != http.StatusOK || browser.screens.Load() != 1 {
		t.Fatalf("trusted LAN screenshot status=%d body=%s", screenshot.Code, screenshot.Body.String())
	}
	input := trustedProxyJavDBRequest(h, http.MethodPost, "/api/v1/integrations/javdb/browser/input", `{"type":"text","text":"test"}`)
	if input.Code != http.StatusNoContent || browser.inputs.Load() != 1 {
		t.Fatalf("trusted LAN browser input status=%d body=%s", input.Code, input.Body.String())
	}

	// Browser control over HTTP does not permit importing a JavDB Cookie.
	cookie := trustedProxyJavDBRequest(h, http.MethodPost, "/api/v1/integrations/javdb/cookie", `{"cookie":"session=secret"}`)
	if cookie.Code != http.StatusUpgradeRequired {
		t.Fatalf("trusted LAN HTTP must not allow Cookie import: %d %s", cookie.Code, cookie.Body.String())
	}
	lists := trustedProxyJavDBRequest(h, http.MethodPost, "/api/v1/integrations/javdb/video-lists", `{"video_url":"https://javdb.com/v/abc"}`)
	if lists.Code != http.StatusOK || !strings.Contains(lists.Body.String(), `"not_configured"`) {
		t.Fatalf("plain HTTP private list read status=%d body=%s", lists.Code, lists.Body.String())
	}
}

func TestJavDBBrowserControlCanUseExplicitDirectLANHTTP(t *testing.T) {
	t.Setenv("AVDA_ALLOW_HTTP_BROWSER_CONTROL", "true")
	t.Setenv("AVDA_TRUSTED_PROXY_CIDRS", "")
	t.Setenv("AVDA_HTTP_BROWSER_CONTROL_CIDRS", "192.168.1.0/24")
	manager, err := javdb.NewSessionManager(nil, time.Second)
	if err != nil {
		t.Fatal("could not create JavDB manager")
	}
	t.Cleanup(manager.Close)
	browser := &fakeInteractiveBrowser{}
	h := testServer(t, Options{
		JavDB: manager,
		JavDBBrowserFactory: func(context.Context) (javdb.InteractiveBrowserSession, error) {
			return browser, nil
		},
	})

	status := directLANJavDBRequest(h, http.MethodGet, "/api/v1/integrations/javdb", "", "192.168.1.22:43100")
	if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), `"secure_transport":false`) || !strings.Contains(status.Body.String(), `"browser_control_allowed":true`) {
		t.Fatalf("direct LAN transport status=%d body=%s", status.Code, status.Body.String())
	}
	started := directLANJavDBRequest(h, http.MethodPost, "/api/v1/integrations/javdb/browser/start", "", "192.168.1.22:43100")
	if started.Code != http.StatusOK || !strings.Contains(started.Body.String(), `"running":true`) {
		t.Fatalf("direct LAN browser start status=%d body=%s", started.Code, started.Body.String())
	}
	remote := directLANJavDBRequest(h, http.MethodPost, "/api/v1/integrations/javdb/browser/start", "", "192.0.2.3:43100")
	if remote.Code != http.StatusUpgradeRequired {
		t.Fatalf("non-LAN HTTP browser start status=%d body=%s", remote.Code, remote.Body.String())
	}
	cookie := directLANJavDBRequest(h, http.MethodPost, "/api/v1/integrations/javdb/cookie", `{"cookie":"session=secret"}`, "192.168.1.22:43100")
	if cookie.Code != http.StatusUpgradeRequired {
		t.Fatalf("direct LAN HTTP must not allow Cookie import: %d %s", cookie.Code, cookie.Body.String())
	}
}

func directLANJavDBRequest(h http.Handler, method, path, body, remoteAddr string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, "http://192.168.1.100"+path, strings.NewReader(body))
	request.RemoteAddr = remoteAddr
	request.Host = "192.168.1.100"
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	return response
}

func trustedProxyJavDBRequest(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, "http://192.168.1.100"+path, strings.NewReader(body))
	request.RemoteAddr = "172.29.10.2:43100"
	request.Host = "192.168.1.100"
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	return response
}

func localJavDBRequest(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	return localJavDBRequestWithToken(h, method, path, body, "")
}

func localJavDBRequestWithToken(h http.Handler, method, path, body, token string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.RemoteAddr = "127.0.0.1:43100"
	request.Host = "127.0.0.1:8787"
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	return response
}
