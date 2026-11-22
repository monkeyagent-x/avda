package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"avda/internal/integrations/javdb"
)

const javdbVideoListsURL = "/api/v1/integrations/javdb/video-lists"

func TestJavDBVideoListsUsesExactDetailURLAndReturnsRedactedLists(t *testing.T) {
	const secret = "private-cookie-secret"
	var listCalls atomic.Int32
	transport := javdbRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/users/profile" {
			return javdbResponse(req, http.StatusOK, `<a href="/users/sign_out">Sign out</a>`), nil
		}
		if req.URL.Path != "/users/simple_lists" || req.URL.Query().Get("vid") != "db123" {
			t.Errorf("unexpected list lookup target: %s", req.URL.Redacted())
		}
		if got := req.Header.Get("Cookie"); got != "session="+secret {
			t.Errorf("expected imported Cookie on exact list request")
		}
		listCalls.Add(1)
		return javdbResponse(req, http.StatusOK, `{"lists":"<label><input type=\"checkbox\" data-list-id=\"list1\" data-list-name=\"预设清单\" value=\"db123\" checked></label><input type=\"checkbox\" data-list-id=\"list2\" data-list-name=\"稍后看\" value=\"db123\">"}`), nil
	})
	manager, err := javdb.NewSessionManager(transport, time.Second)
	if err != nil {
		t.Fatal("could not create JavDB session manager")
	}
	t.Cleanup(manager.Close)
	if result := manager.ReplaceCookie(context.Background(), "session="+secret); result.Status != javdb.StatusAuthenticated {
		t.Fatalf("test session was not authenticated: %s", result.Status)
	}

	h := testServer(t, Options{JavDB: manager})
	response := localJavDBPost(h, javdbVideoListsURL, `{"video_url":"https://javdb.com/v/db123"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("video list lookup status=%d body=%s", response.Code, response.Body.String())
	}
	var got javdbVideoListsResponse
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.VideoID != "db123" || got.VideoURL != "https://javdb.com/v/db123" || got.Status != string(javdb.StatusAuthenticated) {
		t.Fatalf("unexpected response identity/status: %#v", got)
	}
	if len(got.Lists) != 2 || got.Lists[0] != (javdb.SimpleList{ID: "list1", Name: "预设清单", Checked: true}) || got.Lists[1] != (javdb.SimpleList{ID: "list2", Name: "稍后看", Checked: false}) {
		t.Fatalf("unexpected list snapshot: %#v", got.Lists)
	}
	if listCalls.Load() != 1 {
		t.Fatalf("expected one exact list request, got %d", listCalls.Load())
	}
	if strings.Contains(response.Body.String(), secret) || strings.Contains(response.Body.String(), "<input") {
		t.Fatal("response exposed credentials or upstream HTML")
	}
}

func TestJavDBVideoListsRejectsMalformedURLWithoutRequest(t *testing.T) {
	var listCalls atomic.Int32
	manager, err := javdb.NewSessionManager(javdbRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/users/profile" {
			return javdbResponse(req, http.StatusOK, `<a href="/users/sign_out">Sign out</a>`), nil
		}
		listCalls.Add(1)
		return javdbResponse(req, http.StatusOK, `{"lists":""}`), nil
	}), time.Second)
	if err != nil {
		t.Fatal("could not create JavDB session manager")
	}
	t.Cleanup(manager.Close)
	if result := manager.ReplaceCookie(context.Background(), "session=secret"); result.Status != javdb.StatusAuthenticated {
		t.Fatalf("test session was not authenticated: %s", result.Status)
	}
	before := listCalls.Load()

	h := testServer(t, Options{JavDB: manager})
	badURL := "https://javdb.com/v/db123?redirect=private-value"
	response := localJavDBPost(h, javdbVideoListsURL, `{"video_url":"`+badURL+`"}`)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"invalid_javdb_video_url"`) {
		t.Fatalf("malformed URL should return sanitized 400: %d %s", response.Code, response.Body.String())
	}
	if listCalls.Load() != before {
		t.Fatal("malformed URL caused a JavDB list request")
	}
	if strings.Contains(response.Body.String(), "private-value") || strings.Contains(response.Body.String(), badURL) {
		t.Fatal("malformed URL was echoed in the error response")
	}
}

