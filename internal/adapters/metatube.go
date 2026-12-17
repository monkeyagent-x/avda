package adapters

import (
	"avda/internal/metadata"
	"context"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strings"
)

type MetaTube struct{ t transport }

func NewMetaTube(c Config) (*MetaTube, error) {
	t, err := newTransport(c)
	if err != nil {
		return nil, err
	}
	return &MetaTube{t: t}, nil
}
func (*MetaTube) Capabilities() metadata.Capabilities {
	return metadata.Capabilities{ID: "metatube", Lookup: true, MediaTypes: []string{"jav"}, UpstreamSelection: true}
}
func (a *MetaTube) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, a.t.timeout)
	defer cancel()
	var envelope struct {
		Data *struct {
			MovieProviders map[string]string `json:"movie_providers"`
		} `json:"data"`
	}
	if err := a.t.request(ctx, http.MethodGet, "/v1/providers", nil, nil, &envelope); err != nil {
		return err
	}
	if envelope.Data == nil || envelope.Data.MovieProviders == nil {
		return metadata.NewError(metadata.Protocol, "provider inventory is missing", false)
	}
	// Provider inventory is public; also verify the protected read-only endpoint.
	var version struct {
		Data *struct {
			Version string `json:"version"`
		} `json:"data"`
	}
	if err := a.t.request(ctx, http.MethodGet, "/v1/db/version", nil, nil, &version); err != nil {
		return err
	}
	if version.Data == nil || version.Data.Version == "" {
		return metadata.NewError(metadata.Protocol, "database version response is missing", false)
	}
	return nil
}

func (a *MetaTube) AvailableUpstreams(ctx context.Context) ([]string, error) {
	var envelope struct {
		Data *struct {
			MovieProviders map[string]string `json:"movie_providers"`
		} `json:"data"`
	}
	if err := a.t.request(ctx, http.MethodGet, "/v1/providers", nil, nil, &envelope); err != nil {
		return nil, err
	}
	if envelope.Data == nil || envelope.Data.MovieProviders == nil {
		return nil, metadata.NewError(metadata.Protocol, "provider inventory is missing", false)
	}
	values := make([]string, 0, len(envelope.Data.MovieProviders))
	for name := range envelope.Data.MovieProviders {
		name = strings.TrimSpace(name)
		if name != "" && len(name) <= 64 {
			values = append(values, name)
		}
	}
	sort.Strings(values)
	return values, nil
}

type mtMovie struct {
	ID          string   `json:"id"`
	Number      string   `json:"number"`
	Title       string   `json:"title"`
	Provider    string   `json:"provider"`
	Homepage    string   `json:"homepage"`
	ThumbURL    string   `json:"thumb_url"`
	BigThumbURL string   `json:"big_thumb_url"`
	CoverURL    string   `json:"cover_url"`
	BigCoverURL string   `json:"big_cover_url"`
	Score       float64  `json:"score"`
	Actors      []string `json:"actors"`
	ReleaseDate string   `json:"release_date"`
	Description string   `json:"summary"`
	Runtime     int      `json:"runtime"`
	Director    string   `json:"director"`
	Maker       string   `json:"maker"`
	Label       string   `json:"label"`
	Series      string   `json:"series"`
	Genres      []string `json:"genres"`
	Screenshots []string `json:"preview_images"`
	SampleURL   string   `json:"sample_url"`
}

type mtActor struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Provider string   `json:"provider"`
	Homepage string   `json:"homepage"`
	Aliases  []string `json:"aliases"`
}

// LookupActorIdentities asks MetaTube's actor providers for an exact actor
// name, then reads the provider profile so aliases are not lost when search
// results only contain the current display name.
func (a *MetaTube) LookupActorIdentities(ctx context.Context, name string) ([]metadata.ActorIdentity, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 160 || strings.ContainsAny(name, "\x00\r\n") {
		return nil, metadata.NewError(metadata.InvalidQuery, "actor name is invalid", false)
	}
	ctx, cancel := queryContext(ctx, metadata.MetadataQuery{Timeout: a.t.timeout})
	defer cancel()
	var envelope struct {
		Data *[]mtActor `json:"data"`
	}
	params := url.Values{"q": {name}, "fallback": {"true"}}
	if err := a.t.request(ctx, http.MethodGet, "/v1/actors/search", params, nil, &envelope); err != nil {
		return nil, err
	}
	if envelope.Data == nil {
		return nil, metadata.NewError(metadata.Protocol, "actor search data is missing", false)
	}
	identities := make([]metadata.ActorIdentity, 0, len(*envelope.Data))
	seen := make(map[string]bool)
	for _, searchResult := range *envelope.Data {
		if searchResult.ID == "" || searchResult.Provider == "" || searchResult.Name == "" || !actorNameMatches(name, searchResult.Name, searchResult.Aliases) {
			continue
		}
		key := strings.ToLower(searchResult.Provider) + ":" + searchResult.ID
		if seen[key] {
			continue
		}
		seen[key] = true
		profile := searchResult
		var detail struct {
			Data *mtActor `json:"data"`
		}
		path := "/v1/actors/" + url.PathEscape(searchResult.Provider) + "/" + url.PathEscape(searchResult.ID)
		if err := a.t.request(ctx, http.MethodGet, path, url.Values{"lazy": {"true"}}, nil, &detail); err != nil {
			if ctx.Err() != nil {
				return identities, metadata.NewError(metadata.Cancelled, "actor lookup cancelled", false)
			}
			return identities, err
		}
		if detail.Data == nil {
			return identities, metadata.NewError(metadata.Protocol, "actor profile data is missing", false)
		}
		if detail.Data.ID != searchResult.ID || !strings.EqualFold(detail.Data.Provider, searchResult.Provider) || strings.TrimSpace(detail.Data.Name) == "" {
			return identities, metadata.NewError(metadata.IdentityConflict, "actor profile differs from its search identity", false)
		}
		profile = *detail.Data
		if !actorNameMatches(name, profile.Name, profile.Aliases) {
			continue
		}
		identities = append(identities, metadata.ActorIdentity{
			Name: strings.TrimSpace(profile.Name), Aliases: cleanActorAliases(profile.Aliases),
			Provider: strings.TrimSpace(profile.Provider), ID: strings.TrimSpace(profile.ID), Homepage: strings.TrimSpace(profile.Homepage),
		})
		if len(identities) >= 10 {
			break
		}
	}
	return identities, nil
}

