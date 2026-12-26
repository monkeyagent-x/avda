package javdb

import (
	"context"
	"errors"
	"net"
	"net/url"
	"regexp"
	"strings"
)

var (
	ErrPageSessionUnavailable = errors.New("JavDB session unavailable")
	ErrPageRequiresLogin      = errors.New("JavDB login required")
	ErrPageRequiresAgeCheck   = errors.New("JavDB age confirmation required")
	ErrPageChallenged         = errors.New("JavDB request challenged")
)

const maxSearchResults = 30

type SearchHit struct {
	VideoID     string   `json:"video_id"`
	Number      string   `json:"number"`
	Title       string   `json:"title"`
	ReleaseDate string   `json:"release_date,omitempty"`
	URL         string   `json:"url"`
	Thumbnail   string   `json:"thumbnail,omitempty"`
	Actors      []string `json:"actors,omitempty"`
}

type SearchPage struct {
	Status CheckStatus `json:"status"`
	Items  []SearchHit `json:"items"`
	Actors []ActorHit  `json:"actors,omitempty"`
	Error  string      `json:"error,omitempty"`
}

type ActorHit struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

type ActorFilmography struct {
	ActorID string      `json:"actor_id"`
	Actor   string      `json:"actor"`
	Items   []SearchHit `json:"items"`
}

// Search queries the active App session.
func (m *SessionManager) Search(ctx context.Context, query string) SearchPage {
	return m.search(ctx, query, "all")
}

// SearchNumberPrefix queries through the established authenticated search
// path.
func (m *SessionManager) SearchNumberPrefix(ctx context.Context, prefix string) SearchPage {
	return m.Search(ctx, prefix)
}

func (m *SessionManager) search(ctx context.Context, query, filter string) SearchPage {
	if m == nil {
		return SearchPage{Status: StatusUnexpected, Items: []SearchHit{}}
	}
	query = strings.TrimSpace(query)
	if query == "" || len([]rune(query)) > 200 || hasControl(query) || (filter != "all" && filter != "code" && filter != "actor") {
		return SearchPage{Status: StatusUnexpected, Items: []SearchHit{}}
	}
	if !m.acquire(ctx) {
		return SearchPage{Status: statusForContextError(ctxErr(ctx)), Items: []SearchHit{}}
	}
	defer m.release()

	m.mu.RLock()
	active, closed := m.active, m.closed
	m.mu.RUnlock()
	if closed || active == nil {
		return SearchPage{Status: StatusUnauthenticated, Items: []SearchHit{}}
	}
	appClient, ok := active.snapshotApp()
	if !ok {
		return SearchPage{Status: StatusUnexpected, Items: []SearchHit{}}
	}
	if filter == "actor" {
		return searchActorsApp(ctx, appClient, query)
	}
	return searchApp(ctx, appClient, query, filter)
}

// SearchActors resolves a display name to JavDB actor entries using the App API.
func (m *SessionManager) SearchActors(ctx context.Context, query string) SearchPage {
	return m.search(ctx, query, "actor")
}

// ActorFilmography fetches an actor's filmography via the App API.
func (m *SessionManager) ActorFilmography(ctx context.Context, actorID, actorName string) (ActorFilmography, error) {
	if m == nil || !collectionIDPattern.MatchString(actorID) {
		return ActorFilmography{}, errors.New("invalid JavDB actor id")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !m.acquire(ctx) {
		return ActorFilmography{}, ErrPageSessionUnavailable
	}
	defer m.release()
	appClient, ok := m.activeAppClient()
	if !ok {
		return ActorFilmography{}, ErrPageSessionUnavailable
	}
	return actorFilmographyApp(ctx, m, appClient, actorID, actorName)
}

// ResolvePreviewURL resolves a video's HLS preview URL via the App API.
func (m *SessionManager) ResolvePreviewURL(ctx context.Context, rawResolverURL string) (string, error) {
	videoID, _, err := ParsePreviewResolverURL(rawResolverURL)
	if err != nil {
		return "", err
	}
	if m == nil {
		return "", ErrPageSessionUnavailable
	}
	if ctx == nil {
		ctx = context.Background()
	}
	detail, err := m.LookupAppMovieDetail(ctx, videoID)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(detail.PreviewVideoURL) == "" {
		return "", errors.New("JavDB preview endpoint did not include a URL")
	}
	u, parseErr := url.Parse(strings.TrimSpace(detail.PreviewVideoURL))
	if parseErr != nil || !validJavDBPreviewPlaybackURL(u) {
		return "", errors.New("JavDB returned an unsupported preview URL")
	}
	return u.String(), nil
}

// ParsePreviewResolverURL accepts only JavDB's exact per-video preview URL and
// returns its stable video ID and same-origin detail page.
func ParsePreviewResolverURL(rawResolverURL string) (string, string, error) {
	u, err := url.Parse(strings.TrimSpace(rawResolverURL))
	if err != nil || u == nil || strings.TrimSpace(rawResolverURL) != rawResolverURL ||
		!strings.EqualFold(u.Scheme, "https") || (!strings.EqualFold(u.Host, javdbHost) && !strings.EqualFold(u.Host, javdbHost+":443")) ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" || u.Opaque != "" {
		return "", "", errors.New("invalid JavDB preview resolver URL")
	}
	match := regexp.MustCompile(`^/v/([A-Za-z0-9]{1,64})/preview_url$`).FindStringSubmatch(u.Path)
	if len(match) != 2 || u.EscapedPath() != u.Path {
		return "", "", errors.New("invalid JavDB preview resolver URL")
	}
	return match[1], "https://" + javdbHost + "/v/" + match[1], nil
}

func validJavDBPreviewPlaybackURL(playbackURL *url.URL) bool {
	if playbackURL == nil || !strings.EqualFold(playbackURL.Scheme, "https") || playbackURL.User != nil ||
		playbackURL.Fragment != "" || playbackURL.RawFragment != "" || len(playbackURL.String()) > 4096 {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(playbackURL.Hostname()), ".")
	if host == "" || !strings.Contains(host, ".") || net.ParseIP(host) != nil {
		return false
	}
	if port := playbackURL.Port(); port != "" && port != "443" {
		return false
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".test", ".invalid"} {
		if host == strings.TrimPrefix(suffix, ".") || strings.HasSuffix(host, suffix) {
			return false
		}
	}
	return true
}

// IsAllowedPreviewResourceURL validates a URL referenced by a JavDB HLS
// playlist.
func IsAllowedPreviewResourceURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	return err == nil && u != nil && strings.TrimSpace(rawURL) == rawURL && validJavDBPreviewPlaybackURL(u)
}

func hasControl(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}
