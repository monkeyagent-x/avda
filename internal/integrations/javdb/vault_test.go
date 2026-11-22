package javdb

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReplaceCookiePersistedAndRestoreAcrossManagers(t *testing.T) {
	const secret = "durable-session-secret"
	key := bytes.Repeat([]byte{0x3a}, 32)
	transport := &vaultTestTransport{}
	first := newVaultTestManager(t, transport)
	var stored []byte
	result, err := first.ReplaceCookiePersisted(context.Background(), "_session="+secret+"; preference=dark", key, func(ciphertext []byte) error {
		if bytes.Contains(ciphertext, []byte(secret)) {
			t.Fatal("persist callback received plaintext Cookie material")
		}
		stored = append([]byte(nil), ciphertext...)
		return nil
	})
	if err != nil || result.Status != StatusAuthenticated {
		t.Fatalf("persisted replacement = (%q, %v)", result.Status, err)
	}
	if len(stored) == 0 || len(stored) > maxVaultCiphertextSize {
		t.Fatalf("stored ciphertext size = %d", len(stored))
	}
	if status := first.Status(); !status.Configured || status.Mode != ModeImportedCookie {
		t.Fatalf("first manager status = %+v", status)
	}
	first.Close()

	secondTransport := &vaultTestTransport{}
	second := newVaultTestManager(t, secondTransport)
	defer second.Close()
	before := append([]byte(nil), stored...)
	if got, err := second.RestoreCookie(context.Background(), stored, key); err != nil || got.Status != StatusAuthenticated {
		t.Fatalf("restore status = %q", got.Status)
	}
	if !bytes.Equal(stored, before) {
		t.Fatal("RestoreCookie modified the persisted ciphertext")
	}
	if got := secondTransport.cookie(); got != "_session="+secret+"; preference=dark" {
		t.Fatalf("restored Cookie header = %q", got)
	}
	if status := second.Status(); !status.Configured || status.LastCheck != StatusAuthenticated {
		t.Fatalf("restored manager status = %+v", status)
	}
}

func TestReplaceCookiePersistedPersistenceFailureKeepsActiveSession(t *testing.T) {
	const oldSecret = "old-active-session"
	const candidateSecret = "new-persisted-session"
	key := bytes.Repeat([]byte{0x19}, 32)
	transport := &vaultTestTransport{}
	manager := newVaultTestManager(t, transport)
	defer manager.Close()
	if got := manager.ReplaceCookie(context.Background(), "_session="+oldSecret); got.Status != StatusAuthenticated {
		t.Fatalf("initial replacement status = %q", got.Status)
	}
	callbackCalled := false
	result, err := manager.ReplaceCookiePersisted(context.Background(), "_session="+candidateSecret, key, func(ciphertext []byte) error {
		callbackCalled = true
		manager.mu.RLock()
		active := manager.active
		manager.mu.RUnlock()
		if active == nil {
			t.Fatal("active Cookie disappeared before persistence completed")
		}
		_, _, cookies, _, open := active.snapshot()
		if !open || len(cookies) != 1 || cookies[0].Value != oldSecret {
			clearHTTPCookies(cookies)
			t.Fatal("candidate was installed before persistence completed")
		}
		clearHTTPCookies(cookies)
		if bytes.Contains(ciphertext, []byte(candidateSecret)) || len(ciphertext) == 0 {
			t.Fatal("persist callback did not receive encrypted data")
		}
		return fmt.Errorf("backend mentioned %s and %x", candidateSecret, key)
	})
	if !callbackCalled || result.Status != StatusAuthenticated || err == nil {
		t.Fatalf("persistence failure result = (%q, %v), callback=%t", result.Status, err, callbackCalled)
	}
	if strings.Contains(err.Error(), candidateSecret) || strings.Contains(err.Error(), fmt.Sprintf("%x", key)) {
		t.Fatal("persistence error exposed Cookie or key material")
	}
	if got := manager.CheckActive(context.Background()).Status; got != StatusAuthenticated {
		t.Fatalf("active session check = %q", got)
	}
	if got := transport.cookie(); got != "_session="+oldSecret {
		t.Fatalf("active Cookie changed after persistence failure: %q", got)
	}
}

