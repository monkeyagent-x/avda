package subtitlecat

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

const searchFixture = `<!doctype html><html><body><table><tbody>
<tr><td><a href="subs/471/IPX-535.zh.html">IPX-535.zh</a></td><td>translated from Chinese</td></tr>
<tr><td><a href="subs/472/IPX-5350.zh.html">IPX-5350.zh</a></td><td>translated from Chinese</td></tr>
<tr><td><a href="subs/473/IPX-5350-alt.zh.html">Other</a></td><td>Related to IPX-535 but not an exact code</td></tr>
<tr><td><a href="https://example.com/subs/473/IPX-535.zh.html">IPX-535</a></td></tr>
</tbody></table></body></html>`

const detailFixture = `<!doctype html><html><body>
<a id="download_zh-CN" href="/subs/471/IPX-535.zh-CN.srt">Simplified Chinese</a>
<a id="download_zh-TW" href="/subs/471/IPX-535.zh-TW.srt">Traditional Chinese</a>
<a id="download_en" href="/subs/471/IPX-535.en.srt">English</a>
<button id="fr" onclick="translate_from_server('fr')">Translate</button>
</body></html>`

const srtFixture = "1\n00:00:01,000 --> 00:00:02,000\n你好\n"

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}

func testClient(t *testing.T, bodyByPath map[string]string) *Client {
	t.Helper()
	return NewClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "www.subtitlecat.com" || req.URL.Scheme != "https" {
			return nil, fmt.Errorf("unexpected host %s", req.URL)
		}
		body, ok := bodyByPath[req.URL.RequestURI()]
		if !ok {
			return response(http.StatusNotFound, "missing fixture"), nil
		}
		return response(http.StatusOK, body), nil
	})})
}

func TestSearchReturnsOnlyExactNumberWithExistingChineseFiles(t *testing.T) {
	client := testClient(t, map[string]string{
		"/index.php?search=IPX-535": searchFixture,
		"/subs/471/IPX-535.zh.html": detailFixture,
	})
	result, err := client.Search(context.Background(), " ipx-535 ")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Checked != 1 {
		t.Fatalf("unexpected search results: %+v", result)
	}
	item := result.Items[0]
	if item.ID != "/subs/471/IPX-535.zh.html" || item.Title != "IPX-535.zh" {
		t.Fatalf("unexpected candidate: %+v", item)
	}
	if len(item.Languages) != 2 || item.Languages[0].Code != "zh-CN" || item.Languages[1].Code != "zh-TW" {
		t.Fatalf("unexpected language choices: %+v", item.Languages)
	}
}

func TestDownloadFetchesOnlySelectedSubtitleCatChineseSRT(t *testing.T) {
	client := testClient(t, map[string]string{
		"/subs/471/IPX-535.zh.html":   detailFixture,
		"/subs/471/IPX-535.zh-CN.srt": srtFixture,
	})
	result, err := client.Download(context.Background(), "IPX-535", "/subs/471/IPX-535.zh.html", "zh-CN")
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256([]byte(srtFixture))
	if string(result.Data) != srtFixture || result.Language != "zh-CN" || result.SHA256 != fmt.Sprintf("%x", want) {
		t.Fatalf("unexpected subtitle download: %+v", result)
	}
	if result.Filename != "IPX-535.zh-CN.srt" || result.SourceURL != baseURL+"/subs/471/IPX-535.zh-CN.srt" {
		t.Fatalf("unexpected source details: %+v", result)
	}
}

func TestRejectsInvalidNumberCandidateAndNonSRT(t *testing.T) {
	client := testClient(t, map[string]string{
		"/subs/471/IPX-535.zh.html":   detailFixture,
		"/subs/471/IPX-535.zh-CN.srt": "<html>not a subtitle</html>",
	})
	if _, err := client.Search(context.Background(), "../IPX-535"); err == nil {
		t.Fatal("invalid number accepted")
	}
	for _, candidate := range []string{"https://evil.example/subs/1/x.html", "/subs/../x.html", "//evil.example/subs/1/x.html"} {
		if _, err := client.Download(context.Background(), "IPX-535", candidate, "zh-CN"); err == nil {
			t.Fatalf("unsafe candidate accepted: %q", candidate)
		}
	}
	if _, err := client.Download(context.Background(), "IPX-535", "/subs/471/IPX-535.zh.html", "zh-CN"); err == nil {
		t.Fatal("non-SRT response accepted")
	}
}

func TestDownloadRejectsCandidateForAnotherNumber(t *testing.T) {
	client := testClient(t, map[string]string{})
	if _, err := client.Download(context.Background(), "IPX-535", "/subs/471/IPX-5350.zh.html", "zh-CN"); err == nil {
		t.Fatal("candidate for a neighboring code was accepted")
	}
}

func TestSearchDistinguishesNoResultsFromProviderFailure(t *testing.T) {
	client := testClient(t, map[string]string{"/index.php?search=IPX-535": "<html><body>No subtitles</body></html>"})
	result, err := client.Search(context.Background(), "IPX-535")
	if err != nil || len(result.Items) != 0 {
		t.Fatalf("unexpected empty search result: %+v, %v", result, err)
	}
	client = testClient(t, map[string]string{})
	if _, err := client.Search(context.Background(), "IPX-535"); err == nil {
		t.Fatal("provider HTTP error was hidden as an empty result")
	}
}
