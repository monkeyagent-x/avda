package jellyfin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	pathLookupPageSize = 200
	maxPathLookupItems = 10000
	maxPathLookupBytes = 16 << 20
)

type mediaUpdateInfoDTO struct {
	Updates []struct {
		Path       string          `json:"Path"`
		UpdateType MediaUpdateType `json:"UpdateType"`
	} `json:"Updates"`
}

type remoteItem struct {
	ID   string `json:"Id"`
	Name string `json:"Name"`
	Type string `json:"Type"`
	Path string `json:"Path"`
}

type remoteItems struct {
	Items            []remoteItem `json:"Items"`
	TotalRecordCount int          `json:"TotalRecordCount"`
}

func testClient(t *testing.T, server *httptest.Server, timeout time.Duration) *Client {
	t.Helper()
	client, err := New(Config{URL: server.URL + "/jf", APIKey: "test-secret", Timeout: timeout})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestNotifyPathUpdatedUsesJellyfinPathNotification(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.URL.Path != "/jf/Library/Media/Updated" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.URL.RawQuery != "" {
			t.Errorf("unexpected query: %s", r.URL.RawQuery)
		}
		if got := r.Header.Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
			t.Errorf("content type = %q", got)
		}
		if !strings.Contains(r.Header.Get("Authorization"), `Token="test-secret"`) {
			t.Errorf("Jellyfin authorization header missing token")
		}
		var body mediaUpdateInfoDTO
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		if len(body.Updates) != 1 || body.Updates[0].Path != "/library/Actors/A.mkv" || body.Updates[0].UpdateType != MediaCreated {
			t.Errorf("body = %#v", body)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	client := testClient(t, server, time.Second)
	if err := client.NotifyPathUpdated(context.Background(), "/library/Actors/./A.mkv", MediaCreated); err != nil {
		t.Fatalf("NotifyPathUpdated() error = %v", err)
	}
}

func TestSearchUsesBoundedNameQueryAndHidesFullPath(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/jf/System/Info/Public" {
			_, _ = w.Write([]byte(`{"Id":"server-1","ServerName":"Fixture"}`))
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != "/jf/Items" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		query := r.URL.Query()
		if query.Get("searchTerm") != "ABP-123" || query.Get("recursive") != "true" || query.Get("startIndex") != "0" || query.Get("limit") != "25" {
			t.Errorf("query = %v", query)
		}
		if query.Get("includeItemTypes") != "Movie,Series,Episode" || !strings.Contains(query.Get("fields"), "Path") {
			t.Errorf("missing item/path fields: %v", query)
		}
		if !strings.Contains(r.Header.Get("Authorization"), `Token="test-secret"`) {
			t.Errorf("authorization header missing Jellyfin key")
		}
		_, _ = w.Write([]byte(`{"Items":[{"Id":"item-1","Name":"ABP-123 Sample title","Type":"Movie","Path":"/private/library/ABP-123.mkv","DateCreated":"2025-01-02T03:04:05Z","ProductionYear":2024}],"TotalRecordCount":1}`))
	}))
	defer server.Close()
	client := testClient(t, server, time.Second)

	hits, err := client.Search(context.Background(), "ABP-123", 25)
	if err != nil || len(hits) != 1 {
		t.Fatalf("Search() = %#v, %v", hits, err)
	}
	if hits[0].ID != "item-1" || hits[0].Number != "ABP-123" || hits[0].Filename != "ABP-123.mkv" || hits[0].ProductionYear == nil || *hits[0].ProductionYear != 2024 {
		t.Fatalf("search hit = %#v", hits[0])
	}
	if strings.Contains(hits[0].Filename, "/private/") {
		t.Fatalf("search leaked full media path: %#v", hits[0])
	}
}

func TestNotifyPathUpdatedRejectsInvalidInputBeforeRequest(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	client := testClient(t, server, time.Second)

	for _, tc := range []struct {
		name      string
		path      string
		typeValue MediaUpdateType
		wantErr   error
	}{
		{name: "relative path", path: "library/A.mkv", typeValue: MediaCreated, wantErr: ErrInvalidPath},
		{name: "control character", path: "/library/A\nmkv", typeValue: MediaCreated, wantErr: ErrInvalidPath},
		{name: "unknown update type", path: "/library/A.mkv", typeValue: "Moved", wantErr: ErrInvalidMediaUpdate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := client.NotifyPathUpdated(context.Background(), tc.path, tc.typeValue); !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
		})
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("server received %d requests for invalid input", got)
	}
}