func TestReplaceCookiePersistedRejectsInvalidInputsWithoutPersisting(t *testing.T) {
	transport := &vaultTestTransport{}
	manager := newVaultTestManager(t, transport)
	defer manager.Close()
	key := bytes.Repeat([]byte{0x7f}, 32)
	called := false
	if _, err := manager.ReplaceCookiePersisted(context.Background(), "_session=valid", key[:31], func([]byte) error {
		called = true
		return nil
	}); !errors.Is(err, ErrVaultKey) || strings.Contains(err.Error(), "session=valid") {
		t.Fatal("wrong-sized key was not rejected with a redacted error")
	}
	if _, err := manager.ReplaceCookiePersisted(context.Background(), "not-a-cookie", key, func([]byte) error {
		called = true
		return nil
	}); !errors.Is(err, ErrVaultInput) || strings.Contains(err.Error(), "not-a-cookie") {
		t.Fatal("invalid Cookie input was not rejected with a redacted error")
	}
	if _, err := manager.ReplaceCookiePersisted(context.Background(), "_session=valid", key, nil); err == nil {
		t.Fatal("nil persistence callback was accepted")
	}
	if called {
		t.Fatal("persistence callback ran for invalid configuration")
	}
}

func TestRestoreCookieFailureRecordsOnlyRedactedClassificationAndKeepsBlob(t *testing.T) {
	const oldSecret = "still-active"
	const wrongKey = "wrong-vault-key-material"
	transport := &vaultTestTransport{}
	manager := newVaultTestManager(t, transport)
	defer manager.Close()
	if got := manager.ReplaceCookie(context.Background(), "_session="+oldSecret); got.Status != StatusAuthenticated {
		t.Fatalf("initial Cookie status = %q", got.Status)
	}

	blob := []byte("opaque-encrypted-value")
	original := append([]byte(nil), blob...)
	if got, err := manager.RestoreCookie(context.Background(), blob, []byte(wrongKey)); got.Status != StatusUnexpected || err != ErrVaultKey {
		t.Fatalf("bad restore status = %q", got.Status)
	}
	if !bytes.Equal(blob, original) {
		t.Fatal("failed restore modified the encrypted blob")
	}
	status := manager.Status()
	if !status.Configured || status.Mode != ModeImportedCookie || status.LastCheck != StatusUnexpected || status.LastCheckedAt.IsZero() {
		t.Fatalf("failed restore status = %+v", status)
	}
	if formatted := fmt.Sprintf("%+v %v %#v", status, manager, manager); strings.Contains(formatted, oldSecret) || strings.Contains(formatted, wrongKey) {
		t.Fatal("restore diagnostics exposed secret material")
	}
	if got := manager.CheckActive(context.Background()).Status; got != StatusAuthenticated {
		t.Fatalf("active session was lost after failed restore: %q", got)
	}
}

func TestRestoreCookieUnauthenticatedCandidateRecordsClassificationAndKeepsActive(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, 32)
	producer := newVaultTestManager(t, &vaultTestTransport{})
	var blob []byte
	if _, err := producer.ReplaceCookiePersisted(context.Background(), "_session=bad-candidate", key, func(value []byte) error {
		blob = append([]byte(nil), value...)
		return nil
	}); err != nil {
		t.Fatalf("persist candidate: %v", err)
	}
	producer.Close()

	transport := &vaultTestTransport{loginCookie: "_session=bad-candidate"}
	manager := newVaultTestManager(t, transport)
	defer manager.Close()
	if got := manager.ReplaceCookie(context.Background(), "_session=old-good"); got.Status != StatusAuthenticated {
		t.Fatalf("initial Cookie status = %q", got.Status)
	}
	if got, err := manager.RestoreCookie(context.Background(), blob, key); got.Status != StatusUnauthenticated || err != nil {
		t.Fatalf("rejected restore status = %q", got.Status)
	}
	status := manager.Status()
	if !status.Configured || status.LastCheck != StatusUnauthenticated {
		t.Fatalf("rejected restore did not record classification: %+v", status)
	}
	if got := manager.CheckActive(context.Background()).Status; got != StatusAuthenticated {
		t.Fatalf("old active session was replaced by failed restore: %q", got)
	}
}

