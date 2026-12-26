package javdb

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"avda/internal/integrations/collection"
)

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
	key, targetType := "", ""
	switch kind {
	case collection.KindActors:
		key, targetType = "actors", "actress"
	case collection.KindCodes:
		key, targetType = "codes", "number_prefix"
	default:
		return nil, errors.New("JavDB does not support this collection type")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !p.Session.acquire(ctx) {
		return nil, ErrPageSessionUnavailable
	}
	defer p.Session.release()
	appClient, ok := p.Session.activeAppClient()
	if !ok {
		return nil, ErrPageSessionUnavailable
	}
	items, err := collectedApp(ctx, appClient, key)
	if err != nil {
		return nil, err
	}
	return normalizeCollectionEntries(items, kind, targetType)
}

type collectionItem struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	NameZHT string `json:"name_zht"`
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

func cleanCollectionName(value string) string {
	value = strings.TrimSpace(strings.Join(strings.Fields(value), " "))
	if len([]rune(value)) > 200 {
		return ""
	}
	return value
}
