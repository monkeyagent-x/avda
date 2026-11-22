package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"path/filepath"
	"strings"
	"testing"

	"avda/internal/integrationconfig"
	"avda/internal/integrations/javlibrary"
	"avda/internal/integrations/jellyfin"
	"avda/internal/integrations/notion"
	"avda/internal/integrations/mediaserver"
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

type fakeFleetAdapter struct {
	*jellyfin.Manager
	configured []mediaserver.InstanceConfig
	failConfig bool
}

func (f *fakeFleetAdapter) ConfigureInstances(instances []mediaserver.InstanceConfig) error {
	if f.failConfig {
		return errors.New("fleet configure error")
	}
	f.configured = slices.Clone(instances)
	return nil
}

func (f *fakeFleetAdapter) Providers() []string {
	return []string{"jellyfin", "emby"}
}

func TestMediaServersViewAndUpsertAPI(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	key := bytes.Repeat([]byte{0x77}, 32)
	jfMgr, err := jellyfin.NewManager(jellyfin.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer jfMgr.Close()
	fleet := &fakeFleetAdapter{Manager: jfMgr}

	h := New(st, Options{
		JavDBEncryptionKey:                    key,
		IntegrationConfigPersistenceAvailable: true,
		MediaServer:                           fleet,
	})

	// 1. Initial GET returns empty list and available providers
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/api/v1/integrations/config", nil))
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET status=%d: %s", getRec.Code, getRec.Body.String())
	}
	var view integrationConfigView
	if err := json.Unmarshal(getRec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.MediaServers) != 0 {
		t.Fatalf("expected 0 media servers initially, got %d", len(view.MediaServers))
	}
	if !slices.Equal(view.MediaServer.AvailableProviders, []string{"jellyfin", "emby"}) {
		t.Fatalf("unexpected available providers: %+v", view.MediaServer.AvailableProviders)
	}

	// 2. Add first instance with missing ID (server generates ms_...)
	addBody := `{"media_servers":[{"name":"Primary JF","enabled":true,"provider":"jellyfin","url":"http://127.0.0.1:8096","api_key":"secret-jf-key-1","user_id":"jf-u1"}]}`
	putRec := httptest.NewRecorder()
	h.ServeHTTP(putRec, httptest.NewRequest(http.MethodPut, "/api/v1/integrations/config", strings.NewReader(addBody)))
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT add status=%d: %s", putRec.Code, putRec.Body.String())
	}
	if strings.Contains(putRec.Body.String(), "secret-jf-key-1") {
		t.Fatalf("secret appeared in response: %s", putRec.Body.String())
	}

	var putResp struct {
		Config integrationConfigView `json:"config"`
	}
	if err := json.Unmarshal(putRec.Body.Bytes(), &putResp); err != nil {
		t.Fatal(err)
	}
	if len(putResp.Config.MediaServers) != 1 {
		t.Fatalf("expected 1 media server, got %d", len(putResp.Config.MediaServers))
	}
	inst1 := putResp.Config.MediaServers[0]
	if !strings.HasPrefix(inst1.ID, "ms_") || inst1.Name != "Primary JF" || !inst1.Enabled || !inst1.APIKeySet {
		t.Fatalf("unexpected inst1 in response: %+v", inst1)
	}
	if len(fleet.configured) != 1 || fleet.configured[0].Connection.APIKey != "secret-jf-key-1" {
		t.Fatalf("fleet not reloaded with secret: %+v", fleet.configured)
	}

	// 3. Add second instance (Emby) with path mapping and update first instance (disable, omit api_key to preserve secret)
	updateBody := `{"media_servers":[
		{"id":"` + inst1.ID + `","name":"Primary JF (Disabled)","enabled":false,"provider":"jellyfin","url":"http://127.0.0.1:8096","user_id":"jf-u1"},
		{"name":"Secondary Emby","enabled":true,"provider":"emby","url":"http://127.0.0.1:8097","api_key":"secret-emby-key-2","user_id":"emby-u2","path_mapping":{"media_server_prefix":"/mnt/remote","local_prefix":"/mnt/local"}}
	]}`
	putRec2 := httptest.NewRecorder()
	h.ServeHTTP(putRec2, httptest.NewRequest(http.MethodPut, "/api/v1/integrations/config", strings.NewReader(updateBody)))
	if putRec2.Code != http.StatusOK {
		t.Fatalf("PUT update status=%d: %s", putRec2.Code, putRec2.Body.String())
	}
	if strings.Contains(putRec2.Body.String(), "secret-emby-key-2") {
		t.Fatalf("secret appeared in response: %s", putRec2.Body.String())
	}

	if err := json.Unmarshal(putRec2.Body.Bytes(), &putResp); err != nil {
		t.Fatal(err)
	}
	if len(putResp.Config.MediaServers) != 2 {
		t.Fatalf("expected 2 media servers, got %d", len(putResp.Config.MediaServers))
	}
	got1 := putResp.Config.MediaServers[0]
	got2 := putResp.Config.MediaServers[1]
	if got1.ID != inst1.ID || got1.Enabled || !got1.APIKeySet || got1.Name != "Primary JF (Disabled)" {
		t.Fatalf("inst1 state not preserved correctly: %+v", got1)
	}
	if !strings.HasPrefix(got2.ID, "ms_") || !got2.Enabled || !got2.APIKeySet || got2.Provider != "emby" {
		t.Fatalf("inst2 not configured correctly: %+v", got2)
	}
	if got2.PathMapping.MediaServerPrefix != "/mnt/remote" || got2.PathMapping.LocalPrefix != "/mnt/local" {
		t.Fatalf("inst2 path mapping not preserved: %+v", got2.PathMapping)
	}

	// Verify credentials preserved in fleet hot-reload
	if len(fleet.configured) != 2 {
		t.Fatalf("fleet expected 2 instances, got %d", len(fleet.configured))
	}
	if fleet.configured[0].Connection.APIKey != "secret-jf-key-1" {
		t.Fatalf("inst1 secret was not preserved: %q", fleet.configured[0].Connection.APIKey)
	}
	if fleet.configured[1].Connection.APIKey != "secret-emby-key-2" {
		t.Fatalf("inst2 secret was not set: %q", fleet.configured[1].Connection.APIKey)
	}

	// 4. Update inst1 provider to emby without providing new key: credential must NOT copy across providers
	switchProviderBody := `{"media_servers":[{"id":"` + inst1.ID + `","name":"Switched to Emby","enabled":true,"provider":"emby","url":"http://127.0.0.1:8099"}]}`
	putRec3 := httptest.NewRecorder()
	h.ServeHTTP(putRec3, httptest.NewRequest(http.MethodPut, "/api/v1/integrations/config", strings.NewReader(switchProviderBody)))
	if putRec3.Code != http.StatusOK {
		t.Fatalf("PUT switch provider status=%d: %s", putRec3.Code, putRec3.Body.String())
	}
	if err := json.Unmarshal(putRec3.Body.Bytes(), &putResp); err != nil {
		t.Fatal(err)
	}
	switched := putResp.Config.MediaServers[0]
	if switched.APIKeySet {
		t.Fatalf("expected api_key_set=false after switching provider without key: %+v", switched)
	}
	if fleet.configured[0].Connection.APIKey != "" {
		t.Fatalf("credential copied across providers: %q", fleet.configured[0].Connection.APIKey)
	}
	// Ensure inst2 was preserved (upsert preserving omitted instances)
	if len(putResp.Config.MediaServers) != 2 || putResp.Config.MediaServers[1].ID != got2.ID {
		t.Fatalf("omitted instance was not preserved: %+v", putResp.Config.MediaServers)
	}

	// 5. Nonexistent ID must be rejected
	nonexistentBody := `{"media_servers":[{"id":"ms_nonexistent_12345","name":"Nonexistent","enabled":true,"provider":"jellyfin"}]}`
	nonexistentRec := httptest.NewRecorder()
	h.ServeHTTP(nonexistentRec, httptest.NewRequest(http.MethodPut, "/api/v1/integrations/config", strings.NewReader(nonexistentBody)))
	if nonexistentRec.Code != http.StatusBadRequest || !strings.Contains(nonexistentRec.Body.String(), "invalid_media_server_id") {
		t.Fatalf("expected 400 invalid_media_server_id, got %d: %s", nonexistentRec.Code, nonexistentRec.Body.String())
	}

	// 6. Empty name must be rejected
	emptyNameBody := `{"media_servers":[{"name":"  ","enabled":true,"provider":"jellyfin"}]}`
	emptyNameRec := httptest.NewRecorder()
	h.ServeHTTP(emptyNameRec, httptest.NewRequest(http.MethodPut, "/api/v1/integrations/config", strings.NewReader(emptyNameBody)))
	if emptyNameRec.Code != http.StatusBadRequest || !strings.Contains(emptyNameRec.Body.String(), "invalid_media_server_name") {
		t.Fatalf("expected 400 invalid_media_server_name, got %d: %s", emptyNameRec.Code, emptyNameRec.Body.String())
	}

	// 7. Empty media_servers array is a no-op
	emptyArrRec := httptest.NewRecorder()
	h.ServeHTTP(emptyArrRec, httptest.NewRequest(http.MethodPut, "/api/v1/integrations/config", strings.NewReader(`{"media_servers":[]}`)))
	if emptyArrRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for empty media_servers no-op, got %d: %s", emptyArrRec.Code, emptyArrRec.Body.String())
	}
	if err := json.Unmarshal(emptyArrRec.Body.Bytes(), &putResp); err != nil {
		t.Fatal(err)
	}
	if len(putResp.Config.MediaServers) != 2 {
		t.Fatalf("expected 2 media servers preserved after no-op, got %d", len(putResp.Config.MediaServers))
	}
}

