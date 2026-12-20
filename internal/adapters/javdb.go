package adapters

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/net/html"

	"avda/internal/integrations/javdb"
	"avda/internal/metadata"
)

// JavDB uses the application's active imported-cookie or exclusive-browser
// session. It deliberately shares the same session manager as search and list
// operations rather than maintaining a second login state.
type JavDB struct{ session *javdb.SessionManager }

func NewJavDB(session *javdb.SessionManager) *JavDB { return &JavDB{session: session} }

func (*JavDB) Capabilities() metadata.Capabilities {
	return metadata.Capabilities{ID: "javdb", Lookup: true, MediaTypes: []string{"jav"}}
}

func (a *JavDB) Configured() bool {
	return a != nil && a.session != nil && a.session.Status().Configured && !a.session.Status().Closed
}

func (a *JavDB) Check(ctx context.Context) error {
	if !a.Configured() {
		return metadata.NewError(metadata.Authentication, "JavDB login is not configured", false)
	}
	result := a.session.CheckActive(ctx)
	if result.Status == javdb.StatusAuthenticated {
		return nil
	}
	return javDBStatusError(result.Status)
}

func (a *JavDB) Lookup(ctx context.Context, q metadata.MetadataQuery) ([]metadata.Candidate, error) {
	if err := metadata.ValidateQuery(q); err != nil {
		return nil, err
	}
	if !a.Configured() {
		return nil, metadata.NewError(metadata.Authentication, "JavDB login is not configured", false)
	}
	page := a.session.Search(ctx, q.Number)
	if page.Status != javdb.StatusAuthenticated {
		return nil, javDBStatusError(page.Status)
	}
	requested := metadata.NormalizeNumber(q.Number)
	var exact []javdb.SearchHit
	for i := range page.Items {
		if metadata.NormalizeNumber(page.Items[i].Number) == requested {
			exact = append(exact, page.Items[i])
		}
	}
	if len(exact) == 0 {
		return nil, metadata.NewError(metadata.NotFound, "JavDB has no exact matching title", false)
	}
	hit, conflict := selectJavDBExactHit(exact)
	if conflict {
		return nil, metadata.NewError(metadata.IdentityConflict, "JavDB returned multiple exact-number records", false)
	}

	value := metadata.Metadata{Number: requested, Title: hit.Title, ReleaseDate: hit.ReleaseDate, Actors: append([]string(nil), hit.Actors...), CoverURL: hit.Thumbnail, PosterURL: hit.Thumbnail}
	appDetail, appErr := a.session.LookupAppMovieDetail(ctx, hit.VideoID)
	if appErr != nil {
		return nil, mapJavDBPageError(ctx, appErr)
	}
	mergeJavDBMetadata(&value, javDBDetail{
		title:       appDetail.Title,
		release:     appDetail.ReleaseDate,
		studio:      appDetail.Studio,
		label:       appDetail.Label,
		series:      appDetail.Series,
		director:    appDetail.Director,
		plot:        appDetail.Plot,
		cover:       appDetail.CoverURL,
		runtime:     appDetail.Runtime,
		actors:      appDetail.Actors,
		genres:      appDetail.Genres,
		screenshots: appDetail.Screenshots,
	})
	candidate := metadata.Candidate{
		RequestedIdentity: requested,
		ReportedIdentity:  requested,
		Source:            metadata.Source{Adapter: "javdb", Upstream: "JavDB", UpstreamID: hit.VideoID, URL: hit.URL},
		Metadata:          value,
	}
	if err := metadata.ValidateCandidate(q, candidate); err != nil {
		return nil, err
	}
	return []metadata.Candidate{candidate}, nil
}

func selectJavDBExactHit(hits []javdb.SearchHit) (*javdb.SearchHit, bool) {
	if len(hits) == 0 {
		return nil, false
	}
	if len(hits) == 1 {
		return &hits[0], false
	}
	for i := 1; i < len(hits); i++ {
		if !javDBHitsSameWork(hits[0], hits[i]) {
			return nil, true
		}
	}
	best := &hits[0]
	bestScore := javDBHitScore(*best)
	for i := 1; i < len(hits); i++ {
		if s := javDBHitScore(hits[i]); s > bestScore {
			best = &hits[i]
			bestScore = s
		}
	}
	return best, false
}

func javDBHitsSameWork(a, b javdb.SearchHit) bool {
	if strings.TrimSpace(a.ReleaseDate) != "" && strings.TrimSpace(a.ReleaseDate) == strings.TrimSpace(b.ReleaseDate) {
		return true
	}
	actorsA := make(map[string]struct{}, len(a.Actors))
	for _, actor := range a.Actors {
		name := strings.ToLower(strings.TrimSpace(actor))
		if name != "" {
			actorsA[name] = struct{}{}
		}
	}
	for _, actor := range b.Actors {
		name := strings.ToLower(strings.TrimSpace(actor))
		if name != "" {
			if _, ok := actorsA[name]; ok {
				return true
			}
		}
	}
	return false
}

