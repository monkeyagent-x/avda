package javdb

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

const (
	removeTestVideoID = VideoID("kKDKkP")
	removeTestListID  = "LIST_1"
)

func TestRemoveFromListPreconditionsNeverWrite(t *testing.T) {
	tests := []struct {
		name      string
		fragment  string
		listID    string
		want      RemoveOutcome
		wantCalls int32
	}{
		{
			name:      "already unchecked is idempotent success",
			fragment:  removeListFragment(removeTestListID, false),
			listID:    removeTestListID,
			want:      RemoveAlreadyAbsent,
			wantCalls: 2, // Session validation and exact list pre-read.
		},
		{
			name:      "missing selected list",
			fragment:  removeListFragment("OTHER", true),
			listID:    removeTestListID,
			want:      RemoveListNotFound,
			wantCalls: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var writes atomic.Int32
			transport := &recordingRoundTripper{roundTrip: func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case profilePath:
					return fakeHTTPResponse(req, http.StatusOK, nil, `<a href="/users/sign_out">Sign out</a>`), nil
				case simpleListsPath:
					return fakeJSONResponse(req, encodeListFragment(t, tt.fragment)), nil
				case removeHomePath, removeFromListPath:
					writes.Add(1)
					return fakeHTTPResponse(req, http.StatusOK, nil, "unexpected write phase"), nil
				default:
					return nil, errors.New("unexpected request")
				}
			}}
			manager := newActiveCookieManager(t, transport, time.Second, "session=value")
			defer manager.Close()

			got := manager.RemoveFromList(context.Background(), removeTestVideoID, tt.listID)
			if got.Status != StatusAuthenticated || got.Outcome != tt.want || got.Attempted {
				t.Fatalf("RemoveFromList = %#v, want authenticated %q without attempt", got, tt.want)
			}
			if writes.Load() != 0 {
				t.Fatalf("write-phase requests = %d, want 0", writes.Load())
			}
			if calls := transport.calls.Load(); calls != tt.wantCalls {
				t.Fatalf("transport calls = %d, want %d", calls, tt.wantCalls)
			}
		})
	}
}

func TestRemoveFromListValidatesOpaqueIDsBeforeAnyRequest(t *testing.T) {
	transport := &recordingRoundTripper{roundTrip: func(req *http.Request) (*http.Response, error) {
		t.Errorf("unexpected request to %s", req.URL)
		return fakeHTTPResponse(req, http.StatusOK, nil, `<a href="/users/sign_out">Sign out</a>`), nil
	}}
	manager, err := NewSessionManager(transport, time.Second)
	if err != nil {
		t.Fatal("NewSessionManager returned an error")
	}
	defer manager.Close()
	for _, tc := range []struct {
		videoID VideoID
		listID  string
	}{
		{videoID: "ABP-123", listID: removeTestListID},
		{videoID: removeTestVideoID, listID: "bad/list"},
		{videoID: "", listID: removeTestListID},
	} {
		got := manager.RemoveFromList(context.Background(), tc.videoID, tc.listID)
		if got.Outcome != RemoveNotAttempted || got.Attempted {
			t.Fatalf("invalid input result = %#v", got)
		}
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("requests = %d, want 0", transport.calls.Load())
	}
}

func TestRemoveFromListPreReadFailureNeverWrites(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		headers    http.Header
		body       string
		want       CheckStatus
	}{
		{name: "unauthenticated", statusCode: http.StatusFound, headers: http.Header{"Location": []string{"/users/sign_in"}}, want: StatusUnauthenticated},
		{name: "challenge", statusCode: http.StatusForbidden, headers: http.Header{"Cf-Mitigated": []string{"challenge"}}, body: "challenge", want: StatusChallenge},
		{name: "protocol", statusCode: http.StatusOK, body: `not-json`, want: StatusUnexpected},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var laterRequests atomic.Int32
			transport := &recordingRoundTripper{roundTrip: func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case profilePath:
					return fakeHTTPResponse(req, http.StatusOK, nil, `<a href="/users/sign_out">Sign out</a>`), nil
				case simpleListsPath:
					return fakeHTTPResponse(req, tt.statusCode, tt.headers, tt.body), nil
				default:
					laterRequests.Add(1)
					return fakeHTTPResponse(req, http.StatusOK, nil, `<a href="/users/sign_out">Sign out</a><meta name="csrf-token" content="token">`), nil
				}
			}}
			manager := newActiveCookieManager(t, transport, time.Second, "session=value")
			defer manager.Close()

			got := manager.RemoveFromList(context.Background(), removeTestVideoID, removeTestListID)
			if got.Status != tt.want || got.Outcome != RemoveNotAttempted || got.Attempted {
				t.Fatalf("RemoveFromList = %#v, want status %q with no attempt", got, tt.want)
			}
			if laterRequests.Load() != 0 {
				t.Fatalf("requests after failed pre-read = %d, want 0", laterRequests.Load())
			}
		})
	}
}

