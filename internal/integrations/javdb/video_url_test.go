package javdb

import (
	"errors"
	"strings"
	"testing"
)

func TestParseVideoDetailURL(t *testing.T) {
	maxID := strings.Repeat("a", 64)
	tests := []struct {
		name        string
		input       string
		wantID      string
		wantURL     string
		wantInvalid bool
	}{
		{name: "canonical", input: "https://javdb.com/v/a1B2c3", wantID: "a1B2c3", wantURL: "https://javdb.com/v/a1B2c3"},
		{name: "explicit default port", input: "https://javdb.com:443/v/xy9", wantID: "xy9", wantURL: "https://javdb.com/v/xy9"},
		{name: "case normalized host and scheme", input: "HTTPS://JAVDB.COM/v/Ab09", wantID: "Ab09", wantURL: "https://javdb.com/v/Ab09"},
		{name: "one character ID", input: "https://javdb.com/v/x", wantID: "x", wantURL: "https://javdb.com/v/x"},
		{name: "maximum ID length", input: "https://javdb.com/v/" + maxID, wantID: maxID, wantURL: "https://javdb.com/v/" + maxID},
		{name: "empty", input: "", wantInvalid: true},
		{name: "leading whitespace", input: " https://javdb.com/v/abc", wantInvalid: true},
		{name: "trailing whitespace", input: "https://javdb.com/v/abc\n", wantInvalid: true},
		{name: "non HTTPS", input: "http://javdb.com/v/abc", wantInvalid: true},
		{name: "protocol-relative", input: "//javdb.com/v/abc", wantInvalid: true},
		{name: "wrong host", input: "https://example.com/v/abc", wantInvalid: true},
		{name: "host suffix", input: "https://javdb.com.evil.test/v/abc", wantInvalid: true},
		{name: "subdomain", input: "https://www.javdb.com/v/abc", wantInvalid: true},
		{name: "trailing dot host", input: "https://javdb.com./v/abc", wantInvalid: true},
		{name: "userinfo", input: "https://name:pass@javdb.com/v/abc", wantInvalid: true},
		{name: "non-default port", input: "https://javdb.com:8443/v/abc", wantInvalid: true},
		{name: "non-canonical port spelling", input: "https://javdb.com:0443/v/abc", wantInvalid: true},
		{name: "empty port delimiter", input: "https://javdb.com:/v/abc", wantInvalid: true},
		{name: "invalid port", input: "https://javdb.com:abc/v/abc", wantInvalid: true},
		{name: "no video path", input: "https://javdb.com/", wantInvalid: true},
		{name: "wrong path prefix", input: "https://javdb.com/videos/abc", wantInvalid: true},
		{name: "path prefix case mismatch", input: "https://javdb.com/V/abc", wantInvalid: true},
		{name: "empty ID", input: "https://javdb.com/v/", wantInvalid: true},
		{name: "trailing path", input: "https://javdb.com/v/abc/", wantInvalid: true},
		{name: "extra path segment", input: "https://javdb.com/v/abc/other", wantInvalid: true},
		{name: "duplicate slash", input: "https://javdb.com//v/abc", wantInvalid: true},
		{name: "dot path", input: "https://javdb.com/v/../abc", wantInvalid: true},
		{name: "query", input: "https://javdb.com/v/abc?list=1", wantInvalid: true},
		{name: "empty query marker", input: "https://javdb.com/v/abc?", wantInvalid: true},
		{name: "fragment", input: "https://javdb.com/v/abc#section", wantInvalid: true},
		{name: "empty fragment marker", input: "https://javdb.com/v/abc#", wantInvalid: true},
		{name: "hyphen in ID", input: "https://javdb.com/v/abc-def", wantInvalid: true},
		{name: "underscore in ID", input: "https://javdb.com/v/abc_def", wantInvalid: true},
		{name: "percent-encoded ID", input: "https://javdb.com/v/%61bc", wantInvalid: true},
		{name: "encoded slash", input: "https://javdb.com/v/abc%2Fdef", wantInvalid: true},
		{name: "non-ASCII ID", input: "https://javdb.com/v/中文", wantInvalid: true},
		{name: "overlong ID", input: "https://javdb.com/v/" + strings.Repeat("a", 65), wantInvalid: true},
		{name: "backslash ambiguity", input: "https://javdb.com\\@example.test/v/abc", wantInvalid: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, canonicalURL, err := ParseVideoDetailURL(tt.input)
			if tt.wantInvalid {
				if !errors.Is(err, ErrInvalidVideoDetailURL) {
					t.Fatalf("ParseVideoDetailURL() error = %v, want ErrInvalidVideoDetailURL", err)
				}
				if id != "" || canonicalURL != "" {
					t.Fatalf("ParseVideoDetailURL() returned values for invalid input: id=%q url=%q", id, canonicalURL)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseVideoDetailURL() error = %v", err)
			}
			if id != tt.wantID || canonicalURL != tt.wantURL {
				t.Fatalf("ParseVideoDetailURL() = (%q, %q), want (%q, %q)", id, canonicalURL, tt.wantID, tt.wantURL)
			}
		})
	}
}