func TestNotifyPathUpdatedClassifiesStatusWithoutLeakingResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("internal server detail test-secret"))
	}))
	defer server.Close()
	client := testClient(t, server, time.Second)

	err := client.NotifyPathUpdated(context.Background(), "/library/A.mkv", MediaCreated)
	var jellyfinErr *Error
	if !errors.As(err, &jellyfinErr) || jellyfinErr.Kind != ErrorUnavailable || jellyfinErr.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("error = %#v, want unavailable 503", err)
	}
	if strings.Contains(err.Error(), "internal server detail") || strings.Contains(err.Error(), "test-secret") {
		t.Fatalf("error leaked remote data or credential: %v", err)
	}
}

func TestFindByPathPaginatesAndMatchesOnlyExactNormalizedPath(t *testing.T) {
	page := make([]remoteItem, pathLookupPageSize)
	for i := range page {
		page[i] = remoteItem{ID: fmt.Sprintf("filler-%d", i), Name: "A title", Type: "Movie", Path: fmt.Sprintf("/library/other/%d.mkv", i)}
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/jf/Items" {
			t.Errorf("request = %s %s", r.Method, r.URL.String())
		}
		query := r.URL.Query()
		if query.Get("recursive") != "true" || query.Get("fields") != "Path" || query.Get("limit") != fmt.Sprint(pathLookupPageSize) {
			t.Errorf("unexpected query: %v", query)
		}
		if _, exists := query["path"]; exists {
			t.Errorf("GetItems does not support path filtering; got query %v", query)
		}
		pageNumber := calls.Add(1)
		if pageNumber == 1 {
			if query.Get("startIndex") != "0" {
				t.Errorf("first startIndex = %q", query.Get("startIndex"))
			}
			_ = json.NewEncoder(w).Encode(remoteItems{Items: page, TotalRecordCount: pathLookupPageSize + 2})
			return
		}
		if query.Get("startIndex") != fmt.Sprint(pathLookupPageSize) {
			t.Errorf("second startIndex = %q", query.Get("startIndex"))
		}
		_ = json.NewEncoder(w).Encode(remoteItems{Items: []remoteItem{
			{ID: "title-only", Name: "Target A", Type: "Movie", Path: "/library/wrong/Target.mkv"},
			{ID: "case-only", Name: "Target A", Type: "Movie", Path: "/library/Target.mkv"},
			{ID: "suffix-only", Name: "Target A", Type: "Movie", Path: "/library/target.mkv.backup"},
			{ID: "exact", Name: "An unrelated title", Type: "Movie", Path: "/library/target.mkv"},
		}, TotalRecordCount: pathLookupPageSize + 4})
	}))
	defer server.Close()
	client := testClient(t, server, time.Second)

	item, err := client.FindByPath(context.Background(), "/library/actors/../target.mkv")
	if err != nil {
		t.Fatalf("FindByPath() error = %v", err)
	}
	if item == nil || item.ID != "exact" {
		t.Fatalf("item = %#v, want exact path item", item)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("requests = %d, want 2 pages", got)
	}
}

func TestFindByPathDoesNotTreatSameTitleAsImported(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(remoteItems{Items: []remoteItem{{
			ID: "similar-title", Name: "Expected title", Type: "Movie", Path: "/library/another-file.mkv",
		}}, TotalRecordCount: 1})
	}))
	defer server.Close()
	client := testClient(t, server, time.Second)

	item, err := client.FindByPath(context.Background(), "/library/expected-title.mkv")
	if err != nil {
		t.Fatalf("FindByPath() error = %v", err)
	}
	if item != nil {
		t.Fatalf("same-title different-path item was accepted: %#v", item)
	}
}