func TestRemoveFromListSendsExactSingleMutationAndVerifiesReadback(t *testing.T) {
	const cookie = "private-cookie"
	var preReads, readbacks, posts atomic.Int32
	transport := &recordingRoundTripper{roundTrip: func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case profilePath:
			return fakeHTTPResponse(req, http.StatusOK, nil, `<a href="/users/sign_out">Sign out</a>`), nil
		case simpleListsPath:
			if req.Method != http.MethodGet || req.URL.Query().Get("vid") != string(removeTestVideoID) {
				t.Errorf("list read request = %s %s, want exact GET", req.Method, req.URL)
			}
			switch preReads.Add(1) {
			case 1:
				return fakeJSONResponse(req, encodeListFragment(t, removeListFragment(removeTestListID, true))), nil
			case 2:
				readbacks.Add(1)
				return fakeJSONResponse(req, encodeListFragment(t, removeListFragment(removeTestListID, false))), nil
			default:
				t.Errorf("unexpected extra list read")
				return fakeJSONResponse(req, encodeListFragment(t, removeListFragment(removeTestListID, false))), nil
			}
		case removeHomePath:
			if req.Method != http.MethodGet {
				t.Errorf("CSRF request method = %q, want GET", req.Method)
			}
			return fakeHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}},
				`<a href="/users/sign_out">Sign out</a><meta content="csrf&#43;token/1=" name="csrf-token">`), nil
		case removeFromListPath:
			posts.Add(1)
			if req.Method != http.MethodPost {
				t.Errorf("mutation method = %q, want POST", req.Method)
			}
			if req.Header.Get("Cookie") != "session="+cookie {
				t.Errorf("Cookie header = %q", req.Header.Get("Cookie"))
			}
			if req.Header.Get("Content-Type") != "application/json" {
				t.Errorf("Content-Type = %q", req.Header.Get("Content-Type"))
			}
			if req.Header.Get("X-CSRF-Token") != "csrf+token/1=" {
				t.Errorf("CSRF header = %q", req.Header.Get("X-CSRF-Token"))
			}
			if req.Header.Get("Referer") != "https://javdb.com/" || req.Header.Get("Origin") != "https://javdb.com" {
				t.Errorf("Referer/Origin = %q / %q", req.Header.Get("Referer"), req.Header.Get("Origin"))
			}
			if req.Header.Get("X-Requested-With") != "XMLHttpRequest" {
				t.Errorf("X-Requested-With = %q", req.Header.Get("X-Requested-With"))
			}
			var payload map[string]any
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Errorf("decode mutation body: %v", err)
			}
			want := map[string]any{"video_id": string(removeTestVideoID), "checked": false, "list_id": removeTestListID}
			if len(payload) != len(want) || payload["video_id"] != want["video_id"] || payload["checked"] != want["checked"] || payload["list_id"] != want["list_id"] {
				t.Errorf("mutation payload = %#v, want %#v", payload, want)
			}
			return fakeJSONResponse(req, `{"ok":true}`), nil
		default:
			return nil, errors.New("unexpected request")
		}
	}}
	manager := newActiveCookieManager(t, transport, time.Second, "session="+cookie)
	defer manager.Close()

	got := manager.RemoveFromList(context.Background(), removeTestVideoID, removeTestListID)
	if got != (RemoveResult{Status: StatusAuthenticated, Outcome: RemoveRemoved, Attempted: true}) {
		t.Fatalf("RemoveFromList = %#v", got)
	}
	if posts.Load() != 1 || readbacks.Load() != 1 || preReads.Load() != 2 {
		t.Fatalf("posts/readbacks/list reads = %d/%d/%d", posts.Load(), readbacks.Load(), preReads.Load())
	}
}

