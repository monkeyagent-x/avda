package releasewatch

import (
	"strings"

	"avda/internal/domain"
	"avda/internal/metadata"
)

// BlacklistMatch returns the first configured rule that matches a release item.
// Keywords match the title or number, numbers match the normalized number
// exactly, and actress names match cast names case-insensitively.
func BlacklistMatch(settings domain.ReleaseWatchSettings, number, title string, actors []string) (kind, rule string) {
	normalizedNumber := metadata.NormalizeNumber(number)
	searchable := strings.ToLower(title + " " + number)
	for _, keyword := range settings.BlacklistKeywords {
		keyword = strings.TrimSpace(keyword)
		if keyword != "" && strings.Contains(searchable, strings.ToLower(keyword)) {
			return "keyword", keyword
		}
	}
	for _, blockedNumber := range settings.BlacklistNumbers {
		if normalizedNumber != "" && normalizedNumber == metadata.NormalizeNumber(blockedNumber) {
			return "number", blockedNumber
		}
	}
	actorNames := make(map[string]struct{}, len(actors))
	for _, actor := range actors {
		name := strings.ToLower(strings.Join(strings.Fields(actor), " "))
		if name != "" {
			actorNames[name] = struct{}{}
		}
	}
	for _, actress := range settings.BlacklistActresses {
		name := strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(actress)), " "))
		if name == "" {
			continue
		}
		if _, exists := actorNames[name]; exists {
			return "actress", actress
		}
	}
	return "", ""
}