func javDBHitScore(h javdb.SearchHit) int {
	score := 0
	if strings.TrimSpace(h.Thumbnail) != "" {
		score += 2
	}
	if strings.TrimSpace(h.ReleaseDate) != "" {
		score += 2
	}
	if len(h.Actors) > 0 {
		score += 2
	}
	if strings.TrimSpace(h.Title) != "" {
		score += 1
	}
	return score
}

func javDBStatusError(status javdb.CheckStatus) error {
	switch status {
	case javdb.StatusUnauthenticated:
		return metadata.NewError(metadata.Authentication, "JavDB login has expired", false)
	case javdb.StatusRateLimited:
		return metadata.NewError(metadata.RateLimited, "JavDB rate limit reached", true)
	case javdb.StatusTimeout:
		return metadata.NewError(metadata.Unavailable, "JavDB request timed out", true)
	case javdb.StatusChallenge, javdb.StatusForbidden:
		return metadata.NewError(metadata.Unavailable, "JavDB blocked the request", true)
	case javdb.StatusCancelled:
		return metadata.NewError(metadata.Cancelled, "JavDB request cancelled", false)
	default:
		return metadata.NewError(metadata.Unavailable, "JavDB is temporarily unavailable", true)
	}
}

func mapJavDBPageError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return metadata.NewError(metadata.Cancelled, "JavDB request cancelled", false)
	}
	switch {
	case errors.Is(err, javdb.ErrPageRequiresLogin), errors.Is(err, javdb.ErrPageSessionUnavailable):
		return metadata.NewError(metadata.Authentication, "JavDB login is required", false)
	case errors.Is(err, javdb.ErrPageChallenged), errors.Is(err, javdb.ErrPageRequiresAgeCheck):
		return metadata.NewError(metadata.Unavailable, "JavDB blocked the request", true)
	default:
		return metadata.NewError(metadata.Unavailable, "JavDB detail request failed", true)
	}
}

type javDBDetail struct {
	title, release, studio, label, series, director, plot, cover string
	runtime                                                      int
	actors, genres, screenshots                                  []string
}

func parseJavDBDetail(body []byte, requested, sourceURL string) (javDBDetail, error) {
	doc, err := html.Parse(strings.NewReader(string(body)))
	if err != nil {
		return javDBDetail{}, err
	}
	d := javDBDetail{}
	if title := findHTMLClass(doc, "current-title"); title != nil {
		d.title = cleanHTMLText(htmlText(title))
	}
	if d.title == "" {
		return d, fmt.Errorf("missing title")
	}
	labels := map[string][]string{
		"release":  {"日期:", "日期：", "發行日期:", "发行日期:"},
		"studio":   {"片商:", "片商：", "製作商:", "制作商:"},
		"label":    {"發行:", "發行：", "发行:", "发行："},
		"series":   {"系列:", "系列："},
		"runtime":  {"時長", "时长", "長度", "长度"},
		"director": {"導演:", "導演：", "导演:", "导演："},
		"genres":   {"類別:", "類別：", "类别:", "类别："},
		"actors":   {"演員", "演员"},
		"plot":     {"劇情", "剧情", "簡介", "简介"},
	}
	for kind, names := range labels {
		value := javDBLabeledValue(doc, names)
		switch kind {
		case "release":
			d.release = normalizeDate(value)
		case "studio":
			d.studio = value
		case "label":
			d.label = value
		case "series":
			d.series = value
		case "runtime":
			d.runtime = firstInteger(value)
		case "director":
			d.director = value
		case "genres":
			d.genres = javDBLabelLinks(doc, names)
		case "actors":
			d.actors = javDBLabelLinks(doc, names)
		case "plot":
			d.plot = value
		}
	}
	if cover := findHTMLClass(doc, "video-cover"); cover != nil {
		d.cover = htmlAttr(cover, "src")
		if d.cover == "" {
			d.cover = htmlAttr(cover, "data-src")
		}
	}
	if d.cover == "" {
		d.cover = findMetaContent(doc, "og:image")
	}
	d.screenshots = javDBPreviewImages(doc)
	if d.release == "" {
		d.release = normalizeDate(findMetaContent(doc, "video:release_date"))
	}
	if d.title == "" || requested == "" || sourceURL == "" {
		return d, fmt.Errorf("incomplete detail")
	}
	return d, nil
}