func TestParseCSRFMetaTokenIsStrictAndSupportsHTML(t *testing.T) {
	tests := []struct {
		name string
		html string
		want string
		ok   bool
	}{
		{name: "attribute order and entity", html: `<meta content="a&#43;b&amp;c" name="CSRF-token">`, want: "a+b&c", ok: true},
		{name: "single quote and unquoted value", html: `<META name='csrf-token' content=abc_123==>`, want: "abc_123==", ok: true},
		{name: "comment ignored", html: `<!-- <meta name="csrf-token" content="fake"> --><meta name="csrf-token" content="real">`, want: "real", ok: true},
		{name: "script markup ignored", html: `<script>const x = '<meta name="csrf-token" content="fake">';</script><meta name="csrf-token" content="real">`, want: "real", ok: true},
		{name: "script close-like prefix ignored", html: `<script>const x = '</scriptx><meta name="csrf-token" content="fake">';</script><meta name="csrf-token" content="real">`, want: "real", ok: true},
		{name: "template token ignored", html: `<template><meta name="csrf-token" content="inert"></template><meta name="csrf-token" content="real">`, want: "real", ok: true},
		{name: "duplicate tokens ambiguous", html: `<meta name="csrf-token" content="a"><meta name="csrf-token" content="b">`, ok: false},
		{name: "duplicate attribute ambiguous", html: `<meta name="csrf-token" name="csrf-token" content="a">`, ok: false},
		{name: "missing content", html: `<meta name="csrf-token">`, ok: false},
		{name: "empty content", html: `<meta name="csrf-token" content="">`, ok: false},
		{name: "header control rejected", html: `<meta name="csrf-token" content="bad&#10;value">`, ok: false},
		{name: "missing token", html: `<meta name="description" content="x">`, ok: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseCSRFMetaToken([]byte(tt.html))
			if ok != tt.ok || got != tt.want {
				t.Fatalf("parseCSRFMetaToken() = (%q, %t), want (%q, %t)", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestRemoveFromListDoesNotPostWhenCSRFPageIsUnsafe(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		headers    http.Header
		body       string
		wantStatus CheckStatus
	}{
		{name: "challenge", statusCode: http.StatusForbidden, headers: http.Header{"Cf-Mitigated": []string{"challenge"}}, body: "challenge", wantStatus: StatusChallenge},
		{name: "login", statusCode: http.StatusOK, body: `<form action="/users/sign_in">login</form>`, wantStatus: StatusUnauthenticated},
		{name: "missing token", statusCode: http.StatusOK, body: `<a href="/users/sign_out">Sign out</a>`, wantStatus: StatusUnexpected},
		{name: "ambiguous token", statusCode: http.StatusOK, body: `<a href="/users/sign_out">Sign out</a><meta name="csrf-token" content="one"><meta name="csrf-token" content="two">`, wantStatus: StatusUnexpected},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var posts atomic.Int32
			transport := &recordingRoundTripper{roundTrip: func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case profilePath:
					return fakeHTTPResponse(req, http.StatusOK, nil, `<a href="/users/sign_out">Sign out</a>`), nil
				case simpleListsPath:
					return fakeJSONResponse(req, encodeListFragment(t, removeListFragment(removeTestListID, true))), nil
				case removeHomePath:
					return fakeHTTPResponse(req, tt.statusCode, tt.headers, tt.body), nil
				case removeFromListPath:
					posts.Add(1)
					return fakeJSONResponse(req, `{}`), nil
				default:
					return nil, errors.New("unexpected request")
				}
			}}
			manager := newActiveCookieManager(t, transport, time.Second, "session=value")
			defer manager.Close()
			got := manager.RemoveFromList(context.Background(), removeTestVideoID, removeTestListID)
			if got.Status != tt.wantStatus || got.Outcome != RemoveNotAttempted || got.Attempted {
				t.Fatalf("RemoveFromList = %#v, want status %q without attempt", got, tt.wantStatus)
			}
			if posts.Load() != 0 {
				t.Fatalf("POST count = %d, want 0", posts.Load())
			}
		})
	}
}

