package main

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadJavDBEncryptionKey(t *testing.T) {
	if key, err := loadJavDBEncryptionKey(""); err != nil || key != nil {
		t.Fatalf("empty key path should disable persistence: len=%d err=%v", len(key), err)
	}
	path := filepath.Join(t.TempDir(), "javdb.key")
	expected := make([]byte, 32)
	for i := range expected {
		expected[i] = byte(i + 1)
	}
	if err := os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(expected)+"\n"), 0600); err != nil {
		t.Fatal("could not write test key")
	}
	got, err := loadJavDBEncryptionKey(path)
	if err != nil {
		t.Fatalf("valid key rejected: %v", err)
	}
	if string(got) != string(expected) {
		t.Fatal("decoded key did not match the key file")
	}
}

func TestMountAtBasePathStripsPrefixAndRedirectsRoot(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(r.URL.Path)) })
	handler := mountAtBasePath("/avda/", inner)

	request := httptest.NewRequest(http.MethodGet, "/avda/api/v1/health", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Body.String() != "/api/v1/health" {
		t.Fatalf("prefixed request was not routed to the app: status=%d body=%q", response.Code, response.Body.String())
	}

	root := httptest.NewRecorder()
	handler.ServeHTTP(root, httptest.NewRequest(http.MethodGet, "/avda", nil))
	if root.Code != http.StatusPermanentRedirect || !strings.HasSuffix(root.Header().Get("Location"), "/avda/") {
		t.Fatalf("base path without trailing slash was not redirected: status=%d location=%q", root.Code, root.Header().Get("Location"))
	}

	outside := httptest.NewRecorder()
	handler.ServeHTTP(outside, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	if outside.Code != http.StatusNotFound {
		t.Fatalf("request outside the configured mount was accepted: status=%d", outside.Code)
	}
}

func TestLoadJavDBEncryptionKeyRejectsInvalidKeyWithoutEcho(t *testing.T) {
	path := filepath.Join(t.TempDir(), "javdb.key")
	const secret = "not-a-valid-encryption-key"
	if err := os.WriteFile(path, []byte(secret), 0600); err != nil {
		t.Fatal("could not write invalid test key")
	}
	if _, err := loadJavDBEncryptionKey(path); err == nil || err.Error() == secret {
		t.Fatal("invalid key was accepted or leaked in an error")
	}
}
