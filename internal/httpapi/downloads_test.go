package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func localSecureRequest(handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = "localhost:8787"
	r.RemoteAddr = "127.0.0.1:12345"
	handler.ServeHTTP(w, r)
	return w
}

func TestAria2SettingsEncryptTokenAndIsolateInstances(t *testing.T) {
	var receivedToken atomic.Bool
	working := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var calls []struct {
			ID     string `json:"id"`
			Params []any  `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&calls); err != nil {
			t.Errorf("decode RPC batch: %v", err)
			return
		}
		if len(calls) == 4 && len(calls[0].Params) > 0 && calls[0].Params[0] == "token:private-rpc-token" {
			receivedToken.Store(true)
		}
		_, _ = w.Write([]byte(`[
            {"jsonrpc":"2.0","id":"global","result":{"downloadSpeed":"2048","uploadSpeed":"0","numActive":"1","numWaiting":"0","numStopped":"0"}},
            {"jsonrpc":"2.0","id":"active","result":[{"gid":"abc123","status":"active","totalLength":"4000","completedLength":"2000","downloadSpeed":"2048","uploadSpeed":"0","files":[{"path":"/srv/private/path/film.mkv","length":"4000","completedLength":"2000","selected":"true"}]}]},
            {"jsonrpc":"2.0","id":"waiting","result":[]},
            {"jsonrpc":"2.0","id":"stopped","result":[]}
        ]`))
	}))
	defer working.Close()
	unauthorized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "internal response contains secret", http.StatusUnauthorized)
	}))
	defer unauthorized.Close()
	key := bytes.Repeat([]byte{0x62}, 32)
	h := testServer(t, Options{Aria2EncryptionKey: key})
	config := `{"instances":[` +
		`{"id":"home","name":"Local aria2","rpc_url":"` + working.URL + `","enabled":true,"secret":"private-rpc-token"},` +
		`{"id":"remote","name":"Remote aria2","rpc_url":"` + unauthorized.URL + `","enabled":true}` +
		`]}`
	w := localSecureRequest(h, http.MethodPut, "/api/v1/downloads/instances", config)
	if w.Code != http.StatusOK {
		t.Fatalf("save status = %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "private-rpc-token") {
		t.Fatalf("settings response leaked RPC token: %s", w.Body.String())
	}

	w = req(h, http.MethodGet, "/api/v1/downloads/instances", "")
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "private-rpc-token") {
		t.Fatalf("settings read status/body = %d: %s", w.Code, w.Body.String())
	}

	w = req(h, http.MethodGet, "/api/v1/downloads", "")
	if w.Code != http.StatusOK {
		t.Fatalf("snapshot status = %d: %s", w.Code, w.Body.String())
	}
	var result struct {
		Instances []struct {
			ID        string `json:"id"`
			Status    string `json:"status"`
			Downloads []struct {
				Name string `json:"name"`
			} `json:"downloads"`
		} `json:"instances"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]struct {
		Status    string
		Downloads []struct {
			Name string `json:"name"`
		} `json:"downloads"`
	})
	for _, instance := range result.Instances {
		byID[instance.ID] = struct {
			Status    string
			Downloads []struct {
				Name string `json:"name"`
			} `json:"downloads"`
		}{Status: instance.Status, Downloads: instance.Downloads}
	}
	if len(byID) != 2 || byID["home"].Status != "connected" || len(byID["home"].Downloads) != 1 || byID["home"].Downloads[0].Name != "film.mkv" || byID["remote"].Status != "authentication_required" {
		t.Fatalf("snapshot instances = %#v", result.Instances)
	}
	if !receivedToken.Load() {
		t.Fatal("aria2 RPC did not receive the stored token")
	}
	for _, private := range []string{"private-rpc-token", "/srv/private/path", "internal response contains secret"} {
		if strings.Contains(w.Body.String(), private) {
			t.Fatalf("snapshot leaked %q: %s", private, w.Body.String())
		}
	}
}

func TestAria2CredentialSaveRequiresSecureLocalTransportAndKey(t *testing.T) {
	h := testServer(t, Options{})
	payload := `{"instances":[{"id":"one","name":"one","rpc_url":"http://127.0.0.1:6800/jsonrpc","enabled":true,"secret":"private-token"}]}`
	if w := req(h, http.MethodPut, "/api/v1/downloads/instances", payload); w.Code != http.StatusUpgradeRequired {
		t.Fatalf("insecure transport returned %d: %s", w.Code, w.Body.String())
	}
	if w := localSecureRequest(h, http.MethodPut, "/api/v1/downloads/instances", payload); w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "private-token") {
		t.Fatalf("missing key returned %d: %s", w.Code, w.Body.String())
	}
}

func TestAria2InstanceValidationDoesNotPersistPartialConfiguration(t *testing.T) {
	h := testServer(t, Options{Aria2EncryptionKey: bytes.Repeat([]byte{7}, 32)})
	for _, body := range []string{
		`{}`,
		`{"instances":null}`,
		`{"instances":[{"id":"same","name":"one","rpc_url":"http://127.0.0.1:6800/jsonrpc","enabled":true},{"id":"same","name":"two","rpc_url":"http://127.0.0.1:6801/jsonrpc","enabled":true}]}`,
		`{"instances":[{"id":"one","name":"one","rpc_url":"http://example.com/jsonrpc?token=x","enabled":true}]}`,
		`{"instances":[{"id":"one","name":"one","rpc_url":"http://127.0.0.1:6800/jsonrpc","enabled":true,"secret":"bad\nsecret"}]}`,
	} {
		if w := localSecureRequest(h, http.MethodPut, "/api/v1/downloads/instances", body); w.Code != http.StatusBadRequest {
			t.Fatalf("invalid config returned %d: %s", w.Code, w.Body.String())
		}
	}
	w := req(h, http.MethodGet, "/api/v1/downloads/instances", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"instances":[]`) {
		t.Fatalf("invalid input persisted configuration: %d %s", w.Code, w.Body.String())
	}
}

func TestAria2TokenCanBePreservedOrExplicitlyCleared(t *testing.T) {
	h := testServer(t, Options{Aria2EncryptionKey: bytes.Repeat([]byte{3}, 32)})
	base := `{"instances":[{"id":"one","name":"one","rpc_url":"http://127.0.0.1:6800/jsonrpc","enabled":true`
	if w := localSecureRequest(h, http.MethodPut, "/api/v1/downloads/instances", base+`,"secret":"keep-me"}]}`); w.Code != http.StatusOK {
		t.Fatalf("initial save returned %d: %s", w.Code, w.Body.String())
	}
	if w := localSecureRequest(h, http.MethodPut, "/api/v1/downloads/instances", base+`}]}`); w.Code != http.StatusOK {
		t.Fatalf("save preserving token returned %d: %s", w.Code, w.Body.String())
	}
	w := req(h, http.MethodGet, "/api/v1/downloads/instances", "")
	if !strings.Contains(w.Body.String(), `"secret_configured":true`) || strings.Contains(w.Body.String(), "keep-me") {
		t.Fatalf("token was not safely preserved: %s", w.Body.String())
	}
	if w := localSecureRequest(h, http.MethodPut, "/api/v1/downloads/instances", base+`,"clear_secret":true}]}`); w.Code != http.StatusOK {
		t.Fatalf("clear token returned %d: %s", w.Code, w.Body.String())
	}
	w = req(h, http.MethodGet, "/api/v1/downloads/instances", "")
	if !strings.Contains(w.Body.String(), `"secret_configured":false`) {
		t.Fatalf("token was not cleared: %s", w.Body.String())
	}
}
