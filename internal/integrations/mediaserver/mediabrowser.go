package mediaserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	mbDefaultTimeout          = 10 * time.Second
	mbDefaultMaxResponseBytes = 2 << 20
	mbMaxResponseBytes        = 8 << 20
	mbEmbyPrefix              = "/emby"
	mbMetadataFields          = "Path,DateCreated,ProductionYear,Overview,Genres,People,Studios,SeriesName,RunTimeTicks,PremiereDate"
	mbMaxLibraries            = 1000
	mbPathLookupPageSize      = 200
	mbMaxPathLookupItems      = 10000
	mbMaxPathLookupPages      = mbMaxPathLookupItems / mbPathLookupPageSize
	mbMaxPathLookupBytes      = 16 << 20
	mbMaxPathLookupDuration   = 30 * time.Second
)

var (
	SafeItemID    = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
	numberPattern = regexp.MustCompile(`(?i)\b[A-Z]{2,10}-[A-Z]?\d{2,5}\b`)
)

// MediaBrowserConfig holds shared connection settings for Emby and Jellyfin.
type MediaBrowserConfig struct {
	URL              string
	APIKey           string
	UserID           string
	Client           *http.Client
	Timeout          time.Duration
	MaxResponseBytes int64
}

// MediaBrowserDialect parameterizes the small protocol differences between
// Emby and Jellyfin while sharing the MediaBrowser REST implementation.
type MediaBrowserDialect struct {
	AllowEmbyPrefix        bool
	SendEmbyTokenHeader    bool
	DirectItemPathEndpoint bool
	UserScopedLatest       bool
	DirectPathFilter       bool
	StrictUserID           bool
	LowercaseQueryKeys     bool
	WebItemURL             func(base url.URL, itemID, serverID string) string
	WrapError              func(err error) error
	ErrNotConfigured       error
	ErrInvalidConfig       error
	ErrInvalidPath         error
	ErrInvalidChangeType   error
}

type mbConnection struct {
	prefix string
	id     string
}

// MediaBrowserClient implements the shared Emby/Jellyfin MediaBrowser REST API.
type MediaBrowserClient struct {
	dialect          MediaBrowserDialect
	baseURL          *url.URL
	apiKey           string
	userID           string
	httpClient       *http.Client
	timeout          time.Duration
	maxResponseBytes int64
	connection       atomic.Pointer[mbConnection]
}

