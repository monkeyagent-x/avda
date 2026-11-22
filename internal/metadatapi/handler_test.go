package metadatapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"avda/internal/metadata"
)

type checkFixtureAdapter struct {
	id   string
	err  error
	wait <-chan struct{}
}

func (a checkFixtureAdapter) Capabilities() metadata.Capabilities {
	return metadata.Capabilities{ID: a.id, Lookup: true, MediaTypes: []string{"jav"}}
}
func (a checkFixtureAdapter) Check(context.Context) error {
	if a.wait != nil {
		<-a.wait
	}
	return a.err
}
func (a checkFixtureAdapter) Lookup(context.Context, metadata.MetadataQuery) ([]metadata.Candidate, error) {
	return nil, nil
}

func TestUnconfiguredSourcesAreExplicitAndSecretsStayServerSide(t *testing.T) {
	for _, name := range []string{"METATUBE"} {
		t.Setenv("AVDA_"+name+"_URL", "")
		t.Setenv("AVDA_"+name+"_TOKEN", "a-test-secret-that-must-not-be-returned")
	}
	h, err := NewFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/metadata/adapters", nil))
	if w.Code != 200 || strings.Contains(w.Body.String(), "test-secret") || !strings.Contains(w.Body.String(), `"configured":false`) {
		t.Fatalf("unexpected source status: %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/metadata/lookup", strings.NewReader(`{"number":"IPX-535","adapters":["metatube"]}`)))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"needs_review":true`) || strings.Contains(w.Body.String(), "test-secret") {
		t.Fatalf("unconfigured result: %d %s", w.Code, w.Body.String())
	}
}

func TestClientCannotSupplyCredentialEndpointOrMultiplePayloads(t *testing.T) {
	t.Setenv("AVDA_METATUBE_URL", "")
	h, err := NewFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"number":"IPX-535","adapters":["metatube"],"endpoint":"http://127.0.0.1:1"}`,
		`{"number":"IPX-535","adapters":["unknown"]}`,
		`{"number":"IPX-535","adapters":["metatube"]} {}`,
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/metadata/lookup", strings.NewReader(body)))
		if w.Code != 400 {
			t.Fatalf("request accepted: %s => %d", body, w.Code)
		}
	}
}

func TestMetadataCheckIsReadOnlyOrderedAndOmitsUnknownErrorDetails(t *testing.T) {
	registry := map[string]metadata.Adapter{
		"metatube": checkFixtureAdapter{id: "metatube", err: metadata.NewError(metadata.Authentication, "metadata service authentication failed", false)},
		"r18dev":   checkFixtureAdapter{id: "r18dev"},
	}
	h := New(registry, []adapterInfo{
		{ID: "metatube", Configured: true, Upstreams: []string{}},
		{ID: "r18dev", Configured: true, Upstreams: []string{"r18.dev"}},
	})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/metadata/check", strings.NewReader(`{"adapters":["r18dev","metatube"]}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("connection check failed: %d %s", w.Code, w.Body.String())
	}
	var response struct {
		Items []adapterCheck `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 2 || response.Items[0].ID != "r18dev" || response.Items[0].Status != "connected" {
		t.Fatalf("connection results lost request order: %+v", response.Items)
	}
	if response.Items[1].ID != "metatube" || response.Items[1].Status != "error" || response.Items[1].ErrorKind != string(metadata.Authentication) {
		t.Fatalf("classified connection failure missing: %+v", response.Items[1])
	}
	if strings.Contains(w.Body.String(), "secret") {
		t.Fatalf("connection check leaked secret material: %s", w.Body.String())
	}
}

func TestMetadataCheckRejectsUnconfiguredAndInvalidSelection(t *testing.T) {
	h := New(map[string]metadata.Adapter{"metatube": checkFixtureAdapter{id: "metatube"}}, []adapterInfo{
		{ID: "metatube", Configured: false},
		{ID: "r18dev", Configured: false},
	})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/metadata/check", strings.NewReader(`{"adapters":["metatube","r18dev"]}`)))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"status":"not_configured"`) {
		t.Fatalf("unconfigured adapters should report state without network calls: %d %s", w.Code, w.Body.String())
	}
	for _, body := range []string{
		`{"adapters":[]}`,
		`{"adapters":["metatube","metatube"]}`,
		`{"adapters":["unknown"]}`,
		`{"adapters":["metatube"]} {}`,
	} {
		w = httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/metadata/check", strings.NewReader(body)))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("invalid check request accepted: %s => %d %s", body, w.Code, w.Body.String())
		}
	}
}

func TestMetadataCheckReturnsWhenRequestIsCancelled(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	h := New(map[string]metadata.Adapter{
		"metatube": checkFixtureAdapter{id: "metatube", wait: release},
	}, []adapterInfo{{ID: "metatube", Configured: true}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/metadata/check", strings.NewReader(`{"adapters":["metatube"]}`)).WithContext(ctx)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"error_kind":"cancelled"`) {
		t.Fatalf("cancelled check did not return a bounded result: %d %s", w.Code, w.Body.String())
	}
}
