package releasewatch

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"avda/internal/domain"
	"avda/internal/integrations/javdb"
	xhtml "golang.org/x/net/html"
)

var (
	numberPattern = regexp.MustCompile(`(?i)\b[A-Z][A-Z0-9]{0,19}-[0-9]{2,8}[A-Z0-9-]*\b`)
	datePattern   = regexp.MustCompile(`\b(?:19|20)\d{2}[-/.]\d{1,2}[-/.]\d{1,2}\b`)
	actorLabel    = regexp.MustCompile(`(?i)(?:演员|女优|女優|出演者|出演|actresses?|actors?|cast)\s*[:：]\s*([^|｜;；\n]+)`)
	errBlocked    = errors.New("来源站点要求验证或暂时无法访问")
	errAgeGate    = errors.New("来源站点要求成年确认")
	errFeedFormat = errors.New("来源没有返回可识别的 RSS/Atom 内容")
)

type Candidate struct {
	IdentityKey string
	Number      string
	Title       string
	ReleaseDate string
	CoverURL    string
	Actors      []string
	DetailURL   string
	ExternalID  string
}

type Fetcher struct {
	Client *http.Client
	JavDB  *javdb.SessionManager
}

func NewFetcher() *Fetcher {
	return &Fetcher{Client: &http.Client{Timeout: 20 * time.Second}}
}

func (f *Fetcher) Fetch(ctx context.Context, source domain.ReleaseSource, sub domain.ReleaseSubscription) ([]Candidate, error) {
	if source.Kind == "rsshub" {
		return f.fetchFeed(ctx, source, sub)
	}
	if source.Kind == "direct" {
		if strings.EqualFold(source.Provider, "javdb") && sub.TargetType == "number_prefix" && f != nil && f.JavDB != nil && f.JavDB.Status().Configured {
			return f.fetchJavDBPrefix(ctx, sub)
		}
		return f.fetchPage(ctx, source, sub)
	}
	return nil, errors.New("不支持的来源类型")
}

func (f *Fetcher) fetchJavDBPrefix(ctx context.Context, sub domain.ReleaseSubscription) ([]Candidate, error) {
	page := f.JavDB.SearchNumberPrefix(ctx, sub.TargetValue)
	if page.Status != javdb.StatusAuthenticated {
		switch page.Status {
		case javdb.StatusUnauthenticated:
			return nil, javdb.ErrPageRequiresLogin
		case javdb.StatusAgeVerification:
			return nil, javdb.ErrPageRequiresAgeCheck
		case javdb.StatusChallenge, javdb.StatusForbidden, javdb.StatusRateLimited:
			return nil, javdb.ErrPageChallenged
		default:
			if strings.TrimSpace(page.Error) != "" {
				return nil, errors.New(page.Error)
			}
			return nil, errors.New("JavDB prefix search unavailable")
		}
	}
	items := make([]Candidate, 0, len(page.Items))
	for _, hit := range page.Items {
		if !matchesTarget(sub, hit.Number) || strings.TrimSpace(hit.URL) == "" {
			continue
		}
		items = append(items, Candidate{
			IdentityKey: identityKey("javdb", hit.VideoID, hit.Number),
			Number:      hit.Number,
			Title:       hit.Title,
			ReleaseDate: hit.ReleaseDate,
			CoverURL:    hit.Thumbnail,
			Actors:      hit.Actors,
			DetailURL:   hit.URL,
			ExternalID:  hit.VideoID,
		})
	}
	return items, nil
}

func (f *Fetcher) actorsFromJavDBDetail(ctx context.Context, rawURL string) []string {
	if f == nil || f.JavDB == nil || !f.JavDB.Status().Configured {
		return nil
	}
	body, err := f.JavDB.ReadPage(ctx, rawURL)
	if err != nil || looksLikeChallenge(string(body)) || isAgeVerificationPage(string(body)) {
		return nil
	}
	doc, err := xhtml.Parse(strings.NewReader(string(body)))
	if err != nil {
		return nil
	}
	return extractActors(doc)
}

