package chromium

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

func TestSplitCookieHeaderKeepsEncodedSession(t *testing.T) {
	cookies := splitCookieHeader([]string{"over18=1; _jdb_session=abc%2Fdef%3D%3D; cf_clearance=token"})
	if len(cookies) != 3 {
		t.Fatalf("cookies = %#v", cookies)
	}
	if cookies[1] != [2]string{"_jdb_session", "abc%2Fdef%3D%3D"} {
		t.Fatalf("session cookie = %#v", cookies[1])
	}
}

func TestUserAgentOverrideUsesImportedChromeIdentity(t *testing.T) {
	header := make(http.Header)
	header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/155.0.0.0 Safari/537.36")
	header.Set("Sec-Ch-Ua-Platform", `"Windows"`)
	header.Set("Sec-Ch-Ua-Full-Version", `"155.0.8059.85"`)
	header.Set("Sec-Ch-Ua-Platform-Version", `"19.0.0"`)
	override := userAgentOverride(header)
	if override.UserAgent == "" || override.Platform != "Win32" {
		t.Fatalf("override = %#v", override)
	}
	if override.UserAgentMetadata == nil || override.UserAgentMetadata.Platform != "Windows" || override.UserAgentMetadata.PlatformVersion != "19.0.0" {
		t.Fatalf("metadata = %#v", override.UserAgentMetadata)
	}
	if override.UserAgentMetadata.Brands[0].Version != "155" || override.UserAgentMetadata.FullVersionList[0].Version != "155.0.8059.85" {
		t.Fatalf("version metadata = %#v", override.UserAgentMetadata)
	}
}

func TestOpenRejectsInvalidDebuggerURL(t *testing.T) {
	_, err := Open(context.Background(), Config{DebuggerURL: "javascript:alert(1)"})
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("error = %v", err)
	}
}
