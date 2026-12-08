package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	xhtml "golang.org/x/net/html"

	"avda/internal/metadata"
)

const dmmSearchBaseURL = "https://www.dmm.co.jp/search/=/searchstr="

var (
	dmmEscapedDetailURLPattern = regexp.MustCompile(`detailUrl\\":\\"(.*?)\\"`)
	dmmPlainDetailURLPattern   = regexp.MustCompile(`"detailUrl":"(.*?)"`)
	dmmCIDPattern              = regexp.MustCompile(`(?i)(?:cid|id|content)=([^/&?#]+)`)
	dmmCIDNumberPattern        = regexp.MustCompile(`^(\d*[a-z]+)0*(\d+)(?:so|sp|tk|hd|hhb|hib)?$`)
)

// DMM queries the public DMM/FANZA search page and then its public digital
// product GraphQL response. Search result identity is derived from the cid
// and checked before the detail response is accepted.
type DMM struct{ client *http.Client }

func NewDMM(client *http.Client) *DMM {
	if client == nil {
		client = &http.Client{Timeout: 25 * time.Second}
	} else {
		copy := *client
		client = &copy
	}
	if client.Jar == nil {
		client.Jar, _ = cookiejar.New(nil)
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 || req.URL.Scheme != "https" || !isDMMHost(req.URL.Hostname()) {
			return http.ErrUseLastResponse
		}
		return nil
	}
	return &DMM{client: client}
}

func (*DMM) Capabilities() metadata.Capabilities {
	return metadata.Capabilities{ID: "dmm", Lookup: true, MediaTypes: []string{"jav"}}
}

func (a *DMM) Check(ctx context.Context) error {
	_, err := a.get(ctx, dmmSearchBaseURL+"ipx-00535/sort=ranking/", 1<<20)
	return err
}

type dmmGraphQLRequest struct {
	OperationName string `json:"operationName"`
	Variables     struct {
		ID string `json:"id"`
	} `json:"variables"`
	Query string `json:"query"`
}

const dmmDigitalQuery = `query FetchDigitalContent($id: ID!) {
  ppvContent(id: $id) {
    title description deliveryStartDate duration actresses { name } directors { name }
    series { name } maker { name } label { name } genres { name }
    packageImage { largeUrl mediumUrl } sampleImages { imageUrl largeImageUrl }
    sample2DMovie { highestMovieUrl }
  }
  reviewSummary(contentId: $id) { average }
}`

