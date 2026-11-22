package magnets

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestTitleMatchRequiresTheWorkNumber(t *testing.T) {
	matcher := numberPattern("SSIS-001")
	for _, title := range []string{"SSIS-001", "prefix SSIS001 suffix", "[SSIS-001]", "SSIS-001-C"} {
		if !matcher.matches(title) {
			t.Fatalf("expected match: %s", title)
		}
	}
	for _, title := range []string{"SSIS-0010", "SSIS-1001", "XSSIS-001", "ABC-123"} {
		if matcher.matches(title) {
			t.Fatalf("expected rejection: %s", title)
		}
	}
	longer := numberPattern("FC2-PPV-123456")
	if !longer.matches("FC2PPV123456") || longer.matches("FC2-PPV-1234567") {
		t.Fatal("multi-part number boundaries failed")
	}
}

func TestParseBT4GKeepsMatchingMagnets(t *testing.T) {
	body := []byte(`<rss version="2.0"><channel>
<item><title>SSIS-001 sample</title><link>magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&amp;dn=SSIS-001</link><guid>https://bt4gprx.com/magnet/abc</guid><pubDate>Sun,13 Sep 2026 01:50:42 -0000</pubDate><description><![CDATA[SSIS-001 sample<br>1.25GB<br>Video]]></description></item>
<item><title>SSIS-0010 other</title><link>magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&amp;dn=nope</link><description><![CDATA[SSIS-0010<br>2GB]]></description></item>
<item><title>SSIS-001 bad</title><link>javascript:alert(1)</link></item>
</channel></rss>`)
	hits := parseBT4G(body, numberPattern("SSIS-001"))
	if len(hits) != 1 || hits[0].InfoHash != "0123456789abcdef0123456789abcdef01234567" || hits[0].Size != "1.25GB" || hits[0].SizeBytes == 0 || hits[0].Published == "" || hits[0].PageURL == "" {
		t.Fatalf("unexpected bt4g hits: %+v", hits)
	}
}

func TestParseSukebeiBuildsMagnetFromInfoHash(t *testing.T) {
	body := []byte(`<rss xmlns:nyaa="https://sukebei.nyaa.si/xmlns/nyaa" version="2.0"><channel><item>
<title>[Sub] SSIS-001</title><guid>https://sukebei.nyaa.si/view/1</guid><pubDate>Thu, 03 Feb 2022 14:26:30 -0000</pubDate>
<nyaa:seeders>4</nyaa:seeders><nyaa:infoHash>0123456789ABCDEF0123456789ABCDEF01234567</nyaa:infoHash><nyaa:size>1.2 GiB</nyaa:size>
</item></channel></rss>`)
	hits := parseSukebei(body, numberPattern("SSIS-001"))
	if len(hits) != 1 || hits[0].Seeders == nil || *hits[0].Seeders != 4 || !strings.Contains(hits[0].Magnet, "xt=urn:btih:0123456789abcdef0123456789abcdef01234567") || !strings.Contains(hits[0].Magnet, "&tr=") {
		t.Fatalf("unexpected sukebei hits: %+v", hits)
	}
}

func TestSearchMergesHashesAndKeepsSourceErrors(t *testing.T) {
	hash := "0123456789abcdef0123456789abcdef01234567"
	bt4g := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") != "SSIS-001" || r.URL.Query().Get("page") != "rss" {
			t.Errorf("unexpected bt4g query %s", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`<rss><channel><item><title>SSIS-001</title><link>magnet:?xt=urn:btih:` + hash + `&amp;dn=SSIS-001</link><description><![CDATA[SSIS-001<br>1GB]]></description></item></channel></rss>`))
	}))
	defer bt4g.Close()
	sukebei := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<rss xmlns:nyaa="https://sukebei.nyaa.si/xmlns/nyaa"><channel><item><title>SSIS-001 sub</title><guid>https://sukebei.nyaa.si/view/9</guid><nyaa:seeders>8</nyaa:seeders><nyaa:infoHash>` + hash + `</nyaa:infoHash><nyaa:size>1 GiB</nyaa:size></item></channel></rss>`))
	}))
	defer sukebei.Close()
	client := NewClient(nil)
	client.bt4gURL = bt4g.URL
	client.sukebeiURL = sukebei.URL
	result, err := client.Search(context.Background(), "ssis-001")
	if err != nil {
		t.Fatal(err)
	}
	if result.Number != "SSIS-001" || len(result.Items) != 1 || len(result.Items[0].Sources) != 2 || result.Items[0].Seeders == nil || *result.Items[0].Seeders != 8 {
		t.Fatalf("unexpected merged result: %+v", result)
	}
	if !strings.Contains(result.Items[0].Magnet, "&tr=") {
		t.Fatalf("merged magnet lost trackers: %s", result.Items[0].Magnet)
	}
	if len(result.Sources) != 2 || result.Sources[0].Status != "ok" || result.Sources[1].Status != "ok" {
		t.Fatalf("unexpected source statuses: %+v", result.Sources)
	}
	failed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failed.Close()
	client.sukebeiURL = failed.URL
	result, err = client.Search(context.Background(), "SSIS-001")
	if err != nil || len(result.Items) != 1 || result.Sources[1].Status != "error" || result.Sources[1].Error == "" {
		t.Fatalf("source failure was not isolated: %+v %v", result.Sources, err)
	}
}

func TestLiveIndexesReturnMagnets(t *testing.T) {
	if os.Getenv("MAGNET_LIVE") == "" {
		t.Skip("set MAGNET_LIVE=1 to query the public indexes")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	result, err := NewClient(nil).Search(ctx, "SSIS-001")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("items=%d", len(result.Items))
	okSources := 0
	for _, source := range result.Sources {
		t.Logf("source=%s status=%s count=%d err=%s", source.ID, source.Status, source.Count, source.Error)
		if source.Status == "ok" {
			okSources++
		}
	}
	if okSources == 0 || len(result.Items) == 0 {
		t.Fatal("no live magnet results")
	}
	for _, item := range result.Items {
		if _, _, ok := parseMagnet(item.Magnet); !ok || item.InfoHash == "" || !numberPattern("SSIS-001").matches(item.Title) {
			t.Fatalf("invalid live hit hash=%s", item.InfoHash)
		}
	}
}

func TestSearchRejectsInvalidNumber(t *testing.T) {
	client := NewClient(nil)
	if _, err := client.Search(context.Background(), "not a number"); err == nil {
		t.Fatal("expected invalid number")
	}
}