func TestRemoveFromListUncertainWhenReadbackDoesNotVerifyRemoval(t *testing.T) {
	tests := []struct {
		name     string
		readback func(*http.Request) *http.Response
		want     CheckStatus
	}{
		{name: "still checked", readback: func(req *http.Request) *http.Response {
			return fakeJSONResponse(req, encodeListFragment(t, removeListFragment(removeTestListID, true)))
		}, want: StatusAuthenticated},
		{name: "challenge", readback: func(req *http.Request) *http.Response {
			return fakeHTTPResponse(req, http.StatusForbidden, http.Header{"Cf-Mitigated": []string{"challenge"}}, "challenge")
		}, want: StatusChallenge},
		{name: "unauthenticated", readback: func(req *http.Request) *http.Response {
			return fakeHTTPResponse(req, http.StatusFound, http.Header{"Location": []string{"/users/sign_in"}}, "")
		}, want: StatusUnauthenticated},
		{name: "protocol error", readback: func(req *http.Request) *http.Response {
			return fakeJSONResponse(req, `not-json`)
		}, want: StatusUnexpected},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var listReads atomic.Int32
			var posts atomic.Int32
			transport := &recordingRoundTripper{roundTrip: func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case profilePath:
					return fakeHTTPResponse(req, http.StatusOK, nil, `<a href="/users/sign_out">Sign out</a>`), nil
				case simpleListsPath:
					if listReads.Add(1) == 1 {
						return fakeJSONResponse(req, encodeListFragment(t, removeListFragment(removeTestListID, true))), nil
					}
					return tt.readback(req), nil
				case removeHomePath:
					return fakeHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, `<a href="/users/sign_out">Sign out</a><meta name="csrf-token" content="token">`), nil
				case removeFromListPath:
					posts.Add(1)
					return fakeJSONResponse(req, `{}`), nil
				default:
					return nil, errors.New("unexpected request")
				}
			}}
			manager := newActiveCookieManager(t, transport, time.Second, "session=value")
			defer manager.Close()

			got := manager.RemoveFromList(context.Background(), removeTestVideoID, removeTestListID)
			if got.Outcome != RemoveUncertain || got.Status != tt.want || !got.Attempted {
				t.Fatalf("RemoveFromList = %#v, want uncertain attempted with status %q", got, tt.want)
			}
			if posts.Load() != 1 {
				t.Fatalf("POST count = %d, want exactly one", posts.Load())
			}
		})
	}
}

func TestRemoveFromListCancellationBeforePostIsNotAttempted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	transport := &recordingRoundTripper{roundTrip: func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case profilePath:
			return fakeHTTPResponse(req, http.StatusOK, nil, `<a href="/users/sign_out">Sign out</a>`), nil
		case simpleListsPath:
			return fakeJSONResponse(req, encodeListFragment(t, removeListFragment(removeTestListID, true))), nil
		case removeHomePath:
			cancel()
			return fakeHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, `<a href="/users/sign_out">Sign out</a><meta name="csrf-token" content="token">`), nil
		case removeFromListPath:
			t.Error("POST dispatched after context cancellation")
			return fakeJSONResponse(req, `{}`), nil
		default:
			return nil, errors.New("unexpected request")
		}
	}}
	manager := newActiveCookieManager(t, transport, time.Second, "session=value")
	defer manager.Close()

	got := manager.RemoveFromList(ctx, removeTestVideoID, removeTestListID)
	if got.Status != StatusCancelled || got.Outcome != RemoveNotAttempted || got.Attempted {
		t.Fatalf("RemoveFromList = %#v", got)
	}
}

func TestRemoveFromListPostTimeoutIsUncertainAndNotRetried(t *testing.T) {
	var posts atomic.Int32
	var listReads atomic.Int32
	transport := &recordingRoundTripper{roundTrip: func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case profilePath:
			return fakeHTTPResponse(req, http.StatusOK, nil, `<a href="/users/sign_out">Sign out</a>`), nil
		case simpleListsPath:
			listReads.Add(1)
			return fakeJSONResponse(req, encodeListFragment(t, removeListFragment(removeTestListID, true))), nil
		case removeHomePath:
			return fakeHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, `<a href="/users/sign_out">Sign out</a><meta name="csrf-token" content="token">`), nil
		case removeFromListPath:
			posts.Add(1)
			<-req.Context().Done()
			return nil, req.Context().Err()
		default:
			return nil, errors.New("unexpected request")
		}
	}}
	manager := newActiveCookieManager(t, transport, 25*time.Millisecond, "session=value")
	defer manager.Close()

	got := manager.RemoveFromList(context.Background(), removeTestVideoID, removeTestListID)
	if got.Status != StatusTimeout || got.Outcome != RemoveUncertain || !got.Attempted {
		t.Fatalf("RemoveFromList = %#v, want uncertain attempted timeout", got)
	}
	if posts.Load() != 1 {
		t.Fatalf("POST calls = %d, want exactly one", posts.Load())
	}
	if listReads.Load() != 2 {
		t.Fatalf("list reads = %d, want pre-read and timeout readback", listReads.Load())
	}
}