func actorNameMatches(query, name string, aliases []string) bool {
	key := normalizedActorName(query)
	if key == "" {
		return false
	}
	if key == normalizedActorName(name) {
		return true
	}
	for _, alias := range aliases {
		if key == normalizedActorName(alias) {
			return true
		}
	}
	return false
}

func normalizedActorName(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(value)), " "))
}

func cleanActorAliases(values []string) []string {
	result := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		key := normalizedActorName(value)
		if value == "" || len([]rune(value)) > 160 || key == "" || seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, value)
	}
	return result
}

// imageAPIURL mirrors the Jellyfin MetaTube plugin's image provider. The
// plugin asks MetaTube to resolve and process primary, thumb, and backdrop
// images instead of handing Jellyfin the provider's often-small source URL.
// AVDA stores the resulting bytes, so request the best available JPEG quality.
func (a *MetaTube) imageAPIURL(kind, provider, id string) string {
	if a.t.endpoint == nil || (kind != "primary" && kind != "thumb" && kind != "backdrop") || provider == "" || id == "" {
		return ""
	}
	// The file publisher intentionally fetches remote images only from public
	// HTTPS/HTTP origins. If MetaTube is configured on a private or custom-port
	// address, retain the direct provider image URLs instead of producing a URL
	// that the safe image reader must reject.
	u := *a.t.endpoint
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	port := u.Port()
	if (u.Scheme == "http" && port != "" && port != "80") || (u.Scheme == "https" && port != "" && port != "443") {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return ""
	}
	if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil && (!ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()) {
		return ""
	}
	escapedPath := strings.TrimRight(u.EscapedPath(), "/") + "/v1/images/" +
		url.PathEscape(kind) + "/" + url.PathEscape(provider) + "/" + url.PathEscape(id)
	path, err := url.PathUnescape(escapedPath)
	if err != nil {
		return ""
	}
	u.Path, u.RawPath = path, escapedPath
	query := url.Values{}
	query.Set("ratio", "-1")
	query.Set("pos", "-1")
	query.Set("auto", "false")
	query.Set("quality", "100")
	u.RawQuery = query.Encode()
	return u.String()
}

func bestImage(large, normal string) string {
	if strings.TrimSpace(large) != "" {
		return strings.TrimSpace(large)
	}
	return strings.TrimSpace(normal)
}

