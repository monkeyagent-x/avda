package javdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseVideoIDAndDetailURL(t *testing.T) {
	for _, raw := range []string{"kKDKkP", "A123xyz"} {
		if got, err := ParseVideoID(raw); err != nil || string(got) != raw {
			t.Fatalf("ParseVideoID(%q) = %q, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"", "ABP-123", "https://javdb.com/v/kKDKkP", "kKDKkP?x=1", "你好", strings.Repeat("a", maxVideoIDBytes+1)} {
		if _, err := ParseVideoID(raw); err == nil {
			t.Errorf("ParseVideoID(%q) accepted invalid token", raw)
		}
	}

	if id, _, err := ParseVideoDetailURL("https://javdb.com/v/kKDKkP"); err != nil || id != "kKDKkP" {
		t.Errorf("ParseVideoDetailURL() = (%q, %v), want the explicit video ID", id, err)
	}
}

func TestSimpleListsReadsOnlyExactVideoIDThroughInjectedTransport(t *testing.T) {
	const cookie = "private-cookie-value"
	const videoID = "kKDKkP"
	fragment := `<p><label class="checkbox"><input type="checkbox" value="kKDKkP" data-list-id="KP9BO" data-action="change->list#toggle" checked="checked" /> 默认清单 <span>(246)</span></label></p><label><input type=checkbox value=kKDKkP data-list-id=SECOND /> Later</label>`
	transport := &recordingRoundTripper{roundTrip: func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case profilePath:
			return fakeHTTPResponse(req, http.StatusOK, nil, `<a href="/users/sign_out">Sign out</a>`), nil
		case simpleListsPath:
			if req.Method != http.MethodGet {
				t.Errorf("method = %q, want GET", req.Method)
			}
			if got := req.URL.Query().Get("vid"); got != videoID {
				t.Errorf("vid = %q, want exact opaque ID", got)
			}
			if got := req.Header.Get("Cookie"); got != "session="+cookie {
				t.Errorf("Cookie header = %q", got)
			}
			if got := req.Header.Get("X-Requested-With"); got != "XMLHttpRequest" {
				t.Errorf("X-Requested-With = %q", got)
			}
			body, _ := json.Marshal(map[string]string{"lists": fragment})
			return fakeHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"application/json"}}, string(body)), nil
		default:
			t.Errorf("unexpected path %q", req.URL.Path)
			return nil, errors.New("unexpected path")
		}
	}}
	manager := newActiveCookieManager(t, transport, time.Second, "session="+cookie)
	defer manager.Close()

	id, err := ParseVideoID(videoID)
	if err != nil {
		t.Fatal("ParseVideoID rejected expected opaque ID")
	}
	got := manager.SimpleLists(context.Background(), id)
	if got.Status != StatusAuthenticated || len(got.Lists) != 2 {
		t.Fatalf("SimpleLists = %#v", got)
	}
	if got.Lists[0] != (SimpleList{ID: "KP9BO", Name: "默认清单 (246)", Checked: true}) {
		t.Fatalf("first list = %#v", got.Lists[0])
	}
	if got.Lists[1] != (SimpleList{ID: "SECOND", Name: "Later", Checked: false}) {
		t.Fatalf("second list = %#v", got.Lists[1])
	}
	if transport.calls.Load() != 2 {
		t.Fatalf("transport calls = %d, want one profile check and one list query", transport.calls.Load())
	}
}

func TestSimpleListsParsesEscapedAttributesAndQuotedGreaterThan(t *testing.T) {
	fragment := `<label><input type="checkbox" value="kKDKkP" data-list-id=&quot;LIST_1&quot; data-action="change->list#toggle" checked=&quot;checked&quot; /> My &amp; List</label>`
	lists, err := parseSimpleListsHTML(fragment, VideoID("kKDKkP"))
	if err != nil {
		t.Fatal("parseSimpleListsHTML rejected escaped HTML attributes")
	}
	if len(lists) != 1 || lists[0] != (SimpleList{ID: "LIST_1", Name: "My & List", Checked: true}) {
		t.Fatalf("lists = %#v", lists)
	}
}

