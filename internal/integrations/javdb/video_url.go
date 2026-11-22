package javdb

import (
	"errors"
	"net/url"
	"strings"
)

// ErrInvalidVideoDetailURL indicates that a URL is not an unambiguous JavDB
// video detail URL. The error intentionally does not include the input.
var ErrInvalidVideoDetailURL = errors.New("invalid JavDB video detail URL")

// ParseVideoDetailURL accepts only an HTTPS URL for javdb.com with the exact
// /v/{id} path. IDs are 1–64 ASCII letters or digits; no title, catalog number,
// search result, or URL from another domain can be used to infer an ID.
// An explicit default HTTPS port is accepted and omitted from the canonical URL.
func ParseVideoDetailURL(raw string) (id, canonicalURL string, err error) {
	if raw == "" || strings.TrimSpace(raw) != raw || strings.ContainsAny(raw, "?#\\") {
		return "", "", ErrInvalidVideoDetailURL
	}

	u, parseErr := url.Parse(raw)
	if parseErr != nil || u == nil || !strings.EqualFold(u.Scheme, "https") || u.Opaque != "" || u.User != nil {
		return "", "", ErrInvalidVideoDetailURL
	}
	if !strings.EqualFold(u.Host, javdbHost) && !strings.EqualFold(u.Host, javdbHost+":443") {
		return "", "", ErrInvalidVideoDetailURL
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
		return "", "", ErrInvalidVideoDetailURL
	}

	const prefix = "/v/"
	if !strings.HasPrefix(u.Path, prefix) {
		return "", "", ErrInvalidVideoDetailURL
	}
	id = strings.TrimPrefix(u.Path, prefix)
	if len(id) < 1 || len(id) > 64 || !isASCIIAlphaNumeric(id) {
		return "", "", ErrInvalidVideoDetailURL
	}
	// Reject alternate escaping and path spellings, even when net/url decodes
	// them to the same Path value.
	if u.EscapedPath() != prefix+id {
		return "", "", ErrInvalidVideoDetailURL
	}

	return id, "https://javdb.com" + prefix + id, nil
}

func isASCIIAlphaNumeric(value string) bool {
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}