func (f *Fetcher) client() *http.Client {
	if f != nil && f.Client != nil {
		return f.Client
	}
	return NewFetcher().Client
}

func (f *Fetcher) fetchFeed(ctx context.Context, source domain.ReleaseSource, sub domain.ReleaseSubscription) ([]Candidate, error) {
	body, contentType, err := f.get(ctx, source.FeedURL)
	if err != nil {
		return nil, err
	}
	entries, err := parseFeed(body)
	if err != nil {
		if strings.Contains(strings.ToLower(contentType), "html") || looksLikeChallenge(string(body)) {
			return nil, errBlocked
		}
		return nil, err
	}
	items := make([]Candidate, 0, len(entries))
	for _, entry := range entries {
		title := cleanText(entry.Title)
		description := cleanText(entry.description())
		combined := strings.TrimSpace(title + " " + description)
		if title == "" {
			title = description
		}
		if title == "" {
			continue
		}
		number := extractNumber(combined)
		if !matchesTarget(sub, number) {
			continue
		}
		rawLink := strings.TrimSpace(entry.link())
		link := resolveExternalURL(rawLink, source.PageURL)
		if rawLink == "" {
			link = safeExternalURL(source.PageURL)
		}
		if link == "" {
			continue
		}
		cover := resolveExternalURL(extractImage(entry.Description), source.PageURL)
		identity := number
		if identity == "" {
			identity = strings.TrimSpace(entry.ID)
		}
		if identity == "" {
			identity = link
		}
		items = append(items, Candidate{IdentityKey: identityKey(source.Provider, identity, number), Number: number, Title: title, ReleaseDate: cleanDate(entry.date()), CoverURL: cover, Actors: actorsFromText(description), DetailURL: link, ExternalID: entry.ID})
	}
	return items, nil
}

type feedEntry struct {
	Title       string   `xml:"title"`
	Link        feedLink `xml:"link"`
	ID          string   `xml:"id"`
	GUID        string   `xml:"guid"`
	PubDate     string   `xml:"pubDate"`
	Published   string   `xml:"published"`
	Updated     string   `xml:"updated"`
	Description string   `xml:"description"`
	Summary     string   `xml:"summary"`
	Content     string   `xml:"content"`
}

type feedLink struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr"`
	Text string `xml:",chardata"`
}

func (e feedEntry) link() string {
	if strings.TrimSpace(e.HrefForAlternate()) != "" {
		return strings.TrimSpace(e.HrefForAlternate())
	}
	if strings.TrimSpace(e.Link.Href) != "" {
		return strings.TrimSpace(e.Link.Href)
	}
	if strings.TrimSpace(e.Link.Text) != "" {
		return strings.TrimSpace(e.Link.Text)
	}
	if strings.TrimSpace(e.GUID) != "" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(e.GUID)), "http") {
		return strings.TrimSpace(e.GUID)
	}
	return ""
}

// HrefForAlternate is a narrow hook for feeds that encode multiple links.
func (e feedEntry) HrefForAlternate() string { return "" }