func TestSimpleListsClassifiesAuthenticationChallengeAndProtocolFailures(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		header     http.Header
		body       string
		want       CheckStatus
	}{
		{name: "unauthorized", statusCode: http.StatusUnauthorized, want: StatusUnauthenticated},
		{name: "login redirect", statusCode: http.StatusFound, header: http.Header{"Location": []string{"/users/sign_in"}}, want: StatusUnauthenticated},
		{name: "challenge", statusCode: http.StatusForbidden, header: http.Header{"Cf-Mitigated": []string{"challenge"}}, body: "challenge page", want: StatusChallenge},
		{name: "login page", statusCode: http.StatusOK, body: `<form action="/users/sign_in">login</form>`, want: StatusUnauthenticated},
		{name: "invalid json", statusCode: http.StatusOK, body: `not-json`, want: StatusUnexpected},
		{name: "missing lists", statusCode: http.StatusOK, body: `{}`, want: StatusUnexpected},
		{name: "empty lists", statusCode: http.StatusOK, body: `{"lists":""}`, want: StatusUnexpected},
		{name: "no recognized list checkbox", statusCode: http.StatusOK, body: `{"lists":"<p>no checkbox</p>"}`, want: StatusUnexpected},
		{name: "checkbox missing value", statusCode: http.StatusOK, body: `{"lists":"<label><input type=checkbox data-list-id=LIST1> Main</label>"}`, want: StatusUnexpected},
		{name: "checkbox value mismatch", statusCode: http.StatusOK, body: `{"lists":"<label><input type=checkbox value=otherID data-list-id=LIST1> Main</label>"}`, want: StatusUnexpected},
		{name: "malformed list html", statusCode: http.StatusOK, body: `{"lists":"<input type=checkbox data-list-id=bad!>"}`, want: StatusUnexpected},
		{name: "oversized body", statusCode: http.StatusOK, body: `{"lists":"` + strings.Repeat("x", maxSimpleListsBody) + `"}`, want: StatusUnexpected},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			transport := &recordingRoundTripper{roundTrip: func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == profilePath {
					return fakeHTTPResponse(req, http.StatusOK, nil, `<a href="/users/sign_out">Sign out</a>`), nil
				}
				return fakeHTTPResponse(req, tt.statusCode, tt.header, tt.body), nil
			}}
			manager := newActiveCookieManager(t, transport, time.Second, "session=value")
			defer manager.Close()
			result := manager.SimpleLists(context.Background(), VideoID("kKDKkP"))
			if result.Status != tt.want {
				t.Fatalf("status = %q, want %q", result.Status, tt.want)
			}
			if result.Status != StatusAuthenticated && len(result.Lists) != 0 {
				t.Fatalf("failed result contained partial list data: %#v", result.Lists)
			}
		})
	}
}

func TestSimpleListsRejectsInvalidIDAndMissingSessionWithoutRequest(t *testing.T) {
	transport := &recordingRoundTripper{roundTrip: func(req *http.Request) (*http.Response, error) {
		t.Errorf("unexpected request to %s", req.URL)
		return fakeHTTPResponse(req, http.StatusOK, nil, `{}`), nil
	}}
	manager, err := NewSessionManager(transport, time.Second)
	if err != nil {
		t.Fatal("NewSessionManager returned error")
	}
	defer manager.Close()
	if got := manager.SimpleLists(context.Background(), VideoID("ABP-123")); got.Status != StatusUnexpected {
		t.Fatalf("invalid ID status = %q", got.Status)
	}
	if got := manager.SimpleLists(context.Background(), VideoID("kKDKkP")); got.Status != StatusUnexpected {
		t.Fatalf("missing session status = %q", got.Status)
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("transport calls = %d, want 0", transport.calls.Load())
	}
}

func TestSimpleListsUsesActiveExclusiveBrowserSession(t *testing.T) {
	var cookieTransportCalls atomic.Int32
	cookieTransport := &recordingRoundTripper{roundTrip: func(req *http.Request) (*http.Response, error) {
		cookieTransportCalls.Add(1)
		return nil, errors.New("Cookie transport must not be used")
	}}
	backend := &collectionBrowserSession{roundTrip: func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == profilePath {
			return fakeHTTPResponse(req, http.StatusOK, nil, `<a href="/users/sign_out">Sign out</a>`), nil
		}
		if req.URL.Path == simpleListsPath {
			return fakeJSONResponse(req, `{"lists":"<label><input type=checkbox value=kKDKkP data-list-id=LIST1 checked> Main</label>"}`), nil
		}
		return nil, errors.New("unexpected request")
	}}
	manager, err := NewSessionManager(cookieTransport, time.Second)
	if err != nil {
		t.Fatal("NewSessionManager returned error")
	}
	defer manager.Close()
	if result := manager.ReplaceBrowserSession(context.Background(), backend); result.Status != StatusAuthenticated {
		t.Fatalf("browser login status = %q", result.Status)
	}
	result := manager.SimpleLists(context.Background(), VideoID("kKDKkP"))
	if result.Status != StatusAuthenticated || len(result.Lists) != 1 || result.Lists[0].ID != "LIST1" || !result.Lists[0].Checked {
		t.Fatalf("browser SimpleLists = %#v", result)
	}
	if cookieTransportCalls.Load() != 0 {
		t.Fatalf("Cookie transport calls = %d", cookieTransportCalls.Load())
	}
}