func (a *MetaTube) Lookup(ctx context.Context, q metadata.MetadataQuery) ([]metadata.Candidate, error) {
	if err := metadata.ValidateQuery(q); err != nil {
		return nil, err
	}
	if q.Timeout <= 0 {
		q.Timeout = a.t.timeout
	}
	ctx, cancel := queryContext(ctx, q)
	defer cancel()
	providers := upstreams(q, a.t)
	if len(providers) > 1 || len(providers) == 1 && strings.TrimSpace(providers[0]) == "" {
		return nil, metadata.NewError(metadata.InvalidQuery, "select one MetaTube provider or search all providers", false)
	}
	var envelope struct {
		Data *[]mtMovie `json:"data"`
	}
	params := url.Values{"q": {metadata.NormalizeNumber(q.Number)}, "fallback": {"false"}}
	if len(providers) == 1 {
		params.Set("provider", strings.TrimSpace(providers[0]))
	}
	if err := a.t.request(ctx, http.MethodGet, "/v1/movies/search", params, nil, &envelope); err != nil {
		return nil, err
	}
	if envelope.Data == nil {
		return nil, metadata.NewError(metadata.Protocol, "movie search data is missing", false)
	}
	if len(*envelope.Data) == 0 {
		return nil, metadata.NewError(metadata.NotFound, "no matching movie found", false)
	}
	candidates := make([]metadata.Candidate, 0, len(*envelope.Data))
	exactIndices := make([]int, 0, len(*envelope.Data))
	var firstIdentityErr error
	for _, m := range *envelope.Data {
		if m.ID == "" || m.Provider == "" || m.Title == "" {
			return candidates, metadata.NewError(metadata.Protocol, "incomplete movie search record", false)
		}
		if q.SourceID != "" && q.SourceID != m.ID {
			return candidates, metadata.NewError(metadata.IdentityConflict, "upstream content identity changed from the expected identity", false)
		}
		c := metadata.Candidate{RequestedIdentity: metadata.NormalizeNumber(q.Number), ReportedIdentity: metadata.NormalizeNumber(m.Number), Source: metadata.Source{Adapter: "metatube", Upstream: m.Provider, UpstreamID: m.ID, URL: m.Homepage}, Metadata: metadata.Metadata{Number: metadata.NormalizeNumber(m.Number), Title: m.Title, ReleaseDate: m.ReleaseDate, Actors: m.Actors, Maker: m.Maker, Label: m.Label, Genres: m.Genres, CoverURL: bestImage(m.BigCoverURL, m.CoverURL), PosterURL: bestImage(m.BigThumbURL, m.CoverURL)}}
		if len(providers) == 1 && !strings.EqualFold(m.Provider, providers[0]) {
			return candidates, metadata.NewError(metadata.Protocol, "movie provider differs from selected provider", false)
		}
		if m.Score > 0 {
			c.Metadata.Rating = &metadata.Rating{Score: m.Score, Source: m.Provider}
		}
		if err := metadata.ValidateCandidate(q, c); err != nil {
			if firstIdentityErr == nil {
				firstIdentityErr = err
			}
		} else {
			exactIndices = append(exactIndices, len(candidates))
		}
		candidates = append(candidates, c)
	}
	if len(exactIndices) == 0 && firstIdentityErr != nil {
		return candidates, firstIdentityErr
	}
	if len(exactIndices) == 1 {
		c := &candidates[exactIndices[0]]
		var detail struct {
			Data *mtMovie `json:"data"`
		}
		path := "/v1/movies/" + url.PathEscape(c.Source.Upstream) + "/" + url.PathEscape(c.Source.UpstreamID)
		if err := a.t.request(ctx, http.MethodGet, path, nil, nil, &detail); err != nil {
			var classified *metadata.Error
			if errors.As(err, &classified) && (classified.Kind == metadata.IdentityConflict || classified.Kind == metadata.Authentication || classified.Kind == metadata.Cancelled) {
				return candidates, err
			}
			c.Warnings = append(c.Warnings, "MetaTube detail lookup failed; search fields retained")
		} else if detail.Data == nil || detail.Data.Title == "" {
			c.Warnings = append(c.Warnings, "MetaTube detail response incomplete; search fields retained")
		} else {
			m := detail.Data
			if metadata.NormalizeNumber(m.Number) != metadata.NormalizeNumber(q.Number) || m.ID != c.Source.UpstreamID || !strings.EqualFold(m.Provider, c.Source.Upstream) {
				return candidates, metadata.NewError(metadata.IdentityConflict, "detail identity differs from search identity", false)
			}
			if strings.TrimSpace(m.Description) != "" {
				c.Metadata.Description = m.Description
			}
			if m.Runtime > 0 {
				c.Metadata.Runtime = m.Runtime
			}
			if strings.TrimSpace(m.Director) != "" {
				c.Metadata.Director = m.Director
			}
			if strings.TrimSpace(m.Maker) != "" {
				c.Metadata.Maker = m.Maker
			}
			if strings.TrimSpace(m.Label) != "" {
				c.Metadata.Label = m.Label
			}
			if strings.TrimSpace(m.Series) != "" {
				c.Metadata.Series = m.Series
			}
			if len(m.Actors) > 0 {
				c.Metadata.Actors = m.Actors
			}
			if len(m.Genres) > 0 {
				c.Metadata.Genres = m.Genres
			}
			if len(m.Screenshots) > 0 {
				c.Metadata.Screenshots = m.Screenshots
			}
			// Prefer MetaTube's image endpoints, like the Jellyfin plugin does.
			// They select/crop the primary and backdrop images on the MetaTube
			// service and avoid persisting a low-resolution thumb_url/cover_url.
			if primary := a.imageAPIURL("primary", m.Provider, m.ID); primary != "" {
				c.Metadata.PosterURL = primary
			} else {
				c.Metadata.PosterURL = bestImage(m.BigThumbURL, m.CoverURL)
			}
			if backdrop := a.imageAPIURL("backdrop", m.Provider, m.ID); backdrop != "" {
				c.Metadata.CoverURL = backdrop
			} else {
				c.Metadata.CoverURL = bestImage(m.BigCoverURL, m.CoverURL)
			}
			if strings.TrimSpace(m.SampleURL) != "" {
				c.Metadata.MediaLinks = append(c.Metadata.MediaLinks, metadata.MediaLink{Kind: "preview_video", Label: "官方预览片段", URL: strings.TrimSpace(m.SampleURL)})
			}
		}
	}
	return candidates, nil
}
