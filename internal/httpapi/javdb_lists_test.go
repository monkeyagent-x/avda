package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"avda/internal/integrations/javdb"
)

const javdbVideoListsURL = "/api/v1/integrations/javdb/video-lists"

func newAppSessionManagerForTest(t *testing.T, handler http.HandlerFunc) *javdb.SessionManager {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/devices" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"success": 1, "data": map[string]any{"device_id": "dev-1", "device_secret": "sec-1"}})
			return
		}
		handler(w, r)
	}))
	t.Cleanup(upstream.Close)

	manager, err := javdb.NewSessionManager(time.Second)
	if err != nil {
		t.Fatal("could not create JavDB session manager")
	}
	manager.SetRequestInterval(time.Millisecond)
	t.Cleanup(manager.Close)

	res, err := manager.ReplaceAppTokenPersisted(context.Background(), "secret-jwt-token", upstream.URL, make([]byte, 32), func([]byte) error { return nil })
	if err != nil || res.Status != javdb.StatusAuthenticated {
		t.Fatalf("test session was not authenticated: %+v err=%v", res, err)
	}
	return manager
}

func TestJavDBVideoListsUsesExactDetailURLAndReturnsRedactedLists(t *testing.T) {
	var listCalls atomic.Int32
	manager := newAppSessionManagerForTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/users":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": 1, "data": map[string]any{"id": 1, "username": "tester"}})
		case "/api/v1/lists/simple":
			if got := r.URL.Query().Get("movie_id"); got != "db123" {
				t.Errorf("unexpected movie_id: %q", got)
			}
			if got := r.Header.Get("Authorization"); got != "Bearer secret-jwt-token" {
				t.Errorf("expected App JWT on exact list request, got %q", got)
			}
			listCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": 1,
				"data": map[string]any{
					"lists": []map[string]any{
						{"id": "list1", "name": "预设清单", "has_movie": true},
						{"id": "list2", "name": "稍后看", "has_movie": false},
					},
				},
			})
		default:
			t.Errorf("unexpected list lookup target: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})

	h := testServer(t, Options{JavDB: manager})
	response := localJavDBPost(h, javdbVideoListsURL, `{"video_url":"https://javdb.com/v/db123"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("video list lookup status=%d body=%s", response.Code, response.Body.String())
	}
	var got javdbVideoListsResponse
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.VideoID != "db123" || got.VideoURL != "https://javdb.com/v/db123" || got.Status != string(javdb.StatusAuthenticated) {
		t.Fatalf("unexpected response identity/status: %#v", got)
	}
	if len(got.Lists) != 2 || got.Lists[0] != (javdb.SimpleList{ID: "list1", Name: "预设清单", Checked: true}) || got.Lists[1] != (javdb.SimpleList{ID: "list2", Name: "稍后看", Checked: false}) {
		t.Fatalf("unexpected list snapshot: %#v", got.Lists)
	}
	if listCalls.Load() != 1 {
		t.Fatalf("expected one exact list request, got %d", listCalls.Load())
	}
	if strings.Contains(response.Body.String(), "secret-jwt-token") {
		t.Fatal("response exposed credentials")
	}
}

func TestJavDBVideoListsRejectsMalformedURLWithoutRequest(t *testing.T) {
	var listCalls atomic.Int32
	manager := newAppSessionManagerForTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/users" {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": 1, "data": map[string]any{"id": 1, "username": "tester"}})
			return
		}
		listCalls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": 1, "data": map[string]any{"lists": []any{}}})
	})
	before := listCalls.Load()

	h := testServer(t, Options{JavDB: manager})
	badURL := "https://javdb.com/v/db123?redirect=private-value"
	response := localJavDBPost(h, javdbVideoListsURL, `{"video_url":"`+badURL+`"}`)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"invalid_javdb_video_url"`) {
		t.Fatalf("malformed URL should return sanitized 400: %d %s", response.Code, response.Body.String())
	}
	if listCalls.Load() != before {
		t.Fatal("malformed URL caused a JavDB list request")
	}
	if strings.Contains(response.Body.String(), "private-value") || strings.Contains(response.Body.String(), badURL) {
		t.Fatal("malformed URL was echoed in the error response")
	}
}

func TestJavDBVideoListsReturnsOnlyUnauthenticatedOrForbiddenClassification(t *testing.T) {
	for _, tc := range []struct {
		name       string
		statusCode int
		body       string
		want       javdb.CheckStatus
	}{
		{name: "unauthenticated", statusCode: http.StatusUnauthorized, body: `{"success":0,"message":"private upstream detail"}`, want: javdb.StatusUnauthenticated},
		{name: "forbidden", statusCode: http.StatusForbidden, body: `{"success":0,"message":"private upstream detail"}`, want: javdb.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager := newAppSessionManagerForTest(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/api/v1/users" {
					_ = json.NewEncoder(w).Encode(map[string]any{"success": 1, "data": map[string]any{"id": 1, "username": "tester"}})
					return
				}
				w.WriteHeader(tc.statusCode)
				_, _ = w.Write([]byte(tc.body))
			})

			h := testServer(t, Options{JavDB: manager})
			response := localJavDBPost(h, javdbVideoListsURL, `{"video_url":"https://javdb.com/v/db123"}`)
			if response.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			var got javdbVideoListsResponse
			if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.Status != string(tc.want) || got.Lists == nil || len(got.Lists) != 0 {
				t.Fatalf("unexpected classified response: %#v", got)
			}
			if strings.Contains(response.Body.String(), "private upstream detail") || strings.Contains(response.Body.String(), "secret-jwt-token") {
				t.Fatal("response exposed upstream details or credentials")
			}
		})
	}
}

func TestJavDBVideoListsRequiresSecureTransportAndManager(t *testing.T) {
	var listCalls atomic.Int32
	manager := newAppSessionManagerForTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/users" {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": 1, "data": map[string]any{"id": 1, "username": "tester"}})
			return
		}
		listCalls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": 1, "data": map[string]any{"lists": []any{}}})
	})

	h := testServer(t, Options{JavDB: manager})
	request := httptest.NewRequest(http.MethodPost, javdbVideoListsURL, strings.NewReader(`{"video_url":"https://javdb.com/v/db123"}`))
	request.RemoteAddr = "192.0.2.9:43100"
	request.Host = "media.example.com"
	blocked := httptest.NewRecorder()
	h.ServeHTTP(blocked, request)
	if blocked.Code != http.StatusOK || listCalls.Load() == 0 {
		t.Fatalf("plain HTTP list read status=%d calls=%d body=%s", blocked.Code, listCalls.Load(), blocked.Body.String())
	}
	if strings.Contains(blocked.Body.String(), "secret-jwt-token") {
		t.Fatal("list response leaked credentials")
	}

	noManager := testServer(t, Options{})
	missing := localJavDBPost(noManager, javdbVideoListsURL, `{"video_url":"https://javdb.com/v/db123"}`)
	if missing.Code != http.StatusServiceUnavailable || !strings.Contains(missing.Body.String(), `"javdb_unavailable"`) {
		t.Fatalf("missing manager should return 503: %d %s", missing.Code, missing.Body.String())
	}
}

func localJavDBPost(h http.Handler, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.RemoteAddr = "127.0.0.1:43100"
	request.Host = "127.0.0.1:8787"
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	return response
}
