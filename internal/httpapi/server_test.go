package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"avda/internal/domain"
	"avda/internal/files"
	"avda/internal/integrations/jellyfin"
	"avda/internal/store"
)

func testServer(t *testing.T, opts Options) http.Handler {
	t.Helper()
	st, e := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { st.Close() })
	return New(st, opts)
}
func req(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	h.ServeHTTP(w, r)
	return w
}

func TestRetiredFixedTaskRoutesAreNotCompatible(t *testing.T) {
	h := testServer(t, Options{})
	for _, path := range []string{"/api/v1/tasks", "/api/v1/overview"} {
		response := req(h, http.MethodGet, path, "")
		if response.Code != http.StatusNotFound {
			t.Errorf("retired route %s returned %d; body=%s", path, response.Code, response.Body.String())
		}
	}
}

func TestDirectoryConfigPersistsValidatedAbsoluteRoots(t *testing.T) {
	importRoot, libraryRoot := t.TempDir(), t.TempDir()
	h := testServer(t, Options{FileConfig: files.Config{ImportRoot: "/env/import", LibraryRoot: "/env/library"}})
	w := req(h, "GET", "/api/v1/directories", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"import_root":"/env/import"`) {
		t.Fatalf("GET directories: %d %s", w.Code, w.Body.String())
	}
	body, _ := json.Marshal(map[string]string{"import_root": importRoot, "library_root": libraryRoot})
	w = req(h, "PUT", "/api/v1/directories", string(body))
	if w.Code != 200 || strings.Contains(w.Body.String(), `"restart_required"`) {
		t.Fatalf("PUT directories: %d %s", w.Code, w.Body.String())
	}
	w = req(h, "GET", "/api/v1/directories", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), importRoot) || !strings.Contains(w.Body.String(), `"configured":true`) {
		t.Fatalf("persisted directories: %d %s", w.Code, w.Body.String())
	}
	for _, bad := range []map[string]string{
		{"import_root": "relative/path", "library_root": libraryRoot},
		{"import_root": filepath.Join(importRoot, "missing"), "library_root": libraryRoot},
		{"import_root": importRoot, "library_root": importRoot},
	} {
		badBody, _ := json.Marshal(bad)
		if w = req(h, "PUT", "/api/v1/directories", string(badBody)); w.Code != 400 {
			t.Fatalf("expected invalid roots to be rejected, got %d: %s", w.Code, w.Body.String())
		}
	}
}

func TestRuntimeFileConfigPrefersPersistedDirectoryConfig(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	oldImport, newImport, newLibrary := "/env/import", "/saved/import", "/saved/library"
	st.SetActiveDirectoryConfig(domain.DirectoryConfig{
		ImportRoot: oldImport, ImportRoots: []string{oldImport}, LibraryRoot: "/env/library", Configured: true,
	})
	if err = st.SaveDirectoryConfig(domain.DirectoryConfig{
		ImportRoot: newImport, ImportRoots: []string{newImport}, LibraryRoot: newLibrary, Configured: true,
	}); err != nil {
		t.Fatal(err)
	}
	s := &server{store: st, opts: Options{FileConfig: files.Config{ImportRoot: oldImport, LibraryRoot: "/env/library"}}}
	if got := s.currentDirectoryConfig(); got.ImportRoot != newImport || got.LibraryRoot != newLibrary {
		t.Fatalf("currentDirectoryConfig() = %+v, want persisted directories", got)
	}
	if got := s.currentFileConfig(); got.ImportRoot != newImport || len(got.ImportRoots) != 1 || got.ImportRoots[0] != newImport || got.LibraryRoot != newLibrary {
		t.Fatalf("currentFileConfig() = %+v, want persisted directories", got)
	}
}
func TestValidationAuthenticationAndExtensionRoute(t *testing.T) {
	extension := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { write(w, 200, map[string]bool{"real_preview": true}) })
	h := testServer(t, Options{AdminToken: "test-secret", Metadata: extension})
	if w := req(h, "GET", "/api/v1/metadata/preview", ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	r := httptest.NewRequest("GET", "/api/v1/metadata/preview", nil)
	r.Header.Set("Authorization", "Bearer test-secret")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "real_preview") {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestReleaseWatchSubscriptionAndListRoutes(t *testing.T) {
	h := testServer(t, Options{})
	body := `{"name":"SNOS 新作","target_type":"number_prefix","target_value":"SNOS","enabled":true,"interval_minutes":360,"include_existing":false,"sources":[{"id":"src-1","kind":"rsshub","provider":"javdb","feed_url":"http://rsshub.local/javdb/snos","page_url":"https://javdb.com/series/snos","enabled":true}],"javdb_add_mode":"off"}`
	w := req(h, "POST", "/api/v1/release/subscriptions", body)
	if w.Code != http.StatusOK {
		t.Fatalf("create subscription: %d %s", w.Code, w.Body.String())
	}
	var created struct {
		Subscription domain.ReleaseSubscription `json:"subscription"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || created.Subscription.ID == "" {
		t.Fatalf("decode subscription: %#v err=%v", created, err)
	}
	w = req(h, "GET", "/api/v1/release/subscriptions", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "SNOS 新作") {
		t.Fatalf("list subscriptions: %d %s", w.Code, w.Body.String())
	}
	bad := strings.Replace(body, "https://javdb.com/series/snos", "https://example.com/series/snos", 1)
	if w = req(h, "POST", "/api/v1/release/subscriptions", bad); w.Code != http.StatusBadRequest {
		t.Fatalf("expected invalid provider source to be rejected, got %d: %s", w.Code, w.Body.String())
	}
	w = req(h, "GET", "/api/v1/release/lists", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "稍后看看") {
		t.Fatalf("default release list: %d %s", w.Code, w.Body.String())
	}
	w = req(h, "POST", "/api/v1/release/lists", `{"name":"周末再看"}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "周末再看") {
		t.Fatalf("create release list: %d %s", w.Code, w.Body.String())
	}
}

func TestIntegrationCheckReadsOneRecordButReturnsOnlyConnectionState(t *testing.T) {
	var methods []string
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method+" "+r.URL.Path)
		if r.Method != http.MethodGet {
			t.Errorf("unexpected integration check method: %s %s", r.Method, r.URL.Path)
		}
		if r.URL.Path == "/System/Info/Public" {
			_, _ = w.Write([]byte(`{"Id":"server-1"}`))
			return
		}
		if r.URL.Path != "/Items/Latest" {
			t.Errorf("unexpected integration check request: %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"Id":"fixture-item","Name":"private media title","Type":"Movie"}]`))
	}))
	defer external.Close()
	client, err := jellyfin.New(jellyfin.Config{URL: external.URL, APIKey: "test-secret", UserID: "fixture-user"})
	if err != nil {
		t.Fatal(err)
	}
	h := testServer(t, Options{Jellyfin: client})
	w := req(h, http.MethodPost, "/api/v1/integrations/check", "")
	if w.Code != http.StatusOK {
		t.Fatalf("integration check failed: %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"jellyfin":{"status":"connected"}`) || !strings.Contains(w.Body.String(), `"notion":{"status":"not_configured"}`) {
		t.Fatalf("unexpected integration status: %s", w.Body.String())
	}
	if strings.Contains(w.Body.String(), "private media title") || strings.Contains(w.Body.String(), "test-secret") || strings.Contains(w.Body.String(), "fixture-user") {
		t.Fatalf("connection check leaked record/configuration data: %s", w.Body.String())
	}
	if len(methods) != 2 || methods[0] != "GET /Items/Latest" || methods[1] != "GET /System/Info/Public" {
		t.Fatalf("connection check performed unexpected requests: %v", methods)
	}
}

func TestIntegrationCheckReportsUnconfiguredWithoutExternalRequests(t *testing.T) {
	h := testServer(t, Options{})
	w := req(h, http.MethodPost, "/api/v1/integrations/check", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"status":"not_configured"`) {
		t.Fatalf("unexpected unconfigured status: %d %s", w.Code, w.Body.String())
	}
}

func TestIntegrationCheckDoesNotExposeUpstreamErrorBody(t *testing.T) {
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"private upstream response and secret-token"}`))
	}))
	defer external.Close()
	client, err := jellyfin.New(jellyfin.Config{URL: external.URL, APIKey: "test-secret", UserID: "fixture-user"})
	if err != nil {
		t.Fatal(err)
	}
	h := testServer(t, Options{Jellyfin: client})
	w := req(h, http.MethodPost, "/api/v1/integrations/check", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"status":"error"`) {
		t.Fatalf("unexpected failed check response: %d %s", w.Code, w.Body.String())
	}
	for _, private := range []string{"private upstream response", "secret-token", "test-secret", "fixture-user"} {
		if strings.Contains(w.Body.String(), private) {
			t.Fatalf("integration check leaked %q: %s", private, w.Body.String())
		}
	}
}
