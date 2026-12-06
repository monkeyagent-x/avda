package magnets

import (
	"context"
	"encoding/base32"
	"encoding/hex"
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

func TestBase32AndHexSameBTIHMergeAcrossSources(t *testing.T) {
	rawHex := "0123456789abcdef0123456789abcdef01234567"
	rawBytes, err := hex.DecodeString(rawHex)
	if err != nil {
		t.Fatal(err)
	}
	base32Hash := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(rawBytes)
	mixedBase32 := strings.ToLower(base32Hash[:10]) + base32Hash[10:]
	ns := defaultSukebeiURL + "/xmlns/nyaa"

	bt4g := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<rss><channel><item><title>ABP-123 HD</title><link>magnet:?xt=urn:btih:` + mixedBase32 + `&amp;dn=ABP-123</link><description><![CDATA[ABP-123 HD<br>2.5GB]]></description></item></channel></rss>`))
	}))
	defer bt4g.Close()

	sukebei := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<rss xmlns:nyaa="` + ns + `"><channel><item><title>ABP-123 Sub</title><guid>` + defaultSukebeiURL + `/view/42</guid><nyaa:seeders>12</nyaa:seeders><nyaa:infoHash>` + strings.ToUpper(rawHex) + `</nyaa:infoHash><nyaa:size>2.5 GiB</nyaa:size></item></channel></rss>`))
	}))
	defer sukebei.Close()

	client := NewClient(nil)
	client.bt4gURL = bt4g.URL
	client.sukebeiURL = sukebei.URL

	result, err := client.Search(context.Background(), "abp-123")
	if err != nil {
		t.Fatal(err)
	}
	if result.Number != "ABP-123" || len(result.Items) != 1 {
		t.Fatalf("expected 1 merged hit for Base32+Hex BTIH, got %+v", result)
	}
	hit := result.Items[0]
	if hit.InfoHash != rawHex || hit.ID != rawHex {
		t.Fatalf("expected canonical hex %s, got hash=%s id=%s", rawHex, hit.InfoHash, hit.ID)
	}
	if len(hit.Sources) != 2 || hit.Sources[0].ID != "bt4g" || hit.Sources[1].ID != "sukebei" {
		t.Fatalf("expected both sources merged, got %+v", hit.Sources)
	}
	if hit.Seeders == nil || *hit.Seeders != 12 {
		t.Fatalf("expected higher seeder count 12, got %+v", hit.Seeders)
	}
}

func TestDifferentBTIHSameTitleAndBoundaryNonOverlap(t *testing.T) {
	hashA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	hashB := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	hashOther := "cccccccccccccccccccccccccccccccccccccccc"
	ns := defaultSukebeiURL + "/xmlns/nyaa"

	bt4g := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<rss><channel>
<item><title>ABP-123</title><link>magnet:?xt=urn:btih:` + hashA + `</link><description><![CDATA[ABP-123<br>1.5GB]]></description></item>
<item><title>ABP-123</title><link>magnet:?xt=urn:btih:` + hashB + `</link><description><![CDATA[ABP-123<br>3.0GB]]></description></item>
<item><title>ABP-1234</title><link>magnet:?xt=urn:btih:` + hashOther + `</link><description><![CDATA[ABP-1234<br>4.0GB]]></description></item>
</channel></rss>`))
	}))
	defer bt4g.Close()

	sukebei := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<rss xmlns:nyaa="` + ns + `"><channel></channel></rss>`))
	}))
	defer sukebei.Close()

	client := NewClient(nil)
	client.bt4gURL = bt4g.URL
	client.sukebeiURL = sukebei.URL

	result, err := client.Search(context.Background(), "ABP-123")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 {
		t.Fatalf("expected 2 distinct BTIH hits (excluding ABP-1234), got %+v", result.Items)
	}
	if result.Items[0].InfoHash == result.Items[1].InfoHash {
		t.Fatalf("expected distinct info hashes, got %+v", result.Items)
	}
}

