package javdb

import (
	"net/url"
	"strings"
)

// PreferOriginalCoverURL replaces a JavDB thumbnail URL with the matching
// full cover. Search and filmography responses use /thumbs/ or /small_covers/;
// the full image lives at the same path under /covers/.
func PreferOriginalCoverURL(raw string) string {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u == nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.Host == "" {
		return raw
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	path := u.Path
	lower := strings.ToLower(path)
	switch {
	case host == "jdbstatic.com" || strings.HasSuffix(host, ".jdbstatic.com"):
		if index := strings.Index(lower, "/thumbs/"); index >= 0 {
			u.Path = path[:index] + "/covers/" + path[index+len("/thumbs/"):]
			u.RawPath = ""
			return u.String()
		}
	case host == "mllsh.com" || strings.HasSuffix(host, ".mllsh.com"):
		if index := strings.Index(lower, "/small_covers/"); index >= 0 {
			u.Path = path[:index] + "/covers/" + path[index+len("/small_covers/"):]
			u.RawPath = ""
			return u.String()
		}
	}
	return raw
}
