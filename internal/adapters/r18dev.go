package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"avda/internal/metadata"
)

const r18DevBaseURL = "https://r18.dev"

var r18NumberParts = regexp.MustCompile(`^([A-Za-z0-9]+)[-_. ]*([0-9]+)$`)
var r18SafeContentID = regexp.MustCompile(`^[A-Za-z0-9]+$`)

// R18Dev talks directly to the public R18.dev JSON endpoint. It has no
// Javinizer service, credentials, or configurable remote endpoint.
type R18Dev struct {
	client *http.Client
}

func NewR18Dev(client *http.Client) *R18Dev {
	if client == nil {
		client = &http.Client{Timeout: 25 * time.Second}
	} else {
		copy := *client
		client = &copy
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 || req.URL.Scheme != "https" || !isR18DevHost(req.URL.Hostname()) {
			return http.ErrUseLastResponse
		}
		return nil
	}
	return &R18Dev{client: client}
}

func (*R18Dev) Capabilities() metadata.Capabilities {
	return metadata.Capabilities{ID: "r18dev", Lookup: true, MediaTypes: []string{"jav"}}
}

func (a *R18Dev) Check(ctx context.Context) error {
	_, err := a.lookup(ctx, "IPX-535")
	return err
}

type r18Person struct {
	ID         int64  `json:"id"`
	NameRomaji string `json:"name_romaji"`
	NameKanji  string `json:"name_kanji"`
	NameKana   string `json:"name_kana"`
}

type r18Category struct {
	NameEN string `json:"name_en"`
	NameJA string `json:"name_ja"`
}

type r18GalleryImage struct {
	ImageFull string `json:"image_full"`
}

type r18Movie struct {
	ContentID   string            `json:"content_id"`
	DVDID       string            `json:"dvd_id"`
	TitleEN     string            `json:"title_en"`
	TitleJA     string            `json:"title_ja"`
	TitleENAuto bool              `json:"title_en_is_machine_translation"`
	CommentEN   string            `json:"comment_en"`
	ReleaseDate string            `json:"release_date"`
	Runtime     int               `json:"runtime_mins"`
	Director    []r18Person       `json:"directors"`
	Actresses   []r18Person       `json:"actresses"`
	Categories  []r18Category     `json:"categories"`
	MakerEN     string            `json:"maker_name_en"`
	MakerJA     string            `json:"maker_name_ja"`
	LabelEN     string            `json:"label_name_en"`
	LabelJA     string            `json:"label_name_ja"`
	SeriesEN    string            `json:"series_name_en"`
	SeriesJA    string            `json:"series_name_ja"`
	CoverURL    string            `json:"jacket_full_url"`
	PosterURL   string            `json:"jacket_thumb_url"`
	SampleURL   string            `json:"sample_url"`
	Gallery     []r18GalleryImage `json:"gallery"`
}

func (a *R18Dev) Lookup(ctx context.Context, q metadata.MetadataQuery) ([]metadata.Candidate, error) {
	if err := metadata.ValidateQuery(q); err != nil {
		return nil, err
	}
	return a.lookup(ctx, q.Number)
}