func (e feedEntry) description() string {
	for _, value := range []string{e.Description, e.Summary, e.Content} {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func (e feedEntry) date() string {
	for _, value := range []string{e.PubDate, e.Published, e.Updated} {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func parseFeed(data []byte) ([]feedEntry, error) {
	decoder := xml.NewDecoder(strings.NewReader(string(data)))
	items := make([]feedEntry, 0)
	var current *feedEntry
	var currentField string
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch value := token.(type) {
		case xml.StartElement:
			name := strings.ToLower(value.Name.Local)
			if name == "item" || name == "entry" {
				items = append(items, feedEntry{})
				current = &items[len(items)-1]
				currentField = ""
				continue
			}
			if current == nil {
				continue
			}
			if name == "link" {
				link := feedLink{}
				for _, attr := range value.Attr {
					switch strings.ToLower(attr.Name.Local) {
					case "href":
						link.Href = attr.Value
					case "rel":
						link.Rel = attr.Value
					}
				}
				if link.Href != "" && (link.Rel == "" || link.Rel == "alternate") && current.Link.Href == "" {
					current.Link = link
				}
				currentField = "link"
				continue
			}
			currentField = name
		case xml.CharData:
			if current == nil {
				continue
			}
			text := string(value)
			switch currentField {
			case "title":
				current.Title += text
			case "link":
				current.Link.Text += text
			case "id":
				current.ID += text
			case "guid":
				current.GUID += text
			case "pubdate":
				current.PubDate += text
			case "published":
				current.Published += text
			case "updated":
				current.Updated += text
			case "description":
				current.Description += text
			case "summary":
				current.Summary += text
			case "content", "encoded":
				current.Content += text
			}
		case xml.EndElement:
			name := strings.ToLower(value.Name.Local)
			if name == "item" || name == "entry" {
				current = nil
				currentField = ""
			} else if current != nil && name == currentField {
				currentField = ""
			}
		}
	}
	if len(items) == 0 {
		return nil, errFeedFormat
	}
	for i := range items {
		items[i].Title = strings.TrimSpace(items[i].Title)
		items[i].Description = firstNonEmpty(items[i].Description, items[i].Summary, items[i].Content)
		items[i].Link.Text = items[i].link()
		items[i].PubDate = items[i].date()
		if items[i].ID == "" {
			items[i].ID = items[i].GUID
		}
	}
	return items, nil
}

func (f *Fetcher) fetchPage(ctx context.Context, source domain.ReleaseSource, sub domain.ReleaseSubscription) ([]Candidate, error) {
	var body []byte
	var err error
	if strings.EqualFold(source.Provider, "javdb") && f != nil && f.JavDB != nil && f.JavDB.Status().Configured {
		body, err = f.JavDB.ReadPage(ctx, source.PageURL)
	} else {
		body, _, err = f.get(ctx, source.PageURL)
	}
	if err != nil {
		return nil, err
	}
	if looksLikeChallenge(string(body)) {
		return nil, errBlocked
	}
	if isAgeVerificationPage(string(body)) {
		return nil, errAgeGate
	}
	doc, err := xhtml.Parse(strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	base, err := url.Parse(source.PageURL)
	if err != nil {
		return nil, errors.New("来源链接无效")
	}
	items := make([]Candidate, 0)
	seen := map[string]bool{}
	var walk func(*xhtml.Node)
	walk = func(node *xhtml.Node) {
		if node.Type == xhtml.ElementNode && strings.EqualFold(node.Data, "a") {
			href := attr(node, "href")
			if detail := directDetailURL(source.Provider, base, href); detail != "" {
				text := nodeText(node)
				container := node.Parent
				for depth := 0; container != nil && depth < 3; depth++ {
					text += " " + nodeText(container)
					if extractNumber(text) != "" {
						break
					}
					container = container.Parent
				}
				number := extractNumber(text)
				if matchesTarget(sub, number) {
					title := strings.TrimSpace(nodeText(node))
					if title == "" {
						title = cleanText(attr(node, "title"))
					}
					if title == "" {
						title = strings.TrimSpace(nodeText(container))
					}
					if title == "" {
						title = number
					}
					date := extractDate(text)
					cover := resolveExternalURL(findImage(node), source.PageURL)
					key := detail
					if number != "" {
						key = number
					}
					if !seen[key] {
						seen[key] = true
						items = append(items, Candidate{IdentityKey: identityKey(source.Provider, key, number), Number: number, Title: title, ReleaseDate: date, CoverURL: cover, Actors: extractActors(container), DetailURL: detail, ExternalID: detail})
					}
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	return items, nil
}

func (f *Fetcher) get(ctx context.Context, rawURL string) ([]byte, string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
		return nil, "", errors.New("来源链接必须是有效的 HTTP 或 HTTPS 地址")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Accept", "application/rss+xml, application/atom+xml, application/xml, text/xml, text/html;q=0.9, */*;q=0.5")
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; AVDA/1.0; +https://github.com/avda)")
	resp, err := f.client().Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("来源读取失败：%w", err)
	}
	if resp == nil || resp.Body == nil {
		return nil, "", errors.New("来源没有返回内容")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.Header.Get("Content-Type"), fmt.Errorf("来源返回 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
	if err != nil {
		return nil, "", errors.New("读取来源内容失败")
	}
	if len(body) > 4<<20 {
		return nil, "", errors.New("来源内容超过 4 MB")
	}
	return body, resp.Header.Get("Content-Type"), nil
}

func matchesTarget(sub domain.ReleaseSubscription, number string) bool {
	if sub.TargetType != "number_prefix" {
		return true
	}
	prefix := strings.ToUpper(strings.TrimSpace(sub.TargetValue))
	number = strings.ToUpper(strings.TrimSpace(number))
	return prefix != "" && (number == prefix || strings.HasPrefix(number, prefix+"-"))
}

func extractNumber(value string) string {
	if match := numberPattern.FindString(strings.ToUpper(value)); match != "" {
		return match
	}
	return ""
}
func extractDate(value string) string { return datePattern.FindString(value) }

func cleanDate(value string) string {
	value = cleanText(value)
	if match := extractDate(value); match != "" {
		return strings.ReplaceAll(strings.ReplaceAll(match, ".", "-"), "/", "-")
	}
	for _, layout := range []string{time.RFC3339, time.RFC1123, time.RFC1123Z, "2006-01-02 15:04:05", "2006-01-02"} {
		if parsed, err := time.Parse(layout, strings.TrimSpace(value)); err == nil {
			return parsed.Format("2006-01-02")
		}
	}
	return ""
}

func cleanText(value string) string {
	value = html.UnescapeString(value)
	parsed, err := xhtml.Parse(strings.NewReader("<div>" + value + "</div>"))
	if err != nil {
		return strings.Join(strings.Fields(value), " ")
	}
	text := nodeText(parsed)
	return strings.Join(strings.Fields(text), " ")
}

func actorsFromText(value string) []string {
	matches := actorLabel.FindStringSubmatch(value)
	if len(matches) < 2 {
		return nil
	}
	return cleanActorNames(splitActorNames(matches[1]))
}

func extractActors(root *xhtml.Node) []string {
	var actors []string
	var walk func(*xhtml.Node)
	walk = func(node *xhtml.Node) {
		if node == nil {
			return
		}
		if node.Type == xhtml.ElementNode {
			if strings.EqualFold(node.Data, "a") && actorPageURL(attr(node, "href")) {
				if name := strings.TrimSpace(nodeText(node)); name != "" {
					actors = append(actors, name)
				}
			}
			className := strings.ToLower(attr(node, "class"))
			itemProp := strings.ToLower(attr(node, "itemprop"))
			if actorClass(className) || itemProp == "actor" || itemProp == "actors" {
				actors = append(actors, actorNodeNames(node)...)
			}
			if labeled := actorsFromText(nodeText(node)); len(labeled) > 0 {
				actors = append(actors, labeled...)
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
	return cleanActorNames(actors)
}

func actorPageURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	parts := strings.Split(strings.Trim(strings.ToLower(u.Path), "/"), "/")
	return len(parts) >= 2 && (parts[0] == "actors" || parts[0] == "actresses" || parts[0] == "actress")
}

func actorClass(className string) bool {
	for _, token := range strings.Fields(className) {
		if strings.Contains(token, "actor") || strings.Contains(token, "actress") || token == "cast" || token == "casts" {
			return true
		}
	}
	return false
}

func actorNodeNames(node *xhtml.Node) []string {
	var linked []string
	var walk func(*xhtml.Node)
	walk = func(current *xhtml.Node) {
		if current == nil {
			return
		}
		if current.Type == xhtml.ElementNode && strings.EqualFold(current.Data, "a") {
			if name := strings.TrimSpace(nodeText(current)); name != "" {
				linked = append(linked, name)
			}
			return
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	if len(linked) > 0 {
		return cleanActorNames(linked)
	}
	if labeled := actorsFromText(nodeText(node)); len(labeled) > 0 {
		return labeled
	}
	return cleanActorNames(splitActorNames(nodeText(node)))
}

func splitActorNames(value string) []string {
	value = strings.NewReplacer("、", ",", "，", ",", "／", ",", ";", ",", "；", ",", "|", ",", "｜", ",", "・", ",").Replace(value)
	parts := strings.Split(value, ",")
	return parts
}

func cleanActorNames(values []string) []string {
	actors := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		for _, part := range splitActorNames(value) {
			name := strings.TrimSpace(strings.Trim(part, ":：|｜,，;；・/／"))
			name = strings.Join(strings.Fields(name), " ")
			if name == "" || len(name) > 120 || len(actors) >= 20 || genericActorCategory(name) {
				continue
			}
			key := strings.ToLower(name)
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
			actors = append(actors, name)
		}
	}
	return actors
}

func genericActorCategory(value string) bool {
	value = strings.ToLower(strings.NewReplacer(" ", "", "　", "", "・", "", "_", "", "-", "").Replace(value))
	switch value {
	case "有码", "无码", "有碼", "無碼", "欧美", "歐美", "中文字幕", "中字", "字幕", "中文", "无码流出", "有码流出":
		return true
	default:
		return false
	}
}

func extractImage(value string) string {
	parsed, err := xhtml.Parse(strings.NewReader(value))
	if err != nil {
		return ""
	}
	var found string
	var walk func(*xhtml.Node)
	walk = func(node *xhtml.Node) {
		if found != "" {
			return
		}
		if node.Type == xhtml.ElementNode && strings.EqualFold(node.Data, "img") {
			found = bestImageSource(node)
			return
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(parsed)
	return found
}

func findImage(node *xhtml.Node) string {
	var found string
	var walk func(*xhtml.Node)
	walk = func(current *xhtml.Node) {
		if found != "" {
			return
		}
		if current.Type == xhtml.ElementNode && strings.EqualFold(current.Data, "img") {
			found = bestImageSource(current)
			return
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return found
}

func bestImageSource(node *xhtml.Node) string {
	bestURL, bestScore := "", -1.0
	for _, name := range []string{"data-original", "data-original-src", "data-full", "data-large", "data-src", "data-lazy-src", "data-srcset", "srcset", "src"} {
		value := strings.TrimSpace(attr(node, name))
		if value == "" {
			continue
		}
		if strings.Contains(name, "srcset") {
			value = largestSrcsetURL(value)
		}
		if value == "" {
			continue
		}
		score := map[string]float64{"data-original": 60, "data-original-src": 60, "data-full": 60, "data-large": 55, "data-src": 40, "data-lazy-src": 35, "data-srcset": 50, "srcset": 50, "src": 20}[name]
		if parsed, err := url.Parse(value); err == nil {
			path := strings.ToLower(parsed.Path)
			if strings.Contains(path, "/covers/") {
				score += 100
			}
			if strings.Contains(path, "/thumbs/") || strings.Contains(path, "/thumbnails/") {
				score -= 100
			}
		}
		if score > bestScore {
			bestURL, bestScore = value, score
		}
	}
	return bestURL
}

func largestSrcsetURL(value string) string {
	bestURL, bestScore := "", -1.0
	for _, entry := range strings.Split(value, ",") {
		parts := strings.Fields(strings.TrimSpace(entry))
		if len(parts) == 0 {
			continue
		}
		score := 1.0
		if len(parts) > 1 {
			descriptor := parts[len(parts)-1]
			if strings.HasSuffix(descriptor, "w") {
				if parsed, err := strconv.ParseFloat(strings.TrimSuffix(descriptor, "w"), 64); err == nil {
					score = parsed
				}
			} else if strings.HasSuffix(descriptor, "x") {
				if parsed, err := strconv.ParseFloat(strings.TrimSuffix(descriptor, "x"), 64); err == nil {
					score = parsed
				}
			}
		}
		if score > bestScore {
			bestURL, bestScore = parts[0], score
		}
	}
	return bestURL
}

func directDetailURL(provider string, base *url.URL, raw string) string {
	href := strings.TrimSpace(raw)
	if href == "" || strings.HasPrefix(href, "#") || strings.HasPrefix(strings.ToLower(href), "javascript:") {
		return ""
	}
	ref, err := url.Parse(href)
	if err != nil {
		return ""
	}
	resolved := base.ResolveReference(ref)
	if resolved.Scheme != "https" && resolved.Scheme != "http" {
		return ""
	}
	path := strings.Trim(strings.ToLower(resolved.Path), "/")
	switch strings.ToLower(provider) {
	case "javdb":
		if !strings.HasPrefix(path, "v/") {
			return ""
		}
	case "javlibrary":
		if resolved.Query().Get("v") == "" && !strings.Contains(path, "video") {
			return ""
		}
	case "javbus":
		if path == "" || strings.Contains(path, "/") || path == "star" || path == "series" || path == "search" || path == "genre" || path == "actresses" || path == "director" {
			return ""
		}
	default:
		return ""
	}
	return safeExternalURL(resolved.String())
}

func safeExternalURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return ""
	}
	return u.String()
}

func resolveExternalURL(raw, base string) string {
	ref, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || ref == nil {
		return ""
	}
	baseURL, err := url.Parse(strings.TrimSpace(base))
	if err != nil || baseURL == nil || baseURL.Host == "" {
		return ""
	}
	resolved := baseURL.ResolveReference(ref)
	if host := strings.ToLower(strings.TrimSuffix(resolved.Hostname(), ".")); host == "jdbstatic.com" || strings.HasSuffix(host, ".jdbstatic.com") {
		if strings.Contains(strings.ToLower(resolved.Path), "/thumbs/") {
			resolved.Path = strings.Replace(resolved.Path, "/thumbs/", "/covers/", 1)
			resolved.RawPath = ""
		}
	}
	return safeExternalURL(resolved.String())
}

func looksLikeChallenge(value string) bool {
	value = strings.ToLower(value)
	for _, marker := range []string{"just a moment...", "cf-chl-", "cf-challenge", "cf-turnstile", "__cf_chl_tk", "attention required", "driver-verify", "verify you are human", "captcha"} {
		if strings.Contains(value, marker) {
			return true
		}
	}
	return false
}

func isAgeVerificationPage(value string) bool {
	value = strings.ToLower(value)
	return strings.Contains(value, "您已年滿18歲嗎") || strings.Contains(value, "您已年满18岁吗") ||
		strings.Contains(value, "are you over 18") || strings.Contains(value, "age verification")
}

func nodeText(node *xhtml.Node) string {
	if node == nil {
		return ""
	}
	if node.Type == xhtml.TextNode {
		return node.Data
	}
	if node.Type == xhtml.ElementNode && (strings.EqualFold(node.Data, "script") || strings.EqualFold(node.Data, "style")) {
		return ""
	}
	var builder strings.Builder
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if part := nodeText(child); part != "" {
			builder.WriteString(part)
			builder.WriteByte(' ')
		}
	}
	return builder.String()
}

func attr(node *xhtml.Node, name string) string {
	for _, attribute := range node.Attr {
		if strings.EqualFold(attribute.Key, name) {
			return strings.TrimSpace(attribute.Val)
		}
	}
	return ""
}
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func identityKey(provider, fallback, number string) string {
	if number != "" {
		return strings.ToUpper(strings.TrimSpace(number))
	}
	return strings.ToLower(strings.TrimSpace(provider)) + ":" + strings.TrimSpace(fallback)
}
