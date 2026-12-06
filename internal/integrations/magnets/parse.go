package magnets

import (
	"encoding/base32"
	"encoding/hex"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"avda/internal/metadata"
)

var (
	sizePattern = regexp.MustCompile(`(?i)^\s*([0-9]+(?:\.[0-9]+)?)\s*([KMGT]?I?B)\s*$`)
	pageHosts   = map[string]struct{}{
		"bt4gprx.com":     {},
		"sukebei.nyaa.si": {},
	}
)

var publicTrackers = []string{
	"udp://tracker.opentrackr.org:1337/announce",
	"udp://open.stealth.si:80/announce",
	"udp://tracker.torrent.eu.org:451/announce",
	"udp://exodus.desync.com:6969/announce",
}

type stringMatcher struct {
	re    *regexp.Regexp
	terms []string
}

func numberPattern(number string) *stringMatcher {
	// Hyphens in catalog numbers are frequently omitted from torrent titles
	// (for example SSIS-001 vs SSIS001). A hyphen is not special in RE2
	// outside a character class, so make the quoted separator optional.
	flexible := strings.ReplaceAll(regexp.QuoteMeta(number), "-", "-?")
	return &stringMatcher{re: regexp.MustCompile(`(?i)(?:^|[^A-Z0-9])` + flexible + `(?:[^0-9]|$)`)}
}

func queryPattern(query string) *stringMatcher {
	number := metadata.NormalizeNumber(query)
	if metadata.ValidateQuery(metadata.MetadataQuery{MediaType: "jav", Number: number}) == nil {
		return numberPattern(number)
	}
	terms := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	return &stringMatcher{terms: terms}
}

func (m *stringMatcher) matches(title string) bool {
	if m == nil {
		return false
	}
	if m.re != nil {
		return m.re.MatchString(" " + title + " ")
	}
	if len(m.terms) == 0 {
		return false
	}
	lowerTitle := strings.ToLower(title)
	for _, term := range m.terms {
		if !strings.Contains(lowerTitle, term) {
			return false
		}
	}
	return true
}

func cleanTitle(value string) string {
	value = strings.Join(strings.Fields(value), " ")
	if utf8.RuneCountInString(value) <= 300 {
		return value
	}
	runes := []rune(value)
	return string(runes[:300])
}

func parseMagnet(raw string) (string, string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, " \t\r\n\"'<>") {
		return "", "", false
	}
	parsed, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(parsed.Scheme, "magnet") {
		return "", "", false
	}
	xt := parsed.Query().Get("xt")
	const prefix = "urn:btih:"
	if len(xt) <= len(prefix) || !strings.EqualFold(xt[:len(prefix)], prefix) {
		return "", "", false
	}
	hash, ok := normalizeInfoHash(xt[len(prefix):])
	if !ok {
		return "", "", false
	}
	return raw, hash, true
}

func normalizeInfoHash(raw string) (string, bool) {
	hash := strings.TrimSpace(raw)
	if len(hash) == 40 {
		for _, r := range hash {
			if !isHex(r) {
				return "", false
			}
		}
		return strings.ToLower(hash), true
	}
	if len(hash) == 32 {
		for _, r := range hash {
			if !isBase32(r) {
				return "", false
			}
		}
		decoded, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(hash))
		if err != nil || len(decoded) != 20 {
			return "", false
		}
		return hex.EncodeToString(decoded), true
	}
	return "", false
}

func isHex(r rune) bool {
	return (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')
}

func isBase32(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '2' && r <= '7')
}

func buildMagnet(hash, title string) string {
	var b strings.Builder
	b.WriteString("magnet:?xt=urn:btih:")
	b.WriteString(strings.ToLower(hash))
	if title != "" {
		b.WriteString("&dn=")
		b.WriteString(url.QueryEscape(title))
	}
	for _, tracker := range publicTrackers {
		b.WriteString("&tr=")
		b.WriteString(url.QueryEscape(tracker))
	}
	return b.String()
}

