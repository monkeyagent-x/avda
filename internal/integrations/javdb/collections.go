package javdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"avda/internal/integrations/collection"
	xhtml "golang.org/x/net/html"
)

const maxImportedCollectionPages = 100

var (
	collectionIDPattern   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	collectionCodePattern = regexp.MustCompile(`(?i)^([A-Z][A-Z0-9]{0,19})(?:-[0-9]{2,8}[A-Z0-9-]*)?$`)
)

type CollectionProvider struct {
	Session *SessionManager
}

func NewCollectionProvider(session *SessionManager) *CollectionProvider {
	return &CollectionProvider{Session: session}
}

func (p *CollectionProvider) ID() string   { return "javdb" }
func (p *CollectionProvider) Name() string { return "JavDB" }
func (p *CollectionProvider) Kinds() []collection.Kind {
	return []collection.Kind{collection.KindActors, collection.KindCodes}
}

func (p *CollectionProvider) List(ctx context.Context, kind collection.Kind) ([]collection.Entry, error) {
	if p == nil || p.Session == nil || !p.Session.Status().Configured {
		return nil, ErrPageSessionUnavailable
	}
	key, targetType, limit := "", "", 48
	switch kind {
	case collection.KindActors:
		key, targetType, limit = "actors", "actress", 60
	case collection.KindCodes:
		key, targetType = "codes", "number_prefix"
	default:
		return nil, errors.New("JavDB does not support this collection type")
	}
	if kind == collection.KindCodes {
		webItems, webErr := p.listWebCollection(ctx, key)
		var webEntries []collection.Entry
		if webErr == nil {
			webEntries, webErr = normalizeCollectionEntries(webItems, kind, targetType)
		}
		apiItems, apiErr := p.listAPICollection(ctx, key, limit)
		var apiEntries []collection.Entry
		if apiErr == nil {
			apiEntries, apiErr = normalizeCollectionEntries(apiItems, kind, targetType)
		}
		if webErr == nil && len(webEntries) > 0 && (apiErr != nil || len(webEntries) >= len(apiEntries)) {
			return webEntries, nil
		}
		if apiErr == nil && len(apiEntries) > 0 {
			return apiEntries, nil
		}
		if webErr != nil {
			return nil, webErr
		}
		if apiErr != nil {
			return nil, apiErr
		}
		return webEntries, nil
	}
	items, htmlErr := p.listWebCollection(ctx, key)
	if htmlErr == nil {
		return normalizeCollectionEntries(items, kind, targetType)
	}
	items, apiErr := p.listAPICollection(ctx, key, limit)
	if apiErr == nil {
		return normalizeCollectionEntries(items, kind, targetType)
	}
	if errors.Is(apiErr, ErrPageRequiresLogin) || errors.Is(apiErr, ErrPageChallenged) || errors.Is(apiErr, ErrPageRequiresAgeCheck) {
		return nil, apiErr
	}
	return nil, htmlErr
}

func (p *CollectionProvider) listAPICollection(ctx context.Context, key string, limit int) ([]collectionItem, error) {
	items := make([]collectionItem, 0)
	seen := make(map[string]struct{})
	for page := 1; page <= maxImportedCollectionPages; page++ {
		query := url.Values{"page": {fmt.Sprint(page)}, "limit": {fmt.Sprint(limit)}}
		path := "/api/v1/users/collected_" + key + "?" + query.Encode()
		body, err := p.Session.ReadAPIPath(ctx, path)
		if err != nil {
			return nil, err
		}
		batch, err := parseCollectionPage(body, key)
		if err != nil {
			return nil, err
		}
		for _, item := range batch {
			if _, duplicate := seen[item.ID]; !duplicate {
				items = append(items, item)
				seen[item.ID] = struct{}{}
			}
		}
		if len(batch) < limit {
			return items, nil
		}
	}
	return nil, errors.New("JavDB collection exceeds the current import limit")
}

func (p *CollectionProvider) listWebCollection(ctx context.Context, key string) ([]collectionItem, error) {
	items := make([]collectionItem, 0)
	seen := make(map[string]struct{})
	for page := 1; page <= maxImportedCollectionPages; page++ {
		query := url.Values{"page": {fmt.Sprint(page)}}
		path := "/users/collection_" + key + "?" + query.Encode()
		body, err := p.Session.ReadCollectionPage(ctx, path)
		if err != nil {
			return nil, err
		}
		batch, lastPage, err := parseCollectionHTML(body, key)
		if err != nil {
			return nil, err
		}
		for _, item := range batch {
			if _, duplicate := seen[item.ID]; duplicate {
				continue
			}
			seen[item.ID] = struct{}{}
			items = append(items, item)
		}
		if lastPage <= page {
			return items, nil
		}
	}
	return nil, errors.New("JavDB collection exceeds the current import limit")
}

