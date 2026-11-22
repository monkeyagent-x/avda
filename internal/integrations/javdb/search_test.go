package javdb

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSessionManagerSearchUsesActiveCookieSession(t *testing.T) {
	const cookie = "private-cookie-value"
	const fixture = `<div class="movie-list"><div class="item"><a class="box" href="/v/abc123"><div class="video-title"><strong>ABP-123</strong> Sample title</div><div class="meta">2024-03-09</div></a></div></div>`
	transport := &recordingRoundTripper{roundTrip: func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case profilePath:
			return fakeHTTPResponse(req, http.StatusOK, nil, `<a href="/users/sign_out">Sign out</a>`), nil
		case searchPath:
			if req.Method != http.MethodGet || req.URL.Query().Get("q") != "ABP-123" || req.URL.Query().Get("f") != "all" {
				t.Errorf("search request = %s %s", req.Method, req.URL.String())
			}
			if req.Header.Get("Cookie") != "session="+cookie {
				t.Errorf("search Cookie header = %q", req.Header.Get("Cookie"))
			}
			return fakeHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, fixture), nil
		default:
			t.Errorf("unexpected request path %q", req.URL.Path)
			return nil, context.Canceled
		}
	}}
	manager := newActiveCookieManager(t, transport, time.Second, "session="+cookie)
	defer manager.Close()
	before := manager.Status().LastCheckedAt

	page := manager.Search(context.Background(), "ABP-123")
	if page.Status != StatusAuthenticated || len(page.Items) != 1 || page.Items[0].VideoID != "abc123" {
		t.Fatalf("Search() = %#v", page)
	}
	if after := manager.Status().LastCheckedAt; !after.Equal(before) {
		t.Fatalf("search changed the last authentication-check time: before=%v after=%v", before, after)
	}
}

func TestParseSearchResultsReturnsBoundedSanitizedCandidate(t *testing.T) {
	fixture := `<div class="movie-list"><div class="item"><a class="box" href="/v/abc123" title="ABP-123 Sample title"><div class="cover"><img src="https://c0.jdbstatic.com/covers/sample.jpg"></div><div class="video-title"><strong>ABP-123</strong> Sample title</div><div class="meta">2024-03-09 · 120 min</div></a></div></div>`
	hits, found, err := parseSearchResults([]byte(fixture), "javdb.com")
	if err != nil || !found || len(hits) != 1 {
		t.Fatalf("parseSearchResults() = %#v, %t, %v", hits, found, err)
	}
	want := SearchHit{
		VideoID: "abc123", Number: "ABP-123", Title: "Sample title",
		ReleaseDate: "2024-03-09", URL: "https://javdb.com/v/abc123",
		Thumbnail: "https://c0.jdbstatic.com/covers/sample.jpg",
		Actors:    []string{},
	}
	if !reflect.DeepEqual(hits[0], want) {
		t.Fatalf("hit = %#v, want %#v", hits[0], want)
	}
}

func TestParseSearchResultsRejectsUntrustedTargets(t *testing.T) {
	fixture := `<div class="movie-list"><div class="item"><a class="box" href="https://attacker.example/v/abc123"><div class="video-title"><strong>ABP-123</strong> Sample title</div></a></div></div>`
	hits, found, err := parseSearchResults([]byte(fixture), "javdb.com")
	if err != nil || !found || len(hits) != 0 {
		t.Fatalf("external result target accepted: %#v, %t, %v", hits, found, err)
	}

	thumbnail := safeJavDBThumbnail("https://attacker.example/image.jpg", "javdb.com")
	if thumbnail != "" {
		t.Fatalf("untrusted thumbnail accepted: %q", thumbnail)
	}
	if got := safeJavDBThumbnail("/covers/sample.jpg", "javdb.com"); !strings.HasPrefix(got, "https://javdb.com/") {
		t.Fatalf("same-origin HTTPS thumbnail = %q", got)
	}
}
