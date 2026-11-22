package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"avda/internal/integrations/magnets"
)

type fakeMagnetSearch struct {
	number string
	result magnets.Result
	err    error
}

func (f *fakeMagnetSearch) Search(_ context.Context, number string) (magnets.Result, error) {
	f.number = number
	return f.result, f.err
}

func TestMagnetSearchAPIValidatesNumber(t *testing.T) {
	provider := &fakeMagnetSearch{result: magnets.Result{Number: "SSIS-001", Items: []magnets.Hit{{ID: "abc", Title: "SSIS-001", Magnet: "magnet:?xt=urn:btih:abc"}}, Sources: []magnets.SourceStatus{{ID: "bt4g", Status: "ok", Count: 1}}}}
	h := testServer(t, Options{Magnets: provider})
	response := req(h, http.MethodPost, "/api/v1/magnets/search", `{"number":"ssis-001"}`)
	if response.Code != http.StatusOK || provider.number != "SSIS-001" || !strings.Contains(response.Body.String(), `"title":"SSIS-001"`) {
		t.Fatalf("unexpected magnet search response %d %s", response.Code, response.Body.String())
	}
	for _, body := range []string{`{"number":"not-a-code"}`, `{"number":"SSIS-001","extra":true}`} {
		if response := req(h, http.MethodPost, "/api/v1/magnets/search", body); response.Code != http.StatusBadRequest {
			t.Fatalf("invalid magnet request accepted: %d %s", response.Code, response.Body.String())
		}
	}
	unavailable := testServer(t, Options{})
	if response := req(unavailable, http.MethodPost, "/api/v1/magnets/search", `{"number":"SSIS-001"}`); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing provider status %d", response.Code)
	}
}