func mergeJavDBMetadata(dst *metadata.Metadata, src javDBDetail) {
	if src.title != "" {
		dst.Title = src.title
	}
	if src.release != "" {
		dst.ReleaseDate = src.release
	}
	if src.studio != "" {
		dst.Maker = src.studio
	}
	if src.label != "" {
		dst.Label = src.label
	}
	if src.series != "" {
		dst.Series = src.series
	}
	if src.director != "" {
		dst.Director = src.director
	}
	if src.runtime > 0 {
		dst.Runtime = src.runtime
	}
	if src.plot != "" {
		dst.Description = src.plot
	}
	if src.cover != "" {
		dst.CoverURL, dst.PosterURL = src.cover, src.cover
	}
	if len(src.actors) > 0 {
		dst.Actors = src.actors
	}
	if len(src.genres) > 0 {
		dst.Genres = src.genres
	}
	if len(src.screenshots) > 0 {
		dst.Screenshots = src.screenshots
	}
}

func javDBLabeledValue(root *html.Node, labels []string) string {
	labelSet := make(map[string]bool, len(labels))
	for _, label := range labels {
		labelSet[strings.TrimSpace(label)] = true
	}
	var result string
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node == nil || result != "" {
			return
		}
		if node.Type == html.ElementNode && (node.Data == "strong" || node.Data == "b") {
			name := cleanHTMLText(htmlText(node))
			for label := range labelSet {
				if strings.HasPrefix(name, label) {
					parent := node.Parent
					if parent != nil {
						for child := parent.FirstChild; child != nil; child = child.NextSibling {
							if child == node {
								continue
							}
							candidate := cleanHTMLText(htmlText(child))
							if candidate != "" {
								result = candidate
								return
							}
						}
						candidate := cleanHTMLText(strings.TrimPrefix(htmlText(parent), name))
						if candidate != "" {
							result = candidate
							return
						}
					}
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
	return result
}

func javDBLabelLinks(root *html.Node, labels []string) []string {
	labelSet := make(map[string]bool, len(labels))
	for _, label := range labels {
		labelSet[strings.TrimSpace(label)] = true
	}
	var result []string
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node == nil {
			return
		}
		if node.Type == html.ElementNode && (node.Data == "strong" || node.Data == "b") {
			name := cleanHTMLText(htmlText(node))
			for label := range labelSet {
				if strings.HasPrefix(name, label) && node.Parent != nil {
					for child := node.Parent.FirstChild; child != nil; child = child.NextSibling {
						if child != node {
							collectHTMLLinks(child, &result)
						}
					}
					return
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
	return uniqueStrings(result)
}

func javDBPreviewImages(root *html.Node) []string {
	container := findHTMLClass(root, "preview-images")
	if container == nil {
		return nil
	}
	var values []string
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode && node.Data == "a" {
			if href := htmlAttr(node, "href"); strings.HasPrefix(href, "https://") {
				values = append(values, href)
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(container)
	return uniqueStrings(values)
}

func findHTMLClass(root *html.Node, class string) *html.Node {
	if root == nil {
		return nil
	}
	if root.Type == html.ElementNode {
		for _, attr := range root.Attr {
			if attr.Key == "class" {
				for _, item := range strings.Fields(attr.Val) {
					if item == class {
						return root
					}
				}
			}
		}
	}
	for child := root.FirstChild; child != nil; child = child.NextSibling {
		if found := findHTMLClass(child, class); found != nil {
			return found
		}
	}
	return nil
}

func findMetaContent(root *html.Node, property string) string {
	var result string
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node == nil || result != "" {
			return
		}
		if node.Type == html.ElementNode && node.Data == "meta" {
			if htmlAttr(node, "property") == property || htmlAttr(node, "name") == property {
				result = htmlAttr(node, "content")
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
	return result
}

func collectHTMLLinks(root *html.Node, out *[]string) {
	if root == nil {
		return
	}
	if root.Type == html.ElementNode && root.Data == "a" {
		if text := cleanHTMLText(htmlText(root)); text != "" {
			*out = append(*out, text)
		}
		return
	}
	for child := root.FirstChild; child != nil; child = child.NextSibling {
		collectHTMLLinks(child, out)
	}
}

func htmlAttr(node *html.Node, name string) string {
	if node == nil {
		return ""
	}
	for _, attr := range node.Attr {
		if strings.EqualFold(attr.Key, name) {
			return strings.TrimSpace(attr.Val)
		}
	}
	return ""
}

func htmlText(node *html.Node) string {
	if node == nil {
		return ""
	}
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		if current.Type == html.TextNode {
			b.WriteString(current.Data)
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return b.String()
}

var metadataNumberPart = regexp.MustCompile(`\d+`)

func firstInteger(value string) int {
	match := metadataNumberPart.FindString(value)
	if match == "" {
		return 0
	}
	var result int
	_, _ = fmt.Sscanf(match, "%d", &result)
	return result
}

func normalizeDate(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 10 && value[4] == '-' && value[7] == '-' {
		return value[:10]
	}
	return strings.ReplaceAll(value, "/", "-")
}

func cleanHTMLText(value string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" && !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	return out
}
