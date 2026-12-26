package javdb

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	javdbsdk "github.com/FlanChanXwO/javdb-cli/sdk"
	sdkapierror "github.com/FlanChanXwO/javdb-cli/sdk/apierror"
	sdkauth "github.com/FlanChanXwO/javdb-cli/sdk/auth"
	sdkentity "github.com/FlanChanXwO/javdb-cli/sdk/entity"
	sdkjavdb "github.com/FlanChanXwO/javdb-cli/sdk/javdb"
	sdklist "github.com/FlanChanXwO/javdb-cli/sdk/list"
	sdkmovie "github.com/FlanChanXwO/javdb-cli/sdk/movie"
)

const (
	appTokenVaultMagic     = "AVJT"
	appTokenVaultVersion   = byte(1)
	appTokenVaultNonceSize = 12
	appTokenVaultTagSize   = 16
	appTokenVaultAAD       = "avda/javdb-app-token-vault/v1"
	maxVaultPlaintextBytes = 96 << 10
	maxVaultCiphertextSize = 5 + appTokenVaultNonceSize + maxVaultPlaintextBytes + appTokenVaultTagSize
)

var (
	// ErrVaultKey identifies a missing or incorrectly sized AES-256 key.
	ErrVaultKey = errors.New("invalid JavDB vault key")
	// ErrVaultData identifies malformed, unsupported, or undecryptable vault data.
	ErrVaultData = errors.New("invalid JavDB vault data")
	// ErrVaultInput identifies a token or credential value that failed input validation.
	ErrVaultInput = errors.New("invalid JavDB input")
	// ErrVaultPersistence is returned when the encrypted value could not be stored.
	ErrVaultPersistence = errors.New("JavDB persistence failed")
	// ErrVaultUnavailable identifies a nil, closed, or otherwise unavailable manager.
	ErrVaultUnavailable = errors.New("JavDB vault unavailable")
)

