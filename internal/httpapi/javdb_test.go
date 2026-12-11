package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSecureCredentialTransportTrustsForwardedHTTPSOnlyFromConfiguredProxy(t *testing.T) {
	t.Setenv("AVDA_TRUSTED_PROXY_CIDRS", "172.29.10.0/29")
	proxied := httptest.NewRequest(http.MethodPost, "https://avda.example.com/api/v1/integrations/javdb/app/login", nil)
	proxied.TLS = nil // NPM terminates TLS; the application connection is HTTP.
	proxied.RemoteAddr = "172.29.10.2:42000"
	proxied.Header.Set("X-Forwarded-Proto", "https")
	if !secureCredentialTransport(proxied) {
		t.Fatal("trusted NPM request with forwarded HTTPS scheme was rejected")
	}

	spoofed := httptest.NewRequest(http.MethodPost, "http://avda.example.com/api/v1/integrations/javdb/app/login", nil)
	spoofed.RemoteAddr = "192.0.2.8:42000"
	spoofed.Header.Set("X-Forwarded-Proto", "https")
	if secureCredentialTransport(spoofed) {
		t.Fatal("untrusted client was allowed to spoof forwarded HTTPS")
	}

	plain := httptest.NewRequest(http.MethodPost, "http://avda.example.com/api/v1/integrations/javdb/app/login", nil)
	plain.RemoteAddr = "172.29.10.2:42000"
	if secureCredentialTransport(plain) {
		t.Fatal("trusted proxy request without forwarded HTTPS was accepted")
	}
}