func parseSize(value string) (string, int64) {
	value = strings.TrimSpace(value)
	match := sizePattern.FindStringSubmatch(value)
	if match == nil {
		return "", 0
	}
	amount, err := strconv.ParseFloat(match[1], 64)
	if err != nil || amount < 0 {
		return "", 0
	}
	unit := strings.ToUpper(match[2])
	multiplier := map[string]float64{
		"B": 1, "KB": 1e3, "MB": 1e6, "GB": 1e9, "TB": 1e12,
		"KIB": 1024, "MIB": 1024 * 1024, "GIB": 1024 * 1024 * 1024, "TIB": 1024 * 1024 * 1024 * 1024,
	}[unit]
	if multiplier == 0 {
		return "", 0
	}
	return value, int64(amount * multiplier)
}

func formatBytes(n int64) string {
	if n <= 0 {
		return ""
	}
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	value := float64(n)
	unit := 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	if unit == 0 {
		return strconv.FormatInt(n, 10) + " B"
	}
	return strconv.FormatFloat(value, 'f', 2, 64) + " " + units[unit]
}

func parsePublished(value string) string {
	value = strings.TrimSpace(value)
	for _, layout := range []string{time.RFC3339, time.RFC1123Z, "Mon,02 Jan 2006 15:04:05 -0700", "Mon, 02 Jan 2006 15:04:05 -0700"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

func safePageURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.Host == "" {
		return ""
	}
	if _, ok := pageHosts[strings.ToLower(parsed.Hostname())]; !ok {
		return ""
	}
	parsed.Fragment = ""
	return parsed.String()
}

func intPtr(value int) *int { return &value }

func seedCount(value *int) int {
	if value == nil {
		return -1
	}
	return *value
}

func preferMagnet(current, next string) string {
	if current == "" || (strings.Contains(next, "&tr=") && !strings.Contains(current, "&tr=")) {
		return next
	}
	return current
}

func merge(query string, outcomes []sourceOutcome) Result {
	result := Result{Query: query, Items: []Hit{}, Sources: make([]SourceStatus, 0, len(outcomes))}
	byHash := map[string]int{}
	for _, outcome := range outcomes {
		status := SourceStatus{ID: outcome.id, Label: outcome.label, Status: "empty"}
		if outcome.err != nil {
			status.Status = "error"
			status.Error = sourceFailure(outcome.err)
			result.Sources = append(result.Sources, status)
			continue
		}
		status.Count = len(outcome.hits)
		if status.Count > 0 {
			status.Status = "ok"
		}
		result.Sources = append(result.Sources, status)
		ref := SourceRef{ID: outcome.id, Label: outcome.label}
		for _, hit := range outcome.hits {
			index, ok := byHash[hit.InfoHash]
			if !ok {
				hit.Sources = []SourceRef{ref}
				byHash[hit.InfoHash] = len(result.Items)
				result.Items = append(result.Items, hit)
				continue
			}
			current := result.Items[index]
			if !hasSource(current.Sources, ref.ID) {
				current.Sources = append(current.Sources, ref)
			}
			current.Magnet = preferMagnet(current.Magnet, hit.Magnet)
			if seedCount(hit.Seeders) > seedCount(current.Seeders) {
				current.Seeders = hit.Seeders
				if hit.Title != "" {
					current.Title = hit.Title
				}
			}
			if hit.SizeBytes > current.SizeBytes {
				current.SizeBytes = hit.SizeBytes
				if hit.Size != "" {
					current.Size = hit.Size
				}
			} else if current.Size == "" {
				current.Size = hit.Size
			}
			if current.Published == "" {
				current.Published = hit.Published
			}
			if current.PageURL == "" {
				current.PageURL = hit.PageURL
			}
			if current.Origin == "" {
				current.Origin = hit.Origin
			}
			result.Items[index] = current
		}
	}
	sort.SliceStable(result.Items, func(i, j int) bool {
		left, right := result.Items[i], result.Items[j]
		if seedCount(left.Seeders) != seedCount(right.Seeders) {
			return seedCount(left.Seeders) > seedCount(right.Seeders)
		}
		if left.SizeBytes != right.SizeBytes {
			return left.SizeBytes > right.SizeBytes
		}
		return left.Title < right.Title
	})
	if len(result.Items) > maxResults {
		result.Items = result.Items[:maxResults]
	}
	return result
}

func hasSource(sources []SourceRef, id string) bool {
	for _, source := range sources {
		if source.ID == id {
			return true
		}
	}
	return false
}