// NewMediaBrowserClient validates settings and constructs a shared client.
func NewMediaBrowserClient(cfg MediaBrowserConfig, d MediaBrowserDialect) (*MediaBrowserClient, error) {
	if d.ErrNotConfigured == nil {
		d.ErrNotConfigured = ErrNotConfigured
	}
	cfg.URL = strings.TrimSpace(cfg.URL)
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	cfg.UserID = strings.TrimSpace(cfg.UserID)
	if hasControl(cfg.APIKey) || strings.ContainsAny(cfg.APIKey, `"\`) || hasControl(cfg.UserID) || len(cfg.UserID) > 256 {
		return nil, d.ErrInvalidConfig
	}
	if d.StrictUserID && cfg.UserID != "" && !SafeItemID.MatchString(cfg.UserID) {
		return nil, d.ErrInvalidConfig
	}
	var base *url.URL
	if cfg.URL != "" {
		parsed, err := url.Parse(cfg.URL)
		if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") ||
			parsed.User != nil || parsed.ForceQuery || parsed.RawQuery != "" || parsed.Fragment != "" {
			return nil, d.ErrInvalidConfig
		}
		parsed.Path = strings.TrimRight(parsed.Path, "/")
		parsed.RawPath = ""
		base = parsed
	}
	client := http.Client{}
	if cfg.Client != nil {
		client = *cfg.Client
	}
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = mbDefaultTimeout
	}
	if cfg.MaxResponseBytes <= 0 {
		cfg.MaxResponseBytes = mbDefaultMaxResponseBytes
	}
	return &MediaBrowserClient{
		dialect:          d,
		baseURL:          base,
		apiKey:           cfg.APIKey,
		userID:           cfg.UserID,
		httpClient:       &client,
		timeout:          cfg.Timeout,
		maxResponseBytes: min(cfg.MaxResponseBytes, mbMaxResponseBytes),
	}, nil
}

func (c *MediaBrowserClient) wrap(err error) error {
	if err == nil || c.dialect.WrapError == nil {
		return err
	}
	return c.dialect.WrapError(err)
}

func (c *MediaBrowserClient) invalidResponse() error {
	return c.wrap(&Error{Kind: ErrorInvalidResponse})
}

func (c *MediaBrowserClient) Configured() bool {
	return c != nil && c.baseURL != nil && c.apiKey != ""
}

func (c *MediaBrowserClient) UserIDConfigured() bool {
	return c != nil && c.userID != ""
}

func (c *MediaBrowserClient) ConfigStatus() string {
	switch {
	case !c.Configured():
		return "not_configured"
	case c.userID == "":
		return "user_id_missing"
	default:
		return "configured"
	}
}

type mbSystemInfo struct {
	ID         string `json:"Id"`
	ServerName string `json:"ServerName"`
	Version    string `json:"Version"`
}

func (c *MediaBrowserClient) Health(ctx context.Context) (Health, error) {
	if !c.Configured() {
		return Health{Status: "not_configured"}, nil
	}
	var info mbSystemInfo
	var err error
	if c.dialect.AllowEmbyPrefix {
		info, err = c.readSystemInfo(ctx, "/System/Info")
	} else {
		err = c.jsonAt(ctx, http.MethodGet, "/System/Info", nil, nil, &info, nil)
	}
	if err != nil {
		return Health{}, err
	}
	status := "connected"
	if c.userID == "" {
		status = "user_id_missing"
	}
	return Health{Status: status, Connected: true, ServerName: info.ServerName, Version: info.Version}, nil
}

func (c *MediaBrowserClient) WebItemURL(ctx context.Context, id string) (string, error) {
	if !c.Configured() {
		return "", c.dialect.ErrNotConfigured
	}
	if !SafeItemID.MatchString(id) {
		if !c.dialect.AllowEmbyPrefix {
			return "", c.dialect.ErrInvalidConfig
		}
		return "", c.invalidResponse()
	}
	conn := c.connection.Load()
	if conn == nil {
		if _, err := c.readSystemInfo(ctx, "/System/Info/Public"); err != nil {
			return "", err
		}
		conn = c.connection.Load()
	}
	if conn == nil || conn.id == "" {
		return "", c.invalidResponse()
	}
	return c.dialect.WebItemURL(*c.baseURL, id, conn.id), nil
}

func (c *MediaBrowserClient) readSystemInfo(ctx context.Context, endpoint string) (mbSystemInfo, error) {
	if conn := c.connection.Load(); conn != nil {
		return c.systemInfoAt(ctx, conn.prefix, endpoint)
	}
	info, err := c.systemInfoAt(ctx, "", endpoint)
	if err != nil && c.dialect.AllowEmbyPrefix && !strings.HasSuffix(c.baseURL.Path, mbEmbyPrefix) &&
		(MissingRoute(err) || IsKind(err, ErrorInvalidResponse)) {
		return c.systemInfoAt(ctx, mbEmbyPrefix, endpoint)
	}
	return info, err
}

func (c *MediaBrowserClient) systemInfoAt(ctx context.Context, prefix, endpoint string) (mbSystemInfo, error) {
	var info mbSystemInfo
	if err := c.jsonAt(ctx, http.MethodGet, prefix+endpoint, nil, nil, &info, nil); err != nil {
		return mbSystemInfo{}, err
	}
	if !SafeItemID.MatchString(info.ID) {
		return mbSystemInfo{}, c.invalidResponse()
	}
	c.connection.Store(&mbConnection{prefix: prefix, id: info.ID})
	return info, nil
}

func (c *MediaBrowserClient) apiPrefix(ctx context.Context) (string, error) {
	if !c.dialect.AllowEmbyPrefix {
		return "", nil
	}
	if conn := c.connection.Load(); conn != nil {
		return conn.prefix, nil
	}
	if strings.HasSuffix(c.baseURL.Path, mbEmbyPrefix) {
		return "", nil
	}
	if _, err := c.readSystemInfo(ctx, "/System/Info/Public"); err != nil {
		return "", err
	}
	return c.connection.Load().prefix, nil
}

// JSONRequest resolves the API prefix if needed and performs a JSON request.
func (c *MediaBrowserClient) JSONRequest(ctx context.Context, method, endpoint string, query url.Values, body, destination any) error {
	prefix, err := c.apiPrefix(ctx)
	if err != nil {
		return err
	}
	return c.jsonAt(ctx, method, prefix+endpoint, query, body, destination, nil)
}

func (c *MediaBrowserClient) jsonAt(ctx context.Context, method, endpoint string, query url.Values, body, destination any, responseBytes *int64) error {
	data, err := c.request(ctx, method, endpoint, query, body, "application/json")
	if err != nil {
		return err
	}
	if responseBytes != nil {
		*responseBytes = int64(len(data))
	}
	if destination != nil && json.Unmarshal(data, destination) != nil {
		return c.invalidResponse()
	}
	return nil
}

func (c *MediaBrowserClient) request(ctx context.Context, method, endpoint string, query url.Values, body any, accept string) ([]byte, error) {
	if ctx == nil {
		return nil, c.wrap(&Error{Kind: ErrorRequest})
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	target := *c.baseURL
	target.Path += endpoint
	target.RawPath = ""
	if c.dialect.LowercaseQueryKeys && len(query) > 0 {
		norm := make(url.Values, len(query))
		for k, v := range query {
			if len(k) > 0 {
				k = strings.ToLower(k[:1]) + k[1:]
			}
			norm[k] = v
		}
		query = norm
	}
	target.RawQuery = query.Encode()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, c.wrap(&Error{Kind: ErrorRequest})
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), reader)
	if err != nil {
		return nil, c.wrap(&Error{Kind: ErrorRequest})
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "AVDA/0.1")
	if c.dialect.SendEmbyTokenHeader {
		req.Header.Set("X-Emby-Token", c.apiKey)
	}
	req.Header.Set("Authorization", `MediaBrowser Client="AVDA", Device="AVDA server", DeviceId="avda", Version="0.1", Token="`+c.apiKey+`"`)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := c.httpClient.Do(req)
	if err != nil {
		return nil, c.wrap(mbTransportError(ctx, err))
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, c.wrap(mbStatusError(response.StatusCode))
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, c.maxResponseBytes+1))
	if err != nil {
		return nil, c.wrap(mbTransportError(ctx, err))
	}
	if int64(len(data)) > c.maxResponseBytes {
		return nil, c.wrap(&Error{Kind: ErrorResponseTooLarge})
	}
	return data, nil
}

type mbRemoteItem struct {
	ID             string `json:"Id"`
	Name           string
	Type           string
	Path           string
	DateCreated    string
	ProductionYear *int
	Overview       string
	Genres         []string
	People         []struct{ Name, Type string }
	Studios        []struct{ Name string }
	SeriesName     string
	RunTimeTicks   int64
	PremiereDate   string
	CollectionType string
}

type mbItemList struct {
	Items            []mbRemoteItem
	TotalRecordCount *int
}

func (c *MediaBrowserClient) userQuery(query url.Values) url.Values {
	if c.userID != "" {
		query.Set("UserId", c.userID)
	}
	return query
}

func (c *MediaBrowserClient) fetchItems(ctx context.Context, query url.Values, limit int, responseBytes *int64) (mbItemList, error) {
	query.Set("EnableTotalRecordCount", "true")
	prefix, err := c.apiPrefix(ctx)
	if err != nil {
		return mbItemList{}, err
	}
	var result mbItemList
	if err := c.jsonAt(ctx, http.MethodGet, prefix+"/Items", query, nil, &result, responseBytes); err != nil {
		return mbItemList{}, err
	}
	if result.Items == nil || len(result.Items) > limit ||
		(result.TotalRecordCount != nil && (*result.TotalRecordCount < 0 || *result.TotalRecordCount < len(result.Items))) {
		return mbItemList{}, c.invalidResponse()
	}
	return result, nil
}

func (c *MediaBrowserClient) Libraries(ctx context.Context) ([]Library, error) {
	if !c.Configured() {
		return nil, c.dialect.ErrNotConfigured
	}
	var folders mbItemList
	if err := c.JSONRequest(ctx, http.MethodGet, "/Library/MediaFolders", c.userQuery(url.Values{}), nil, &folders); err != nil {
		return nil, err
	}
	if folders.Items == nil || len(folders.Items) > mbMaxLibraries {
		return nil, c.invalidResponse()
	}
	libraries := make([]Library, 0, len(folders.Items))
	for _, folder := range folders.Items {
		if !folder.valid(512) {
			return nil, c.invalidResponse()
		}
		libraries = append(libraries, Library{ID: folder.ID, Name: folder.Name, CollectionType: folder.CollectionType})
	}
	return libraries, nil
}

func (c *MediaBrowserClient) BrowseLibrary(ctx context.Context, libraryID, itemType string, start, limit int) (LibraryPage, error) {
	if !c.Configured() {
		return LibraryPage{}, c.dialect.ErrNotConfigured
	}
	if ctx == nil || !SafeItemID.MatchString(libraryID) || (itemType != "Movie" && itemType != "Series") || start < 0 || start > 1000000 {
		return LibraryPage{}, c.invalidResponse()
	}
	if limit <= 0 || limit > 100 {
		limit = 48
	}
	result, err := c.fetchItems(ctx, c.userQuery(url.Values{
		"ParentId":         {libraryID},
		"Recursive":        {"true"},
		"IncludeItemTypes": {itemType},
		"Fields":           {mbMetadataFields},
		"SortBy":           {"DateCreated"},
		"SortOrder":        {"Descending"},
		"StartIndex":       {strconv.Itoa(start)},
		"Limit":            {strconv.Itoa(limit)},
	}), limit, nil)
	if err != nil {
		return LibraryPage{}, err
	}
	if result.TotalRecordCount == nil || (len(result.Items) > 0 && start+len(result.Items) > *result.TotalRecordCount) {
		return LibraryPage{}, c.invalidResponse()
	}
	items := make([]Item, 0, len(result.Items))
	for _, item := range result.Items {
		if !item.valid(2048) || item.Type != itemType {
			return LibraryPage{}, c.invalidResponse()
		}
		entry := item.summary()
		entry.URL, _ = c.WebItemURL(ctx, item.ID)
		entry.Number = item.number()
		entry.Overview = mbConciseText(item.Overview, 2000)
		entry.Actors, _ = item.people()
		entry.Studios = item.studioNames()
		entry.Genres = mbCleanNames(item.Genres, 30)
		entry.PremiereDate = mbParseDate(item.PremiereDate)
		if !c.dialect.AllowEmbyPrefix {
			entry.Path = item.Path
		}
		items = append(items, entry)
	}
	return LibraryPage{Items: items, Total: *result.TotalRecordCount}, nil
}

func (c *MediaBrowserClient) Recent(ctx context.Context, limit int) ([]Item, error) {
	if !c.Configured() {
		return nil, c.dialect.ErrNotConfigured
	}
	if limit <= 0 {
		limit = 20
	}
	limit = min(limit, 50)
	query := url.Values{
		"Limit":  {strconv.Itoa(limit)},
		"Fields": {"DateCreated,ProductionYear"},
	}
	var items []mbRemoteItem
	switch {
	case c.dialect.UserScopedLatest && c.userID == "":
		query.Set("Recursive", "true")
		query.Set("IncludeItemTypes", "Movie,Series,Episode")
		query.Set("SortBy", "DateCreated")
		query.Set("SortOrder", "Descending")
		result, err := c.fetchItems(ctx, query, limit, nil)
		if err != nil {
			return nil, err
		}
		items = result.Items
	case c.dialect.UserScopedLatest:
		query.Set("GroupItems", "false")
		if err := c.JSONRequest(ctx, http.MethodGet, "/Users/"+c.userID+"/Items/Latest", query, nil, &items); err != nil {
			return nil, err
		}
		if items == nil || len(items) > limit {
			return nil, c.invalidResponse()
		}
	default:
		query.Set("GroupItems", "false")
		if err := c.JSONRequest(ctx, http.MethodGet, "/Items/Latest", c.userQuery(query), nil, &items); err != nil {
			return nil, err
		}
		if len(items) > limit {
			items = items[:limit]
		}
	}
	out := make([]Item, 0, len(items))
	for _, item := range items {
		if c.dialect.UserScopedLatest && !item.valid(2048) {
			return nil, c.invalidResponse()
		}
		entry := item.summary()
		entry.URL, _ = c.WebItemURL(ctx, item.ID)
		out = append(out, entry)
	}
	return out, nil
}

func (c *MediaBrowserClient) RecentInLibrary(ctx context.Context, libraryID string, limit int) ([]Item, error) {
	if !c.Configured() {
		return nil, c.dialect.ErrNotConfigured
	}
	if ctx == nil || !SafeItemID.MatchString(libraryID) {
		return nil, c.invalidResponse()
	}
	if limit <= 0 {
		limit = 20
	}
	limit = min(limit, 50)
	result, err := c.fetchItems(ctx, c.userQuery(url.Values{
		"ParentId":         {libraryID},
		"Recursive":        {"true"},
		"IncludeItemTypes": {"Movie,Series,Episode"},
		"Fields":           {"DateCreated,ProductionYear"},
		"SortBy":           {"DateCreated"},
		"SortOrder":        {"Descending"},
		"Limit":            {strconv.Itoa(limit)},
	}), limit, nil)
	if err != nil {
		return nil, err
	}
	out := make([]Item, 0, len(result.Items))
	for _, item := range result.Items {
		if c.dialect.UserScopedLatest && !item.valid(2048) {
			return nil, c.invalidResponse()
		}
		entry := item.summary()
		entry.URL, _ = c.WebItemURL(ctx, item.ID)
		out = append(out, entry)
	}
	return out, nil
}

func (c *MediaBrowserClient) Search(ctx context.Context, term string, limit int) ([]SearchHit, error) {
	return c.searchWithParent(ctx, "", term, limit)
}

func (c *MediaBrowserClient) SearchInLibrary(ctx context.Context, libraryID, term string, limit int) ([]SearchHit, error) {
	if !c.Configured() {
		return nil, c.dialect.ErrNotConfigured
	}
	if ctx == nil || !SafeItemID.MatchString(libraryID) {
		return nil, c.invalidResponse()
	}
	return c.searchWithParent(ctx, libraryID, term, limit)
}

func (c *MediaBrowserClient) searchWithParent(ctx context.Context, libraryID, term string, limit int) ([]SearchHit, error) {
	if !c.Configured() {
		return nil, c.dialect.ErrNotConfigured
	}
	term = strings.TrimSpace(term)
	if ctx == nil || term == "" || utf8.RuneCountInString(term) > 200 || hasControl(term) {
		return nil, c.invalidResponse()
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	searchQuery := c.userQuery(url.Values{
		"SearchTerm":       {term},
		"Recursive":        {"true"},
		"IncludeItemTypes": {"Movie,Series,Episode"},
		"Fields":           {mbMetadataFields},
		"Limit":            {strconv.Itoa(limit)},
	})
	if libraryID != "" {
		searchQuery.Set("ParentId", libraryID)
	}
	if c.dialect.LowercaseQueryKeys {
		searchQuery.Set("StartIndex", "0")
	}
	result, err := c.fetchItems(ctx, searchQuery, limit, nil)
	if err != nil {
		return nil, err
	}
	hits := make([]SearchHit, 0, len(result.Items))
	for _, item := range result.Items {
		filename := item.filename()
		if !item.valid(2048) || len(filename) > 512 || hasControl(filename) {
			return nil, c.invalidResponse()
		}
		webURL, _ := c.WebItemURL(ctx, item.ID)
		actors, director := item.people()
		hits = append(hits, SearchHit{
			ID:             item.ID,
			Name:           strings.TrimSpace(item.Name),
			Type:           item.Type,
			Filename:       filename,
			Number:         item.number(),
			Overview:       mbConciseText(item.Overview, 2000),
			Actors:         actors,
			Genres:         mbCleanNames(item.Genres, 30),
			Director:       director,
			Studios:        item.studioNames(),
			SeriesName:     mbConciseText(item.SeriesName, 160),
			RuntimeMinutes: int(max(0, item.RunTimeTicks) / (10_000_000 * 60)),
			PremiereDate:   mbParseDate(item.PremiereDate),
			DateCreated:    mbParseDate(item.DateCreated),
			ProductionYear: item.ProductionYear,
			URL:            webURL,
		})
	}
	return hits, nil
}

func (c *MediaBrowserClient) ItemPath(ctx context.Context, id string) (string, error) {
	if !c.Configured() {
		return "", c.dialect.ErrNotConfigured
	}
	if ctx == nil || !SafeItemID.MatchString(id) {
		return "", c.invalidResponse()
	}
	var item mbRemoteItem
	if c.dialect.DirectItemPathEndpoint {
		if err := c.JSONRequest(ctx, http.MethodGet, "/Items/"+id, c.userQuery(url.Values{"Fields": {"Path"}}), nil, &item); err != nil {
			return "", err
		}
		if item.ID != id {
			return "", c.invalidResponse()
		}
	} else {
		result, err := c.fetchItems(ctx, c.userQuery(url.Values{
			"Ids":       {id},
			"Recursive": {"true"},
			"Fields":    {"Path"},
			"Limit":     {"1"},
		}), 1, nil)
		if err != nil {
			return "", err
		}
		if len(result.Items) != 1 || result.Items[0].ID != id {
			return "", c.invalidResponse()
		}
		item = result.Items[0]
	}
	mediaPath, err := CleanMediaPath(item.Path, c.dialect.ErrInvalidPath)
	if err != nil || mediaPath == "/" {
		return "", c.invalidResponse()
	}
	return mediaPath, nil
}

func (c *MediaBrowserClient) PrimaryImage(ctx context.Context, id string) (Image, error) {
	if !c.Configured() {
		return Image{}, c.dialect.ErrNotConfigured
	}
	if ctx == nil || !SafeItemID.MatchString(id) {
		return Image{}, c.invalidResponse()
	}
	prefix, err := c.apiPrefix(ctx)
	if err != nil {
		return Image{}, err
	}
	data, err := c.request(ctx, http.MethodGet, prefix+"/Items/"+id+"/Images/Primary", url.Values{
		"MaxWidth": {"720"},
		"Quality":  {"86"},
	}, nil, "image/*")
	if err != nil {
		return Image{}, err
	}
	contentType := http.DetectContentType(data)
	switch contentType {
	case "image/jpeg", "image/png", "image/webp", "image/gif":
		return Image{Data: data, ContentType: contentType}, nil
	default:
		return Image{}, c.invalidResponse()
	}
}

func (c *MediaBrowserClient) NotifyPathUpdated(ctx context.Context, mediaPath string, change ChangeType) error {
	if !c.Configured() {
		return c.dialect.ErrNotConfigured
	}
	cleanPath, err := CleanMediaPath(mediaPath, c.dialect.ErrInvalidPath)
	if err != nil {
		return err
	}
	switch change {
	case ChangeCreated, ChangeModified, ChangeDeleted:
	default:
		return c.dialect.ErrInvalidChangeType
	}
	type update struct {
		Path       string     `json:"Path"`
		UpdateType ChangeType `json:"UpdateType"`
	}
	return c.JSONRequest(ctx, http.MethodPost, "/Library/Media/Updated", nil, struct {
		Updates []update `json:"Updates"`
	}{Updates: []update{{Path: cleanPath, UpdateType: change}}}, nil)
}

func (c *MediaBrowserClient) FindByPath(ctx context.Context, mediaPath string) (*Item, error) {
	if !c.Configured() {
		return nil, c.dialect.ErrNotConfigured
	}
	cleanPath, err := CleanMediaPath(mediaPath, c.dialect.ErrInvalidPath)
	if err != nil {
		return nil, err
	}
	if c.dialect.DirectPathFilter {
		return c.FindByPathInLibrary(ctx, cleanPath, "")
	}
	return c.findByPathPaged(ctx, cleanPath)
}

// FindByPathInLibrary queries /Items?Path=... (used by Emby's FindByPath and RefreshPath).
func (c *MediaBrowserClient) FindByPathInLibrary(ctx context.Context, cleanPath, libraryID string) (*Item, error) {
	const limit = 2
	query := url.Values{
		"Path":           {cleanPath},
		"Fields":         {"Path"},
		"Recursive":      {"true"},
		"EnableImages":   {"false"},
		"EnableUserData": {"false"},
		"Limit":          {strconv.Itoa(limit)},
	}
	if libraryID != "" {
		query.Set("ParentId", libraryID)
	}
	result, err := c.fetchItems(ctx, query, limit, nil)
	if err != nil {
		return nil, err
	}
	for _, item := range result.Items {
		foundPath, err := CleanMediaPath(item.Path, c.dialect.ErrInvalidPath)
		if err != nil || foundPath != cleanPath {
			continue
		}
		if !SafeItemID.MatchString(item.ID) {
			return nil, c.invalidResponse()
		}
		return &Item{ID: item.ID, Name: item.Name, Type: item.Type}, nil
	}
	if (result.TotalRecordCount != nil && *result.TotalRecordCount > len(result.Items)) ||
		(result.TotalRecordCount == nil && len(result.Items) == limit) {
		return nil, c.wrap(&Error{Kind: ErrorPathLookupLimit})
	}
	return nil, nil
}

func (c *MediaBrowserClient) findByPathPaged(ctx context.Context, cleanPath string) (*Item, error) {
	lookupCtx, cancel := context.WithTimeout(ctx, mbMaxPathLookupDuration)
	defer cancel()
	totalScanned := 0
	var totalBytes int64
	for startIndex, pages := 0, 0; totalScanned < mbMaxPathLookupItems && pages < mbMaxPathLookupPages; {
		limit := min(mbPathLookupPageSize, mbMaxPathLookupItems-totalScanned)
		query := url.Values{
			"Recursive":  {"true"},
			"Fields":     {"Path"},
			"StartIndex": {strconv.Itoa(startIndex)},
			"Limit":      {strconv.Itoa(limit)},
		}
		var pageBytes int64
		result, err := c.fetchItems(lookupCtx, query, limit, &pageBytes)
		if err != nil {
			return nil, err
		}
		totalBytes += pageBytes
		if totalBytes > mbMaxPathLookupBytes {
			return nil, c.wrap(&Error{Kind: ErrorPathLookupLimit})
		}
		if len(result.Items) == 0 {
			if result.TotalRecordCount != nil && *result.TotalRecordCount > startIndex {
				return nil, c.invalidResponse()
			}
			return nil, nil
		}
		for _, remote := range result.Items {
			if remote.Path == "" || hasControl(remote.Path) || !path.IsAbs(remote.Path) || path.Clean(remote.Path) != cleanPath {
				continue
			}
			if remote.ID == "" {
				return nil, c.invalidResponse()
			}
			return &Item{ID: remote.ID, Name: remote.Name, Type: remote.Type}, nil
		}
		if result.TotalRecordCount != nil && startIndex+len(result.Items) > *result.TotalRecordCount {
			return nil, c.invalidResponse()
		}
		totalScanned += len(result.Items)
		startIndex += len(result.Items)
		pages++
		if result.TotalRecordCount != nil {
			if startIndex >= *result.TotalRecordCount {
				return nil, nil
			}
		} else if len(result.Items) < limit {
			return nil, nil
		}
	}
	return nil, c.wrap(&Error{Kind: ErrorPathLookupLimit})
}

func (item mbRemoteItem) valid(maxNameLength int) bool {
	return SafeItemID.MatchString(item.ID) && strings.TrimSpace(item.Name) != "" && len(item.Name) <= maxNameLength && !hasControl(item.Name)
}

func (item mbRemoteItem) summary() Item {
	return Item{
		ID:             item.ID,
		Name:           item.Name,
		Type:           item.Type,
		DateCreated:    mbParseDate(item.DateCreated),
		ProductionYear: item.ProductionYear,
	}
}

func (item mbRemoteItem) filename() string {
	if item.Path == "" {
		return ""
	}
	return path.Base(strings.ReplaceAll(item.Path, "\\", "/"))
}

func (item mbRemoteItem) number() string {
	number := numberPattern.FindString(item.Name)
	if number == "" {
		number = numberPattern.FindString(item.filename())
	}
	return strings.ToUpper(number)
}

func (item mbRemoteItem) people() (actors []string, director string) {
	var directors []string
	for _, person := range item.People {
		switch strings.ToLower(strings.TrimSpace(person.Type)) {
		case "actor", "actress":
			actors = append(actors, person.Name)
		case "director":
			directors = append(directors, person.Name)
		}
	}
	return mbCleanNames(actors, 20), strings.Join(mbCleanNames(directors, 5), "、")
}

func (item mbRemoteItem) studioNames() []string {
	if len(item.Studios) == 0 {
		return nil
	}
	names := make([]string, 0, len(item.Studios))
	for _, studio := range item.Studios {
		names = append(names, studio.Name)
	}
	return mbCleanNames(names, 20)
}

func mbCleanNames(names []string, limit int) []string {
	if len(names) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, min(len(names), limit))
	cleaned := make([]string, 0, min(len(names), limit))
	for _, name := range names {
		name = mbConciseText(name, 120)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		cleaned = append(cleaned, name)
		if len(cleaned) == limit {
			break
		}
	}
	return cleaned
}

func mbConciseText(value string, maxRunes int) string {
	value = strings.Join(strings.Fields(value), " ")
	count := 0
	for i := range value {
		if count == maxRunes {
			_, lastSize := utf8.DecodeLastRuneInString(value[:i])
			return value[:i-lastSize] + "…"
		}
		count++
	}
	return value
}

func mbParseDate(value string) *time.Time {
	date, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return nil
	}
	return &date
}

func mbTransportError(ctx context.Context, err error) error {
	kind := ErrorUnavailable
	switch {
	case errors.Is(ctx.Err(), context.Canceled), errors.Is(err, context.Canceled):
		kind = ErrorCancelled
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		kind = ErrorTimeout
	}
	return &Error{Kind: kind}
}

func mbStatusError(status int) error {
	kind := ErrorRequest
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		kind = ErrorAuthentication
	case status == http.StatusTooManyRequests:
		kind = ErrorRateLimited
	case status >= http.StatusInternalServerError:
		kind = ErrorUnavailable
	}
	return &Error{Kind: kind, StatusCode: status}
}

// MissingRoute reports whether err is a 404 or 405 mediaserver error.
func MissingRoute(err error) bool {
	var remote *Error
	return errors.As(err, &remote) && (remote.StatusCode == http.StatusNotFound || remote.StatusCode == http.StatusMethodNotAllowed)
}

// CleanMediaPath validates and lexically cleans an absolute media path.
func CleanMediaPath(mediaPath string, invalidErr error) (string, error) {
	if mediaPath == "" || len(mediaPath) > 4096 || !path.IsAbs(mediaPath) || hasControl(mediaPath) || strings.TrimSpace(mediaPath) != mediaPath {
		return "", invalidErr
	}
	return path.Clean(mediaPath), nil
}

func hasControl(value string) bool {
	for _, char := range value {
		if char < 0x20 || char == 0x7f {
			return true
		}
	}
	return false
}
