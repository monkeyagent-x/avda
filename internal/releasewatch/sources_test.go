package releasewatch

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"avda/internal/domain"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return fn(request)
}

func fetcherWithBody(body string, contentType string) *Fetcher {
	return &Fetcher{Client: &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{contentType}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    request,
		}, nil
	})}}
}

func TestFetchFeedFiltersNumberPrefixAndKeepsSourceLink(t *testing.T) {
	feed := `<?xml version="1.0"?><rss><channel>
		<item><title>SNOS-123 新作</title><link>/v/123</link><pubDate>2026-10-20</pubDate><description><![CDATA[<img src="https://img.example/cover.jpg">]]></description></item>
		<item><title>ABCD-456 其他作品</title><link>https://javdb.com/v/456</link></item>
		<item><title>SNOS-789 不安全链接</title><link>javascript:alert(1)</link></item>
	</channel></rss>`
	fetcher := fetcherWithBody(feed, "application/rss+xml")
	items, err := fetcher.Fetch(context.Background(), domain.ReleaseSource{Kind: "rsshub", Provider: "javdb", FeedURL: "http://rsshub.local/javdb/snos", PageURL: "https://javdb.com/series/snos"}, domain.ReleaseSubscription{TargetType: "number_prefix", TargetValue: "snos"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("expected one matching item, got %#v", items)
	}
	if items[0].Number != "SNOS-123" || items[0].DetailURL != "https://javdb.com/v/123" || items[0].CoverURL != "https://img.example/cover.jpg" {
		t.Fatalf("unexpected release candidate: %#v", items[0])
	}
}

func TestResolveExternalURLPrefersFullJavDBCover(t *testing.T) {
	got := resolveExternalURL("https://tp.mllsh.com/rhe951l4q/small_covers/bk/bKvRnB.jpg", "https://javdb.com/video_codes/SNOS")
	if got != "https://tp.mllsh.com/rhe951l4q/covers/bk/bKvRnB.jpg" {
		t.Fatalf("cover url = %q", got)
	}
	got = resolveExternalURL("https://c0.jdbstatic.com/thumbs/bk/bKvRnB.jpg", "https://javdb.com/video_codes/SNOS")
	if got != "https://c0.jdbstatic.com/covers/bk/bKvRnB.jpg" {
		t.Fatalf("jdbstatic cover url = %q", got)
	}
}

func TestFetchDirectPageExtractsCandidateAndRejectsUnsafeLinks(t *testing.T) {
	page := `<html><body><article><a href="/v/123"><img src="https://img.example/123.jpg"><span>SNOS-123 新作标题</span></a></article><a href="javascript:alert(1)">SNOS-456</a></body></html>`
	fetcher := fetcherWithBody(page, "text/html; charset=utf-8")
	items, err := fetcher.Fetch(context.Background(), domain.ReleaseSource{Kind: "direct", Provider: "javdb", PageURL: "https://javdb.com/series/snos"}, domain.ReleaseSubscription{TargetType: "number_prefix", TargetValue: "SNOS"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("expected one direct-page candidate, got %#v", items)
	}
	if items[0].Number != "SNOS-123" || items[0].DetailURL != "https://javdb.com/v/123" {
		t.Fatalf("unexpected direct-page candidate: %#v", items[0])
	}
}