type dmmName struct {
	Name string `json:"name"`
}
type dmmImage struct {
	ImageURL      string `json:"imageUrl"`
	LargeImageURL string `json:"largeImageUrl"`
}
type dmmPackageImage struct {
	LargeURL  string `json:"largeUrl"`
	MediumURL string `json:"mediumUrl"`
}
type dmmMovieDetail struct {
	Title             string           `json:"title"`
	Description       string           `json:"description"`
	DeliveryStartDate string           `json:"deliveryStartDate"`
	Duration          int              `json:"duration"`
	Actresses         []dmmName        `json:"actresses"`
	Directors         []dmmName        `json:"directors"`
	Series            *dmmName         `json:"series"`
	Maker             *dmmName         `json:"maker"`
	Label             *dmmName         `json:"label"`
	Genres            []dmmName        `json:"genres"`
	PackageImage      *dmmPackageImage `json:"packageImage"`
	SampleImages      []dmmImage       `json:"sampleImages"`
	SampleMovie       *struct {
		URL string `json:"highestMovieUrl"`
	} `json:"sample2DMovie"`
}
type dmmGraphQLResponse struct {
	Data struct {
		Content *dmmMovieDetail `json:"ppvContent"`
		Review  *struct {
			Average *float64 `json:"average"`
		} `json:"reviewSummary"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

func (a *DMM) Lookup(ctx context.Context, q metadata.MetadataQuery) ([]metadata.Candidate, error) {
	if err := metadata.ValidateQuery(q); err != nil {
		return nil, err
	}
	if q.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, q.Timeout)
		defer cancel()
	}
	requested := metadata.NormalizeNumber(q.Number)
	cid, pageURL, err := a.search(ctx, requested)
	if err != nil {
		return nil, err
	}
	if got := dmmNumberFromCID(cid); got != requested {
		return nil, metadata.NewError(metadata.IdentityConflict, "DMM search result number does not match request", false)
	}
	detail, score, err := a.detail(ctx, cid)
	if err != nil {
		return nil, err
	}
	if detail.Title == "" {
		return nil, metadata.NewError(metadata.NotFound, "DMM has no matching digital title", false)
	}
	value := metadata.Metadata{
		Number: requested, Title: strings.TrimSpace(detail.Title), Description: dmmPlainText(detail.Description),
		ReleaseDate: normalizeDate(detail.DeliveryStartDate), Runtime: (detail.Duration + 30) / 60,
		CoverURL:  firstNonEmpty(detail.PackageImageLarge(), detail.PackageImageMedium()),
		PosterURL: dmmPosterURL(detail.PackageImageLarge(), detail.PackageImageMedium()), Rating: score,
	}
	if detail.Maker != nil {
		value.Maker = strings.TrimSpace(detail.Maker.Name)
	}
	if detail.Label != nil {
		value.Label = strings.TrimSpace(detail.Label.Name)
	}
	if detail.Series != nil {
		value.Series = strings.TrimSpace(detail.Series.Name)
	}
	for _, person := range detail.Actresses {
		if name := strings.TrimSpace(person.Name); name != "" {
			value.Actors = append(value.Actors, name)
		}
	}
	for _, person := range detail.Directors {
		if name := strings.TrimSpace(person.Name); name != "" && value.Director == "" {
			value.Director = name
		}
	}
	for _, genre := range detail.Genres {
		if name := strings.TrimSpace(genre.Name); name != "" {
			value.Genres = append(value.Genres, name)
		}
	}
	for _, image := range detail.SampleImages {
		if candidate := dmmHighResolutionImage(firstNonEmpty(image.LargeImageURL, image.ImageURL)); candidate != "" {
			value.Screenshots = append(value.Screenshots, candidate)
		}
	}
	if detail.SampleMovie != nil && strings.TrimSpace(detail.SampleMovie.URL) != "" {
		value.MediaLinks = append(value.MediaLinks, metadata.MediaLink{Kind: "preview_video", Label: "DMM 预览片段", URL: strings.TrimSpace(detail.SampleMovie.URL)})
	}
	value.Screenshots = uniqueStrings(value.Screenshots)
	candidate := metadata.Candidate{RequestedIdentity: requested, ReportedIdentity: requested,
		Source: metadata.Source{Adapter: "dmm", Upstream: "DMM/FANZA", UpstreamID: cid, URL: pageURL}, Metadata: value}
	if err = metadata.ValidateCandidate(q, candidate); err != nil {
		return nil, err
	}
	return []metadata.Candidate{candidate}, nil
}

func (a *DMM) search(ctx context.Context, number string) (string, string, error) {
	parts := regexp.MustCompile(`^([A-Z0-9]+)-([0-9]+)$`).FindStringSubmatch(number)
	if len(parts) != 3 {
		return "", "", metadata.NewError(metadata.InvalidQuery, "unsupported DMM product number", false)
	}
	prefix, digits := strings.ToLower(parts[1]), parts[2]
	trimmed := strings.TrimLeft(digits, "0")
	if trimmed == "" {
		trimmed = "0"
	}
	padded := strings.Repeat("0", max(0, 5-len(trimmed))) + trimmed
	terms := []string{prefix + padded, prefix + trimmed}
	seen := map[string]bool{}
	var lastErr error
	searched := false
	for _, term := range terms {
		if seen[term] {
			continue
		}
		seen[term] = true
		searchURL := dmmSearchBaseURL + url.PathEscape(term) + "/sort=ranking/"
		body, err := a.get(ctx, searchURL, 6<<20)
		if err != nil {
			lastErr = err
			continue
		}
		searched = true
		cids := dmmSearchCIDs(string(body))
		var matches []string
		for _, candidate := range cids {
			if dmmNumberFromCID(candidate) == number {
				matches = append(matches, candidate)
			}
		}
		if len(matches) == 0 {
			continue
		}
		sort.Slice(matches, func(i, j int) bool {
			iExact, jExact := strings.EqualFold(matches[i], prefix+trimmed), strings.EqualFold(matches[j], prefix+trimmed)
			if iExact != jExact {
				return iExact
			}
			return matches[i] < matches[j]
		})
		cid := matches[0]
		return cid, dmmProductURL(cid), nil
	}
	if !searched && lastErr != nil {
		return "", "", lastErr
	}
	return "", "", metadata.NewError(metadata.NotFound, "DMM has no exact matching title", false)
}

func dmmSearchCIDs(body string) []string {
	values := dmmEscapedDetailURLPattern.FindAllStringSubmatch(body, -1)
	if len(values) == 0 {
		values = dmmPlainDetailURLPattern.FindAllStringSubmatch(body, -1)
	}
	seen := map[string]bool{}
	var out []string
	for _, item := range values {
		if len(item) < 2 {
			continue
		}
		raw := strings.NewReplacer(`\/`, `/`, `\u0026`, `&`, `\u003d`, `=`, `&amp;`, `&`).Replace(item[1])
		u, err := url.Parse(html.UnescapeString(raw))
		if err != nil || u.Hostname() != "video.dmm.co.jp" && !strings.HasSuffix(u.Hostname(), ".dmm.co.jp") {
			continue
		}
		if !strings.Contains(u.Path, "/digital/") && u.Hostname() != "video.dmm.co.jp" {
			continue
		}
		cid := dmmCIDPattern.FindStringSubmatch(u.String())
		if len(cid) == 2 && !seen[strings.ToLower(cid[1])] {
			seen[strings.ToLower(cid[1])] = true
			out = append(out, strings.ToLower(cid[1]))
		}
	}
	return out
}

func (a *DMM) detail(ctx context.Context, cid string) (dmmMovieDetail, *metadata.Rating, error) {
	payload := dmmGraphQLRequest{OperationName: "FetchDigitalContent", Query: dmmDigitalQuery}
	payload.Variables.ID = cid
	data, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.video.dmm.co.jp/graphql", strings.NewReader(string(data)))
	if err != nil {
		return dmmMovieDetail{}, nil, metadata.NewError(metadata.InvalidQuery, "invalid DMM request", false)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://video.dmm.co.jp")
	req.Header.Set("Referer", "https://video.dmm.co.jp/")
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/131.0 Safari/537.36")
	resp, err := a.client.Do(req)
	if err != nil {
		return dmmMovieDetail{}, nil, dmmRequestError(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return dmmMovieDetail{}, nil, metadata.NewError(metadata.NotFound, "DMM has no matching title", false)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return dmmMovieDetail{}, nil, metadata.NewError(metadata.RateLimited, "DMM rate limit reached", true)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode >= 500 {
			return dmmMovieDetail{}, nil, metadata.NewError(metadata.Unavailable, "DMM is temporarily unavailable", true)
		}
		return dmmMovieDetail{}, nil, metadata.NewError(metadata.Unavailable, "DMM rejected the request", true)
	}
	var result dmmGraphQLResponse
	if err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&result); err != nil {
		return dmmMovieDetail{}, nil, metadata.NewError(metadata.Protocol, "DMM returned invalid metadata", false)
	}
	if result.Data.Content == nil && len(result.Errors) > 0 {
		return dmmMovieDetail{}, nil, metadata.NewError(metadata.Unavailable, "DMM product details are temporarily unavailable", true)
	}
	if result.Data.Content == nil {
		return dmmMovieDetail{}, nil, metadata.NewError(metadata.NotFound, "DMM has no matching title", false)
	}
	var rating *metadata.Rating
	if result.Data.Review != nil && result.Data.Review.Average != nil && *result.Data.Review.Average > 0 {
		rating = &metadata.Rating{Score: *result.Data.Review.Average, Source: "DMM/FANZA"}
	}
	return *result.Data.Content, rating, nil
}

func (a *DMM) get(ctx context.Context, rawURL string, limit int64) ([]byte, error) {
	resp, err := a.doGet(ctx, rawURL)
	if err != nil {
		return nil, dmmRequestError(ctx, err)
	}
	if resp.Request != nil && strings.Contains(resp.Request.URL.Path, "/age_check/=/") && !strings.Contains(resp.Request.URL.Path, "/declared=yes/") {
		_ = resp.Body.Close()
		confirmed := *resp.Request.URL
		confirmed.Path = "/age_check/=/declared=yes/"
		confirmed.RawPath = ""
		resp, err = a.doGet(ctx, confirmed.String())
		if err != nil {
			return nil, dmmRequestError(ctx, err)
		}
	}
	defer resp.Body.Close()
	if dmmRegionBlocked(resp) {
		return nil, metadata.NewError(metadata.Unavailable, "DMM is unavailable from this network region", false)
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, metadata.NewError(metadata.NotFound, "DMM has no matching title", false)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, metadata.NewError(metadata.RateLimited, "DMM rate limit reached", true)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode >= 500 {
			return nil, metadata.NewError(metadata.Unavailable, "DMM is temporarily unavailable", true)
		}
		return nil, metadata.NewError(metadata.Unavailable, "DMM search request was rejected", true)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, metadata.NewError(metadata.Unavailable, "DMM response was interrupted", true)
	}
	if int64(len(body)) > limit {
		return nil, metadata.NewError(metadata.Protocol, "DMM response exceeds the size limit", false)
	}
	return body, nil
}

func (a *DMM) doGet(ctx context.Context, rawURL string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/131.0 Safari/537.36")
	resp, err := a.client.Do(req)
	if err != nil && resp == nil {
		return nil, err
	}
	return resp, nil
}

func dmmRegionBlocked(resp *http.Response) bool {
	if resp == nil {
		return false
	}
	if location := resp.Header.Get("Location"); location != "" {
		if parsed, err := url.Parse(location); err == nil && strings.EqualFold(parsed.Hostname(), "special.fanza.jp") {
			return true
		}
	}
	return resp.Request != nil && strings.EqualFold(resp.Request.URL.Hostname(), "special.fanza.jp") && strings.Contains(resp.Request.URL.Path, "not-available-in-your-region")
}

func dmmRequestError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return metadata.NewError(metadata.Cancelled, "DMM request cancelled", false)
	}
	var classified *metadata.Error
	if errors.As(err, &classified) {
		return classified
	}
	return metadata.NewError(metadata.Unavailable, "DMM is temporarily unavailable", true)
}

func dmmNumberFromCID(cid string) string {
	cid = strings.ToLower(strings.TrimSpace(cid))
	match := dmmCIDNumberPattern.FindStringSubmatch(cid)
	if len(match) != 3 {
		return ""
	}
	digits := strings.TrimLeft(match[2], "0")
	if digits == "" {
		digits = "0"
	}
	return strings.ToUpper(match[1]) + "-" + digits
}

func dmmProductURL(cid string) string {
	return "https://www.dmm.co.jp/digital/videoa/-/detail/=/cid=" + url.PathEscape(cid) + "/"
}

func isDMMHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return host == "dmm.co.jp" || strings.HasSuffix(host, ".dmm.co.jp") || host == "dmm.com" || strings.HasSuffix(host, ".dmm.com")
}

func (d dmmMovieDetail) PackageImageLarge() string {
	if d.PackageImage == nil {
		return ""
	}
	return d.PackageImage.LargeURL
}
func (d dmmMovieDetail) PackageImageMedium() string {
	if d.PackageImage == nil {
		return ""
	}
	return d.PackageImage.MediumURL
}

func dmmPlainText(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	doc, err := xhtml.Parse(strings.NewReader(value))
	if err != nil {
		return cleanHTMLText(html.UnescapeString(value))
	}
	return cleanHTMLText(htmlText(doc))
}

func dmmHighResolutionImage(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	clean := strings.SplitN(strings.SplitN(raw, "?", 2)[0], "#", 2)[0]
	match := regexp.MustCompile(`-(\d+)\.jpg$`).FindStringSubmatch(clean)
	if len(match) != 2 {
		return ""
	}
	return strings.TrimSuffix(clean, "-"+match[1]+".jpg") + "jp-" + match[1] + ".jpg"
}

// dmmPosterURL prefers DMM's real .../pl.jpg package cover for the poster role
// (whose right half is cropped during poster download) and falls back to
// thumbURL when unavailable. It never selects DMM's .../pl.webp placeholder.
func dmmPosterURL(coverURL, thumbURL string) string {
	if cover := dmmFullCoverURL(coverURL); cover != "" {
		return cover
	}
	if cover := dmmFullCoverURL(thumbURL); cover != "" {
		return cover
	}
	thumb := strings.TrimSpace(thumbURL)
	if isDMMPlaceholderWebPURL(thumb) {
		return ""
	}
	return thumb
}

func dmmFullCoverURL(raw string) string {
	u, lowerPath := parseDMMHTTPSURL(raw)
	if u == nil || !strings.HasSuffix(lowerPath, "pl.jpg") {
		return ""
	}
	return u.String()
}

func isDMMPlaceholderWebPURL(raw string) bool {
	u, lowerPath := parseDMMHTTPSURL(raw)
	return u != nil && strings.HasSuffix(lowerPath, "pl.webp")
}

func parseDMMHTTPSURL(raw string) (*url.URL, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, ""
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.Fragment != "" || !isDMMHost(u.Hostname()) {
		return nil, ""
	}
	return u, strings.ToLower(u.Path)
}