func normalizeCollectionEntries(items []collectionItem, kind collection.Kind, targetType string) ([]collection.Entry, error) {
	entries := make([]collection.Entry, 0, len(items))
	seen := make(map[string]struct{})
	key := string(kind)
	if kind == collection.KindCodes {
		key = "video_codes"
	}
	for _, raw := range items {
		id := strings.TrimSpace(raw.ID)
		name := cleanCollectionName(raw.Name)
		if !collectionIDPattern.MatchString(id) {
			return nil, errors.New("JavDB collection contained an invalid entry")
		}
		target := name
		if kind == collection.KindCodes {
			// JavDB links each collected code to /video_codes/{code}. The visible
			// card text may be localized or include a title, so prefer the route
			// value and fall back to the API/page label when it is not a code.
			match := collectionCodePattern.FindStringSubmatch(strings.ToUpper(id))
			if len(match) != 2 {
				match = collectionCodePattern.FindStringSubmatch(strings.ToUpper(name))
			}
			if len(match) != 2 {
				continue
			}
			target = match[1]
			if name == "" {
				name = target
			}
		} else if name == "" {
			return nil, errors.New("JavDB collection contained an invalid entry")
		}
		seenKey := id
		if kind == collection.KindCodes {
			seenKey = target
		}
		if _, duplicate := seen[seenKey]; duplicate {
			continue
		}
		seen[seenKey] = struct{}{}
		entryID := id
		if kind == collection.KindCodes {
			entryID = target
		}
		entries = append(entries, collection.Entry{
			ID:         id,
			Name:       name,
			URL:        "https://javdb.com/" + key + "/" + url.PathEscape(entryID),
			TargetType: targetType,
			Target:     target,
		})
	}
	return entries, nil
}

type collectionItem struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	NameZHT string `json:"name_zht"`
}

