package chromium

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"avda/internal/integrations/javdb"
)

type fakeController struct {
	request fetchRequest
	result  fetchResult
	err     error
}

func (f *fakeController) NavigateLogin(context.Context) error { return nil }
func (f *fakeController) Screenshot(context.Context) ([]byte, error) {
	return []byte("jpeg"), nil
}
func (f *fakeController) Input(context.Context, javdb.BrowserInput) error { return nil }
func (f *fakeController) Fetch(_ context.Context, req fetchRequest) (fetchResult, error) {
	f.request = req
	return f.result, f.err
}
func (f *fakeController) Close() error { return nil }

func TestAllowedJavDBURL(t *testing.T) {
	for _, raw := range []string{
		"https://javdb.com/v/abc",
		"https://www.javdb.com/v/abc",
		"https://javdb.com:443/v/abc",
	} {
		u, err := url.Parse(raw)
		if err != nil || !allowedJavDBURL(u) {
			t.Errorf("allowedJavDBURL(%q) = false, err = %v", raw, err)
		}
	}
	for _, raw := range []string{
		"http://javdb.com/v/abc",
		"https://javdb.com.evil.example/v/abc",
		"https://javdb.com:444/v/abc",
		"https://user@javdb.com/v/abc",
		"https://javdb.com/v/abc#fragment",
		"https://evil.example/",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parse %q: %v", raw, err)
		}
		if allowedJavDBURL(u) {
			t.Errorf("allowedJavDBURL(%q) = true", raw)
		}
	}
}

func TestRoundTripUsesBrowserFetchAndRejectsUnsafeRequests(t *testing.T) {
	controller := &fakeController{result: fetchResult{
		StatusCode: 200,
		StatusText: "OK",
		BodyBase64: "aGVsbG8=",
		Headers:    [][2]string{{"Content-Type", "text/plain"}, {"Set-Cookie", "secret=never-return"}},
	}}
	session := &Session{controller: controller}
	req, err := http.NewRequest(http.MethodPost, "https://javdb.com/api/list", strings.NewReader("id=abc"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := session.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "hello" || resp.StatusCode != 200 {
		t.Fatalf("response = %d %q", resp.StatusCode, body)
	}
	if resp.Header.Get("Set-Cookie") != "" {
		t.Fatal("browser cookies must not be exported as response headers")
	}
	if controller.request.URL != "https://javdb.com/api/list" || controller.request.Method != http.MethodPost {
		t.Fatalf("browser request = %#v", controller.request)
	}
	if decoded, err := base64.StdEncoding.DecodeString(controller.request.BodyBase64); err != nil || string(decoded) != "id=abc" {
		t.Fatalf("request body sent to browser = %q (%v)", decoded, err)
	}

	unsafe, _ := http.NewRequest(http.MethodGet, "https://example.org/", nil)
	if _, err := session.RoundTrip(unsafe); err != ErrUnsupportedURL {
		t.Fatalf("unsafe URL err = %v", err)
	}
	unsupported, _ := http.NewRequest(http.MethodPut, "https://javdb.com/api/list", nil)
	if _, err := session.RoundTrip(unsupported); err != ErrUnsupportedMethod {
		t.Fatalf("unsupported method err = %v", err)
	}
	cookieRequest, _ := http.NewRequest(http.MethodGet, "https://javdb.com/", nil)
	cookieRequest.Header.Set("Cookie", "session=secret")
	if _, err := session.RoundTrip(cookieRequest); err != ErrUnsupportedHeader {
		t.Fatalf("manual Cookie header err = %v", err)
	}
}

func TestRoundTripRejectsOversizedBody(t *testing.T) {
	session := &Session{controller: &fakeController{}}
	req, _ := http.NewRequest(http.MethodPost, "https://javdb.com/api", strings.NewReader(strings.Repeat("x", maxRequestBodyBytes+1)))
	if _, err := session.RoundTrip(req); err != ErrRequestTooLarge {
		t.Fatalf("oversized body err = %v", err)
	}
}

func TestClearProfileRequiresMarkerAndExclusiveLock(t *testing.T) {
	unowned := t.TempDir()
	if err := os.WriteFile(filepath.Join(unowned, "keep.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ClearProfile(unowned); err != ErrProfileNotOwned {
		t.Fatalf("unowned profile err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(unowned, "keep.txt")); err != nil {
		t.Fatalf("unowned directory changed: %v", err)
	}

	owned := filepath.Join(t.TempDir(), "profile")
	lease, err := acquireProfile(owned)
	if err != nil {
		t.Fatal(err)
	}
	if err := ClearProfile(owned); err != ErrProfileInUse {
		t.Fatalf("active profile err = %v", err)
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(owned, "Default"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(owned, "Default", "Cookies"), []byte("cookie"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ClearProfile(owned); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(owned)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("profile data was not cleared; entries = %v", entries)
	}
	for _, entry := range entries {
		if entry.Name() != profileMarkerName && entry.Name() != profileLockName {
			t.Fatalf("unexpected remaining profile entry %q", entry.Name())
		}
	}
}

func TestValidateInputBounds(t *testing.T) {
	if err := validateInput(javdb.BrowserInput{Type: "click", X: 100, Y: 100}, 1280, 900); err != nil {
		t.Fatal(err)
	}
	if err := validateInput(javdb.BrowserInput{Type: "click", X: 1280, Y: 100}, 1280, 900); err != ErrUnsupportedInput {
		t.Fatalf("out-of-bounds click err = %v", err)
	}
	if err := validateInput(javdb.BrowserInput{Type: "text", Text: strings.Repeat("x", maxBrowserInputTextBytes+1)}, 1280, 900); err != ErrUnsupportedInput {
		t.Fatalf("oversized text err = %v", err)
	}
}

func TestKeyMappingIncludesVirtualKeyCodes(t *testing.T) {
	key, code, virtualKeyCode, err := keyMapping("Delete")
	if err != nil {
		t.Fatal(err)
	}
	if key != "Delete" || code != "Delete" || virtualKeyCode != 46 {
		t.Fatalf("Delete mapping = (%q, %q, %d), want (Delete, Delete, 46)", key, code, virtualKeyCode)
	}
	_, _, virtualKeyCode, err = keyMapping("Backspace")
	if err != nil || virtualKeyCode != 8 {
		t.Fatalf("Backspace mapping = (%d, %v), want (8, nil)", virtualKeyCode, err)
	}
}
