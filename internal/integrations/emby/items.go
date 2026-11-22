package emby

import (
	"context"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"avda/internal/integrations/mediaserver"
)

const (
	metadataFields = "Path,DateCreated,ProductionYear,Overview,Genres,People,Studios,SeriesName,RunTimeTicks,PremiereDate"
	maxLibraries   = 1000
)

var numberPattern = regexp.MustCompile(`(?i)\b[A-Z]{2,10}-[A-Z]?\d{2,5}\b`)

type remoteItem struct {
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

type itemList struct {
	Items            []remoteItem
	TotalRecordCount *int
}

func (c *Client) items(ctx context.Context, query url.Values, limit int) (itemList, error) {
	query.Set("EnableTotalRecordCount", "true")
	var result itemList
	if err := c.jsonRequest(ctx, http.MethodGet, "/Items", query, nil, &result); err != nil {
		return itemList{}, err
	}
	if result.Items == nil || len(result.Items) > limit ||
		(result.TotalRecordCount != nil && *result.TotalRecordCount < len(result.Items)) {
		return itemList{}, invalidResponse()
	}
	return result, nil
}

func (c *Client) userQuery(query url.Values) url.Values {
	if c.userID != "" {
		query.Set("UserId", c.userID)
	}
	return query
}

func (c *Client) Libraries(ctx context.Context) ([]mediaserver.Library, error) {
	if !c.Configured() {
		return nil, mediaserver.ErrNotConfigured
	}
	var folders itemList
	if err := c.jsonRequest(ctx, http.MethodGet, "/Library/MediaFolders", c.userQuery(url.Values{}), nil, &folders); err != nil {
		return nil, err
	}
	if folders.Items == nil || len(folders.Items) > maxLibraries {
		return nil, invalidResponse()
	}
	libraries := make([]mediaserver.Library, 0, len(folders.Items))
	for _, folder := range folders.Items {
		if !folder.valid(512) {
			return nil, invalidResponse()
		}
		libraries = append(libraries, mediaserver.Library{ID: folder.ID, Name: folder.Name, CollectionType: folder.CollectionType})
	}
	return libraries, nil
}

func (c *Client) BrowseLibrary(ctx context.Context, libraryID, itemType string, start, limit int) (mediaserver.LibraryPage, error) {
	if !c.Configured() {
		return mediaserver.LibraryPage{}, mediaserver.ErrNotConfigured
	}
	if !safeID.MatchString(libraryID) || (itemType != "Movie" && itemType != "Series") || start < 0 || start > 1000000 {
		return mediaserver.LibraryPage{}, invalidResponse()
	}
	if limit <= 0 || limit > 100 {
		limit = 48
	}
	result, err := c.items(ctx, c.userQuery(url.Values{
		"ParentId":         {libraryID},
		"Recursive":        {"true"},
		"IncludeItemTypes": {itemType},
		"Fields":           {metadataFields},
		"SortBy":           {"DateCreated"},
		"SortOrder":        {"Descending"},
		"StartIndex":       {strconv.Itoa(start)},
		"Limit":            {strconv.Itoa(limit)},
	}), limit)
	if err != nil {
		return mediaserver.LibraryPage{}, err
	}
	if result.TotalRecordCount == nil || (len(result.Items) > 0 && start+len(result.Items) > *result.TotalRecordCount) {
		return mediaserver.LibraryPage{}, invalidResponse()
	}
	items := make([]mediaserver.Item, 0, len(result.Items))
	for _, item := range result.Items {
		if !item.valid(2048) || item.Type != itemType {
			return mediaserver.LibraryPage{}, invalidResponse()
		}
		entry := item.summary()
		entry.URL, _ = c.WebItemURL(ctx, item.ID)
		entry.Number = item.number()
		entry.Overview = conciseText(item.Overview, 2000)
		entry.Actors, _ = item.people()
		entry.Studios = item.studioNames()
		entry.Genres = cleanNames(item.Genres, 30)
		entry.PremiereDate = parseDate(item.PremiereDate)
		items = append(items, entry)
	}
	return mediaserver.LibraryPage{Items: items, Total: *result.TotalRecordCount}, nil
}

func (c *Client) Recent(ctx context.Context, limit int) ([]mediaserver.Item, error) {
	if !c.Configured() {
		return nil, mediaserver.ErrNotConfigured
	}
	if limit <= 0 {
		limit = 20
	}
	limit = min(limit, 50)
	query := url.Values{
		"Limit":  {strconv.Itoa(limit)},
		"Fields": {"DateCreated,ProductionYear"},
	}
	var items []remoteItem
	if c.userID == "" {
		query.Set("Recursive", "true")
		query.Set("IncludeItemTypes", "Movie,Series,Episode")
		query.Set("SortBy", "DateCreated")
		query.Set("SortOrder", "Descending")
		result, err := c.items(ctx, query, limit)
		if err != nil {
			return nil, err
		}
		items = result.Items
	} else {
		query.Set("GroupItems", "false")
		if err := c.jsonRequest(ctx, http.MethodGet, "/Users/"+c.userID+"/Items/Latest", query, nil, &items); err != nil {
			return nil, err
		}
		if items == nil || len(items) > limit {
			return nil, invalidResponse()
		}
	}
	out := make([]mediaserver.Item, 0, len(items))
	for _, item := range items {
		if !item.valid(2048) {
			return nil, invalidResponse()
		}
		entry := item.summary()
		entry.URL, _ = c.WebItemURL(ctx, item.ID)
		out = append(out, entry)
	}
	return out, nil
}

func (c *Client) Search(ctx context.Context, term string, limit int) ([]mediaserver.SearchHit, error) {
	if !c.Configured() {
		return nil, mediaserver.ErrNotConfigured
	}
	term = strings.TrimSpace(term)
	if term == "" || utf8.RuneCountInString(term) > 200 || hasControl(term) {
		return nil, invalidResponse()
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	result, err := c.items(ctx, c.userQuery(url.Values{
		"SearchTerm":       {term},
		"Recursive":        {"true"},
		"IncludeItemTypes": {"Movie,Series,Episode"},
		"Fields":           {metadataFields},
		"Limit":            {strconv.Itoa(limit)},
	}), limit)
	if err != nil {
		return nil, err
	}
	hits := make([]mediaserver.SearchHit, 0, len(result.Items))
	for _, item := range result.Items {
		filename := item.filename()
		if !item.valid(2048) || len(filename) > 512 || hasControl(filename) {
			return nil, invalidResponse()
		}
		webURL, _ := c.WebItemURL(ctx, item.ID)
		actors, director := item.people()
		hits = append(hits, mediaserver.SearchHit{
			ID:             item.ID,
			Name:           strings.TrimSpace(item.Name),
			Type:           item.Type,
			Filename:       filename,
			Number:         item.number(),
			Overview:       conciseText(item.Overview, 2000),
			Actors:         actors,
			Genres:         cleanNames(item.Genres, 30),
			Director:       director,
			Studios:        item.studioNames(),
			SeriesName:     conciseText(item.SeriesName, 160),
			RuntimeMinutes: int(max(0, item.RunTimeTicks) / (10_000_000 * 60)),
			PremiereDate:   parseDate(item.PremiereDate),
			DateCreated:    parseDate(item.DateCreated),
			ProductionYear: item.ProductionYear,
			URL:            webURL,
		})
	}
	return hits, nil
}

func (c *Client) ItemPath(ctx context.Context, id string) (string, error) {
	if !c.Configured() {
		return "", mediaserver.ErrNotConfigured
	}
	if !safeID.MatchString(id) {
		return "", invalidResponse()
	}
	result, err := c.items(ctx, c.userQuery(url.Values{
		"Ids":       {id},
		"Recursive": {"true"},
		"Fields":    {"Path"},
		"Limit":     {"1"},
	}), 1)
	if err != nil {
		return "", err
	}
	if len(result.Items) != 1 || result.Items[0].ID != id {
		return "", invalidResponse()
	}
	mediaPath, err := cleanMediaPath(result.Items[0].Path)
	if err != nil || mediaPath == "/" {
		return "", invalidResponse()
	}
	return mediaPath, nil
}

func (c *Client) PrimaryImage(ctx context.Context, id string) (mediaserver.Image, error) {
	if !c.Configured() {
		return mediaserver.Image{}, mediaserver.ErrNotConfigured
	}
	if !safeID.MatchString(id) {
		return mediaserver.Image{}, invalidResponse()
	}
	prefix, err := c.apiPrefix(ctx)
	if err != nil {
		return mediaserver.Image{}, err
	}
	data, err := c.request(ctx, http.MethodGet, prefix+"/Items/"+id+"/Images/Primary", url.Values{
		"MaxWidth": {"720"},
		"Quality":  {"86"},
	}, nil, "image/*")
	if err != nil {
		return mediaserver.Image{}, err
	}
	contentType := http.DetectContentType(data)
	switch contentType {
	case "image/jpeg", "image/png", "image/webp", "image/gif":
		return mediaserver.Image{Data: data, ContentType: contentType}, nil
	default:
		return mediaserver.Image{}, invalidResponse()
	}
}

func (item remoteItem) valid(maxNameLength int) bool {
	return safeID.MatchString(item.ID) && strings.TrimSpace(item.Name) != "" && len(item.Name) <= maxNameLength && !hasControl(item.Name)
}

func (item remoteItem) summary() mediaserver.Item {
	return mediaserver.Item{
		ID:             item.ID,
		Name:           item.Name,
		Type:           item.Type,
		DateCreated:    parseDate(item.DateCreated),
		ProductionYear: item.ProductionYear,
	}
}

func (item remoteItem) filename() string {
	if item.Path == "" {
		return ""
	}
	return path.Base(strings.ReplaceAll(item.Path, "\\", "/"))
}

func (item remoteItem) number() string {
	number := numberPattern.FindString(item.Name)
	if number == "" {
		number = numberPattern.FindString(item.filename())
	}
	return strings.ToUpper(number)
}

func (item remoteItem) people() (actors []string, director string) {
	var directors []string
	for _, person := range item.People {
		switch strings.ToLower(strings.TrimSpace(person.Type)) {
		case "actor", "actress":
			actors = append(actors, person.Name)
		case "director":
			directors = append(directors, person.Name)
		}
	}
	return cleanNames(actors, 20), strings.Join(cleanNames(directors, 5), "、")
}

func (item remoteItem) studioNames() []string {
	if len(item.Studios) == 0 {
		return nil
	}
	names := make([]string, 0, len(item.Studios))
	for _, studio := range item.Studios {
		names = append(names, studio.Name)
	}
	return cleanNames(names, 20)
}

func cleanNames(names []string, limit int) []string {
	if len(names) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, min(len(names), limit))
	cleaned := make([]string, 0, min(len(names), limit))
	for _, name := range names {
		name = conciseText(name, 120)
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

func conciseText(value string, maxRunes int) string {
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

func parseDate(value string) *time.Time {
	date, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return nil
	}
	return &date
}
