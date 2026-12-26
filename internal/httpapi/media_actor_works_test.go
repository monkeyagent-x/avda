package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"avda/internal/domain"
	"avda/internal/integrations/javdb"
	"avda/internal/store"
)

func setupActorWorksTestServer(t *testing.T, searchHandler func(query string) []map[string]any, moviesHandler func(actorID string) []map[string]any, aliases []domain.ActorDirectoryAliasRule) (http.Handler, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var searchQueries []string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v2/devices":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": 1, "data": map[string]any{"device_id": "dev-1", "device_secret": "sec-1"}})
		case "/api/v1/users":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": 1, "data": map[string]any{"id": 1, "username": "tester"}})
		case "/api/v2/search":
			q := r.URL.Query().Get("q")
			mu.Lock()
			searchQueries = append(searchQueries, q)
			mu.Unlock()
			actors := searchHandler(q)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": 1, "data": map[string]any{"actors": actors}})
		case "/api/v1/movies/tags":
			if page := r.URL.Query().Get("page"); page != "" && page != "1" {
				_ = json.NewEncoder(w).Encode(map[string]any{"success": 1, "data": map[string]any{"movies": []map[string]any{}}})
				return
			}
			actorID := r.URL.Query().Get("filter_by")
			if actorID == "" {
				actorID = r.URL.Query().Get("actor_id")
			}
			movies := moviesHandler(actorID)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": 1, "data": map[string]any{"movies": movies}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "avda.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	if len(aliases) > 0 {
		settings, err := st.Settings()
		if err != nil {
			t.Fatal(err)
		}
		settings.Processing.ActorDirectoryAliases = aliases
		if err := st.SaveSettings(settings); err != nil {
			t.Fatal(err)
		}
	}

	manager, err := javdb.NewSessionManager(0)
	if err != nil {
		t.Fatal(err)
	}
	manager.SetRequestInterval(time.Millisecond)
	t.Cleanup(manager.Close)

	h := New(st, Options{
		JavDB:                     manager,
		JavDBEncryptionKey:        make([]byte, 32),
		JavDBPersistenceAvailable: true,
	})

	loginBody, _ := json.Marshal(map[string]string{"token": "app-jwt-1", "host": upstream.URL})
	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/javdb/app/login", bytes.NewReader(loginBody))
	loginReq.Host = "127.0.0.1"
	loginReq.RemoteAddr = "127.0.0.1:12345"
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("app login status = %d body = %s", loginRec.Code, loginRec.Body.String())
	}
	return h, &searchQueries
}

func TestMediaActorWorksUsesActorDirectoryAliasesAndCachesResult(t *testing.T) {
	aliases := []domain.ActorDirectoryAliasRule{
		{Canonical: "水卜さくら", Aliases: []string{"水卜櫻", "水卜樱"}},
	}
	h, queries := setupActorWorksTestServer(
		t,
		func(q string) []map[string]any {
			if q == "水卜櫻" {
				return []map[string]any{{"id": "act-sakura", "name": "水卜櫻"}}
			}
			return []map[string]any{}
		},
		func(filterBy string) []map[string]any {
			if strings.Contains(filterBy, "act-sakura") {
				return []map[string]any{{"id": "m1", "number": "MIDE-515", "title": "MIDE-515 Sample"}}
			}
			return nil
		},
		aliases,
	)

	// 1. Canonical directory name misses directly, falls back to 水卜櫻, stops before 水卜樱.
	w := req(h, http.MethodGet, "/api/v1/media/actor-works?name="+url.QueryEscape("水卜さくら"), "")
	if w.Code != http.StatusOK {
		t.Fatalf("canonical alias lookup status = %d body = %s", w.Code, w.Body.String())
	}
	var resp mediaActorWorksResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Status != "fresh" || resp.Resolution != "configured_alias" || resp.Actor != "水卜櫻" || resp.ActorID != "act-sakura" || len(resp.Items) != 1 || resp.Items[0].Number != "MIDE-515" {
		t.Fatalf("unexpected response = %+v", resp)
	}
	if len(*queries) != 2 || (*queries)[0] != "水卜さくら" || (*queries)[1] != "水卜櫻" {
		t.Fatalf("search queries = %v, want [水卜さくら 水卜櫻]", *queries)
	}

	// 2. Second request hits cache under requested name without extra upstream calls.
	w2 := req(h, http.MethodGet, "/api/v1/media/actor-works?name="+url.QueryEscape("水卜さくら"), "")
	if w2.Code != http.StatusOK {
		t.Fatalf("cached lookup status = %d body = %s", w2.Code, w2.Body.String())
	}
	var cached mediaActorWorksResponse
	if err := json.Unmarshal(w2.Body.Bytes(), &cached); err != nil {
		t.Fatal(err)
	}
	if cached.Status != "cached" || cached.Resolution != "configured_alias" || len(*queries) != 2 {
		t.Fatalf("cached = %+v, queries = %v", cached, *queries)
	}

	// 3. Another alias in the same group (水卜樱) also resolves to 水卜櫻.
	w3 := req(h, http.MethodGet, "/api/v1/media/actor-works?name="+url.QueryEscape("水卜樱"), "")
	if w3.Code != http.StatusOK {
		t.Fatalf("secondary alias lookup status = %d body = %s", w3.Code, w3.Body.String())
	}
}

func TestMediaActorWorksAliasRequiresExactNameAndPreservesAmbiguity(t *testing.T) {
	aliases := []domain.ActorDirectoryAliasRule{
		{Canonical: "水卜さくら", Aliases: []string{"水卜櫻"}},
		{Canonical: "同名测试", Aliases: []string{"同名别名"}},
	}
	h, _ := setupActorWorksTestServer(
		t,
		func(q string) []map[string]any {
			switch q {
			case "水卜櫻":
				// Different name in single result must NOT match an alias fallback.
				return []map[string]any{{"id": "act-other", "name": "別の女優"}}
			case "同名别名":
				// Multiple distinct IDs with the same alias name must fail as ambiguous.
				return []map[string]any{
					{"id": "act-1", "name": "同名别名"},
					{"id": "act-2", "name": "同名别名"},
				}
			default:
				return []map[string]any{}
			}
		},
		func(string) []map[string]any { return nil },
		aliases,
	)

	w := req(h, http.MethodGet, "/api/v1/media/actor-works?name="+url.QueryEscape("水卜さくら"), "")
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), `"code":"javdb_actor_not_found"`) {
		t.Fatalf("mismatched alias status = %d body = %s, want 502 javdb_actor_not_found", w.Code, w.Body.String())
	}

	wAmbiguous := req(h, http.MethodGet, "/api/v1/media/actor-works?name="+url.QueryEscape("同名测试"), "")
	if wAmbiguous.Code != http.StatusBadGateway {
		t.Fatalf("ambiguous alias status = %d body = %s, want 502", wAmbiguous.Code, wAmbiguous.Body.String())
	}
	if !strings.Contains(wAmbiguous.Body.String(), `"code":"javdb_actor_ambiguous"`) {
		t.Fatalf("expected ambiguity code, got %s", wAmbiguous.Body.String())
	}
}