func TestSimpleListsHonorsTimeoutAndCancellation(t *testing.T) {
	transport := &recordingRoundTripper{roundTrip: func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == profilePath {
			return fakeHTTPResponse(req, http.StatusOK, nil, `<a href="/users/sign_out">Sign out</a>`), nil
		}
		<-req.Context().Done()
		return nil, req.Context().Err()
	}}
	manager := newActiveCookieManager(t, transport, 20*time.Millisecond, "session=value")
	defer manager.Close()
	if got := manager.SimpleLists(context.Background(), VideoID("kKDKkP")).Status; got != StatusTimeout {
		t.Fatalf("timeout status = %q", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := manager.SimpleLists(ctx, VideoID("kKDKkP")).Status; got != StatusCancelled {
		t.Fatalf("cancel status = %q", got)
	}
}

func TestParseSimpleListsRejectsAmbiguousDuplicateIDs(t *testing.T) {
	fragment := `<input type=checkbox value=kKDKkP data-list-id=LIST1 checked><input type=checkbox value=kKDKkP data-list-id=LIST1>`
	if _, err := parseSimpleListsHTML(fragment, VideoID("kKDKkP")); err == nil {
		t.Fatal("duplicate list IDs should be treated as a protocol failure")
	}
}

func newActiveCookieManager(t *testing.T, transport *recordingRoundTripper, timeout time.Duration, cookie string) *SessionManager {
	t.Helper()
	manager, err := NewSessionManager(transport, timeout)
	if err != nil {
		t.Fatal("NewSessionManager returned error")
	}
	if got := manager.ReplaceCookie(context.Background(), cookie); got.Status != StatusAuthenticated {
		manager.Close()
		t.Fatalf("test Cookie session setup status = %q", got.Status)
	}
	return manager
}

type recordingRoundTripper struct {
	roundTrip func(*http.Request) (*http.Response, error)
	calls     atomic.Int32
}

func (rt *recordingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.calls.Add(1)
	return rt.roundTrip(req)
}

type collectionBrowserSession struct {
	roundTrip func(*http.Request) (*http.Response, error)
}

func (b *collectionBrowserSession) RoundTrip(req *http.Request) (*http.Response, error) {
	return b.roundTrip(req)
}

func (b *collectionBrowserSession) Close() error { return nil }

func fakeJSONResponse(req *http.Request, body string) *http.Response {
	return fakeHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"application/json"}}, body)
}

func fakeHTTPResponse(req *http.Request, status int, header http.Header, body string) *http.Response {
	if header == nil {
		header = make(http.Header)
	}
	copyHeader := header.Clone()
	if copyHeader.Get("Content-Type") == "" && status == http.StatusOK {
		copyHeader.Set("Content-Type", "application/json")
	}
	return &http.Response{
		StatusCode: status,
		Header:     copyHeader,
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func TestParseUserListsDocumentReadsListCards(t *testing.T) {
	body := []byte(`<ul><li class="list-item columns" id="list-KP9BO"><a href="/users/list_detail?id=KP9BO"><strong class="list-name">預設清單</strong></a></li><li id="list-SECOND"><strong class="list-name">Later &amp; Soon</strong></li></ul>`)
	lists, err := parseUserListsDocument(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(lists) != 2 || lists[0].ID != "KP9BO" || lists[0].Name != "預設清單" || lists[1].ID != "SECOND" || lists[1].Name != "Later & Soon" {
		t.Fatalf("lists = %#v", lists)
	}
	if _, err := parseUserListsDocument([]byte(`<li id="list-KP9BO"><li id="list-KP9BO">`)); err == nil {
		t.Fatal("duplicate list id was accepted")
	}
}

func ExampleParseVideoID() {
	id, err := ParseVideoID("kKDKkP")
	if err != nil {
		fmt.Println("invalid")
		return
	}
	fmt.Println(id)
	// Output: kKDKkP
}
