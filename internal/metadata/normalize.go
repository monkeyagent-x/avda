package metadata

import (
	"sort"
	"strings"
	"unicode/utf8"
)

type compiledWordRule struct {
	from         string
	to           string
	wildcard     bool
	patternRunes []rune
	literalPref  string
}

func compileWordRules(rules []TextReplacement) []compiledWordRule {
	if len(rules) == 0 {
		return nil
	}
	compiled := make([]compiledWordRule, 0, len(rules))
	for _, rule := range rules {
		if rule.From == "" {
			continue
		}
		if rule.MatchMode == "wildcard" && strings.ContainsRune(rule.From, '?') {
			qIdx := strings.IndexByte(rule.From, '?')
			compiled = append(compiled, compiledWordRule{
				from:         rule.From,
				to:           rule.To,
				wildcard:     true,
				patternRunes: []rune(rule.From),
				literalPref:  rule.From[:qIdx],
			})
		} else {
			compiled = append(compiled, compiledWordRule{
				from: rule.From,
				to:   rule.To,
			})
		}
	}
	return compiled
}

// replaceWildcard performs leftmost-first non-overlapping replacement where
// each '?' in patRunes matches any single UTF-8 rune (equivalent to (?s:.)).
func replaceWildcard(value string, patRunes []rune, literalPref, repl string) string {
	if len(patRunes) == 0 || value == "" {
		return value
	}
	if literalPref != "" && !strings.Contains(value, literalPref) {
		return value
	}
	var out strings.Builder
	wrote := false
	pos := 0
	for pos < len(value) {
		if literalPref != "" {
			rel := strings.Index(value[pos:], literalPref)
			if rel < 0 {
				break
			}
			if rel > 0 {
				if wrote {
					out.WriteString(value[pos : pos+rel])
				}
				pos += rel
			}
		}
		// Try matching patRunes starting at byte offset pos.
		cur := pos
		matched := true
		for _, pr := range patRunes {
			if cur >= len(value) {
				matched = false
				break
			}
			r, sz := utf8.DecodeRuneInString(value[cur:])
			if pr != '?' && pr != r {
				matched = false
				break
			}
			cur += sz
		}
		if matched {
			if !wrote {
				out.Grow(len(value))
				out.WriteString(value[:pos])
				wrote = true
			}
			out.WriteString(repl)
			pos = cur
			continue
		}
		_, sz := utf8.DecodeRuneInString(value[pos:])
		if wrote {
			out.WriteString(value[pos : pos+sz])
		}
		pos += sz
	}
	if !wrote {
		return value
	}
	if pos < len(value) {
		out.WriteString(value[pos:])
	}
	return out.String()
}

// Normalize applies user-owned vocabulary rules after source merging. The raw
// source values remain available in Outcomes and Differences for review.
func Normalize(md Metadata, rules NormalizationRules) (Metadata, bool) {
	original := md
	compiled := compileWordRules(rules.WordReplacements)
	apply := func(value string) string {
		if value == "" || len(compiled) == 0 {
			return value
		}
		for i := range compiled {
			r := &compiled[i]
			if r.wildcard {
				value = replaceWildcard(value, r.patternRunes, r.literalPref, r.to)
			} else {
				value = strings.ReplaceAll(value, r.from, r.to)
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

	var ignored map[string]bool
	if len(rules.IgnoredGenres) > 0 {
		ignored = make(map[string]bool, len(rules.IgnoredGenres))
		for _, value := range rules.IgnoredGenres {
			ignored[fold(value)] = true
		}
	}
	var genreMap map[string]string
	if len(rules.GenreReplacements) > 0 {
		genreMap = make(map[string]string, len(rules.GenreReplacements))
		for _, rule := range rules.GenreReplacements {
			if strings.TrimSpace(rule.From) != "" {
				genreMap[fold(rule.From)] = rule.To
			}
		}
	}
	var genreTransform func(string) (string, bool)
	if len(genreMap) > 0 || len(ignored) > 0 {
		genreTransform = func(value string) (string, bool) {
			if len(genreMap) > 0 {
				if replacement, ok := genreMap[fold(value)]; ok {
					value = replacement
				}
			}
			return value, !ignored[fold(value)]
		}
	}
	md.Genres = normalizeNames(md.Genres, apply, genreTransform)
	if len(md.Genres) > 1 && len(rules.FavoriteGenres) > 0 {
		priority := make(map[string]int, len(rules.FavoriteGenres))
		for index, value := range rules.FavoriteGenres {
			priority[fold(value)] = index
		}
		originalOrder := make(map[string]int, len(md.Genres))
		for index, value := range md.Genres {
			originalOrder[fold(value)] = index
		}
		sort.SliceStable(md.Genres, func(i, j int) bool {
			left, leftOK := priority[fold(md.Genres[i])]
			right, rightOK := priority[fold(md.Genres[j])]
			if leftOK != rightOK {
				return leftOK
			}
			if leftOK && left != right {
				return left < right
			}
			return originalOrder[fold(md.Genres[i])] < originalOrder[fold(md.Genres[j])]
		})
	}
	changed := md.Title != original.Title || md.Description != original.Description || md.Director != original.Director || md.Maker != original.Maker || md.Label != original.Label || md.Series != original.Series || !sameStrings(md.Actors, original.Actors) || !sameStrings(md.Genres, original.Genres)
	return md, changed
}

func normalizeNames(values []string, apply func(string) string, transform func(string) (string, bool)) []string {
	if len(values) == 0 {
		return nil
	}
	result := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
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
