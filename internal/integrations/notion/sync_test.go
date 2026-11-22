package notion

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testDataSourceID = "01234567-89ab-cdef-0123-456789abcdef"
	testPageID       = "11111111-2222-3333-4444-555555555555"
)

func newMockClient(t *testing.T, handler http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := New(Config{DataSourceID: testDataSourceID, APIVersion: "2025-09-03", token: "test-secret"})
	if err != nil {
		t.Fatal(err)
	}
	client.baseURL = server.URL + "/v1"
	client.httpClient = server.Client()
	return client, server
}

func schemaResponse() string {
	return `{"object":"data_source","id":"` + testDataSourceID + `","properties":{
		"番号":{"id":"number","type":"title"},
		"标题":{"id":"title","type":"rich_text"},
		"演员":{"id":"actors","type":"multi_select"},
		"标签":{"id":"tags","type":"multi_select"},
		"日期":{"id":"date","type":"date"},
		"下载过":{"id":"downloaded","type":"checkbox"},
		"url":{"id":"url","type":"url"},
		"备注":{"id":"notes","type":"rich_text"}
	}}`
}

func pageResult(id, number string) map[string]any {
	return map[string]any{
		"object": "page",
		"id":     id,
		"url":    "https://www.notion.so/" + id,
		"properties": map[string]any{
			"番号": map[string]any{"type": "title", "title": []any{map[string]any{"plain_text": number, "text": map[string]any{"content": number}}}},
		},
	}
}

func decodeBody(t *testing.T, request *http.Request) map[string]any {
	t.Helper()
	var value map[string]any
	if err := json.NewDecoder(request.Body).Decode(&value); err != nil {
		t.Fatalf("decode request body: %v", err)
	}
	return value
}