func parseCollectionHTML(body []byte, key string) ([]collectionItem, int, error) {
	doc, err := xhtml.Parse(strings.NewReader(string(body)))
	if err != nil {
		return nil, 0, errors.New("JavDB collection page could not be parsed")
	}
	items := make([]collectionItem, 0)
	seen := make(map[string]struct{})
	lastPage := 1
	var walk func(*xhtml.Node)
	walk = func(node *xhtml.Node) {
		if node == nil {
			return
		}
		if node.Type == xhtml.ElementNode && strings.EqualFold(node.Data, "a") {
			href := strings.TrimSpace(htmlAttr(node, "href"))
			if page := collectionPageNumber(href, key); page > lastPage {
				lastPage = page
			}
			if id := collectionEntityID(href, key); id != "" && collectionIDPattern.MatchString(id) {
				if !insideGlobalChrome(node) {
					name := cleanCollectionName(collectionNodeText(node))
					if name == "" {
						name = strings.TrimSpace(htmlAttr(node, "title"))
					}
					if name == "" {
						name = strings.TrimSpace(htmlAttr(node, "aria-label"))
					}
					if name != "" {
						if _, duplicate := seen[id]; !duplicate {
							seen[id] = struct{}{}
							items = append(items, collectionItem{ID: id, Name: name})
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
	if len(items) == 0 {
		text := strings.ToLower(collectionNodeText(doc))
		if !hasEmptyCollectionMarker(text, key) {
			return nil, 0, errors.New("JavDB collection page has an unexpected format")
		}
	}
	return items, lastPage, nil
}

func collectionEntityID(raw, key string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host != "" && !isAllowedJavDBURL(u) {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	entityPath := key
	if key == "codes" {
		entityPath = "video_codes"
	}
	if len(parts) != 2 || parts[0] != entityPath {
		return ""
	}
	return parts[1]
}

func insideGlobalChrome(node *xhtml.Node) bool {
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		if parent.Type != xhtml.ElementNode {
			continue
		}
		switch strings.ToLower(parent.Data) {
		case "header", "nav", "footer":
			return true
		}
		for _, className := range strings.Fields(strings.ToLower(htmlAttr(parent, "class"))) {
			if className == "navbar" || strings.HasPrefix(className, "navbar-") ||
				className == "footer" || strings.HasPrefix(className, "footer-") ||
				className == "search-bar-wrap" || className == "search-recent-keywords" || className == "search-bar-container" {
				return true
			}
		}
	}
	return false
}

func collectionPageNumber(raw, key string) int {
	u, err := url.Parse(raw)
	if err != nil {
		return 0
	}
	if u.Path != "" && u.Path != "/users/collection_"+key {
		return 0
	}
	page, err := strconv.Atoi(u.Query().Get("page"))
	if err != nil || page < 1 || page > maxImportedCollectionPages {
		return 0
	}
	return page
}

func collectionNodeText(node *xhtml.Node) string {
	var text strings.Builder
	var walk func(*xhtml.Node)
	walk = func(current *xhtml.Node) {
		if current == nil {
			return
		}
		if current.Type == xhtml.TextNode {
			text.WriteString(current.Data)
			text.WriteByte(' ')
			return
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return text.String()
}

func htmlAttr(node *xhtml.Node, key string) string {
	for _, attr := range node.Attr {
		if strings.EqualFold(attr.Key, key) {
			return attr.Val
		}
	}
	return ""
}

func hasEmptyCollectionMarker(text, key string) bool {
	for _, marker := range []string{"暫無收藏", "暂无收藏", "尚無收藏", "尚无收藏", "沒有收藏", "没有收藏", "no actors", "no codes", "no results"} {
		if strings.Contains(text, strings.ToLower(marker)) {
			return true
		}
	}
	if strings.Contains(text, "收藏") {
		if key == "actors" && (strings.Contains(text, "演员") || strings.Contains(text, "女优") || strings.Contains(text, "女優")) {
			return true
		}
		if key == "codes" && (strings.Contains(text, "番号") || strings.Contains(text, "番號")) {
			return true
		}
	}
	return false
}

func parseCollectionPage(body []byte, key string) ([]collectionItem, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, errors.New("JavDB returned an unreadable collection response")
	}
	if message := collectionErrorMessage(envelope); message != "" {
		if isCollectionFailureMessage(message) {
			return nil, ErrPageRequiresLogin
		}
		return nil, errors.New("JavDB could not read the account collection")
	}
	if data, ok := envelope["data"]; ok && len(data) > 0 && string(data) != "null" {
		if err := json.Unmarshal(data, &envelope); err != nil {
			return nil, errors.New("JavDB returned an unreadable collection response")
		}
	}
	if message := collectionErrorMessage(envelope); message != "" {
		if isCollectionFailureMessage(message) {
			return nil, ErrPageRequiresLogin
		}
		return nil, errors.New("JavDB could not read the account collection")
	}
	var items []collectionItem
	if raw := envelope[key]; len(raw) == 0 || json.Unmarshal(raw, &items) != nil {
		return nil, errors.New("JavDB collection response has an unexpected format")
	}
	for i := range items {
		if items[i].Name == "" {
			items[i].Name = items[i].NameZHT
		}
	}
	return items, nil
}

func collectionErrorMessage(envelope map[string]json.RawMessage) string {
	for _, key := range []string{"error", "errors"} {
		var message string
		if json.Unmarshal(envelope[key], &message) == nil && strings.TrimSpace(message) != "" {
			return strings.TrimSpace(message)
		}
	}
	for _, key := range []string{"message", "msg", "error_code", "code"} {
		var message string
		if json.Unmarshal(envelope[key], &message) == nil && isCollectionFailureMessage(message) {
			return strings.TrimSpace(message)
		}
	}
	var success any
	if json.Unmarshal(envelope["success"], &success) == nil {
		switch value := success.(type) {
		case bool:
			if !value {
				return "collection request failed"
			}
		case float64:
			if value == 0 {
				for _, key := range []string{"message", "msg", "error_code", "code"} {
					var message string
					if json.Unmarshal(envelope[key], &message) == nil && strings.TrimSpace(message) != "" {
						return strings.TrimSpace(message)
					}
				}
				return "request failed"
			}
		}
	}
	return ""
}

func isCollectionFailureMessage(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	return strings.Contains(value, "jwt") || strings.Contains(value, "login") || strings.Contains(value, "unauthorized") || strings.Contains(value, "請登入") || strings.Contains(value, "请登录") || strings.Contains(value, "unauthenticated")
}

func cleanCollectionName(value string) string {
	value = strings.TrimSpace(strings.Join(strings.Fields(value), " "))
	if len([]rune(value)) > 200 {
		return ""
	}
	return value
}