func TestJavDBVideoListsReturnsOnlyUnauthenticatedOrChallengeClassification(t *testing.T) {
	for _, tc := range []struct {
		name       string
		statusCode int
		body       string
		want       javdb.CheckStatus
	}{
		{name: "unauthenticated", statusCode: http.StatusUnauthorized, body: "private upstream detail", want: javdb.StatusUnauthenticated},
		{name: "challenge", statusCode: http.StatusForbidden, body: "Just a moment... cf-challenge private upstream detail", want: javdb.StatusChallenge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager, err := javdb.NewSessionManager(javdbRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/users/profile" {
					return javdbResponse(req, http.StatusOK, `<a href="/users/sign_out">Sign out</a>`), nil
				}
				return javdbResponse(req, tc.statusCode, tc.body), nil
			}), time.Second)
			if err != nil {
				t.Fatal("could not create JavDB session manager")
			}
			t.Cleanup(manager.Close)
			if result := manager.ReplaceCookie(context.Background(), "session=secret"); result.Status != javdb.StatusAuthenticated {
				t.Fatalf("test session was not authenticated: %s", result.Status)
			}

			h := testServer(t, Options{JavDB: manager})
			response := localJavDBPost(h, javdbVideoListsURL, `{"video_url":"https://javdb.com/v/db123"}`)
			if response.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			var got javdbVideoListsResponse
			if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.Status != string(tc.want) || got.Lists == nil || len(got.Lists) != 0 {
				t.Fatalf("unexpected classified response: %#v", got)
			}
			if strings.Contains(response.Body.String(), tc.body) || strings.Contains(response.Body.String(), "secret") {
				t.Fatal("response exposed upstream details or credentials")
			}
		})
	}
}

func TestJavDBVideoListsRequiresSecureTransportAndManager(t *testing.T) {
	var listCalls atomic.Int32
	manager, err := javdb.NewSessionManager(javdbRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/users/profile" {
			return javdbResponse(req, http.StatusOK, `<a href="/users/sign_out">Sign out</a>`), nil
		}
		listCalls.Add(1)
		return javdbResponse(req, http.StatusOK, `{"lists":""}`), nil
	}), time.Second)
	if err != nil {
		t.Fatal("could not create JavDB session manager")
	}
	t.Cleanup(manager.Close)
	if result := manager.ReplaceCookie(context.Background(), "session=secret"); result.Status != javdb.StatusAuthenticated {
		t.Fatalf("test session was not authenticated: %s", result.Status)
	}

	h := testServer(t, Options{JavDB: manager})
	request := httptest.NewRequest(http.MethodPost, javdbVideoListsURL, strings.NewReader(`{"video_url":"https://javdb.com/v/db123"}`))
	request.RemoteAddr = "192.0.2.9:43100"
	request.Host = "media.example.com"
	blocked := httptest.NewRecorder()
	h.ServeHTTP(blocked, request)
	if blocked.Code != http.StatusOK || listCalls.Load() == 0 {
		t.Fatalf("plain HTTP list read status=%d calls=%d body=%s", blocked.Code, listCalls.Load(), blocked.Body.String())
	}
	if strings.Contains(blocked.Body.String(), "secret") {
		t.Fatal("list response leaked credentials")
	}

	noManager := testServer(t, Options{})
	missing := localJavDBPost(noManager, javdbVideoListsURL, `{"video_url":"https://javdb.com/v/db123"}`)
	if missing.Code != http.StatusServiceUnavailable || !strings.Contains(missing.Body.String(), `"javdb_unavailable"`) {
		t.Fatalf("missing manager should return 503: %d %s", missing.Code, missing.Body.String())
	}
}

func localJavDBPost(h http.Handler, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.RemoteAddr = "127.0.0.1:43100"
	request.Host = "127.0.0.1:8787"
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	return response
}