func (a *R18Dev) lookup(ctx context.Context, number string) ([]metadata.Candidate, error) {
	requested := metadata.NormalizeNumber(number)
	dvdID, ok := r18DVDID(requested)
	if !ok {
		return nil, metadata.NewError(metadata.InvalidQuery, "unsupported R18.dev product number", false)
	}
	resolved, err := a.movieAt(ctx, "/videos/vod/movies/detail/-/dvd_id="+dvdID+"/json")
	if err != nil {
		return nil, err
	}
	contentID := strings.TrimSpace(resolved.ContentID)
	if !r18SafeContentID.MatchString(contentID) {
		return nil, metadata.NewError(metadata.Protocol, "R18.dev did not resolve a valid content ID", false)
	}
	if resolvedDVDID := metadata.NormalizeNumber(resolved.DVDID); resolvedDVDID != "" && resolvedDVDID != requested {
		return nil, metadata.NewError(metadata.IdentityConflict, "R18.dev returned a different product identity", false)
	}
	movie, err := a.movieAt(ctx, "/videos/vod/movies/detail/-/combined="+contentID+"/json")
	if err != nil {
		return nil, err
	}
	contentIDMatches := strings.EqualFold(strings.TrimSpace(movie.ContentID), contentID)
	reportedDVDID := metadata.NormalizeNumber(movie.DVDID)
	if !contentIDMatches || reportedDVDID != "" && reportedDVDID != requested {
		return nil, metadata.NewError(metadata.IdentityConflict, "R18.dev returned a different product identity", false)
	}
	// Prefer R18.dev's original Japanese fields. Its English title can be a
	// machine translation; only use it as a fallback when it is not marked as
	// translated by the source.
	title := strings.TrimSpace(movie.TitleJA)
	if title == "" && !movie.TitleENAuto {
		title = strings.TrimSpace(movie.TitleEN)
	}
	if title == "" {
		return nil, metadata.NewError(metadata.Protocol, "R18.dev title is missing", false)
	}
	value := metadata.Metadata{
		Number: requested, Title: title, Description: strings.TrimSpace(movie.CommentEN),
		ReleaseDate: strings.TrimSpace(movie.ReleaseDate), Runtime: movie.Runtime,
		Maker: firstNonEmpty(movie.MakerJA, movie.MakerEN), Label: firstNonEmpty(movie.LabelJA, movie.LabelEN),
		Series: firstNonEmpty(movie.SeriesJA, movie.SeriesEN), CoverURL: movie.CoverURL, PosterURL: dmmPosterURL(movie.CoverURL, movie.PosterURL),
	}
	if len(movie.Director) > 0 {
		value.Director = personName(movie.Director[0])
	}
	for _, actress := range movie.Actresses {
		if name := personName(actress); name != "" {
			value.Actors = append(value.Actors, name)
			if actress.ID > 0 {
				if value.ActorLinks == nil {
					value.ActorLinks = make(map[string]string)
				}
				value.ActorLinks[name] = "https://r18.dev/videos/vod/movies/list/?id=" + strconv.FormatInt(actress.ID, 10) + "&type=actress"
			}
		}
	}
	for _, genre := range movie.Categories {
		if name := firstNonEmpty(genre.NameJA, genre.NameEN); name != "" {
			value.Genres = append(value.Genres, name)
		}
	}
	for _, image := range movie.Gallery {
		if safeR18AssetURL(image.ImageFull) {
			value.Screenshots = append(value.Screenshots, image.ImageFull)
		}
	}
	if safeR18AssetURL(movie.SampleURL) {
		value.MediaLinks = append(value.MediaLinks, metadata.MediaLink{Kind: "preview_video", Label: "官方预览片段", URL: movie.SampleURL})
	}
	pageURL := "https://r18.dev/videos/vod/movies/detail/-/id=" + url.PathEscape(movie.ContentID) + "/"
	candidate := metadata.Candidate{
		RequestedIdentity: requested,
		ReportedIdentity:  requested,
		Source:            metadata.Source{Adapter: "r18dev", Upstream: "r18.dev", UpstreamID: movie.ContentID, URL: pageURL},
		Metadata:          value,
	}
	if err = metadata.ValidateCandidate(metadata.MetadataQuery{MediaType: "jav", Number: requested}, candidate); err != nil {
		var classified *metadata.Error
		if errors.As(err, &classified) {
			return []metadata.Candidate{candidate}, classified
		}
		return nil, metadata.NewError(metadata.Protocol, "R18.dev metadata is incomplete", false)
	}
	return []metadata.Candidate{candidate}, nil
}

func (a *R18Dev) movieAt(ctx context.Context, path string) (r18Movie, error) {
	var movie r18Movie
	requestURL, _ := url.Parse(r18DevBaseURL)
	requestURL.Path = path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL.String(), nil)
	if err != nil {
		return movie, metadata.NewError(metadata.InvalidQuery, "invalid R18.dev request", false)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "AVDA metadata client")
	resp, err := a.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return movie, metadata.NewError(metadata.Cancelled, "R18.dev request cancelled", false)
		}
		return movie, metadata.NewError(metadata.Unavailable, "R18.dev is temporarily unavailable", true)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return movie, metadata.NewError(metadata.NotFound, "R18.dev has no matching title", false)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return movie, metadata.NewError(metadata.RateLimited, "R18.dev rate limit reached", true)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode >= 500 {
			return movie, metadata.NewError(metadata.Unavailable, "R18.dev is temporarily unavailable", true)
		}
		return movie, metadata.NewError(metadata.Protocol, "R18.dev returned an unexpected response", false)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if err != nil {
		return movie, metadata.NewError(metadata.Unavailable, "R18.dev response was interrupted", true)
	}
	if len(data) > 2<<20 {
		return movie, metadata.NewError(metadata.Protocol, "R18.dev response exceeds the size limit", false)
	}
	if err := json.Unmarshal(data, &movie); err != nil {
		return movie, metadata.NewError(metadata.Protocol, "R18.dev returned invalid JSON", false)
	}
	return movie, nil
}

func r18DVDID(number string) (string, bool) {
	parts := r18NumberParts.FindStringSubmatch(strings.TrimSpace(number))
	if len(parts) != 3 {
		return "", false
	}
	return strings.ToLower(parts[1] + parts[2]), true
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func personName(value r18Person) string {
	return firstNonEmpty(value.NameKanji, value.NameKana, value.NameRomaji)
}

func isR18DevHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	return host == "r18.dev" || host == "www.r18.dev"
}

func safeR18AssetURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.Fragment != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "r18.dev" || strings.HasSuffix(host, ".r18.dev") || host == "dmm.co.jp" || strings.HasSuffix(host, ".dmm.co.jp")
}