func TestMalformedEntriesSkippedWithoutDroppingValidHits(t *testing.T) {
	validHex := "1111111111222222222233333333334444444444"
	ns := defaultSukebeiURL + "/xmlns/nyaa"
	bt4gBody := []byte(`<rss><channel>
<item><title>ABP-123 missing hash</title><link>magnet:?xt=urn:btih:</link></item>
<item><title>ABP-123 short hash</title><link>magnet:?xt=urn:btih:12345</link></item>
<item><title>ABP-123 invalid chars</title><link>magnet:?xt=urn:btih:zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz</link></item>
<item><title></title><link>magnet:?xt=urn:btih:` + validHex + `</link></item>
<item><title>ABP-123 valid</title><link>magnet:?xt=urn:btih:` + validHex + `</link><description><![CDATA[ABP-123 valid<br>1.2GB]]></description></item>
</channel></rss>`)
	hits := parseBT4G(bt4gBody, numberPattern("ABP-123"))
	if len(hits) != 1 || hits[0].InfoHash != validHex {
		t.Fatalf("expected 1 valid bt4g hit after skipping malformed items, got %+v", hits)
	}

	sukebeiBody := []byte(`<rss xmlns:nyaa="` + ns + `"><channel>
<item><title>ABP-123 bad hash</title><nyaa:infoHash>not-a-valid-hash</nyaa:infoHash></item>
<item><title>ABP-123 valid</title><nyaa:infoHash>` + strings.ToUpper(validHex) + `</nyaa:infoHash><nyaa:seeders>3</nyaa:seeders><nyaa:size>1.5 GiB</nyaa:size></item>
</channel></rss>`)
	sHits := parseSukebei(sukebeiBody, numberPattern("ABP-123"))
	if len(sHits) != 1 || sHits[0].InfoHash != validHex {
		t.Fatalf("expected 1 valid sukebei hit after skipping malformed items, got %+v", sHits)
	}
}

func TestSearchEmptyAndFailureStates(t *testing.T) {
	ns := defaultSukebeiURL + "/xmlns/nyaa"
	emptyRSS := `<rss xmlns:nyaa="` + ns + `"><channel></channel></rss>`
	okBT4GRSS := `<rss><channel><item><title>ABP-123</title><link>magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567</link><description><![CDATA[ABP-123<br>1GB]]></description></item></channel></rss>`

	cases := []struct {
		name          string
		bt4gStatus    int
		bt4gBody      string
		sukebeiStatus int
		sukebeiBody   string
		wantItems     int
		wantBT4G      string
		wantSukebei   string
	}{
		{"both_empty", http.StatusOK, emptyRSS, http.StatusOK, emptyRSS, 0, "empty", "empty"},
		{"ok_and_error", http.StatusOK, okBT4GRSS, http.StatusServiceUnavailable, "", 1, "ok", "error"},
		{"empty_and_error", http.StatusOK, emptyRSS, http.StatusBadGateway, "", 0, "empty", "error"},
		{"all_error", http.StatusBadGateway, "", http.StatusServiceUnavailable, "", 0, "error", "error"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bt4g := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.bt4gStatus)
				_, _ = w.Write([]byte(tc.bt4gBody))
			}))
			defer bt4g.Close()

			sukebei := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.sukebeiStatus)
				_, _ = w.Write([]byte(tc.sukebeiBody))
			}))
			defer sukebei.Close()

			client := NewClient(nil)
			client.bt4gURL = bt4g.URL
			client.sukebeiURL = sukebei.URL

			res, err := client.Search(context.Background(), "ABP-123")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.Items == nil || len(res.Items) != tc.wantItems {
				t.Fatalf("expected %d items (non-nil), got %#v", tc.wantItems, res.Items)
			}
			if len(res.Sources) != 2 || res.Sources[0].Status != tc.wantBT4G || res.Sources[1].Status != tc.wantSukebei {
				t.Fatalf("unexpected sources: %+v", res.Sources)
			}
		})
	}
}

func TestSearchQueryPassesFreeTextKeyword(t *testing.T) {
	var bt4gQ, sukebeiQ string
	hash := "abcdef0123456789abcdef0123456789abcdef01"
	ns := defaultSukebeiURL + "/xmlns/nyaa"

	bt4g := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bt4gQ = r.URL.Query().Get("q")
		_, _ = w.Write([]byte(`<rss><channel><item><title>Sample Keyword 1080p Pack</title><link>magnet:?xt=urn:btih:` + hash + `</link><description><![CDATA[Sample Keyword 1080p<br>2GB]]></description></item></channel></rss>`))
	}))
	defer bt4g.Close()

	sukebei := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sukebeiQ = r.URL.Query().Get("q")
		_, _ = w.Write([]byte(`<rss xmlns:nyaa="` + ns + `"><channel></channel></rss>`))
	}))
	defer sukebei.Close()

	client := NewClient(nil)
	client.bt4gURL = bt4g.URL
	client.sukebeiURL = sukebei.URL

	res, err := client.SearchQuery(context.Background(), "sample keyword 1080p")
	if err != nil {
		t.Fatal(err)
	}
	if bt4gQ != "sample keyword 1080p" || sukebeiQ != "sample keyword 1080p" {
		t.Fatalf("expected keyword passed to both sources, got bt4g=%q sukebei=%q", bt4gQ, sukebeiQ)
	}
	if res.Number != "" || res.Query != "sample keyword 1080p" || len(res.Items) != 1 {
		t.Fatalf("unexpected SearchQuery result: %+v", res)
	}
}
