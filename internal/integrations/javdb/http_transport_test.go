package javdb

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTTPTransportOmitsClearanceAndClientHints(t *testing.T) {
	var got http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)

	transport, cleanup, err := NewHTTPTransport()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)

	req, err := http.NewRequest(http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 Chrome/155.0.0.0")
	req.Header.Set("Sec-Ch-Ua", `"Chromium";v="155"`)
	req.Header.Set("Sec-Ch-Ua-Platform", `"Windows"`)
	req.Header.Set("Cookie", "over18=1; cf_clearance=secret-clearance; _jdb_session=abc%2Fdef")

	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	cookie := got.Get("Cookie")
	if strings.Contains(cookie, "cf_clearance") || strings.Contains(cookie, "secret-clearance") {
		t.Fatalf("clearance cookie was forwarded: %s", cookie)
	}
	if !strings.Contains(cookie, "over18=1") || !strings.Contains(cookie, "_jdb_session=abc%2Fdef") {
		t.Fatalf("session cookie = %q", cookie)
	}
	if got.Get("Sec-Ch-Ua") != "" || got.Get("Sec-Ch-Ua-Platform") != "" {
		t.Fatalf("client hints forwarded: %v", got)
	}
	if !strings.HasPrefix(got.Get("User-Agent"), "curl/") {
		t.Fatalf("user agent = %q", got.Get("User-Agent"))
	}
	if req.Header.Get("Sec-Ch-Ua") == "" || !strings.Contains(req.Header.Get("Cookie"), "cf_clearance") {
		t.Fatal("original request headers were rewritten")
	}
}