func ctxErrIfSet(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

func (m *SessionManager) recordVaultCheck(status CheckStatus) {
	m.mu.Lock()
	if !m.closed {
		m.lastCheck = status
		m.checkedAt = time.Now().UTC()
	}
	m.mu.Unlock()
}

// AppCaptcha represents a JavDB App login captcha challenge.
type AppCaptcha struct {
	Key       string `json:"captcha_key"`
	Image     []byte `json:"-"`
	ExpiresIn int    `json:"expires_in_seconds"`
}

// AppMovieDetail holds structured movie metadata returned by the JavDB App API.
type AppMovieDetail struct {
	Title           string
	ReleaseDate     string
	Studio          string
	Label           string
	Series          string
	Director        string
	Plot            string
	CoverURL        string
	PreviewVideoURL string
	Runtime         int
	Actors          []string
	Genres          []string
	Screenshots     []string
}

type appSDKClient interface {
	CheckAuth(ctx context.Context) error
	FetchCaptcha(ctx context.Context) (sdkauth.LoginCaptcha, error)
	Login(ctx context.Context, username, password string) (string, error)
	LoginWithCaptcha(ctx context.Context, username, password, captchaKey, answer string) (string, error)
	Search(ctx context.Context, query sdkjavdb.SearchQuery) (sdkjavdb.SearchResult, error)
	GetMovie(ctx context.Context, movieID string) (sdkmovie.Movie, error)
	ListEntityMovies(ctx context.Context, kind, entityID string, opt sdkjavdb.EntityMoviesQuery) (sdkmovie.Page, error)
	AllEntityMovies(ctx context.Context, kind, entityID string, opt sdkjavdb.EntityMoviesQuery, maxPages int) ([]sdkmovie.Movie, error)
	ListMyLists(ctx context.Context, page, limit int, sortBy string) (sdklist.Page, error)
	ListMovieMemberships(ctx context.Context, movieID string) ([]sdklist.Membership, error)
	AddMovieToList(ctx context.Context, listID, movieID string) error
	RemoveMovieFromList(ctx context.Context, listID, movieID string) error
	AllCollected(ctx context.Context, kind string) ([]sdkentity.Entity, error)
}

type realAppSDKClient struct {
	client *javdbsdk.Client
}

func (r *realAppSDKClient) CheckAuth(ctx context.Context) error { return r.client.CheckAuth(ctx) }
func (r *realAppSDKClient) FetchCaptcha(ctx context.Context) (sdkauth.LoginCaptcha, error) {
	return r.client.FetchCaptcha(ctx)
}
func (r *realAppSDKClient) Login(ctx context.Context, username, password string) (string, error) {
	return r.client.Login(ctx, username, password)
}
func (r *realAppSDKClient) LoginWithCaptcha(ctx context.Context, username, password, captchaKey, answer string) (string, error) {
	return r.client.LoginWithCaptcha(ctx, username, password, captchaKey, answer)
}
func (r *realAppSDKClient) Search(ctx context.Context, query sdkjavdb.SearchQuery) (sdkjavdb.SearchResult, error) {
	return r.client.Search(ctx, query)
}
func (r *realAppSDKClient) GetMovie(ctx context.Context, movieID string) (sdkmovie.Movie, error) {
	return r.client.GetMovie(ctx, movieID)
}
func (r *realAppSDKClient) ListEntityMovies(ctx context.Context, kind, entityID string, opt sdkjavdb.EntityMoviesQuery) (sdkmovie.Page, error) {
	return r.client.ListEntityMovies(ctx, kind, entityID, opt)
}
func (r *realAppSDKClient) AllEntityMovies(ctx context.Context, kind, entityID string, opt sdkjavdb.EntityMoviesQuery, maxPages int) ([]sdkmovie.Movie, error) {
	return r.client.AllEntityMovies(ctx, kind, entityID, opt, maxPages)
}
func (r *realAppSDKClient) ListMyLists(ctx context.Context, page, limit int, sortBy string) (sdklist.Page, error) {
	return r.client.ListMyLists(ctx, page, limit, sortBy)
}
func (r *realAppSDKClient) ListMovieMemberships(ctx context.Context, movieID string) ([]sdklist.Membership, error) {
	return r.client.ListMovieMemberships(ctx, movieID)
}
func (r *realAppSDKClient) AddMovieToList(ctx context.Context, listID, movieID string) error {
	return r.client.AddMovieToList(ctx, listID, movieID)
}
func (r *realAppSDKClient) RemoveMovieFromList(ctx context.Context, listID, movieID string) error {
	return r.client.RemoveMovieFromList(ctx, listID, movieID)
}
func (r *realAppSDKClient) AllCollected(ctx context.Context, kind string) ([]sdkentity.Entity, error) {
	return r.client.AllCollected(ctx, kind)
}

func defaultAppFactory(host, token string) (appSDKClient, error) {
	h := strings.TrimSpace(host)
	if h == "" {
		h = javdbsdk.HostMirror
	}
	opts := []javdbsdk.Option{
		javdbsdk.WithHost(h),
		javdbsdk.WithLanguage("zh-TW"),
		javdbsdk.WithTimeout(defaultCheckTimeout),
	}
	if token != "" {
		opts = append(opts, javdbsdk.WithToken(token))
	}
	if proxy := appProxyFromEnv(); proxy != "" {
		opts = append(opts, javdbsdk.WithProxy(proxy))
	}
	client, err := javdbsdk.New(opts...)
	if err != nil {
		return nil, err
	}
	return &realAppSDKClient{client: client}, nil
}

func appProxyFromEnv() string {
	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy", "HTTP_PROXY", "http_proxy"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return ""
}

func (m *SessionManager) buildAppClient(host, token string) (appSDKClient, error) {
	if m != nil && m.appFactory != nil {
		return m.appFactory(host, token)
	}
	return defaultAppFactory(host, token)
}

// NewAppTokenSession constructs an in-memory App API token session.
func NewAppTokenSession(token, host string, factory func(host, token string) (appSDKClient, error)) (*SessionConfig, error) {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" || hasControl(trimmed) || strings.ContainsAny(trimmed, " \t\r\n") {
		return nil, ErrVaultInput
	}
	h := strings.TrimSpace(host)
	if h == "" {
		h = javdbsdk.HostMirror
	}
	var client appSDKClient
	var err error
	if factory != nil {
		client, err = factory(h, trimmed)
	} else {
		client, err = defaultAppFactory(h, trimmed)
	}
	if err != nil {
		return nil, err
	}
	return &SessionConfig{
		mode:      ModeAppToken,
		appToken:  trimmed,
		appHost:   h,
		appClient: client,
	}, nil
}

