package metadata

import (
	"regexp"
	"sort"
	"strings"
)

// Normalize applies user-owned vocabulary rules after source merging. The raw
// source values remain available in Outcomes and Differences for review.
func Normalize(md Metadata, rules NormalizationRules) (Metadata, bool) {
	original, changed := md, false
	apply := func(value string) string {
		for _, rule := range rules.WordReplacements {
			if rule.From == "" {
				continue
			}
			if rule.MatchMode == "wildcard" {
				pattern := regexp.QuoteMeta(rule.From)
				pattern = strings.ReplaceAll(pattern, `\?`, `(?s:.)`)
				if compiled, err := regexp.Compile(pattern); err == nil {
					value = compiled.ReplaceAllStringFunc(value, func(string) string { return rule.To })
				}
			} else {
				value = strings.ReplaceAll(value, rule.From, rule.To)
			}
		}
		return value
	}
	md.Title = apply(md.Title)
	md.Description = apply(md.Description)
	md.Director = apply(md.Director)
	md.Maker = apply(md.Maker)
	md.Label = apply(md.Label)
	md.Series = apply(md.Series)
	md.Actors = normalizeNames(md.Actors, apply, nil)
	ignored := map[string]bool{}
	for _, value := range rules.IgnoredGenres {
		ignored[fold(value)] = true
	}
genreMap := map[string]string{}
	for _, rule := range rules.GenreReplacements {
		if strings.TrimSpace(rule.From) != "" {
			genreMap[fold(rule.From)] = rule.To
		}
	}
	md.Genres = normalizeNames(md.Genres, apply, func(value string) (string, bool) {
		if replacement, ok := genreMap[fold(value)]; ok {
			value = replacement
		}
		return value, !ignored[fold(value)]
	})
	if len(md.Genres) > 1 && len(rules.FavoriteGenres) > 0 {
		priority := map[string]int{}
		for index, value := range rules.FavoriteGenres {
			priority[fold(value)] = index
		}
		originalOrder := make(map[string]int, len(md.Genres))
		for index, value := range md.Genres { originalOrder[fold(value)] = index }
		sort.SliceStable(md.Genres, func(i, j int) bool {
			left, leftOK := priority[fold(md.Genres[i])]
			right, rightOK := priority[fold(md.Genres[j])]
			if leftOK != rightOK { return leftOK }
			if leftOK && left != right { return left < right }
			return originalOrder[fold(md.Genres[i])] < originalOrder[fold(md.Genres[j])]
		})
	}
	changed = md.Title != original.Title || md.Description != original.Description || md.Director != original.Director || md.Maker != original.Maker || md.Label != original.Label || md.Series != original.Series || !sameStrings(md.Actors, original.Actors) || !sameStrings(md.Genres, original.Genres)
	return md, changed
}

func normalizeNames(values []string, apply func(string) string, transform func(string) (string, bool)) []string {
	result := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(apply(strings.TrimSpace(value)))
		keep := true
		if transform != nil {
			value, keep = transform(value)
		}
		key := fold(value)
		if !keep || value == "" || seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, value)
	}
	return result
}

func fold(value string) string { return strings.ToLower(strings.TrimSpace(value)) }

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
