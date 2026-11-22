package jellyfin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"avda/internal/integrations/mediaserver"
)

const (
	defaultTimeout          = 10 * time.Second
	defaultMaxResponseBytes = 2 << 20
	maxResponseBytes        = 8 << 20
	defaultRecentLimit      = 20
	maxRecentLimit          = 50
	pathLookupPageSize      = 200
	maxPathLookupItems      = 10000
	maxPathLookupPages      = maxPathLookupItems / pathLookupPageSize
	maxPathLookupBytes      = 16 << 20
	maxPathLookupDuration   = 30 * time.Second
	maxLibraryPageLimit     = 100
)

var (
	// ErrNotConfigured is returned when the server URL or API key is missing.
	ErrNotConfigured = errors.New("Jellyfin is not configured")
	// ErrInvalidConfiguration indicates invalid operator-supplied settings.
	ErrInvalidConfiguration = errors.New("invalid Jellyfin configuration")
	// ErrInvalidPath indicates a media path that is not a safe absolute path.
	ErrInvalidPath = errors.New("invalid Jellyfin media path")
	// ErrInvalidMediaUpdate indicates an unsupported filesystem change kind.
	ErrInvalidMediaUpdate = errors.New("invalid Jellyfin media update type")
)

// Config contains operator-owned Jellyfin connection settings. APIKey is
// private to the client and is never included in results or errors.
type Config struct {
	URL              string
	APIKey           string
	UserID           string
	Client           *http.Client
	Timeout          time.Duration
	MaxResponseBytes int64
}

// ConfigFromEnv reads the Jellyfin settings used by the AVDA server process.
// An empty URL or API key leaves the client not configured.
func ConfigFromEnv() Config {
	return Config{
		URL:    strings.TrimSpace(os.Getenv("AVDA_JELLYFIN_URL")),
		APIKey: strings.TrimSpace(os.Getenv("AVDA_JELLYFIN_API_KEY")),
		UserID: strings.TrimSpace(os.Getenv("AVDA_JELLYFIN_USER_ID")),
	}
}

// Client reads Jellyfin state and can send explicit media path-change notifications.
type Client struct {
	baseURL          *url.URL
	apiKey           string
	userID           string
	httpClient       *http.Client
	timeout          time.Duration
	maxResponseBytes int64
	serverIDMu       sync.Mutex
	serverID         string
	serverIDChecked  bool
}

var _ mediaserver.Adapter = (*Client)(nil)

