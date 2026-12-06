package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"avda/internal/integrations/magnets"
)

type fakeMagnetSearch struct {
	number string
	query  string
	result magnets.Result
	err    error
}

func (f *fakeMagnetSearch) Search(_ context.Context, number string) (magnets.Result, error) {
	f.number = number
	return f.result, f.err
}

func (f *fakeMagnetSearch) SearchQuery(_ context.Context, query string) (magnets.Result, error) {
	f.query = query
	return f.result, f.err
}

func TestMagnetSearchAPIValidatesNumber(t *testing.T) {
	provider := &fakeMagnetSearch{result: magnets.Result{Number: "SSIS-001", Items: []magnets.Hit{{ID: "abc", Title: "SSIS-001", Magnet: "magnet:?xt=urn:btih:abc"}}, Sources: []magnets.SourceStatus{{ID: "bt4g", Status: "ok", Count: 1}}}}
	h := testServer(t, Options{Magnets: provider})
	response := req(h, http.MethodPost, "/api/v1/magnets/search", `{"number":"ssis-001"}`)
	if response.Code != http.StatusOK || provider.number != "SSIS-001" || !strings.Contains(response.Body.String(), `"title":"SSIS-001"`) {
		t.Fatalf("unexpected magnet search response %d %s", response.Code, response.Body.String())
	}
	for _, body := range []string{`{"number":""}`, `{"number":"not-a-code"}`, `{"number":"SSIS-001","extra":true}`} {
		if response := req(h, http.MethodPost, "/api/v1/magnets/search", body); response.Code != http.StatusBadRequest {
			t.Fatalf("invalid magnet request accepted: %d %s", response.Code, response.Body.String())
		}
	}
	unavailable := testServer(t, Options{})
	if response := req(unavailable, http.MethodPost, "/api/v1/magnets/search", `{"number":"SSIS-001"}`); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing provider status %d", response.Code)
	}
}

func TestMagnetSearchAPIBearerAuthAndReverseProxyPrefix(t *testing.T) {
	provider := &fakeMagnetSearch{
		result: magnets.Result{
			Number:  "ABP-123",
			Items:   []magnets.Hit{{ID: "0123456789abcdef0123456789abcdef01234567", Title: "ABP-123", Magnet: "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567", InfoHash: "0123456789abcdef0123456789abcdef01234567", Sources: []magnets.SourceRef{{ID: "bt4g", Label: "BT4G"}}}},
			Sources: []magnets.SourceStatus{{ID: "bt4g", Label: "BT4G", Status: "ok", Count: 1}},
		},
	}
	h := testServer(t, Options{AdminToken: "secret-token", Magnets: provider})

	// Missing Bearer token -> 401
	unauth := req(h, http.MethodPost, "/api/v1/magnets/search", `{"number":"abp-123"}`)
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d %s", unauth.Code, unauth.Body.String())
	}

	// Wrong Bearer token -> 401
	wrongReq := httptest.NewRequest(http.MethodPost, "/api/v1/magnets/search", strings.NewReader(`{"number":"abp-123"}`))
	wrongReq.Header.Set("Content-Type", "application/json")
	wrongReq.Header.Set("Authorization", "Bearer wrong-token")
	wrongRec := httptest.NewRecorder()
	h.ServeHTTP(wrongRec, wrongReq)
	if wrongRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with wrong token, got %d %s", wrongRec.Code, wrongRec.Body.String())
	}

	// Valid Bearer token behind reverse-proxy prefix -> 200 and normalized number
	proxied := http.StripPrefix("/avda", h)
	okReq := httptest.NewRequest(http.MethodPost, "/avda/api/v1/magnets/search", strings.NewReader(`{"number":"abp-123"}`))
	okReq.Header.Set("Content-Type", "application/json")
	okReq.Header.Set("Authorization", "Bearer secret-token")
	okRec := httptest.NewRecorder()
	proxied.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid bearer token via prefix, got %d %s", okRec.Code, okRec.Body.String())
	}
	if provider.number != "ABP-123" {
		t.Fatalf("expected normalized number ABP-123, got %q", provider.number)
	}
}

func TestMagnetSearchAPIEmptyAndFailureStatesJSONContract(t *testing.T) {
	cases := []struct {
		name      string
		result    magnets.Result
		wantItems int
	}{
		{
			name: "both_empty",
			result: magnets.Result{
				Query:  "ABP-123",
				Number: "ABP-123",
				Items:  []magnets.Hit{},
				Sources: []magnets.SourceStatus{
					{ID: "bt4g", Label: "BT4G", Status: "empty", Count: 0},
					{ID: "sukebei", Label: "Sukebei", Status: "empty", Count: 0},
				},
			},
			wantItems: 0,
		},
		{
			name: "ok_and_error",
			result: magnets.Result{
				Query:  "ABP-123",
				Number: "ABP-123",
				Items: []magnets.Hit{{
					ID:       "0123456789abcdef0123456789abcdef01234567",
					Title:    "ABP-123",
					Magnet:   "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567",
					InfoHash: "0123456789abcdef0123456789abcdef01234567",
					Sources:  []magnets.SourceRef{{ID: "bt4g", Label: "BT4G"}},
				}},
				Sources: []magnets.SourceStatus{
					{ID: "bt4g", Label: "BT4G", Status: "ok", Count: 1},
					{ID: "sukebei", Label: "Sukebei", Status: "error", Error: "暂时无法读取"},
				},
			},
			wantItems: 1,
		},
		{
			name: "empty_and_error",
			result: magnets.Result{
				Query:  "ABP-123",
				Number: "ABP-123",
				Items:  []magnets.Hit{},
				Sources: []magnets.SourceStatus{
					{ID: "bt4g", Label: "BT4G", Status: "empty", Count: 0},
					{ID: "sukebei", Label: "Sukebei", Status: "error", Error: "查询超时"},
				},
			},
			wantItems: 0,
		},
		{
			name: "all_error",
			result: magnets.Result{
				Query:  "ABP-123",
				Number: "ABP-123",
				Items:  []magnets.Hit{},
				Sources: []magnets.SourceStatus{
					{ID: "bt4g", Label: "BT4G", Status: "error", Error: "暂时无法读取"},
					{ID: "sukebei", Label: "Sukebei", Status: "error", Error: "暂时无法读取"},
				},
			},
			wantItems: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := testServer(t, Options{Magnets: &fakeMagnetSearch{result: tc.result}})
			resp := req(h, http.MethodPost, "/api/v1/magnets/search", `{"number":"ABP-123"}`)
			if resp.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d %s", resp.Code, resp.Body.String())
			}
			if tc.wantItems == 0 && !strings.Contains(resp.Body.String(), `"items":[]`) {
				t.Fatalf("expected non-null empty items array, got %s", resp.Body.String())
			}
			var decoded magnets.Result
			if err := json.Unmarshal(resp.Body.Bytes(), &decoded); err != nil {
				t.Fatalf("invalid json response: %v", err)
			}
			if len(decoded.Items) != tc.wantItems || len(decoded.Sources) != 2 {
				t.Fatalf("unexpected decoded payload: %+v", decoded)
			}
		})
	}
}