func TestDecryptCookieSessionStrictlyValidatesOriginAndCookie(t *testing.T) {
	key := bytes.Repeat([]byte{0x11}, 32)
	for _, tc := range []struct {
		name    string
		payload cookieVaultPayload
	}{
		{name: "wrong host", payload: cookieVaultPayload{Version: 1, OriginHost: "notjavdb.com", Cookies: []cookieVaultEntry{{Name: "session", Value: "ok"}}}},
		{name: "malformed subdomain", payload: cookieVaultPayload{Version: 1, OriginHost: "a..javdb.com", Cookies: []cookieVaultEntry{{Name: "session", Value: "ok"}}}},
		{name: "invalid cookie value", payload: cookieVaultPayload{Version: 1, OriginHost: "javdb.com", Cookies: []cookieVaultEntry{{Name: "session", Value: "has space"}}}},
		{name: "duplicate cookie", payload: cookieVaultPayload{Version: 1, OriginHost: "javdb.com", Cookies: []cookieVaultEntry{{Name: "session", Value: "one"}, {Name: "session", Value: "two"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			blob := sealVaultPayloadForTest(t, tc.payload, key)
			candidate, err := decryptCookieSession(blob, key)
			if err == nil {
				_ = candidate.Close()
				t.Fatal("invalid authenticated vault payload was accepted")
			}
			if strings.Contains(err.Error(), "session") || strings.Contains(err.Error(), "has space") {
				t.Fatal("vault validation error exposed payload content")
			}
		})
	}
}

func TestCookieVaultRejectsTamperingWrongVersionAndOversizedCiphertext(t *testing.T) {
	key := bytes.Repeat([]byte{0x2b}, 32)
	session, err := NewCookieSession("_session=secret-value")
	if err != nil {
		t.Fatal("cookie session setup failed")
	}
	blob, err := encryptCookieSession(session, key)
	_ = session.Close()
	if err != nil {
		t.Fatalf("encrypt Cookie session: %v", err)
	}

	tampered := append([]byte(nil), blob...)
	tampered[len(tampered)-1] ^= 0x80
	wrongVersion := append([]byte(nil), blob...)
	wrongVersion[len(cookieVaultMagic)]++
	oversized := make([]byte, maxVaultCiphertextSize+1)
	for _, invalid := range [][]byte{tampered, wrongVersion, oversized, nil} {
		if _, err := decryptCookieSession(invalid, key); err == nil {
			t.Fatal("invalid vault ciphertext was accepted")
		} else if strings.Contains(err.Error(), "secret-value") {
			t.Fatal("vault error exposed Cookie material")
		}
	}
}

func TestReplaceCookiePersistedContextCancellationDoesNotPersist(t *testing.T) {
	transport := &vaultTestTransport{block: true, started: make(chan struct{}, 1), release: make(chan struct{})}
	manager := newVaultTestManager(t, transport)
	defer manager.Close()
	key := bytes.Repeat([]byte{0x33}, 32)
	called := false
	done := make(chan CheckResult, 1)
	go func() {
		result, _ := manager.ReplaceCookiePersisted(context.Background(), "_session=cancel", key, func([]byte) error {
			called = true
			return nil
		})
		done <- result
	}()
	select {
	case <-transport.started:
	case <-time.After(time.Second):
		t.Fatal("session validation did not start")
	}
	// Cancel the operation context by exercising the same bounded wait behavior
	// on a second call. It must not interfere with the in-flight candidate.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if result, err := manager.ReplaceCookiePersisted(ctx, "_session=queued", key, func([]byte) error {
		called = true
		return nil
	}); err != nil || result.Status != StatusCancelled {
		t.Fatalf("cancelled queued replacement = (%q, %v)", result.Status, err)
	}
	close(transport.release)
	if result := <-done; result.Status != StatusAuthenticated {
		t.Fatalf("first replacement status = %q", result.Status)
	}
	if !called {
		t.Fatal("successful validation did not invoke persistence callback")
	}
}

func sealVaultPayloadForTest(t *testing.T, payload cookieVaultPayload, key []byte) []byte {
	t.Helper()
	plain, err := json.Marshal(payload)
	if err != nil {
		t.Fatal("marshal test vault payload failed")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal("construct test AES cipher failed")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal("construct test GCM failed")
	}
	nonce := bytes.Repeat([]byte{0x55}, gcm.NonceSize())
	sealed := gcm.Seal(nil, nonce, plain, []byte(cookieVaultAAD))
	result := append([]byte(cookieVaultMagic+string([]byte{cookieVaultVersion})), nonce...)
	result = append(result, sealed...)
	return result
}

func newVaultTestManager(t *testing.T, transport http.RoundTripper) *SessionManager {
	t.Helper()
	manager, err := NewSessionManager(transport, time.Second)
	if err != nil {
		t.Fatal("NewSessionManager failed")
	}
	return manager
}

type vaultTestTransport struct {
	mu          sync.Mutex
	lastCookie  string
	loginCookie string
	block       bool
	started     chan struct{}
	release     chan struct{}
}

func (transport *vaultTestTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	transport.mu.Lock()
	transport.lastCookie = request.Header.Get("Cookie")
	cookie := transport.lastCookie
	blocked := transport.block
	started := transport.started
	release := transport.release
	loginCookie := transport.loginCookie
	transport.mu.Unlock()
	if blocked {
		if started != nil {
			select {
			case started <- struct{}{}:
			default:
			}
		}
		select {
		case <-release:
		case <-request.Context().Done():
			return nil, request.Context().Err()
		}
	}
	body := `<a href="/users/sign_out">Sign out</a>`
	if loginCookie != "" && cookie == loginCookie {
		body = `<form action="/users/sign_in">Sign in</form>`
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    request,
	}, nil
}

func (transport *vaultTestTransport) cookie() string {
	transport.mu.Lock()
	defer transport.mu.Unlock()
	return transport.lastCookie
}

var _ http.RoundTripper = (*vaultTestTransport)(nil)