func TestUpsertUpdatesOnlyExplicitlySetAVDAFields(t *testing.T) {
	var patched map[string]any
	client, _ := newMockClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-secret" || r.Header.Get("Notion-Version") != "2025-09-03" {
			t.Errorf("missing configured authorization/version headers")
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/data_sources/"+testDataSourceID:
			io.WriteString(w, schemaResponse())
		case r.Method == http.MethodPost && r.URL.Path == "/v1/data_sources/"+testDataSourceID+"/query":
			request := decodeBody(t, r)
			filter := request["filter"].(map[string]any)
			if filter["property"] != "番号" || filter["title"].(map[string]any)["equals"] != "ABP-001" {
				t.Errorf("expected exact title filter, got %#v", filter)
			}
			if request["is_archived"] == true {
				io.WriteString(w, `{"object":"list","has_more":false,"results":[]}`)
				return
			}
			result, _ := json.Marshal(map[string]any{"object": "list", "has_more": false, "results": []any{pageResult(testPageID, "ABP-001")}})
			w.Write(result)
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/pages/"+testPageID:
			body := decodeBody(t, r)
			patched = body["properties"].(map[string]any)
			w.Write([]byte(`{"object":"page","id":"` + testPageID + `"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})

	got, err := client.UpsertByNumber(context.Background(), WritableRecord{
		Number: "ABP-001",
		Title:  Field[string]{Set: true, Value: "New title"},
		Actors: Field[[]string]{Set: true, Value: []string{"Actor A"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.PageID != testPageID || got.Created {
		t.Fatalf("unexpected sync result: %#v", got)
	}
	if len(patched) != 2 || patched["标题"] == nil || patched["演员"] == nil {
		t.Fatalf("expected only explicitly set AVDA fields, got %#v", patched)
	}
	if _, exists := patched["备注"]; exists {
		t.Fatalf("manual Notion field was overwritten: %#v", patched)
	}
}

func TestFindByNumberRejectsBroadResultsAndUsesExactFilter(t *testing.T) {
	requests := 0
	client, _ := newMockClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		switch {
		case r.Method == http.MethodGet:
			io.WriteString(w, schemaResponse())
		case r.Method == http.MethodPost:
			body := decodeBody(t, r)
			filter := body["filter"].(map[string]any)
			if filter["title"].(map[string]any)["equals"] != "ABP-001" {
				t.Errorf("query was not an exact equality filter: %#v", filter)
			}
			results := []any{}
			if body["is_archived"] != true {
				results = []any{pageResult(testPageID, "ABP-001"), pageResult("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "ABP-001")}
			}
			data, _ := json.Marshal(map[string]any{"object": "list", "has_more": false, "results": results})
			w.Write(data)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	})

	_, err := client.UpsertByNumber(context.Background(), WritableRecord{Number: "ABP-001", Title: Field[string]{Set: true, Value: "title"}})
	if !errors.Is(err, ErrDuplicateNumber) {
		t.Fatalf("expected duplicate-number error, got %v", err)
	}
	if requests != 2 {
		t.Fatalf("duplicate check should stop before write or archived query, got %d requests", requests)
	}
}

func TestUpsertCreatesWithManagedPropertyMapping(t *testing.T) {
	var created map[string]any
	client, _ := newMockClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet:
			io.WriteString(w, schemaResponse())
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/query"):
			io.WriteString(w, `{"object":"list","has_more":false,"results":[]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/pages":
			created = decodeBody(t, r)
			w.Write([]byte(`{"object":"page","id":"` + testPageID + `"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})

	got, err := client.UpsertByNumber(context.Background(), WritableRecord{
		Number:         "ABP-002",
		Title:          Field[string]{Set: true, Value: "Film title"},
		Actors:         Field[[]string]{Set: true, Value: []string{"Actor A", "Actor B"}},
		Tags:           Field[[]string]{Set: true, Value: []string{"Drama"}},
		Date:           Field[DateRange]{Set: true, Value: DateRange{Start: "2026-10-20"}},
		DownloadStatus: Field[string]{Set: true, Value: "已下载"},
		URL:            Field[string]{Set: true, Value: "https://javdb.com/v/abc"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Created || got.PageID != testPageID {
		t.Fatalf("unexpected create result: %#v", got)
	}
	if created["parent"].(map[string]any)["data_source_id"] != testDataSourceID {
		t.Fatalf("unexpected page parent: %#v", created["parent"])
	}
	properties := created["properties"].(map[string]any)
	if len(properties) != 7 {
		t.Fatalf("expected seven explicitly managed fields, got %#v", properties)
	}
	if _, exists := properties["备注"]; exists {
		t.Fatalf("manual property included in create payload: %#v", properties)
	}
	if properties["番号"].(map[string]any)["title"].([]any)[0].(map[string]any)["text"].(map[string]any)["content"] != "ABP-002" {
		t.Fatalf("number property not mapped: %#v", properties["番号"])
	}
	if properties["下载过"].(map[string]any)["checkbox"] != true {
		t.Fatalf("checkbox status not mapped: %#v", properties["下载过"])
	}
}

func TestCreateTimeoutIsMarkedAmbiguous(t *testing.T) {
	var createCount atomic.Int32
	var createHandlers sync.WaitGroup
	createSeen := make(chan struct{}, 1)
	client, _ := newMockClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet:
			io.WriteString(w, schemaResponse())
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/query"):
			io.WriteString(w, `{"object":"list","has_more":false,"results":[]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/pages":
			createHandlers.Add(1)
			defer createHandlers.Done()
			createCount.Add(1)
			select {
			case createSeen <- struct{}{}:
			default:
			}
			time.Sleep(100 * time.Millisecond)
			io.WriteString(w, `{"object":"page","id":"`+testPageID+`"}`)
		default:
			http.NotFound(w, r)
		}
	})
	client.httpClient.Timeout = 20 * time.Millisecond

	_, err := client.UpsertByNumber(context.Background(), WritableRecord{Number: "ABP-003"})
	if !errors.Is(err, ErrCreateOutcomeUnknown) {
		t.Fatalf("expected ambiguous create timeout, got %v", err)
	}
	select {
	case <-createSeen:
	case <-time.After(time.Second):
		t.Fatal("timed-out create request did not reach the mock server")
	}
	if strings.Contains(err.Error(), "test-secret") {
		t.Fatalf("error leaked the configured token: %v", err)
	}
	_, err = client.UpsertByNumber(context.Background(), WritableRecord{Number: "ABP-003"})
	if !errors.Is(err, ErrCreateOutcomeUnknown) {
		t.Fatalf("expected unresolved create to block an automatic second attempt, got %v", err)
	}
	createHandlers.Wait()
	if got := createCount.Load(); got != 1 {
		t.Fatalf("ambiguous create was retried automatically %d times", got)
	}
}

func TestCreateHTTP408IsAmbiguousAndRequiresConfirmedReconciliation(t *testing.T) {
	var createCount atomic.Int32
	client, _ := newMockClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet:
			io.WriteString(w, schemaResponse())
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/query"):
			io.WriteString(w, `{"object":"list","has_more":false,"results":[]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/pages":
			if createCount.Add(1) == 1 {
				w.WriteHeader(http.StatusRequestTimeout)
				io.WriteString(w, `{"message":"request timed out"}`)
				return
			}
			io.WriteString(w, `{"object":"page","id":"`+testPageID+`"}`)
		default:
			http.NotFound(w, r)
		}
	})

	record := WritableRecord{Number: "ABP-408"}
	if _, err := client.UpsertByNumber(context.Background(), record); !errors.Is(err, ErrCreateOutcomeUnknown) {
		t.Fatalf("HTTP 408 create should have an unknown outcome, got %v", err)
	}
	if _, err := client.UpsertByNumber(context.Background(), record); !errors.Is(err, ErrCreateOutcomeUnknown) {
		t.Fatalf("unresolved create should remain blocked, got %v", err)
	}
	if got := createCount.Load(); got != 1 {
		t.Fatalf("ambiguous HTTP 408 create was retried without confirmation: got %d creates", got)
	}
	if err := client.ConfirmCreateOutcomeAbsent(record.Number, false); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("resolver must require explicit confirmation, got %v", err)
	}
	if _, err := client.UpsertByNumber(context.Background(), record); !errors.Is(err, ErrCreateOutcomeUnknown) {
		t.Fatalf("rejected confirmation cleared the unknown marker: %v", err)
	}
	if err := client.ConfirmCreateOutcomeAbsent(record.Number, true); err != nil {
		t.Fatalf("confirmed absence should clear the marker: %v", err)
	}
	result, err := client.UpsertByNumber(context.Background(), record)
	if err != nil || !result.Created || result.PageID != testPageID {
		t.Fatalf("confirmed retry should re-query then create: result=%#v err=%v", result, err)
	}
	if got := createCount.Load(); got != 2 {
		t.Fatalf("expected one initial and one confirmed create, got %d", got)
	}
}

func TestAPIErrorDoesNotLeakResponseBodyOrToken(t *testing.T) {
	client, _ := newMockClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"message":"secret test-secret diagnostic details"}`)
	})
	_, _, err := client.FindByNumber(context.Background(), "ABP-004")
	if err == nil {
		t.Fatal("expected authorization error")
	}
	if strings.Contains(err.Error(), "test-secret") || strings.Contains(err.Error(), "diagnostic") {
		t.Fatalf("error leaked response details: %v", err)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected sanitized APIError, got %T %v", err, err)
	}
}