func TestFindByPathRejectsMalformedPageInsteadOfClaimingNotFound(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"TotalRecordCount":0}`))
	}))
	defer server.Close()
	client := testClient(t, server, time.Second)

	item, err := client.FindByPath(context.Background(), "/library/target.mkv")
	var jellyfinErr *Error
	if item != nil || !errors.As(err, &jellyfinErr) || jellyfinErr.Kind != ErrorInvalidResponse {
		t.Fatalf("item=%#v error=%#v, want invalid response and no not-found claim", item, err)
	}
}

func TestFindByPathIsCaseSensitive(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(remoteItems{Items: []remoteItem{{
			ID: "different-case", Name: "Same title", Type: "Movie", Path: "/library/Target.mkv",
		}}, TotalRecordCount: 1})
	}))
	defer server.Close()
	client := testClient(t, server, time.Second)

	item, err := client.FindByPath(context.Background(), "/library/target.mkv")
	if err != nil {
		t.Fatalf("FindByPath() error = %v", err)
	}
	if item != nil {
		t.Fatalf("case-different path was accepted: %#v", item)
	}
}

func TestFindByPathReportsIncompleteSearchInsteadOfNotFound(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("startIndex") == "0" {
			items := make([]remoteItem, pathLookupPageSize)
			_ = json.NewEncoder(w).Encode(remoteItems{Items: items, TotalRecordCount: pathLookupPageSize + 1})
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	client := testClient(t, server, time.Second)

	item, err := client.FindByPath(context.Background(), "/library/target.mkv")
	var jellyfinErr *Error
	if item != nil || !errors.As(err, &jellyfinErr) || jellyfinErr.Kind != ErrorUnavailable {
		t.Fatalf("item=%#v error=%#v, want unavailable error and no absence claim", item, err)
	}
	if calls.Load() != 2 {
		t.Fatalf("requests = %d, want second page request", calls.Load())
	}
}

func TestFindByPathBoundsItemsScanned(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("startIndex") == "" {
			t.Errorf("missing startIndex")
		}
		items := make([]remoteItem, pathLookupPageSize)
		for i := range items {
			items[i] = remoteItem{ID: fmt.Sprintf("id-%s-%d", r.URL.Query().Get("startIndex"), i), Name: "movie", Type: "Movie", Path: "/library/other.mkv"}
		}
		_ = json.NewEncoder(w).Encode(remoteItems{Items: items, TotalRecordCount: maxPathLookupItems + 1})
	}))
	defer server.Close()
	client := testClient(t, server, time.Second)

	item, err := client.FindByPath(context.Background(), "/library/target.mkv")
	var jellyfinErr *Error
	if item != nil || !errors.As(err, &jellyfinErr) || jellyfinErr.Kind != ErrorPathLookupLimit {
		t.Fatalf("item=%#v error=%#v, want bounded incomplete-search error", item, err)
	}
	if got, want := calls.Load(), int32(maxPathLookupItems/pathLookupPageSize); got != want {
		t.Fatalf("requests = %d, want %d", got, want)
	}
}

func TestFindByPathBoundsAggregateResponseBytes(t *testing.T) {
	var calls atomic.Int32
	largeTitle := strings.Repeat("x", 1<<20)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(remoteItems{Items: []remoteItem{{
			ID: "irrelevant", Name: largeTitle, Type: "Movie", Path: "/library/other.mkv",
		}}, TotalRecordCount: 100})
	}))
	defer server.Close()
	client, err := New(Config{URL: server.URL, APIKey: "test-secret", Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}

	item, err := client.FindByPath(context.Background(), "/library/target.mkv")
	var jellyfinErr *Error
	if item != nil || !errors.As(err, &jellyfinErr) || jellyfinErr.Kind != ErrorPathLookupLimit {
		t.Fatalf("item=%#v error=%#v, want aggregate-response bound error", item, err)
	}
	if got, wantMax := calls.Load(), int32(maxPathLookupBytes/(1<<20)+1); got > wantMax {
		t.Fatalf("requests = %d, exceeded aggregate response bound by allowing an extra page", got)
	}
}

func TestFindByPathHonorsContextCancellationAndTimeout(t *testing.T) {
	started := make(chan struct{}, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-r.Context().Done()
	}))
	defer server.Close()

	t.Run("canceled context", func(t *testing.T) {
		client := testClient(t, server, time.Second)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			_, err := client.FindByPath(ctx, "/library/target.mkv")
			done <- err
		}()
		<-started
		cancel()
		var jellyfinErr *Error
		if err := <-done; !errors.As(err, &jellyfinErr) || jellyfinErr.Kind != ErrorCancelled {
			t.Fatalf("error = %#v, want cancelled", err)
		}
	})

	t.Run("request timeout", func(t *testing.T) {
		client := testClient(t, server, 20*time.Millisecond)
		_, err := client.FindByPath(context.Background(), "/library/target.mkv")
		var jellyfinErr *Error
		if !errors.As(err, &jellyfinErr) || jellyfinErr.Kind != ErrorTimeout {
			t.Fatalf("error = %#v, want timeout", err)
		}
	})
}