func TestRemoveFromListTransportErrorStillUsesConclusiveReadback(t *testing.T) {
	var listReads atomic.Int32
	var posts atomic.Int32
	transport := &recordingRoundTripper{roundTrip: func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case profilePath:
			return fakeHTTPResponse(req, http.StatusOK, nil, `<a href="/users/sign_out">Sign out</a>`), nil
		case simpleListsPath:
			checked := listReads.Add(1) == 1
			return fakeJSONResponse(req, encodeListFragment(t, removeListFragment(removeTestListID, checked))), nil
		case removeHomePath:
			return fakeHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, `<a href="/users/sign_out">Sign out</a><meta name="csrf-token" content="token">`), nil
		case removeFromListPath:
			posts.Add(1)
			return nil, errors.New("connection ended after dispatch")
		default:
			return nil, errors.New("unexpected request")
		}
	}}
	manager := newActiveCookieManager(t, transport, time.Second, "session=value")
	defer manager.Close()

	got := manager.RemoveFromList(context.Background(), removeTestVideoID, removeTestListID)
	if got != (RemoveResult{Status: StatusAuthenticated, Outcome: RemoveRemoved, Attempted: true}) {
		t.Fatalf("RemoveFromList = %#v, want verified removal despite POST transport error", got)
	}
	if posts.Load() != 1 || listReads.Load() != 2 {
		t.Fatalf("POSTs/list reads = %d/%d, want one POST and two reads", posts.Load(), listReads.Load())
	}
}

func TestRemoveFromListHoldsOperationGateAcrossMutation(t *testing.T) {
	rootEntered := make(chan struct{})
	releaseRoot := make(chan struct{})
	closed := make(chan struct{}, 1)
	var listReads atomic.Int32
	backend := &collectionBrowserSession{roundTrip: func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case profilePath:
			return fakeHTTPResponse(req, http.StatusOK, nil, `<a href="/users/sign_out">Sign out</a>`), nil
		case simpleListsPath:
			checked := listReads.Add(1) == 1
			return fakeJSONResponse(req, encodeListFragment(t, removeListFragment(removeTestListID, checked))), nil
		case removeHomePath:
			close(rootEntered)
			<-releaseRoot
			return fakeHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, `<a href="/users/sign_out">Sign out</a><meta name="csrf-token" content="token">`), nil
		case removeFromListPath:
			return fakeJSONResponse(req, `{}`), nil
		default:
			return nil, errors.New("unexpected request")
		}
	}}
	manager, err := NewSessionManager(nil, time.Second)
	if err != nil {
		t.Fatal("NewSessionManager returned an error")
	}
	if got := manager.ReplaceBrowserSession(context.Background(), &closeObservedBrowser{BrowserSession: backend, closed: closed}); got.Status != StatusAuthenticated {
		t.Fatalf("ReplaceBrowserSession status = %q", got.Status)
	}

	removeDone := make(chan RemoveResult, 1)
	go func() {
		removeDone <- manager.RemoveFromList(context.Background(), removeTestVideoID, removeTestListID)
	}()
	select {
	case <-rootEntered:
	case <-time.After(time.Second):
		t.Fatal("remove did not reach CSRF page")
	}

	clearDone := make(chan struct{})
	go func() {
		manager.Clear()
		close(clearDone)
	}()
	select {
	case <-clearDone:
		t.Fatal("Clear completed while mutation held the operation gate")
	case <-closed:
		t.Fatal("browser session closed while mutation held the operation gate")
	case <-time.After(20 * time.Millisecond):
	}

	close(releaseRoot)
	select {
	case got := <-removeDone:
		if got.Outcome != RemoveRemoved || !got.Attempted {
			t.Fatalf("RemoveFromList = %#v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("remove did not finish after CSRF response was released")
	}
	select {
	case <-clearDone:
	case <-time.After(time.Second):
		t.Fatal("Clear did not proceed after mutation completed")
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("browser backend was not closed by Clear")
	}
	manager.Close()
}

type closeObservedBrowser struct {
	BrowserSession
	closed chan<- struct{}
}

func (b *closeObservedBrowser) Close() error {
	select {
	case b.closed <- struct{}{}:
	default:
	}
	return b.BrowserSession.Close()
}

func removeListFragment(id string, checked bool) string {
	checkedAttr := ""
	if checked {
		checkedAttr = ` checked="checked"`
	}
	return `<label><input type="checkbox" value="kKDKkP" data-list-id="` + id + `"` + checkedAttr + `> My list</label>`
}

func encodeListFragment(t *testing.T, fragment string) string {
	t.Helper()
	body, err := json.Marshal(map[string]string{"lists": fragment})
	if err != nil {
		t.Fatal("marshal fake list response")
	}
	return string(body)
}
