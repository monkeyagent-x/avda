package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"avda/internal/integrations/javdb"
	"avda/internal/store"
)

func TestJavDBAppTokenEndpointsAndClear(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/avda.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Mock JavDB App API server.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v2/devices":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": 1, "data": map[string]any{"device_id": "dev-1", "device_secret": "sec-1"}})
		case "/api/v1/users":
			if got := r.Header.Get("Authorization"); got != "Bearer app-jwt-1" {
				_ = json.NewEncoder(w).Encode(map[string]any{"success": 0, "action": "Unauthorized", "message": "bad token"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": 1, "data": map[string]any{"id": 1, "username": "tester"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	manager, err := javdb.NewSessionManager(0)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	manager.SetRequestInterval(time.Millisecond)

	h := New(st, Options{
		JavDB:                     manager,
		JavDBEncryptionKey:        make([]byte, 32),
		JavDBPersistenceAvailable: true,
	})

	// 1. Save App Token via /api/v1/integrations/javdb/app/login.
	body, _ := json.Marshal(map[string]string{"token": "app-jwt-1", "host": upstream.URL})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/javdb/app/login", bytes.NewReader(body))
	req.Host = "127.0.0.1"
	req.RemoteAddr = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("app login status = %d body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"mode":"app_token"`) || !strings.Contains(rec.Body.String(), `"status":"authenticated"`) {
		t.Fatalf("unexpected login response: %s", rec.Body.String())
	}

	// 2. Verify encrypted token is stored in SQLite under javdb_app_token.
	if _, loadErr := st.LoadIntegrationCredential("javdb_app_token"); loadErr != nil {
		t.Fatalf("expected javdb_app_token stored: %v", loadErr)
	}

	// 3. Clear removes both session and stored app token.
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/integrations/javdb", nil)
	delReq.Host = "127.0.0.1"
	delReq.RemoteAddr = "127.0.0.1:12345"
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("clear status = %d body = %s", delRec.Code, delRec.Body.String())
	}
	if _, loadErr := st.LoadIntegrationCredential("javdb_app_token"); loadErr == nil {
		t.Fatal("expected javdb_app_token deleted after clear")
	}

	// 4. Failed App login must NOT return HTTP 401 (which triggers AVDA Web UI logout).
	badBody, _ := json.Marshal(map[string]string{
		"username":       "tester",
		"password":       "wrong-pass",
		"captcha_key":    "cap-1",
		"captcha_answer": "wrong",
		"host":           upstream.URL,
	})
	badReq := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/javdb/app/login", bytes.NewReader(badBody))
	badReq.Host = "127.0.0.1"
	badReq.RemoteAddr = "127.0.0.1:12345"
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code == http.StatusUnauthorized {
		t.Fatalf("failed JavDB app login must not return 401 (body=%s)", badRec.Body.String())
	}
	if badRec.Code != http.StatusBadRequest && badRec.Code != http.StatusBadGateway {
		t.Fatalf("unexpected failed JavDB app login status=%d body=%s", badRec.Code, badRec.Body.String())
	}
}