// New constructs a client. Missing URL/key are allowed so callers can report
// not_configured without preventing AVDA from starting.
func New(config Config) (*Client, error) {
	config.URL = strings.TrimSpace(config.URL)
	config.APIKey = strings.TrimSpace(config.APIKey)
	config.UserID = strings.TrimSpace(config.UserID)
	if hasControl(config.UserID) || len(config.UserID) > 256 || hasControl(config.APIKey) || strings.ContainsAny(config.APIKey, `"\`) {
		return nil, ErrInvalidConfiguration
	}

	var base *url.URL
	if config.URL != "" {
		parsed, err := url.Parse(config.URL)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
			return nil, ErrInvalidConfiguration
		}
		base = parsed
	}

	client := http.Client{}
	if config.Client != nil {
		client = *config.Client
	}
	// Never forward the Jellyfin credential to a redirect target.
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	if config.Timeout <= 0 {
		config.Timeout = defaultTimeout
	}
	if config.MaxResponseBytes <= 0 {
		config.MaxResponseBytes = defaultMaxResponseBytes
	}
	if config.MaxResponseBytes > maxResponseBytes {
		config.MaxResponseBytes = maxResponseBytes
	}

	return &Client{
		baseURL:          base,
		apiKey:           config.APIKey,
		userID:           config.UserID,
		httpClient:       &client,
		timeout:          config.Timeout,
		maxResponseBytes: config.MaxResponseBytes,
	}, nil
}

// NewFromEnv constructs a client using ConfigFromEnv.
func NewFromEnv() (*Client, error) {
	return New(ConfigFromEnv())
}

// Configured reports whether both the server URL and API key are available.
func (c *Client) Configured() bool {
	return c != nil && c.baseURL != nil && c.apiKey != ""
}

// UserIDConfigured reports whether requests will include the configured user.
func (c *Client) UserIDConfigured() bool {
	return c != nil && c.userID != ""
}

// ConfigStatus returns a safe configuration state for connection indicators.
// User ID is optional to Jellyfin's endpoint, so a missing ID is reported
// separately while the client remains usable with an API key.
func (c *Client) ConfigStatus() string {
	if !c.Configured() {
		return "not_configured"
	}
	if !c.UserIDConfigured() {
		return "user_id_missing"
	}
	return "configured"
}

// Aliases preserve Jellyfin's existing API while allowing AVDA application
// code to use provider-neutral media server data types.
type Item = mediaserver.Item
type Library = mediaserver.Library
type LibraryPage = mediaserver.LibraryPage
type Image = mediaserver.Image

var safeItemID = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// Libraries lists the configured Jellyfin collections visible to the account.
func (c *Client) Libraries(ctx context.Context) ([]Library, error) {
	if !c.Configured() {
		return nil, ErrNotConfigured
	}
	query := url.Values{}
	if c.userID != "" {
		query.Set("userId", c.userID)
	}
	var response struct {
		Items []struct {
			ID             string `json:"Id"`
			Name           string `json:"Name"`
			CollectionType string `json:"CollectionType"`
		} `json:"Items"`
	}
	if err := c.getJSON(ctx, "/Library/MediaFolders", query, &response); err != nil {
		return nil, err
	}
	if response.Items == nil {
		return nil, &Error{Kind: ErrorInvalidResponse}
	}
	if len(response.Items) > 1000 {
		return nil, &Error{Kind: ErrorInvalidResponse}
	}
	out := make([]Library, 0, len(response.Items))
	for _, item := range response.Items {
		if !safeItemID.MatchString(item.ID) || strings.TrimSpace(item.Name) == "" || len(item.Name) > 512 || hasControl(item.Name) {
			return nil, &Error{Kind: ErrorInvalidResponse}
		}
		out = append(out, Library{ID: item.ID, Name: item.Name, CollectionType: item.CollectionType})
	}
	return out, nil
}

// BrowseLibrary returns a bounded page of movies and series from one library.
func (c *Client) BrowseLibrary(ctx context.Context, libraryID, itemType string, start, limit int) (LibraryPage, error) {
	if !c.Configured() {
		return LibraryPage{}, ErrNotConfigured
	}
	if ctx == nil || !safeItemID.MatchString(libraryID) || (itemType != "Movie" && itemType != "Series") || start < 0 || start > 1000000 {
		return LibraryPage{}, &Error{Kind: ErrorInvalidResponse}
	}
	if limit <= 0 || limit > maxLibraryPageLimit {
		limit = 48
	}
	query := url.Values{}
	query.Set("parentId", libraryID)
	query.Set("recursive", "true")
	query.Set("includeItemTypes", itemType)
	query.Set("fields", "DateCreated,ProductionYear,Path,Overview,Genres,People,Studios,PremiereDate,SeriesName,RunTimeTicks")
	query.Set("sortBy", "DateCreated")
	query.Set("sortOrder", "Descending")
	query.Set("startIndex", strconv.Itoa(start))
	query.Set("limit", strconv.Itoa(limit))
	query.Set("enableTotalRecordCount", "true")
	if c.userID != "" {
		query.Set("userId", c.userID)
	}
	var response remoteItems
	if err := c.getJSON(ctx, "/Items", query, &response); err != nil {
		return LibraryPage{}, err
	}
	if !response.totalCountPresent || len(response.Items) > limit {
		return LibraryPage{}, &Error{Kind: ErrorInvalidResponse}
	}
	items := make([]Item, 0, len(response.Items))
	for _, item := range response.Items {
		if !safeItemID.MatchString(item.ID) || strings.TrimSpace(item.Name) == "" || len(item.Name) > 2048 || hasControl(item.Name) || (item.Type != "Movie" && item.Type != "Series") {
			return LibraryPage{}, &Error{Kind: ErrorInvalidResponse}
		}
		webURL, _ := c.WebItemURL(ctx, item.ID)
		actors, _ := jellyfinPeople(item.People)
		studios := make([]string, 0, len(item.Studios))
		for _, studio := range item.Studios {
			if name := conciseJellyfinText(studio.Name, 120); name != "" {
				studios = append(studios, name)
			}
		}
		number := mediaNumberPattern.FindString(item.Name)
		if number == "" && item.Path != "" {
			number = mediaNumberPattern.FindString(path.Base(strings.ReplaceAll(item.Path, "\\", "/")))
		}
		items = append(items, Item{ID: item.ID, Name: item.Name, Type: item.Type, DateCreated: parseDate(item.DateCreated), ProductionYear: item.ProductionYear, URL: webURL, Number: strings.ToUpper(number), Overview: conciseJellyfinText(item.Overview, 2000), Actors: actors, Studios: cleanJellyfinNames(studios, 20), Genres: cleanJellyfinNames(item.Genres, 30), PremiereDate: parseDate(item.PremiereDate), Path: item.Path})
	}
	return LibraryPage{Items: items, Total: response.TotalRecordCount}, nil
}

// ItemPath returns the configured Jellyfin item's absolute filesystem path for
// trusted server-side context resolution. Callers must map it to an AVDA
// configured root before persisting or returning any path information.
func (c *Client) ItemPath(ctx context.Context, itemID string) (string, error) {
	if !c.Configured() {
		return "", ErrNotConfigured
	}
	if ctx == nil || !safeItemID.MatchString(itemID) {
		return "", &Error{Kind: ErrorInvalidResponse}
	}
	query := url.Values{}
	query.Set("fields", "Path")
	if c.userID != "" {
		query.Set("userId", c.userID)
	}
	var item remoteItem
	if err := c.getJSON(ctx, "/Items/"+itemID, query, &item); err != nil {
		return "", err
	}
	if item.ID != itemID || len(item.Path) > 4096 {
		return "", &Error{Kind: ErrorInvalidResponse}
	}
	cleanPath, err := cleanMediaPath(item.Path)
	if err != nil || cleanPath == "/" {
		return "", &Error{Kind: ErrorInvalidResponse}
	}
	return cleanPath, nil
}

// PrimaryImage safely fetches an item's poster using the private Jellyfin API key.
func (c *Client) PrimaryImage(ctx context.Context, itemID string) (Image, error) {
	if !c.Configured() {
		return Image{}, ErrNotConfigured
	}
	if ctx == nil || !safeItemID.MatchString(itemID) {
		return Image{}, &Error{Kind: ErrorInvalidResponse}
	}
	requestContext, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	target := *c.baseURL
	target.Path = strings.TrimRight(target.Path, "/") + "/Items/" + itemID + "/Images/Primary"
	query := url.Values{}
	query.Set("maxWidth", "720")
	query.Set("quality", "86")
	target.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(requestContext, http.MethodGet, target.String(), nil)
	if err != nil {
		return Image{}, &Error{Kind: ErrorRequest}
	}
	req.Header.Set("Accept", "image/*")
	req.Header.Set("User-Agent", "AVDA/0.1")
	req.Header.Set("Authorization", `MediaBrowser Client="AVDA", Device="AVDA server", DeviceId="avda", Version="0.1", Token="`+c.apiKey+`"`)
	response, err := c.httpClient.Do(req)
	if err != nil {
		if errors.Is(requestContext.Err(), context.Canceled) {
			return Image{}, &Error{Kind: ErrorCancelled}
		}
		if errors.Is(requestContext.Err(), context.DeadlineExceeded) {
			return Image{}, &Error{Kind: ErrorTimeout}
		}
		return Image{}, &Error{Kind: ErrorUnavailable}
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return Image{}, statusError(response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, c.maxResponseBytes+1))
	if err != nil {
		return Image{}, &Error{Kind: ErrorUnavailable}
	}
	if int64(len(data)) > c.maxResponseBytes {
		return Image{}, &Error{Kind: ErrorResponseTooLarge}
	}
	contentType := http.DetectContentType(data)
	switch contentType {
	case "image/jpeg", "image/png", "image/webp", "image/gif":
	default:
		return Image{}, &Error{Kind: ErrorInvalidResponse}
	}
	return Image{Data: data, ContentType: contentType}, nil
}

// SearchHit is the small, privacy-conscious subset returned by a library
// search. Filename is only the basename; the full server path is not exposed.
type SearchHit = mediaserver.SearchHit

var mediaNumberPattern = regexp.MustCompile(`(?i)\b[A-Z]{2,10}-[A-Z]?\d{2,5}\b`)

// Health is the result of a read-only authenticated request to /System/Info.
// Status is one of not_configured, connected, or user_id_missing.
type Health = mediaserver.Health

// Recent reads Jellyfin's Recently Added endpoint. Limits outside 1..50 are
// normalized to the safe default (zero) or the maximum (over 50).
func (c *Client) Recent(ctx context.Context, limit int) ([]Item, error) {
	if !c.Configured() {
		return nil, ErrNotConfigured
	}
	if limit <= 0 {
		limit = defaultRecentLimit
	}
	if limit > maxRecentLimit {
		limit = maxRecentLimit
	}

	query := url.Values{}
	query.Set("limit", strconv.Itoa(limit))
	query.Set("groupItems", "false")
	query.Set("fields", "DateCreated")
	if c.userID != "" {
		query.Set("userId", c.userID)
	}

	var remote []remoteItem
	if err := c.getJSON(ctx, "/Items/Latest", query, &remote); err != nil {
		return nil, err
	}
	if len(remote) > limit {
		remote = remote[:limit]
	}
	items := make([]Item, 0, len(remote))
	for _, item := range remote {
		webURL, _ := c.WebItemURL(ctx, item.ID)
		items = append(items, Item{
			ID:             item.ID,
			Name:           item.Name,
			Type:           item.Type,
			DateCreated:    parseDate(item.DateCreated),
			ProductionYear: item.ProductionYear,
			URL:            webURL,
		})
	}
	return items, nil
}

// Search finds a bounded set of movie and episode items by their indexed
// Jellyfin name. The query is sent only to the configured Jellyfin server.
func (c *Client) Search(ctx context.Context, term string, limit int) ([]SearchHit, error) {
	if !c.Configured() {
		return nil, ErrNotConfigured
	}
	term = strings.TrimSpace(term)
	if ctx == nil || term == "" || len([]rune(term)) > 200 || hasControl(term) {
		return nil, &Error{Kind: ErrorInvalidResponse}
	}
	if limit <= 0 || limit > maxRecentLimit {
		limit = defaultRecentLimit
	}
	query := url.Values{}
	query.Set("searchTerm", term)
	query.Set("recursive", "true")
	query.Set("includeItemTypes", "Movie,Series,Episode")
	query.Set("fields", "Path,DateCreated,ProductionYear,Overview,Genres,People,Studios,SeriesName,RunTimeTicks,PremiereDate")
	query.Set("startIndex", "0")
	query.Set("limit", strconv.Itoa(limit))
	query.Set("enableTotalRecordCount", "true")
	if c.userID != "" {
		query.Set("userId", c.userID)
	}

	var response remoteItems
	if err := c.getJSON(ctx, "/Items", query, &response); err != nil {
		return nil, err
	}
	if len(response.Items) > limit {
		return nil, &Error{Kind: ErrorInvalidResponse}
	}
	hits := make([]SearchHit, 0, len(response.Items))
	for _, item := range response.Items {
		if item.ID == "" || len(item.ID) > 256 || hasControl(item.ID) || strings.TrimSpace(item.Name) == "" || len(item.Name) > 2048 || hasControl(item.Name) {
			return nil, &Error{Kind: ErrorInvalidResponse}
		}
		filename := ""
		if item.Path != "" {
			filename = path.Base(strings.ReplaceAll(item.Path, "\\", "/"))
			if hasControl(filename) || len(filename) > 512 {
				return nil, &Error{Kind: ErrorInvalidResponse}
			}
		}
		number := mediaNumberPattern.FindString(item.Name)
		if number == "" {
			number = mediaNumberPattern.FindString(filename)
		}
		webURL, _ := c.WebItemURL(ctx, item.ID)
		actors, director := jellyfinPeople(item.People)
		studios := make([]string, 0, len(item.Studios))
		for _, studio := range item.Studios {
			if name := conciseJellyfinText(studio.Name, 120); name != "" {
				studios = append(studios, name)
			}
		}
		premiereDate := parseDate(item.PremiereDate)
		runtimeMinutes := 0
		if item.RunTimeTicks != nil && *item.RunTimeTicks > 0 {
			runtimeMinutes = int((*item.RunTimeTicks / 10_000_000) / 60)
		}
		hits = append(hits, SearchHit{
			ID:             item.ID,
			Name:           strings.TrimSpace(item.Name),
			Type:           item.Type,
			Filename:       filename,
			Number:         strings.ToUpper(number),
			Overview:       conciseJellyfinText(item.Overview, 2000),
			Actors:         actors,
			Genres:         cleanJellyfinNames(item.Genres, 30),
			Director:       director,
			Studios:        studios,
			SeriesName:     conciseJellyfinText(item.SeriesName, 160),
			RuntimeMinutes: runtimeMinutes,
			PremiereDate:   premiereDate,
			DateCreated:    parseDate(item.DateCreated),
			ProductionYear: item.ProductionYear,
			URL:            webURL,
		})
	}
	return hits, nil
}

// Health performs a small GET to Jellyfin's authenticated system information
// endpoint. A missing UserID is surfaced in the result but does not prevent the
// API-key-authenticated request.
func (c *Client) Health(ctx context.Context) (Health, error) {
	if !c.Configured() {
		return Health{Status: "not_configured"}, nil
	}
	var info remoteSystemInfo
	if err := c.getJSON(ctx, "/System/Info", nil, &info); err != nil {
		return Health{}, err
	}
	status := "connected"
	if !c.UserIDConfigured() {
		status = "user_id_missing"
	}
	return Health{Status: status, Connected: true, ServerName: info.ServerName, Version: info.Version}, nil
}

// MediaUpdateType is the filesystem change reported to Jellyfin.
type MediaUpdateType = mediaserver.ChangeType

const (
	MediaCreated  = mediaserver.ChangeCreated
	MediaModified = mediaserver.ChangeModified
	MediaDeleted  = mediaserver.ChangeDeleted
)

// NotifyPathUpdated reports one path change to Jellyfin. It uses Jellyfin's
// path-aware external-media notification endpoint; unlike RefreshLibrary, it
// does not request an unconditional full-library scan. The server may process
// the notification asynchronously, so a successful return does not prove the
// item has been indexed yet.
func (c *Client) NotifyPathUpdated(ctx context.Context, mediaPath string, updateType MediaUpdateType) error {
	if !c.Configured() {
		return ErrNotConfigured
	}
	cleanPath, err := cleanMediaPath(mediaPath)
	if err != nil {
		return err
	}
	switch updateType {
	case MediaCreated, MediaModified, MediaDeleted:
	default:
		return ErrInvalidMediaUpdate
	}
	body := mediaUpdateInfoDTO{Updates: []mediaUpdatePathDTO{{Path: cleanPath, UpdateType: updateType}}}
	return c.doJSON(ctx, http.MethodPost, "/Library/Media/Updated", nil, body, nil, nil)
}

// FindByPath searches Jellyfin's library for an item whose reported Path is
// exactly equal to exactPath after lexical path cleaning. Matching is
// case-sensitive and never falls back to the title or file name. Jellyfin's
// GetItems API does not accept a path filter, so this method pages through
// items requesting Fields=Path. It returns nil when the complete bounded
// search finds no exact path; a search-limit or timeout error is returned
// instead of claiming absence when the full result set was not checked.
func (c *Client) FindByPath(ctx context.Context, exactPath string) (*Item, error) {
	if !c.Configured() {
		return nil, ErrNotConfigured
	}
	cleanPath, err := cleanMediaPath(exactPath)
	if err != nil {
		return nil, err
	}

	lookupCtx, cancel := context.WithTimeout(ctx, maxPathLookupDuration)
	defer cancel()

	totalScanned := 0
	var totalResponseBytes int64
	for startIndex, pages := 0, 0; totalScanned < maxPathLookupItems && pages < maxPathLookupPages; {
		limit := pathLookupPageSize
		if remaining := maxPathLookupItems - totalScanned; remaining < limit {
			limit = remaining
		}
		query := url.Values{}
		query.Set("recursive", "true")
		query.Set("fields", "Path")
		query.Set("startIndex", strconv.Itoa(startIndex))
		query.Set("limit", strconv.Itoa(limit))

		var result remoteItems
		var responseBytes int64
		if err := c.doJSON(lookupCtx, http.MethodGet, "/Items", query, nil, &result, &responseBytes); err != nil {
			return nil, err
		}
		totalResponseBytes += responseBytes
		if totalResponseBytes > maxPathLookupBytes {
			return nil, &Error{Kind: ErrorPathLookupLimit}
		}
		if len(result.Items) == 0 {
			if result.totalCountPresent && result.TotalRecordCount > startIndex {
				return nil, &Error{Kind: ErrorInvalidResponse}
			}
			return nil, nil
		}
		if len(result.Items) > limit {
			return nil, &Error{Kind: ErrorInvalidResponse}
		}

		for _, remote := range result.Items {
			if remote.Path == "" || !sameMediaPath(remote.Path, cleanPath) {
				continue
			}
			if remote.ID == "" {
				return nil, &Error{Kind: ErrorInvalidResponse}
			}
			return &Item{ID: remote.ID, Name: remote.Name, Type: remote.Type}, nil
		}
		if result.totalCountPresent && startIndex+len(result.Items) > result.TotalRecordCount {
			return nil, &Error{Kind: ErrorInvalidResponse}
		}

		totalScanned += len(result.Items)
		startIndex += len(result.Items)
		pages++
		if result.totalCountPresent {
			if startIndex >= result.TotalRecordCount {
				return nil, nil
			}
		} else if len(result.Items) < limit {
			// Older server responses may omit TotalRecordCount. A short page is
			// the only safe end-of-results signal in that case.
			return nil, nil
		}
	}

	return nil, &Error{Kind: ErrorPathLookupLimit}
}

type mediaUpdateInfoDTO struct {
	Updates []mediaUpdatePathDTO `json:"Updates"`
}

type mediaUpdatePathDTO struct {
	Path       string          `json:"Path"`
	UpdateType MediaUpdateType `json:"UpdateType"`
}

type remoteItem struct {
	ID             string         `json:"Id"`
	Name           string         `json:"Name"`
	Type           string         `json:"Type"`
	Path           string         `json:"Path"`
	DateCreated    string         `json:"DateCreated"`
	ProductionYear *int           `json:"ProductionYear"`
	Overview       string         `json:"Overview"`
	Genres         []string       `json:"Genres"`
	People         []remotePerson `json:"People"`
	Studios        []remoteNameID `json:"Studios"`
	SeriesName     string         `json:"SeriesName"`
	RunTimeTicks   *int64         `json:"RunTimeTicks"`
	PremiereDate   string         `json:"PremiereDate"`
}

type remotePerson struct {
	Name string `json:"Name"`
	Type string `json:"Type"`
}

type remoteNameID struct {
	Name string `json:"Name"`
}

func jellyfinPeople(people []remotePerson) ([]string, string) {
	actors := make([]string, 0)
	directors := make([]string, 0)
	for _, person := range people {
		name := conciseJellyfinText(person.Name, 120)
		if name == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(person.Type)) {
		case "actor", "actress":
			actors = append(actors, name)
		case "director":
			directors = append(directors, name)
		}
	}
	actors = cleanJellyfinNames(actors, 20)
	directors = cleanJellyfinNames(directors, 5)
	return actors, strings.Join(directors, "、")
}

func cleanJellyfinNames(values []string, limit int) []string {
	seen := make(map[string]struct{}, len(values))
	cleaned := make([]string, 0, len(values))
	for _, value := range values {
		name := conciseJellyfinText(value, 120)
		key := strings.ToLower(name)
		if name == "" {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		cleaned = append(cleaned, name)
		if limit > 0 && len(cleaned) >= limit {
			break
		}
	}
	return cleaned
}

func conciseJellyfinText(value string, maxRunes int) string {
	value = strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
	runes := []rune(value)
	if maxRunes > 0 && len(runes) > maxRunes {
		return string(runes[:maxRunes-1]) + "…"
	}
	return value
}

type remoteItems struct {
	Items             []remoteItem `json:"Items"`
	TotalRecordCount  int          `json:"TotalRecordCount"`
	totalCountPresent bool
}

func (r *remoteItems) UnmarshalJSON(data []byte) error {
	var wire struct {
		Items            json.RawMessage `json:"Items"`
		TotalRecordCount *int            `json:"TotalRecordCount"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	if len(wire.Items) == 0 || strings.EqualFold(strings.TrimSpace(string(wire.Items)), "null") {
		return errors.New("Jellyfin item list is missing")
	}
	if err := json.Unmarshal(wire.Items, &r.Items); err != nil {
		return err
	}
	if r.Items == nil {
		return errors.New("Jellyfin item list is invalid")
	}
	if wire.TotalRecordCount != nil {
		if *wire.TotalRecordCount < 0 {
			return errors.New("Jellyfin item count is invalid")
		}
		r.TotalRecordCount = *wire.TotalRecordCount
		r.totalCountPresent = true
	}
	return nil
}

type remoteSystemInfo struct {
	ID         string `json:"Id"`
	ServerName string `json:"ServerName"`
	Version    string `json:"Version"`
}

// WebItemURL builds a link to a media item in the configured Jellyfin web client.
// Server ID comes from Jellyfin; the API key is never included in the URL.
func (c *Client) WebItemURL(ctx context.Context, itemID string) (string, error) {
	if !c.Configured() || !safeItemID.MatchString(itemID) {
		return "", ErrInvalidConfiguration
	}
	c.serverIDMu.Lock()
	defer c.serverIDMu.Unlock()
	if c.serverID == "" && !c.serverIDChecked {
		c.serverIDChecked = true
		var info remoteSystemInfo
		if err := c.getJSON(ctx, "/System/Info/Public", nil, &info); err != nil {
			return "", err
		}
		if !safeItemID.MatchString(info.ID) {
			return "", &Error{Kind: ErrorInvalidResponse}
		}
		c.serverID = info.ID
	}
	if c.serverID == "" {
		return "", &Error{Kind: ErrorInvalidResponse}
	}
	base := *c.baseURL
	base.Path = strings.TrimRight(base.Path, "/") + "/web/"
	base.RawQuery = ""
	base.Fragment = ""
	return base.String() + "#/details?id=" + url.QueryEscape(itemID) + "&serverId=" + url.QueryEscape(c.serverID), nil
}

func (c *Client) getJSON(ctx context.Context, path string, query url.Values, destination any) error {
	return c.doJSON(ctx, http.MethodGet, path, query, nil, destination, nil)
}

func (c *Client) doJSON(ctx context.Context, method, requestPath string, query url.Values, requestBody, destination any, responseBytes *int64) error {
	requestContext, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	target := *c.baseURL
	target.Path = strings.TrimRight(target.Path, "/") + requestPath
	target.RawPath = ""
	target.RawQuery = query.Encode()
	var requestReader io.Reader
	if requestBody != nil {
		encoded, err := json.Marshal(requestBody)
		if err != nil {
			return &Error{Kind: ErrorRequest}
		}
		requestReader = strings.NewReader(string(encoded))
	}
	req, err := http.NewRequestWithContext(requestContext, method, target.String(), requestReader)
	if err != nil {
		return &Error{Kind: ErrorRequest}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "AVDA/0.1")
	if requestBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// The MediaBrowser authorization form remains supported when Jellyfin's
	// legacy X-Emby-Token authorization is disabled.
	req.Header.Set("Authorization", `MediaBrowser Client="AVDA", Device="AVDA server", DeviceId="avda", Version="0.1", Token="`+c.apiKey+`"`)

	response, err := c.httpClient.Do(req)
	if err != nil {
		if errors.Is(requestContext.Err(), context.Canceled) {
			return &Error{Kind: ErrorCancelled}
		}
		if errors.Is(requestContext.Err(), context.DeadlineExceeded) {
			return &Error{Kind: ErrorTimeout}
		}
		return &Error{Kind: ErrorUnavailable}
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return statusError(response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, c.maxResponseBytes+1))
	if err != nil {
		return &Error{Kind: ErrorUnavailable}
	}
	if int64(len(body)) > c.maxResponseBytes {
		return &Error{Kind: ErrorResponseTooLarge}
	}
	if responseBytes != nil {
		*responseBytes = int64(len(body))
	}
	if destination == nil {
		return nil
	}
	if err := json.Unmarshal(body, destination); err != nil {
		return &Error{Kind: ErrorInvalidResponse}
	}
	return nil
}

func cleanMediaPath(value string) (string, error) {
	if value == "" || hasControl(value) || strings.TrimSpace(value) != value || !path.IsAbs(value) {
		return "", ErrInvalidPath
	}
	return path.Clean(value), nil
}

func sameMediaPath(left, right string) bool {
	if hasControl(left) || !path.IsAbs(left) {
		return false
	}
	return path.Clean(left) == right
}

func parseDate(value string) *time.Time {
	if value == "" {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return nil
	}
	return &parsed
}

func statusError(status int) error {
	kind := ErrorRequest
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		kind = ErrorAuthentication
	case http.StatusTooManyRequests:
		kind = ErrorRateLimited
	default:
		if status >= http.StatusInternalServerError {
			kind = ErrorUnavailable
		}
	}
	return &Error{Kind: kind, StatusCode: status}
}

