package javlibrary

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func response(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}

func testClient(t *testing.T, rt roundTripFunc) *Client {
	t.Helper()
	c, err := New("userid=u; session=s; over18=18")
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = rt
	return c
}

func TestNewRequiresJavLibrarySessionCookies(t *testing.T) {
	for _, value := range []string{"", "userid=u", "session=s", "userid=u; session=s\r\nX: y"} {
		if _, err := New(value); err == nil {
			t.Fatalf("accepted invalid cookie input %q", value)
		}
	}
	if _, err := New("Cookie: userid=u; session=s; over18=18"); err != nil {
		t.Fatalf("valid cookie rejected: %v", err)
	}
}

func TestSetOwnedRequiresOneExactMatchAndSiteTargetID(t *testing.T) {
	calls := 0
	c := testClient(t, func(r *http.Request) (*http.Response, error) {
		calls++
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "vl_searchbyid.php"):
			return response(200, `<div class="videos"><div class="video"><a href="./?v=javli12abc"></a><div class="id">ABP-123</div></div></div>`), nil
		case r.Method == http.MethodGet:
			return response(200, `<div id="video_favorite_edit"><a href="?type=2&amp;targetid=target123">owned</a></div>`), nil
		case r.Method == http.MethodPost:
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			if r.Form.Get("type") != "2" || r.Form.Get("targetid") != "target123" {
				t.Fatalf("unexpected request form: %v", r.Form)
			}
			return response(200, `{"ERROR":1}`), nil
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL)
			return nil, nil
		}
	})
	defer c.Close()
	if err := c.SetOwned(context.Background(), "abp-123"); err != nil {
		t.Fatalf("SetOwned: %v", err)
	}
	if calls != 3 {
		t.Fatalf("expected exact search, detail read and one write; got %d requests", calls)
	}
}

func TestSetOwnedStopsOnAmbiguousSearchWithoutWriting(t *testing.T) {
	calls := 0
	c := testClient(t, func(r *http.Request) (*http.Response, error) {
		calls++
		return response(200, `<div class="videos"><div class="video"><a href="./?v=javli12abc"></a><div class="id">ABP-123</div></div><div class="video"><a href="./?v=javli12def"></a><div class="id">ABP-123</div></div></div>`), nil
	})
	defer c.Close()
	if err := c.SetOwned(context.Background(), "ABP-123"); err != ErrExactMatch {
		t.Fatalf("want exact-match refusal, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("ambiguous search must not continue to detail or write, calls=%d", calls)
	}
}
