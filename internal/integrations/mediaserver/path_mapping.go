package mediaserver

import (
	"errors"
	"path/filepath"
	"strings"
)

var ErrInvalidPathMapping = errors.New("media server path mapping requires two absolute path prefixes")

// PathMapping relates one AVDA directory prefix to its media server mount.
// A zero value keeps paths unchanged.
type PathMapping struct {
	LocalPrefix       string `json:"local_prefix"`
	MediaServerPrefix string `json:"media_server_prefix"`
}

func (m PathMapping) Normalize() PathMapping {
	m.LocalPrefix = normalizePrefix(m.LocalPrefix)
	m.MediaServerPrefix = normalizePrefix(m.MediaServerPrefix)
	return m
}

func normalizePrefix(prefix string) string {
	if prefix = strings.TrimSpace(prefix); prefix != "" {
		return filepath.Clean(prefix)
	}
	return ""
}

func (m PathMapping) Valid() bool {
	m = m.Normalize()
	return m == (PathMapping{}) || filepath.IsAbs(m.LocalPrefix) && filepath.IsAbs(m.MediaServerPrefix) &&
		!strings.ContainsAny(m.LocalPrefix+m.MediaServerPrefix, "\x00\r\n")
}

func (m PathMapping) localToMediaServer(mediaPath string) string {
	return mapPathPrefix(mediaPath, m.LocalPrefix, m.MediaServerPrefix)
}

func (m PathMapping) mediaServerToLocal(mediaPath string) string {
	return mapPathPrefix(mediaPath, m.MediaServerPrefix, m.LocalPrefix)
}

func (m PathMapping) matchesLocalPath(mediaPath string) bool {
	if m.LocalPrefix == "" {
		return true
	}
	_, ok := pathWithinPrefix(mediaPath, m.LocalPrefix)
	return ok
}

func mapPathPrefix(mediaPath, from, to string) string {
	relative, ok := pathWithinPrefix(mediaPath, from)
	if !ok {
		return mediaPath
	}
	return filepath.Join(to, relative)
}

func pathWithinPrefix(mediaPath, prefix string) (string, bool) {
	if prefix == "" || !filepath.IsAbs(mediaPath) || strings.ContainsRune(mediaPath, 0) {
		return "", false
	}
	relative, err := filepath.Rel(prefix, mediaPath)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", false
	}
	return relative, true
}