func hasControl(value string) bool {
	for _, char := range value {
		if char < 0x20 || char == 0x7f {
			return true
		}
	}
	return false
}

// Error is a safe, classified Jellyfin error. It intentionally omits response
// bodies, request URLs, and credentials.
type Error struct {
	Kind       ErrorKind
	StatusCode int
}

func (e *Error) Error() string {
	if e == nil {
		return "Jellyfin request failed"
	}
	switch e.Kind {
	case ErrorAuthentication:
		return "Jellyfin authentication failed"
	case ErrorRateLimited:
		return "Jellyfin rate limit reached"
	case ErrorUnavailable:
		return "Jellyfin is unavailable or the request timed out"
	case ErrorTimeout:
		return "Jellyfin request timed out"
	case ErrorCancelled:
		return "Jellyfin request was cancelled"
	case ErrorResponseTooLarge:
		return "Jellyfin response exceeds the configured size limit"
	case ErrorPathLookupLimit:
		return "Jellyfin path lookup exceeded its bounded search limits"
	case ErrorInvalidResponse:
		return "Jellyfin returned an invalid response"
	default:
		return "Jellyfin request failed"
	}
}

func (e *Error) MediaServerErrorKind() mediaserver.ErrorKind { return e.Kind }

// ErrorKind remains an alias for compatibility with existing callers.
type ErrorKind = mediaserver.ErrorKind

const (
	ErrorRequest          = mediaserver.ErrorRequest
	ErrorAuthentication   = mediaserver.ErrorAuthentication
	ErrorRateLimited      = mediaserver.ErrorRateLimited
	ErrorUnavailable      = mediaserver.ErrorUnavailable
	ErrorTimeout          = mediaserver.ErrorTimeout
	ErrorCancelled        = mediaserver.ErrorCancelled
	ErrorResponseTooLarge = mediaserver.ErrorResponseTooLarge
	ErrorInvalidResponse  = mediaserver.ErrorInvalidResponse
	ErrorPathLookupLimit  = mediaserver.ErrorPathLookupLimit
)

// String returns the non-secret machine-readable classification.
func (e *Error) String() string {
	if e == nil {
		return ""
	}
	if e.StatusCode != 0 {
		return fmt.Sprintf("%s (HTTP %d)", e.Kind, e.StatusCode)
	}
	return string(e.Kind)
}