func (s *SessionConfig) snapshotApp() (appSDKClient, bool) {
	if s == nil {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.mode != ModeAppToken || s.appClient == nil {
		return nil, false
	}
	return s.appClient, true
}

func checkAppTokenSession(ctx context.Context, candidate *SessionConfig) CheckResult {
	client, ok := candidate.snapshotApp()
	if !ok {
		return CheckResult{Status: StatusUnexpected}
	}
	if err := client.CheckAuth(ctx); err != nil {
		return CheckResult{Status: classifyAppError(ctx, err)}
	}
	return CheckResult{Status: StatusAuthenticated}
}

type appTokenVaultPayload struct {
	Version int    `json:"version"`
	Host    string `json:"host"`
	Token   string `json:"token"`
}

func encryptAppTokenSession(session *SessionConfig, key []byte) ([]byte, error) {
	if len(key) != 32 || session == nil {
		return nil, ErrVaultKey
	}
	session.mu.RLock()
	token := session.appToken
	host := session.appHost
	mode := session.mode
	closed := session.closed
	session.mu.RUnlock()
	if closed || mode != ModeAppToken || token == "" {
		return nil, ErrVaultData
	}
	plaintext, err := json.Marshal(appTokenVaultPayload{
		Version: 1,
		Host:    host,
		Token:   token,
	})
	if err != nil {
		return nil, ErrVaultData
	}
	defer zeroBytes(plaintext)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrVaultKey
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrVaultKey
	}
	nonce := make([]byte, appTokenVaultNonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, ErrVaultData
	}
	sealed := gcm.Seal(nil, nonce, plaintext, []byte(appTokenVaultAAD))
	out := make([]byte, 0, len(appTokenVaultMagic)+1+len(nonce)+len(sealed))
	out = append(out, appTokenVaultMagic...)
	out = append(out, appTokenVaultVersion)
	out = append(out, nonce...)
	out = append(out, sealed...)
	return out, nil
}

func decryptAppTokenSession(ciphertext, key []byte, factory func(host, token string) (appSDKClient, error)) (*SessionConfig, error) {
	if len(key) != 32 {
		return nil, ErrVaultKey
	}
	headerLen := len(appTokenVaultMagic) + 1
	if len(ciphertext) < headerLen+appTokenVaultNonceSize+appTokenVaultTagSize || len(ciphertext) > maxVaultCiphertextSize {
		return nil, ErrVaultData
	}
	if string(ciphertext[:len(appTokenVaultMagic)]) != appTokenVaultMagic || ciphertext[len(appTokenVaultMagic)] != appTokenVaultVersion {
		return nil, ErrVaultData
	}
	nonce := ciphertext[headerLen : headerLen+appTokenVaultNonceSize]
	sealed := ciphertext[headerLen+appTokenVaultNonceSize:]
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrVaultKey
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrVaultKey
	}
	plaintext, err := gcm.Open(nil, nonce, sealed, []byte(appTokenVaultAAD))
	if err != nil {
		return nil, ErrVaultData
	}
	defer zeroBytes(plaintext)
	var payload appTokenVaultPayload
	if err := json.Unmarshal(plaintext, &payload); err != nil || payload.Version != 1 || strings.TrimSpace(payload.Token) == "" {
		return nil, ErrVaultData
	}
	return NewAppTokenSession(payload.Token, payload.Host, factory)
}

// FetchAppCaptcha fetches a login captcha image from the JavDB App API.
func (m *SessionManager) FetchAppCaptcha(ctx context.Context, host string) (AppCaptcha, error) {
	if m == nil || m.isClosed() {
		return AppCaptcha{}, ErrVaultUnavailable
	}
	if ctx == nil {
		ctx = context.Background()
	}
	client, err := m.buildAppClient(host, "")
	if err != nil {
		return AppCaptcha{}, err
	}
	if !m.acquire(ctx) {
		return AppCaptcha{}, ctxErr(ctx)
	}
	defer m.release()
	challenge, err := client.FetchCaptcha(ctx)
	if err != nil {
		return AppCaptcha{}, err
	}
	return AppCaptcha{
		Key:       challenge.Key,
		Image:     challenge.Image,
		ExpiresIn: int(challenge.ExpiresIn.Seconds()),
	}, nil
}

