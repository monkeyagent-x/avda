package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"avda/internal/integrations/jellyfin"
)

func TestUnifiedSearchKeepsSourcesSeparateAndOmitsJellyfinAbsolutePath(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/System/Info/Public" {
			_, _ = w.Write([]byte(`{"Id":"server-1"}`))
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != "/Items" || r.URL.Query().Get("searchTerm") != "ABP-123" {
			t.Errorf("unexpected Jellyfin request: %s %s", r.Method, r.URL.String())
		}
		_, _ = w.Write([]byte(`{"Items":[{"Id":"item-1","Name":"ABP-123 Sample title","Type":"Movie","Path":"/srv/private/ABP-123.mkv","ProductionYear":2024}],"TotalRecordCount":1}`))
	}))
	defer upstream.Close()
	client, err := jellyfin.New(jellyfin.Config{URL: upstream.URL, APIKey: "test-secret"})
	if err != nil {
		t.Fatal(err)
	}
	h := testServer(t, Options{Jellyfin: client})
	w := req(h, http.MethodPost, "/api/v1/search", `{"query":"ABP-123","sources":["javdb","jellyfin","notion"]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("search status = %d: %s", w.Code, w.Body.String())
	}
	var response struct {
		Query   string `json:"query"`
		Sources []struct {
			Source string `json:"source"`
			Status string `json:"status"`
			Items  []struct {
				ID       string `json:"id"`
				Number   string `json:"number"`
				Filename string `json:"summary"`
			} `json:"items"`
		} `json:"sources"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Query != "ABP-123" || len(response.Sources) != 3 {
		t.Fatalf("search response = %#v", response)
	}
	if response.Sources[0].Source != "javdb" || response.Sources[0].Status != "not_configured" ||
		response.Sources[1].Source != "jellyfin" || response.Sources[1].Status != "ok" || len(response.Sources[1].Items) != 1 ||
		response.Sources[2].Source != "notion" || response.Sources[2].Status != "not_configured" {
		t.Fatalf("source results = %#v", response.Sources)
	}
	if response.Sources[1].Items[0].ID != "item-1" || response.Sources[1].Items[0].Number != "ABP-123" || !strings.Contains(response.Sources[1].Items[0].Filename, "ABP-123.mkv") {
		t.Fatalf("Jellyfin result = %#v", response.Sources[1].Items[0])
	}
	for _, private := range []string{"/srv/private", "test-secret"} {
		if strings.Contains(w.Body.String(), private) {
			t.Fatalf("search response leaked %q: %s", private, w.Body.String())
		}
	}
}

func TestUnifiedSearchRejectsInvalidQueryAndSource(t *testing.T) {
	h := testServer(t, Options{})
	for _, body := range []string{
		`{"query":"  ","sources":["jellyfin"]}`,
		`{"query":"sample","sources":["file:///etc/passwd"]}`,
	} {
		w := req(h, http.MethodPost, "/api/v1/search", body)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("search %s returned %d: %s", body, w.Code, w.Body.String())
		}
	}
}
