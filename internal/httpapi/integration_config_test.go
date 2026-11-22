package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"avda/internal/integrationconfig"
	"avda/internal/integrations/javlibrary"
	"avda/internal/integrations/jellyfin"
	"avda/internal/integrations/notion"
	"avda/internal/metadatapi"
	"avda/internal/store"
)

func TestIntegrationConfigIsEncryptedAndNeverReturned(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	key := bytes.Repeat([]byte{0x31}, 32)
	notionManager, _ := notion.NewManager(notion.Config{})
	defer notionManager.Close()
	jellyfinManager, _ := jellyfin.NewManager(jellyfin.Config{})
	defer jellyfinManager.Close()
	javlibraryManager, _ := javlibrary.NewManager("")
	defer javlibraryManager.Close()
	metadataRuntime, err := metadatapi.NewRuntime(integrationconfig.Config{})
	if err != nil {
		t.Fatal(err)
	}
	h := New(st, Options{JavDBEncryptionKey: key, IntegrationConfigPersistenceAvailable: true, Notion: notionManager, Jellyfin: jellyfinManager, JavLibrary: javlibraryManager, MetadataRuntime: metadataRuntime})
	body := `{"can_save":true,"notion":{"token_set":true,"token":"secret-notion","data_source_id":"91e4b31c-6598-4c1e-8de5-fd6b2cedb831","api_version":"2026-03-11"},"jellyfin":{"url":"http://127.0.0.1:8096","api_key_set":false,"api_key":"secret-jellyfin","user_id":"user"},"metatube":{"url":"http://127.0.0.1:8080","token_set":false,"token":"secret-metatube"}}`
	put := httptest.NewRequest(http.MethodPut, "/api/v1/integrations/config", strings.NewReader(body))
	put.Header.Set("Content-Type", "application/json")
	putRecorder := httptest.NewRecorder()
	h.ServeHTTP(putRecorder, put)
	if putRecorder.Code != http.StatusOK || !strings.Contains(putRecorder.Body.String(), `"applied_immediately":true`) || strings.Contains(putRecorder.Body.String(), `"restart_required"`) {
		t.Fatalf("PUT status=%d body=%s", putRecorder.Code, putRecorder.Body.String())
	}
	if _, err := st.Settings(); err != nil {
		t.Fatalf("settings could not be read after saving service config: %v", err)
	}
	blob, err := st.LoadIntegrationCredential("integration_settings")
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"secret-notion", "secret-jellyfin", "secret-metatube"} {
		if bytes.Contains(blob, []byte(secret)) {
			t.Fatalf("secret %q was stored in plaintext", secret)
		}
	}
	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/v1/integrations/config", nil))
	if get.Code != http.StatusOK {
		t.Fatalf("GET status=%d body=%s", get.Code, get.Body.String())
	}
	if strings.Contains(get.Body.String(), "secret-") {
		t.Fatalf("GET returned a secret: %s", get.Body.String())
	}
	if strings.Contains(get.Body.String(), `"upstream"`) {
		t.Fatalf("GET returned a global MetaTube upstream setting: %s", get.Body.String())
	}
	var view integrationConfigView
	if err := json.NewDecoder(strings.NewReader(get.Body.String())).Decode(&view); err != nil {
		t.Fatal(err)
	}
	if !view.Notion.TokenSet || !view.Jellyfin.APIKeySet || !view.MetaTube.TokenSet {
		t.Fatalf("saved-secret indicators were not set: %+v", view)
	}
}

func TestJavLibraryCookieUpdateAppliesWithoutRestart(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	key := bytes.Repeat([]byte{0x41}, 32)
	manager, err := javlibrary.NewManager("")
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	h := New(st, Options{JavDBEncryptionKey: key, IntegrationConfigPersistenceAvailable: true, JavLibrary: manager})
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPut, "/api/v1/integrations/config", strings.NewReader(`{"javlibrary":{"cookie":"userid=u; session=s"}}`))
	h.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	var result struct {
		Applied bool `json:"javlibrary_applied_immediately"`
		Config  struct {
			JavLibrary struct {
				CookieSet bool `json:"cookie_set"`
			} `json:"javlibrary"`
		} `json:"config"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !result.Applied || !result.Config.JavLibrary.CookieSet || !manager.Configured() {
		t.Fatalf("JavLibrary cookie did not hot reload: %+v configured=%t", result, manager.Configured())
	}
}

func TestIntegrationConfigHotReloadsAllConfiguredServices(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	notionManager, err := notion.NewManager(notion.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer notionManager.Close()
	jellyfinManager, err := jellyfin.NewManager(jellyfin.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer jellyfinManager.Close()
	javlibraryManager, err := javlibrary.NewManager("")
	if err != nil {
		t.Fatal(err)
	}
	defer javlibraryManager.Close()
	var initial integrationconfig.Config
	metadataRuntime, err := metadatapi.NewRuntime(initial)
	if err != nil {
		t.Fatal(err)
	}
	key := bytes.Repeat([]byte{0x4A}, 32)
	h := New(st, Options{JavDBEncryptionKey: key, IntegrationConfigPersistenceAvailable: true, Notion: notionManager, Jellyfin: jellyfinManager, JavLibrary: javlibraryManager, MetadataRuntime: metadataRuntime})
	body := `{"notion":{"token":"secret-notion","data_source_id":"91e4b31c-6598-4c1e-8de5-fd6b2cedb831","api_version":"2026-03-11"},"jellyfin":{"url":"http://127.0.0.1:8096","api_key":"jf-key","user_id":"jf-user"},"metatube":{"url":"http://127.0.0.1:8080"},"javlibrary":{"cookie":"userid=u; session=s"}}`
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPut, "/api/v1/integrations/config", strings.NewReader(body))
	h.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	var response struct {
		Applied bool `json:"applied_immediately"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if !response.Applied {
		t.Fatalf("config did not hot reload: %+v", response)
	}
	if !notionManager.Configured() || !jellyfinManager.Configured() || !javlibraryManager.Configured() {
		t.Fatalf("service managers not reconfigured: notion=%t jellyfin=%t javlibrary=%t", notionManager.Configured(), jellyfinManager.Configured(), javlibraryManager.Configured())
	}
	adapterRecorder := httptest.NewRecorder()
	metadataRuntime.Handler().ServeHTTP(adapterRecorder, httptest.NewRequest(http.MethodGet, "/api/v1/metadata/adapters", nil))
	if adapterRecorder.Code != http.StatusOK || !strings.Contains(adapterRecorder.Body.String(), `"configured":true`) {
		t.Fatalf("metadata adapter configuration was not switched: %s", adapterRecorder.Body.String())
	}
}

func TestIntegrationUpstreamsAreDiscoveredFromConfiguredServices(t *testing.T) {
	metatube := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/providers" {
			t.Errorf("MetaTube path=%s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"data":{"movie_providers":{"JAV321":"","DMM":""}}}`))
	}))
	defer metatube.Close()
	var config integrationconfig.Config
	config.MetaTube.URL = metatube.URL
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, Options{IntegrationConfig: config})
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/integrations/upstreams", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	var got map[string]upstreamInventory
	if err := json.Unmarshal(recorder.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got["metatube"].Items, ",") != "DMM,JAV321" || strings.Join(got["r18dev"].Items, ",") != "r18.dev" {
		t.Fatalf("unexpected upstream inventory: %+v", got)
	}
}
