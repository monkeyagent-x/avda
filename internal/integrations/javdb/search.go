package javdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
)

var (
	ErrPageSessionUnavailable = errors.New("JavDB session unavailable")
	ErrPageRequiresLogin      = errors.New("JavDB login required")
	ErrPageRequiresAgeCheck   = errors.New("JavDB age confirmation required")
	ErrPageChallenged         = errors.New("JavDB request challenged")
)

const (
	maxSearchBodyBytes = 4 << 20
	maxSearchResults   = 30
)

var searchDatePattern = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}\b`)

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

const maxActorFilmographyPages = 100

// Search reads the active imported-cookie or exclusive-browser session and
// never creates a browser, changes a list, or returns the raw HTML response.
func (m *SessionManager) Search(ctx context.Context, query string) SearchPage {
	return m.search(ctx, query, "all", "")
}

// SearchNumberPrefix queries through the established authenticated search
// path. The caller applies the exact prefix boundary locally so site
// tokenization and filters cannot exclude codes the watch target should see.
func (m *SessionManager) SearchNumberPrefix(ctx context.Context, prefix string) SearchPage {
	return m.Search(ctx, prefix)
}

func (m *SessionManager) search(ctx context.Context, query, filter, sort string) SearchPage {
	if m == nil {
		return SearchPage{Status: StatusUnexpected, Items: []SearchHit{}}
	}
	query = strings.TrimSpace(query)
	if query == "" || len([]rune(query)) > 200 || hasControl(query) || (filter != "all" && filter != "code" && filter != "actor") || (sort != "" && sort != "0" && sort != "1") {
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
	transport := m.cookieTransport
	if active.Mode() == ModeExclusiveBrowser {
		transport = nil
	}
	client, err := NewSessionCheckClient(active, transport, m.timeout)
	if err != nil {
		return SearchPage{Status: StatusUnexpected, Items: []SearchHit{}}
	}
	page := fetchSearchWithOptions(ctx, client, query, filter, sort)
	return page
}

// SearchActors resolves a display name to JavDB actor pages using its actor
// search filter. The caller must still exact-match names before selecting an
// identity because search can return similarly named actors.
func (m *SessionManager) SearchActors(ctx context.Context, query string) SearchPage {
	return m.search(ctx, query, "actor", "")
}

// ActorFilmography pages through a JavDB actor profile. Page bodies remain
// inside this package; only normalized movie records are returned.
func (m *SessionManager) ActorFilmography(ctx context.Context, actorID, actorName string) (ActorFilmography, error) {
	if m == nil || !collectionIDPattern.MatchString(actorID) {
		return ActorFilmography{}, errors.New("invalid JavDB actor id")
	}
	result := ActorFilmography{ActorID: actorID, Actor: strings.TrimSpace(actorName), Items: []SearchHit{}}
	seen := make(map[string]struct{})
	for page := 1; page <= maxActorFilmographyPages; page++ {
		path := "/actors/" + url.PathEscape(actorID)
		if page > 1 {
			path += "?page=" + fmt.Sprint(page)
		}
		body, err := m.ReadPage(ctx, "https://"+javdbHost+path)
		if err != nil {
			return ActorFilmography{}, err
		}
		batch, lastPage, err := parseActorFilmographyPage(body, javdbHost, actorID)
		if err != nil {
			return ActorFilmography{}, err
		}
		for _, hit := range batch {
			key := strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(hit.Number))
			if key == "" {
				key = hit.VideoID
			}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			result.Items = append(result.Items, hit)
		}
		if lastPage <= page {
			return result, nil
		}
	}
	if len(result.Items) == 0 {
		return ActorFilmography{}, errors.New("JavDB actor page had no recognizable works")
	}
	return result, nil
}

// ReadPage fetches a same-origin JavDB page through the active authenticated
// cookie or dedicated-browser session. The response is consumed while the
// manager lock is held so replacing a browser session cannot close an in-flight
// response. Callers must restrict the returned HTML to parsing only and must
// never expose it in API responses or logs.
func (m *SessionManager) ReadPage(ctx context.Context, rawURL string) ([]byte, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || !isAllowedJavDBURL(u) {
		return nil, errors.New("JavDB page URL is not allowed")
	}
	return m.readAuthenticated(ctx, u, "text/html,application/xhtml+xml")
}

// ResolvePreviewURL refreshes JavDB's short-lived HLS address. Only the
// site's exact /v/{id}/preview_url endpoint is accepted; the returned URL is
// validated and is never stored by AVDA.
func (m *SessionManager) ResolvePreviewURL(ctx context.Context, rawResolverURL string) (string, error) {
	videoID, detailURL, err := ParsePreviewResolverURL(rawResolverURL)
	if err != nil {
		return "", err
	}
	if m == nil {
		return "", ErrPageSessionUnavailable
	}
	if ctx == nil {
		ctx = context.Background()
	}
	detailPage, err := m.ReadPage(ctx, detailURL)
	if err != nil {
		return "", fmt.Errorf("JavDB video detail page could not be read: %w", err)
	}
	csrfToken, ok := parseCSRFMetaToken(detailPage)
	if !ok {
		return "", errors.New("JavDB video detail page did not include a valid CSRF token")
	}
	body, statusCode, err := m.readPreviewResolver(ctx, "/v/"+videoID+"/preview_url", detailURL, csrfToken)
	if err != nil {
		return "", fmt.Errorf("JavDB preview request failed: %w", err)
	}
	if statusCode != http.StatusOK {
		return "", fmt.Errorf("JavDB preview endpoint returned HTTP %d", statusCode)
	}
	var response struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(body, &response) != nil {
		return "", errors.New("JavDB preview endpoint returned invalid JSON")
	}
	if strings.TrimSpace(response.URL) == "" || len(response.URL) > 4096 {
		return "", errors.New("JavDB preview endpoint did not include a URL")
	}
	ref, err := url.Parse(strings.TrimSpace(response.URL))
	if err != nil || ref == nil {
		return "", errors.New("JavDB preview endpoint returned an invalid URL")
	}
	playbackURL := (&url.URL{Scheme: "https", Host: javdbHost}).ResolveReference(ref)
	if !validJavDBPreviewPlaybackURL(playbackURL) {
		return "", errors.New("JavDB returned an unsupported preview URL")
	}
	return playbackURL.String(), nil
}

// ParsePreviewResolverURL accepts only JavDB's exact per-video preview URL and
// returns its stable video ID and same-origin detail page. It performs no
// network requests and is safe to use when issuing a short-lived playback
// capability to a browser.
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

func (m *SessionManager) readPreviewResolver(ctx context.Context, resolverPath, referer, csrfToken string) ([]byte, int, error) {
	if m == nil || strings.TrimSpace(csrfToken) == "" {
		return nil, 0, ErrPageSessionUnavailable
	}
	if !m.acquire(ctx) {
		return nil, 0, ErrPageSessionUnavailable
	}
	defer m.release()
	m.mu.RLock()
	active, closed := m.active, m.closed
	m.mu.RUnlock()
	if closed || active == nil {
		return nil, 0, ErrPageSessionUnavailable
	}
	transport := m.cookieTransport
	if active.Mode() == ModeExclusiveBrowser {
		transport = nil
	}
	client, err := NewSessionCheckClient(active, transport, m.timeout)
	if err != nil {
		return nil, 0, ErrPageSessionUnavailable
	}
	req, status := newJavDBRequest(ctx, active, http.MethodGet, resolverPath, nil)
	if status != StatusAuthenticated {
		return nil, 0, ErrPageSessionUnavailable
	}
	req.Header.Set("Accept", "*/*")
	req.Header.Set("X-CSRF-Token", csrfToken)
	req.Header.Set("Referer", referer)
	resp, err := client.httpClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	body, readStatus := readLimitedResponse(ctx, resp, maxSearchBodyBytes)
	if readStatus != "" {
		return nil, 0, fmt.Errorf("response read failed: %s", readStatus)
	}
	return body, resp.StatusCode, nil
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
// playlist. Playlist resources may live on an HTTPS CDN, so this accepts only
// public-looking HTTPS hostnames and rejects credentials, IP literals,
// nonstandard ports, fragments, and local-only domains.
func IsAllowedPreviewResourceURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	return err == nil && u != nil && strings.TrimSpace(rawURL) == rawURL && validJavDBPreviewPlaybackURL(u)
}

// ReadAPIPath reads one of the authenticated collection API routes using the
// active session's own JavDB host. The allowlist is intentionally narrow so
// callers cannot turn the session manager into a general authenticated proxy.
func (m *SessionManager) ReadAPIPath(ctx context.Context, rawPath string) ([]byte, error) {
	u, err := url.ParseRequestURI(strings.TrimSpace(rawPath))
	if err != nil || u.IsAbs() || u.Host != "" || u.User != nil || u.Fragment != "" ||
		(u.Path != "/api/v1/users/collected_actors" && u.Path != "/api/v1/users/collected_codes") {
		return nil, errors.New("JavDB collection API path is not allowed")
	}
	return m.readAuthenticated(ctx, u, "application/json")
}

// ReadCollectionPage reads the web account's actor or code collection page.
// It accepts only these two same-origin routes; raw response HTML stays inside
// the integration layer for parsing and is never returned by the HTTP API.
func (m *SessionManager) ReadCollectionPage(ctx context.Context, rawPath string) ([]byte, error) {
	u, err := url.ParseRequestURI(strings.TrimSpace(rawPath))
	if err != nil || u.IsAbs() || u.Host != "" || u.User != nil || u.Fragment != "" ||
		(u.Path != "/users/collection_actors" && u.Path != "/users/collection_codes") {
		return nil, errors.New("JavDB collection page path is not allowed")
	}
	return m.readAuthenticated(ctx, u, "text/html,application/xhtml+xml")
}

func (m *SessionManager) readAuthenticated(ctx context.Context, u *url.URL, accept string) ([]byte, error) {
	if m == nil {
		return nil, ErrPageSessionUnavailable
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !m.acquire(ctx) {
		return nil, ErrPageSessionUnavailable
	}
	defer m.release()

	m.mu.RLock()
	active, closed := m.active, m.closed
	m.mu.RUnlock()
	if closed || active == nil {
		return nil, ErrPageSessionUnavailable
	}
	mode, originHost, cookies, _, open := active.snapshot()
	if !open || u.IsAbs() && !strings.EqualFold(u.Hostname(), originHost) {
		return nil, ErrPageSessionUnavailable
	}
	requestURL := *u
	requestURL.Scheme = "https"
	requestURL.Host = originHost
	transport := m.cookieTransport
	if mode == ModeExclusiveBrowser {
		transport = nil
	}
	client, err := NewSessionCheckClient(active, transport, m.timeout)
	if err != nil {
		return nil, ErrPageSessionUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL.String(), nil)
	if err != nil {
		return nil, errors.New("JavDB page request is invalid")
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	setJavDBBrowserHeaders(req.Header)
	active.applyImportedHeaders(req.Header)
	req.Header.Set("Referer", "https://"+originHost+"/")
	req.Header.Set("Origin", "https://"+originHost)
	if mode == ModeImportedCookie {
		for i := range cookies {
			req.AddCookie(&cookies[i])
		}
	}
	response, err := client.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("JavDB page request failed")
	}
	if response == nil || response.Body == nil {
		return nil, errors.New("JavDB returned an empty response")
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxSearchBodyBytes+1))
	if err != nil || len(body) > maxSearchBodyBytes {
		return nil, errors.New("JavDB response could not be read")
	}
	bodyText := strings.ToLower(string(body))
	if isChallenge(response.Header, bodyText) {
		return nil, ErrPageChallenged
	}
	if isAgeVerificationPage(bodyText) {
		return nil, ErrPageRequiresAgeCheck
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("JavDB returned HTTP %d", response.StatusCode)
	}
	if hasLoginMarker(bodyText) {
		return nil, ErrPageRequiresLogin
	}
	return body, nil
}

func isAgeVerificationPage(body string) bool {
	body = strings.ToLower(body)
	return strings.Contains(body, "您已年滿18歲嗎") || strings.Contains(body, "您已年满18岁吗") ||
		strings.Contains(body, "are you over 18") || strings.Contains(body, "age verification")
}

func fetchSearch(ctx context.Context, client *SessionCheckClient, query string) SearchPage {
	return fetchSearchWithOptions(ctx, client, query, "all", "")
}

func fetchSearchWithOptions(ctx context.Context, client *SessionCheckClient, query, filter, sort string) SearchPage {
	empty := func(status CheckStatus) SearchPage {
		result := SearchPage{Status: status, Items: []SearchHit{}}
		if status != StatusAuthenticated {
			result.Error = searchStatusError(status).Error()
		}
		return result
	}
	if client == nil || client.session == nil || client.httpClient == nil {
		return empty(StatusUnexpected)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return empty(statusForContextError(err))
	}
	mode, originHost, cookies, _, open := client.session.snapshot()
	if !open || mode != ModeImportedCookie && mode != ModeExclusiveBrowser || !isJavDBHost(originHost) {
		return empty(StatusUnexpected)
	}
	values := url.Values{}
	values.Set("f", filter)
	values.Set("q", query)
	if sort != "" {
		values.Set("sb", sort)
	}
	requestURL := url.URL{Scheme: "https", Host: originHost, Path: searchPath, RawQuery: values.Encode()}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL.String(), nil)
	if err != nil {
		return empty(StatusUnexpected)
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	setJavDBBrowserHeaders(req.Header)
	client.session.applyImportedHeaders(req.Header)
	req.Header.Set("Referer", "https://"+originHost+"/")
	if mode == ModeImportedCookie {
		for i := range cookies {
			req.AddCookie(&cookies[i])
		}
	}
	response, err := client.httpClient.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return empty(statusForContextError(ctxErr))
		}
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr) && netErr.Timeout() {
			return empty(StatusTimeout)
		}
		if errors.Is(err, context.Canceled) {
			return empty(StatusCancelled)
		}
		return empty(StatusNetworkError)
	}
	if response == nil || response.Body == nil {
		return empty(StatusUnexpected)
	}
	defer response.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(response.Body, maxSearchBodyBytes+1))
	if readErr != nil {
		return empty(classifyRequestError(ctx, readErr))
	}
	if len(body) > maxSearchBodyBytes {
		return empty(StatusUnexpected)
	}
	text := strings.ToLower(string(body))
	if isAgeVerificationPage(text) {
		return empty(StatusAgeVerification)
	}
	if isChallenge(response.Header, text) {
		return empty(StatusChallenge)
	}
	switch response.StatusCode {
	case http.StatusUnauthorized:
		return empty(StatusUnauthenticated)
	case http.StatusForbidden:
		return empty(StatusForbidden)
	case http.StatusTooManyRequests:
		return empty(StatusRateLimited)
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return empty(StatusTimeout)
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable:
		return empty(StatusUnavailable)
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		location, parseErr := url.Parse(response.Header.Get("Location"))
		if parseErr == nil && (strings.Contains(strings.ToLower(location.Path), "sign_in") || strings.Contains(strings.ToLower(location.Path), "login")) {
			return empty(StatusUnauthenticated)
		}
		return empty(StatusUnexpected)
	case http.StatusOK:
	default:
		return empty(StatusUnexpected)
	}

	if filter == "actor" {
		actors, foundList, parseErr := parseActorSearchResults(body, originHost)
		if parseErr != nil || !foundList {
			if hasLoginMarker(text) {
				return empty(StatusUnauthenticated)
			}
			return empty(StatusUnexpected)
		}
		return SearchPage{Status: StatusAuthenticated, Items: []SearchHit{}, Actors: actors}
	}
	hits, foundList, parseErr := parseSearchResults(body, originHost)
	if parseErr != nil || !foundList {
		if hasLoginMarker(text) {
			return empty(StatusUnauthenticated)
		}
		return empty(StatusUnexpected)
	}
	if len(hits) == 0 && hasLoginMarker(text) {
		return empty(StatusUnauthenticated)
	}
	return SearchPage{Status: StatusAuthenticated, Items: hits}
}

func parseActorSearchResults(body []byte, originHost string) ([]ActorHit, bool, error) {
	doc, err := html.Parse(strings.NewReader(string(body)))
	if err != nil {
		return nil, false, err
	}
	actors := make([]ActorHit, 0, 20)
	seen := make(map[string]struct{})
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node == nil {
			return
		}
		if node.Type == html.ElementNode && node.Data == "a" {
			if href, ok := attribute(node, "href"); ok {
				if id := actorIDFromURL(href); id != "" {
					name := strings.Join(strings.Fields(textContent(node)), " ")
					if name == "" {
						name, _ = attribute(node, "title")
					}
					if name != "" && len(name) <= 160 && !hasControl(name) {
						if _, found := seen[id]; !found && len(actors) < maxSearchResults {
							seen[id] = struct{}{}
							actors = append(actors, ActorHit{ID: id, Name: name, URL: "https://" + originHost + "/actors/" + id})
						}
					}
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	return actors, findNode(doc, func(node *html.Node) bool {
		return node.Type == html.ElementNode && (hasClass(node, "actor-list") || hasClass(node, "movie-list"))
	}) != nil || len(actors) > 0, nil
}

func actorIDFromURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Host != "" && !isAllowedJavDBURL(u)) || u.User != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 2 || parts[0] != "actors" || !collectionIDPattern.MatchString(parts[1]) {
		return ""
	}
	return parts[1]
}

func parseActorFilmographyPage(body []byte, originHost, actorID string) ([]SearchHit, int, error) {
	doc, err := html.Parse(strings.NewReader(string(body)))
	if err != nil {
		return nil, 0, errors.New("JavDB actor page could not be parsed")
	}
	container := findNode(doc, func(node *html.Node) bool { return node.Type == html.ElementNode && hasClass(node, "movie-list") })
	items := make([]SearchHit, 0, 30)
	if container != nil {
		var walk func(*html.Node)
		walk = func(node *html.Node) {
			if node == nil || len(items) >= maxSearchResults {
				return
			}
			if node.Type == html.ElementNode && hasClass(node, "item") {
				if hit, ok := parseSearchItem(node, originHost); ok {
					items = append(items, hit)
				}
				return
			}
			for child := node.FirstChild; child != nil; child = child.NextSibling {
				walk(child)
			}
		}
		walk(container)
	}
	lastPage := 1
	var pagination func(*html.Node)
	pagination = func(node *html.Node) {
		if node == nil {
			return
		}
		if node.Type == html.ElementNode && node.Data == "a" {
			if href, ok := attribute(node, "href"); ok {
				if u, e := url.Parse(href); e == nil && actorIDFromURL(u.Path) == actorID {
					if p, e := strconv.Atoi(u.Query().Get("page")); e == nil && p > lastPage && p <= maxActorFilmographyPages {
						lastPage = p
					}
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			pagination(child)
		}
	}
	pagination(doc)
	if container == nil && !hasEmptyCollectionMarker(strings.ToLower(textContent(doc)), "actors") {
		return nil, 0, errors.New("JavDB actor page has an unexpected format")
	}
	return items, lastPage, nil
}

func parseSearchResults(body []byte, originHost string) ([]SearchHit, bool, error) {
	document, err := html.Parse(strings.NewReader(string(body)))
	if err != nil {
		return nil, false, err
	}
	container := findNode(document, func(node *html.Node) bool {
		return node.Type == html.ElementNode && hasClass(node, "movie-list")
	})
	if container == nil {
		return nil, false, nil
	}
	items := make([]SearchHit, 0, 20)
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if len(items) >= maxSearchResults {
			return
		}
		if node.Type == html.ElementNode && hasClass(node, "item") {
			if hit, ok := parseSearchItem(node, originHost); ok {
				items = append(items, hit)
			}
			return
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(container)
	return items, true, nil
}

func parseSearchItem(item *html.Node, originHost string) (SearchHit, bool) {
	link := findNode(item, func(node *html.Node) bool {
		return node.Type == html.ElementNode && node.Data == "a" && hasClass(node, "box")
	})
	if link == nil {
		return SearchHit{}, false
	}
	href, ok := attribute(link, "href")
	if !ok {
		return SearchHit{}, false
	}
	parsed, err := url.Parse(href)
	if err != nil || parsed.IsAbs() || parsed.Host != "" {
		return SearchHit{}, false
	}
	segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(segments) != 2 || segments[0] != "v" {
		return SearchHit{}, false
	}
	videoID, err := ParseVideoID(segments[1])
	if err != nil {
		return SearchHit{}, false
	}
	videoTitle := findNode(link, func(node *html.Node) bool {
		return node.Type == html.ElementNode && hasClass(node, "video-title")
	})
	if videoTitle == nil {
		return SearchHit{}, false
	}
	strong := findNode(videoTitle, func(node *html.Node) bool { return node.Type == html.ElementNode && node.Data == "strong" })
	number := strings.TrimSpace(textContent(strong))
	if number == "" || len(number) > 80 || hasControl(number) {
		return SearchHit{}, false
	}
	fullTitle := strings.Join(strings.Fields(textContent(videoTitle)), " ")
	title := strings.TrimSpace(strings.TrimPrefix(fullTitle, number))
	if title == "" {
		title, _ = attribute(link, "title")
		title = strings.TrimSpace(title)
	}
	if title == "" || len(title) > 1000 || hasControl(title) {
		return SearchHit{}, false
	}
	date := ""
	meta := findNode(item, func(node *html.Node) bool { return node.Type == html.ElementNode && hasClass(node, "meta") })
	if matches := searchDatePattern.FindString(textContent(meta)); matches != "" {
		if _, err := time.Parse("2006-01-02", matches); err == nil {
			date = matches
		}
	}
	thumbnail := ""
	cover := findNode(item, func(node *html.Node) bool { return node.Type == html.ElementNode && node.Data == "img" })
	if cover != nil {
		if raw := bestImageSource(cover); raw != "" {
			thumbnail = safeJavDBThumbnail(raw, originHost)
		}
	}
	return SearchHit{
		VideoID: string(videoID), Number: number, Title: title, ReleaseDate: date,
		URL: "https://" + originHost + "/v/" + string(videoID), Thumbnail: thumbnail, Actors: searchActors(item),
	}, true
}

func bestImageSource(node *html.Node) string {
	bestURL, bestScore := "", -1.0
	for _, name := range []string{"data-original", "data-original-src", "data-full", "data-large", "data-src", "data-lazy-src", "data-srcset", "srcset", "src"} {
		value, _ := attribute(node, name)
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if strings.Contains(name, "srcset") {
			value = largestSrcsetURL(value)
		}
		if value == "" {
			continue
		}
		score := map[string]float64{"data-original": 60, "data-original-src": 60, "data-full": 60, "data-large": 55, "data-src": 40, "data-lazy-src": 35, "data-srcset": 50, "srcset": 50, "src": 20}[name]
		if parsed, err := url.Parse(value); err == nil {
			path := strings.ToLower(parsed.Path)
			if strings.Contains(path, "/covers/") {
				score += 100
			}
			if strings.Contains(path, "/thumbs/") || strings.Contains(path, "/thumbnails/") {
				score -= 100
			}
		}
		if score > bestScore {
			bestURL, bestScore = value, score
		}
	}
	return bestURL
}

func largestSrcsetURL(value string) string {
	bestURL, bestScore := "", -1.0
	for _, entry := range strings.Split(value, ",") {
		parts := strings.Fields(strings.TrimSpace(entry))
		if len(parts) == 0 {
			continue
		}
		score := 1.0
		if len(parts) > 1 {
			descriptor := parts[len(parts)-1]
			if strings.HasSuffix(descriptor, "w") {
				if parsed, err := strconv.ParseFloat(strings.TrimSuffix(descriptor, "w"), 64); err == nil {
					score = parsed
				}
			} else if strings.HasSuffix(descriptor, "x") {
				if parsed, err := strconv.ParseFloat(strings.TrimSuffix(descriptor, "x"), 64); err == nil {
					score = parsed
				}
			}
		}
		if score > bestScore {
			bestURL, bestScore = parts[0], score
		}
	}
	return bestURL
}

func searchActors(item *html.Node) []string {
	var names []string
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node == nil {
			return
		}
		if node.Type == html.ElementNode && node.Data == "a" {
			if href, ok := attribute(node, "href"); ok && isActorPageURL(href) {
				if name := textContent(node); name != "" {
					names = append(names, name)
				}
			}
		}
		if node.Type == html.ElementNode && actorElement(node) {
			var links []string
			var collectLinks func(*html.Node)
			collectLinks = func(current *html.Node) {
				if current == nil {
					return
				}
				if current.Type == html.ElementNode && current.Data == "a" {
					if name := textContent(current); name != "" {
						links = append(links, name)
					}
					return
				}
				for child := current.FirstChild; child != nil; child = child.NextSibling {
					collectLinks(child)
				}
			}
			collectLinks(node)
			if len(links) > 0 {
				names = append(names, links...)
			} else if name := textContent(node); name != "" {
				names = append(names, name)
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(item)
	return cleanSearchActors(names)
}

func isActorPageURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	parts := strings.Split(strings.Trim(strings.ToLower(u.Path), "/"), "/")
	return len(parts) >= 2 && (parts[0] == "actors" || parts[0] == "actresses" || parts[0] == "actress")
}

func actorElement(node *html.Node) bool {
	if value, ok := attribute(node, "itemprop"); ok && (strings.EqualFold(value, "actor") || strings.EqualFold(value, "actors")) {
		return true
	}
	value, _ := attribute(node, "class")
	for _, token := range strings.Fields(strings.ToLower(value)) {
		if strings.Contains(token, "actor") || strings.Contains(token, "actress") || token == "cast" || token == "casts" {
			return true
		}
	}
	return false
}

func cleanSearchActors(values []string) []string {
	actors := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.NewReplacer("、", ",", "，", ",", "／", ",", ";", ",", "；", ",", "|", ",", "｜", ",", "・", ",").Replace(value)
		for _, part := range strings.Split(value, ",") {
			name := strings.Join(strings.Fields(strings.TrimSpace(strings.Trim(part, ":：|｜,，;；・/／"))), " ")
			if name == "" || len(name) > 120 || len(actors) >= 20 || genericSearchActorCategory(name) {
				continue
			}
			key := strings.ToLower(name)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			actors = append(actors, name)
		}
	}
	return actors
}

func genericSearchActorCategory(value string) bool {
	value = strings.ToLower(strings.NewReplacer(" ", "", "　", "", "・", "", "_", "", "-", "").Replace(value))
	switch value {
	case "有码", "无码", "有碼", "無碼", "欧美", "歐美", "中文字幕", "中字", "字幕", "中文":
		return true
	default:
		return false
	}
}

func safeJavDBThumbnail(raw, originHost string) string {
	base, _ := url.Parse("https://" + originHost + "/")
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	parsed = base.ResolveReference(parsed)
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if parsed.Scheme != "https" || parsed.User != nil || parsed.Port() != "" && parsed.Port() != "443" ||
		!isJavDBHost(host) && host != "jdbstatic.com" && !strings.HasSuffix(host, ".jdbstatic.com") {
		return ""
	}
	if strings.Contains(strings.ToLower(parsed.Path), "/thumbs/") && (host == "jdbstatic.com" || strings.HasSuffix(host, ".jdbstatic.com")) {
		parsed.Path = strings.Replace(parsed.Path, "/thumbs/", "/covers/", 1)
		parsed.RawPath = ""
	}
	return parsed.String()
}

func hasControl(value string) bool {
	for _, character := range value {
		if character < 0x20 || character == 0x7f {
			return true
		}
	}
	return false
}

func findNode(root *html.Node, match func(*html.Node) bool) *html.Node {
	if root == nil {
		return nil
	}
	if match(root) {
		return root
	}
	for child := root.FirstChild; child != nil; child = child.NextSibling {
		if found := findNode(child, match); found != nil {
			return found
		}
	}
	return nil
}

func hasClass(node *html.Node, class string) bool {
	value, ok := attribute(node, "class")
	if !ok {
		return false
	}
	for _, candidate := range strings.Fields(value) {
		if candidate == class {
			return true
		}
	}
	return false
}

func attribute(node *html.Node, key string) (string, bool) {
	if node == nil {
		return "", false
	}
	for _, attr := range node.Attr {
		if strings.EqualFold(attr.Key, key) {
			return attr.Val, true
		}
	}
	return "", false
}

func textContent(node *html.Node) string {
	if node == nil {
		return ""
	}
	var builder strings.Builder
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		if current.Type == html.TextNode {
			builder.WriteString(current.Data)
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return strings.TrimSpace(builder.String())
}

func searchStatusError(status CheckStatus) error {
	switch status {
	case StatusUnauthenticated:
		return errors.New("JavDB 登录状态无效，请重新登录")
	case StatusAgeVerification:
		return errors.New("JavDB 需要完成年龄确认")
	case StatusForbidden:
		return errors.New("JavDB 拒绝了本次搜索请求")
	case StatusRateLimited:
		return errors.New("JavDB 搜索触发限流，请稍后再试")
	case StatusChallenge:
		return errors.New("JavDB 返回了访问验证页面")
	case StatusTimeout:
		return errors.New("JavDB 搜索超时")
	case StatusNetworkError, StatusUnavailable:
		return errors.New("JavDB 当前不可访问")
	case StatusCancelled:
		return context.Canceled
	default:
		return errors.New("JavDB 返回了无法识别的搜索结果")
	}
}