func TestMediaServersHotReloadFailureRollback(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	key := bytes.Repeat([]byte{0x88}, 32)
	jfMgr, err := jellyfin.NewManager(jellyfin.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer jfMgr.Close()
	fleet := &fakeFleetAdapter{Manager: jfMgr}

	h := New(st, Options{
		JavDBEncryptionKey:                    key,
		IntegrationConfigPersistenceAvailable: true,
		MediaServer:                           fleet,
	})

	// Successfully add one instance
	body := `{"media_servers":[{"name":"Initial JF","enabled":true,"provider":"jellyfin","url":"http://127.0.0.1:8096","api_key":"initial-key"}]}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/integrations/config", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d: %s", rec.Code, rec.Body.String())
	}
	if len(fleet.configured) != 1 {
		t.Fatalf("expected 1 configured instance, got %d", len(fleet.configured))
	}

	// Now make fleet configuration fail
	fleet.failConfig = true
	failBody := `{"media_servers":[{"name":"New Failing JF","enabled":true,"provider":"jellyfin","url":"http://127.0.0.1:8099","api_key":"fail-key"}]}`
	failRec := httptest.NewRecorder()
	h.ServeHTTP(failRec, httptest.NewRequest(http.MethodPut, "/api/v1/integrations/config", strings.NewReader(failBody)))
	if failRec.Code != http.StatusServiceUnavailable || !strings.Contains(failRec.Body.String(), "integration_hot_reload_failed") {
		t.Fatalf("expected 503 integration_hot_reload_failed, got %d: %s", failRec.Code, failRec.Body.String())
	}

	// Ensure store still has previous configuration and not the failed one
	blob, err := st.LoadIntegrationCredential("integration_settings")
	if err != nil {
		t.Fatal(err)
	}
	saved, err := integrationconfig.Decrypt(blob, key)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.MediaServers) != 1 || saved.MediaServers[0].Name != "Initial JF" {
		t.Fatalf("expected saved configuration to remain unchanged, got: %+v", saved.MediaServers)
	}
}