// LoginAppPersisted signs into the JavDB App API, encrypts the resulting JWT,
// and installs ModeAppToken after persistence succeeds.
func (m *SessionManager) LoginAppPersisted(ctx context.Context, username, password, captchaKey, captchaAnswer, host string, key []byte, persist func([]byte) error) (CheckResult, error) {
	if m == nil {
		return CheckResult{Status: StatusUnexpected}, ErrVaultUnavailable
	}
	if len(key) != 32 {
		return CheckResult{Status: StatusUnexpected}, ErrVaultKey
	}
	if persist == nil {
		return CheckResult{Status: StatusUnexpected}, ErrVaultUnavailable
	}
	if strings.TrimSpace(username) == "" || password == "" {
		return CheckResult{Status: StatusUnexpected}, ErrVaultInput
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !m.acquire(ctx) {
		return CheckResult{Status: statusForContextError(ctxErr(ctx))}, nil
	}
	client, err := m.buildAppClient(host, "")
	if err != nil {
		m.release()
		return CheckResult{Status: StatusUnexpected}, err
	}
	var token string
	if strings.TrimSpace(captchaKey) != "" {
		token, err = client.LoginWithCaptcha(ctx, strings.TrimSpace(username), password, strings.TrimSpace(captchaKey), strings.TrimSpace(captchaAnswer))
	} else {
		token, err = client.Login(ctx, strings.TrimSpace(username), password)
	}
	m.release()
	if err != nil {
		return CheckResult{Status: classifyAppError(ctx, err)}, err
	}
	return m.ReplaceAppTokenPersisted(ctx, token, host, key, persist)
}

// ReplaceAppTokenPersisted validates an App API JWT, encrypts it, persists it,
// and installs ModeAppToken.
func (m *SessionManager) ReplaceAppTokenPersisted(ctx context.Context, token, host string, key []byte, persist func([]byte) error) (CheckResult, error) {
	if m == nil {
		return CheckResult{Status: StatusUnexpected}, ErrVaultUnavailable
	}
	if len(key) != 32 {
		return CheckResult{Status: StatusUnexpected}, ErrVaultKey
	}
	if persist == nil {
		return CheckResult{Status: StatusUnexpected}, ErrVaultUnavailable
	}
	if !m.acquire(ctx) {
		return CheckResult{Status: statusForContextError(ctxErr(ctx))}, nil
	}
	defer m.release()
	if m.isClosed() {
		return CheckResult{Status: StatusUnexpected}, ErrVaultUnavailable
	}
	candidate, err := NewAppTokenSession(token, host, m.appFactory)
	if err != nil {
		return CheckResult{Status: StatusUnexpected}, ErrVaultInput
	}
	result := m.check(ctx, candidate)
	if result.Status != StatusAuthenticated {
		_ = candidate.Close()
		return result, nil
	}
	if err := ctxErrIfSet(ctx); err != nil {
		_ = candidate.Close()
		return CheckResult{Status: statusForContextError(err)}, nil
	}
	ciphertext, err := encryptAppTokenSession(candidate, key)
	if err != nil {
		_ = candidate.Close()
		return result, ErrVaultData
	}
	if err := persist(ciphertext); err != nil {
		_ = candidate.Close()
		return result, ErrVaultPersistence
	}
	m.install(candidate, result.Status)
	return result, nil
}

// RestoreAppToken decrypts and validates a persisted App API JWT on startup.
func (m *SessionManager) RestoreAppToken(ctx context.Context, ciphertext, key []byte) (CheckResult, error) {
	if m == nil {
		return CheckResult{Status: StatusUnexpected}, ErrVaultUnavailable
	}
	if !m.acquire(ctx) {
		result := CheckResult{Status: statusForContextError(ctxErr(ctx))}
		m.recordVaultCheck(result.Status)
		return result, nil
	}
	defer m.release()
	if m.isClosed() {
		return CheckResult{Status: StatusUnexpected}, ErrVaultUnavailable
	}
	candidate, err := decryptAppTokenSession(ciphertext, key, m.appFactory)
	if err != nil {
		return CheckResult{Status: StatusUnexpected}, err
	}
	result := m.check(ctx, candidate)
	if result.Status != StatusAuthenticated {
		_ = candidate.Close()
		m.recordVaultCheck(result.Status)
		return result, nil
	}
	m.install(candidate, result.Status)
	return result, nil
}

func (m *SessionManager) activeAppClient() (appSDKClient, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.RLock()
	active, closed := m.active, m.closed
	m.mu.RUnlock()
	if closed || active == nil {
		return nil, false
	}
	return active.snapshotApp()
}

// LookupAppMovieDetail fetches structured movie metadata via the active App API session.
func (m *SessionManager) LookupAppMovieDetail(ctx context.Context, videoID string) (AppMovieDetail, error) {
	if !validVideoID(videoID) {
		return AppMovieDetail{}, errors.New("invalid JavDB video id")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if m == nil || !m.acquire(ctx) {
		return AppMovieDetail{}, ErrPageSessionUnavailable
	}
	defer m.release()
	client, ok := m.activeAppClient()
	if !ok {
		return AppMovieDetail{}, ErrPageSessionUnavailable
	}
	movie, err := client.GetMovie(ctx, videoID)
	if err != nil {
		return AppMovieDetail{}, mapAppPageError(ctx, err)
	}
	raw := movie.Fields
	if raw == nil {
		raw = map[string]any{}
	}
	if appString(raw["title"]) == "" && movie.Title != "" {
		raw["title"] = movie.Title
	}
	if appString(raw["release_date"]) == "" && movie.ReleaseDate != "" {
		raw["release_date"] = movie.ReleaseDate
	}
	if appString(raw["cover_url"]) == "" && movie.ThumbnailURL != "" {
		raw["cover_url"] = movie.ThumbnailURL
	}
	if appString(raw["preview_video_url"]) == "" && movie.PreviewVideoURL != "" {
		raw["preview_video_url"] = movie.PreviewVideoURL
	}
	if appInt(raw["duration"]) == 0 && movie.DurationMinutes != nil && *movie.DurationMinutes > 0 {
		raw["duration"] = int(*movie.DurationMinutes)
	}
	return parseAppMovieDetail(raw)
}

func parseAppMovieDetail(raw map[string]any) (AppMovieDetail, error) {
	title := strings.TrimSpace(appString(raw["title"]))
	if title == "" {
		return AppMovieDetail{}, errors.New("JavDB App API movie detail missing title")
	}
	d := AppMovieDetail{
		Title:           title,
		ReleaseDate:     strings.TrimSpace(appString(raw["release_date"])),
		Studio:          strings.TrimSpace(appString(raw["maker_name"])),
		Label:           strings.TrimSpace(appString(raw["publisher_name"])),
		Series:          strings.TrimSpace(appString(raw["series_name"])),
		Director:        strings.TrimSpace(appString(raw["director_name"])),
		Plot:            strings.TrimSpace(appString(raw["summary"])),
		CoverURL:        safeAppURL(appString(raw["cover_url"])),
		PreviewVideoURL: safeAppURL(appString(raw["preview_video_url"])),
		Runtime:         appInt(raw["duration"]),
	}
	if d.CoverURL == "" {
		d.CoverURL = safeAppURL(appString(raw["thumb_url"]))
	}
	if d.Studio == "" {
		d.Studio = nestedName(raw["maker"])
	}
	if d.Label == "" {
		d.Label = nestedName(raw["publisher"])
	}
	if d.Series == "" {
		d.Series = nestedName(raw["series"])
	}
	if d.Director == "" {
		d.Director = nestedName(raw["director"])
	}
	d.Actors = extractNamedSlice(raw["actors"])
	d.Genres = extractNamedSlice(raw["tags"])
	if len(d.Genres) == 0 {
		d.Genres = extractNamedSlice(raw["genres"])
	}
	if imgs, ok := raw["preview_images"].([]any); ok {
		for _, item := range imgs {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			u := safeAppURL(appString(m["large_url"]))
			if u == "" {
				u = safeAppURL(appString(m["thumb_url"]))
			}
			if u != "" {
				d.Screenshots = append(d.Screenshots, u)
			}
		}
	}
	return d, nil
}

func decodeSearchSlice(res sdkjavdb.SearchResult, key string) []map[string]any {
	raw, ok := res.Data[key]
	if !ok || len(raw) == 0 {
		return nil
	}
	var items []map[string]any
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil
	}
	return items
}

func searchApp(ctx context.Context, client appSDKClient, query, filter string) SearchPage {
	opt := sdkjavdb.SearchQuery{Keyword: query, Zone: sdkjavdb.ZoneAll, Page: 1, Limit: maxSearchResults}
	if filter == "prefix" {
		opt.Dimension = "movie"
	}
	res, err := client.Search(ctx, opt)
	if err != nil {
		return SearchPage{Status: classifyAppError(ctx, err), Error: "JavDB 搜索请求失败"}
	}
	items := appMoviesToHits(decodeSearchSlice(res, "movies"))
	return SearchPage{Status: StatusAuthenticated, Items: items}
}

func searchActorsApp(ctx context.Context, client appSDKClient, query string) SearchPage {
	res, err := client.Search(ctx, sdkjavdb.SearchQuery{Keyword: query, Dimension: "actor", Zone: sdkjavdb.ZoneAll, Page: 1, Limit: maxSearchResults})
	if err != nil {
		return SearchPage{Status: classifyAppError(ctx, err), Error: "JavDB 演员搜索失败"}
	}
	rawActors := decodeSearchSlice(res, "actors")
	actors := make([]ActorHit, 0, len(rawActors))
	for _, item := range rawActors {
		id := strings.TrimSpace(appString(item["id"]))
		name := strings.TrimSpace(appString(item["name"]))
		if id == "" || name == "" {
			continue
		}
		actors = append(actors, ActorHit{
			ID:   id,
			Name: name,
			URL:  "https://javdb.com/actors/" + url.PathEscape(id),
		})
	}
	return SearchPage{Status: StatusAuthenticated, Actors: actors}
}

const maxActorFilmographyPages = 100

func actorFilmographyApp(ctx context.Context, m *SessionManager, client appSDKClient, actorID, actorName string) (ActorFilmography, error) {
	var movies []sdkmovie.Movie
	seen := make(map[string]struct{})
	for page := 1; page <= maxActorFilmographyPages; page++ {
		if page > 1 && (m == nil || !m.pace(ctx)) {
			return ActorFilmography{}, mapAppPageError(ctx, ctxErr(ctx))
		}
		result, err := client.ListEntityMovies(ctx, "actor", actorID, sdkjavdb.EntityMoviesQuery{
			Zone:  sdkjavdb.ZoneCensored,
			Sort:  "release",
			Order: "desc",
			Limit: 50,
			Page:  page,
		})
		if err != nil {
			return ActorFilmography{}, mapAppPageError(ctx, err)
		}
		if len(result.Items) == 0 {
			break
		}
		for _, movie := range result.Items {
			id := strings.TrimSpace(movie.ID)
			if id != "" {
				if _, dup := seen[id]; dup {
					continue
				}
				seen[id] = struct{}{}
			}
			movies = append(movies, movie)
		}
	}
	rawMovies := make([]map[string]any, 0, len(movies))
	for _, m := range movies {
		entry := m.Fields
		if entry == nil {
			entry = map[string]any{}
		}
		if appString(entry["id"]) == "" && m.ID != "" {
			entry["id"] = m.ID
		}
		if appString(entry["number"]) == "" && m.Number != "" {
			entry["number"] = m.Number
		}
		if appString(entry["title"]) == "" && m.Title != "" {
			entry["title"] = m.Title
		}
		if appString(entry["release_date"]) == "" && m.ReleaseDate != "" {
			entry["release_date"] = m.ReleaseDate
		}
		if appString(entry["thumb_url"]) == "" && m.ThumbnailURL != "" {
			entry["thumb_url"] = m.ThumbnailURL
		}
		rawMovies = append(rawMovies, entry)
	}
	return ActorFilmography{
		ActorID: actorID,
		Actor:   strings.TrimSpace(actorName),
		Items:   appMoviesToHits(rawMovies),
	}, nil
}

func userListsApp(ctx context.Context, m *SessionManager, client appSDKClient) UserListsResult {
	var out []UserList
	seen := make(map[string]struct{})
	for page := 1; ; page++ {
		if page > 1 && (m == nil || !m.pace(ctx)) {
			return UserListsResult{Status: statusForContextError(ctxErr(ctx))}
		}
		res, err := client.ListMyLists(ctx, page, 100, "created")
		if err != nil {
			return UserListsResult{Status: classifyAppError(ctx, err)}
		}
		if len(res.Items) == 0 {
			break
		}
		added := 0
		for _, item := range res.Items {
			id := strings.TrimSpace(item.ID)
			name := cleanListName(item.Name)
			if !validListID(id) || name == "" {
				continue
			}
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			added++
			out = append(out, UserList{ID: id, Name: name})
		}
		if added == 0 {
			break
		}
	}
	return UserListsResult{Status: StatusAuthenticated, Lists: out}
}

func simpleListsApp(ctx context.Context, client appSDKClient, videoID VideoID) SimpleListsResult {
	raw, err := client.ListMovieMemberships(ctx, string(videoID))
	if err != nil {
		return SimpleListsResult{Status: classifyAppError(ctx, err)}
	}
	lists := make([]SimpleList, 0, len(raw))
	for _, item := range raw {
		id := strings.TrimSpace(item.ListID)
		name := cleanListName(item.Name)
		if !validListID(id) || name == "" {
			continue
		}
		lists = append(lists, SimpleList{ID: id, Name: name, Checked: item.HasMovie})
	}
	return SimpleListsResult{Status: StatusAuthenticated, Lists: lists}
}

func listState(lists []SimpleList, id string) (SimpleList, bool) {
	for _, list := range lists {
		if list.ID == id {
			return list, true
		}
	}
	return SimpleList{}, false
}

func addToListApp(ctx context.Context, m *SessionManager, client appSDKClient, videoID VideoID, listID string) AddResult {
	pre := simpleListsApp(ctx, client, videoID)
	if pre.Status != StatusAuthenticated {
		return AddResult{Status: pre.Status, Outcome: AddNotAttempted}
	}
	state, found := listState(pre.Lists, listID)
	if !found {
		return AddResult{Status: StatusAuthenticated, Outcome: AddListNotFound}
	}
	if state.Checked {
		return AddResult{Status: StatusAuthenticated, Outcome: AddAlreadyAdded}
	}
	if err := ctx.Err(); err != nil {
		return AddResult{Status: statusForContextError(err), Outcome: AddNotAttempted}
	}
	if m == nil || !m.pace(ctx) {
		return AddResult{Status: statusForContextError(ctxErr(ctx)), Outcome: AddNotAttempted}
	}
	err := client.AddMovieToList(ctx, listID, string(videoID))
	if ctx.Err() != nil {
		return AddResult{Status: statusForContextError(ctx.Err()), Outcome: AddUncertain, Attempted: true}
	}
	if m == nil || !m.pace(ctx) {
		return AddResult{Status: statusForContextError(ctxErr(ctx)), Outcome: AddUncertain, Attempted: true}
	}
	readback := simpleListsApp(ctx, client, videoID)
	if readback.Status != StatusAuthenticated {
		return AddResult{Status: readback.Status, Outcome: AddUncertain, Attempted: true}
	}
	if after, ok := listState(readback.Lists, listID); ok && after.Checked {
		return AddResult{Status: StatusAuthenticated, Outcome: AddAdded, Attempted: true}
	}
	if err != nil {
		return AddResult{Status: classifyAppError(ctx, err), Outcome: AddUncertain, Attempted: true}
	}
	return AddResult{Status: StatusAuthenticated, Outcome: AddUncertain, Attempted: true}
}

func removeFromListApp(ctx context.Context, m *SessionManager, client appSDKClient, videoID VideoID, listID string) RemoveResult {
	pre := simpleListsApp(ctx, client, videoID)
	if pre.Status != StatusAuthenticated {
		return RemoveResult{Status: pre.Status, Outcome: RemoveNotAttempted}
	}
	state, found := listState(pre.Lists, listID)
	if !found {
		return RemoveResult{Status: StatusAuthenticated, Outcome: RemoveListNotFound}
	}
	if !state.Checked {
		return RemoveResult{Status: StatusAuthenticated, Outcome: RemoveAlreadyAbsent}
	}
	if err := ctx.Err(); err != nil {
		return RemoveResult{Status: statusForContextError(err), Outcome: RemoveNotAttempted}
	}
	if m == nil || !m.pace(ctx) {
		return RemoveResult{Status: statusForContextError(ctxErr(ctx)), Outcome: RemoveNotAttempted}
	}
	err := client.RemoveMovieFromList(ctx, listID, string(videoID))
	if ctx.Err() != nil {
		return RemoveResult{Status: statusForContextError(ctx.Err()), Outcome: RemoveUncertain, Attempted: true}
	}
	if m == nil || !m.pace(ctx) {
		return RemoveResult{Status: statusForContextError(ctxErr(ctx)), Outcome: RemoveUncertain, Attempted: true}
	}
	readback := simpleListsApp(ctx, client, videoID)
	if readback.Status != StatusAuthenticated {
		return RemoveResult{Status: readback.Status, Outcome: RemoveUncertain, Attempted: true}
	}
	if after, ok := listState(readback.Lists, listID); ok && !after.Checked {
		return RemoveResult{Status: StatusAuthenticated, Outcome: RemoveRemoved, Attempted: true}
	}
	if err != nil {
		return RemoveResult{Status: classifyAppError(ctx, err), Outcome: RemoveUncertain, Attempted: true}
	}
	return RemoveResult{Status: StatusAuthenticated, Outcome: RemoveUncertain, Attempted: true}
}

func collectedApp(ctx context.Context, client appSDKClient, key string) ([]collectionItem, error) {
	raw, err := client.AllCollected(ctx, key)
	if err != nil {
		return nil, mapAppPageError(ctx, err)
	}
	items := make([]collectionItem, 0, len(raw))
	for _, entry := range raw {
		id := strings.TrimSpace(entry.ID)
		name := cleanCollectionName(entry.Name)
		if id == "" || name == "" {
			continue
		}
		items = append(items, collectionItem{ID: id, Name: name})
	}
	return items, nil
}

func appMoviesToHits(movies []map[string]any) []SearchHit {
	hits := make([]SearchHit, 0, len(movies))
	for _, m := range movies {
		id := strings.TrimSpace(appString(m["id"]))
		number := strings.TrimSpace(appString(m["number"]))
		title := strings.TrimSpace(appString(m["title"]))
		if !validVideoID(id) || (number == "" && title == "") {
			continue
		}
		if len(hits) >= maxSearchResults {
			break
		}
		thumb := safeAppURL(appString(m["thumb_url"]))
		if thumb == "" {
			thumb = safeAppURL(appString(m["cover_url"]))
		}
		hits = append(hits, SearchHit{
			VideoID:     id,
			Number:      number,
			Title:       title,
			ReleaseDate: strings.TrimSpace(appString(m["release_date"])),
			URL:         "https://javdb.com/v/" + id,
			Thumbnail:   thumb,
			Actors:      extractNamedSlice(m["actors"]),
		})
	}
	return hits
}

func classifyAppError(ctx context.Context, err error) CheckStatus {
	if ctx != nil && ctx.Err() != nil {
		return statusForContextError(ctx.Err())
	}
	if err == nil {
		return StatusAuthenticated
	}
	var authReq *sdkapierror.AuthRequired
	if errors.As(err, &authReq) {
		return StatusUnauthenticated
	}
	if errors.Is(err, context.Canceled) {
		return StatusCancelled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return StatusTimeout
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "http 429"), strings.Contains(msg, "rate limit"):
		return StatusRateLimited
	case strings.Contains(msg, "http 403"):
		return StatusForbidden
	case strings.Contains(msg, "http 401"):
		return StatusUnauthenticated
	case strings.Contains(msg, "timeout"), strings.Contains(msg, "deadline"):
		return StatusTimeout
	default:
		return StatusUnexpected
	}
}

func mapAppPageError(ctx context.Context, err error) error {
	switch classifyAppError(ctx, err) {
	case StatusCancelled:
		return ctx.Err()
	case StatusUnauthenticated:
		return ErrPageRequiresLogin
	case StatusForbidden, StatusRateLimited, StatusChallenge:
		return ErrPageChallenged
	default:
		return err
	}
}

func appString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case json.Number:
		return t.String()
	case fmt.Stringer:
		return t.String()
	default:
		return fmt.Sprint(t)
	}
}

func appInt(v any) int {
	switch t := v.(type) {
	case int:
		return t
	case int64:
		return int(t)
	case float64:
		return int(t)
	case json.Number:
		n, _ := t.Int64()
		return int(n)
	default:
		return 0
	}
}

func nestedName(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	return strings.TrimSpace(appString(m["name"]))
}

func extractNamedSlice(v any) []string {
	raw, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		switch t := item.(type) {
		case string:
			if s := strings.TrimSpace(t); s != "" {
				out = append(out, s)
			}
		case map[string]any:
			if s := strings.TrimSpace(appString(t["name"])); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func safeAppURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || hasControl(raw) {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
		return ""
	}
	return u.String()
}
