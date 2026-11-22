// Package magnets searches public torrent indexes and returns magnet links.
// It does not download torrent files or talk to a local download client.
package magnets

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"avda/internal/metadata"
)

const (
	defaultBT4GURL    = "https://bt4gprx.com"
	defaultSukebeiURL = "https://sukebei.nyaa.si"
	bodyLimit         = 2 << 20
	maxPerSource      = 20
	maxResults        = 40
)

// Provider searches magnet indexes for one work number.
type Provider interface {
	Search(context.Context, string) (Result, error)
}

// Result is the merged, read-only search response.
type Result struct {
	Query   string         `json:"query,omitempty"`
	Number  string         `json:"number"`
	Items   []Hit          `json:"items"`
	Sources []SourceStatus `json:"sources"`
}

// Hit is one magnet, possibly seen on more than one index.
type Hit struct {
	ID        string      `json:"id"`
	Title     string      `json:"title"`
	Magnet    string      `json:"magnet"`
	InfoHash  string      `json:"info_hash"`
	Size      string      `json:"size,omitempty"`
	SizeBytes int64       `json:"size_bytes,omitempty"`
	Seeders   *int        `json:"seeders,omitempty"`
	Published string      `json:"published,omitempty"`
	PageURL   string      `json:"page_url,omitempty"`
	Origin    string      `json:"origin,omitempty"`
	Sources   []SourceRef `json:"sources"`
}

// SourceRef identifies an index that returned this magnet.
type SourceRef struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// SourceStatus reports one index without failing the whole search.
type SourceStatus struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Status string `json:"status"`
	Count  int    `json:"count"`
	Error  string `json:"error,omitempty"`
}

// Client queries BT4G and Sukebei over HTTPS.
type Client struct {
	http       *http.Client
	bt4gURL    string
	sukebeiURL string
}

// NewClient uses a short timeout and only follows redirects back to the configured index hosts.
func NewClient(client *http.Client) *Client {
	c := &Client{bt4gURL: defaultBT4GURL, sukebeiURL: defaultSukebeiURL}
	if client == nil {
		client = &http.Client{Timeout: 12 * time.Second}
	}
	c.http = client
	if client.CheckRedirect == nil {
		client.CheckRedirect = c.checkRedirect
	}
	return c
}

func (c *Client) Search(ctx context.Context, number string) (Result, error) {
	number = metadata.NormalizeNumber(number)
	if err := metadata.ValidateQuery(metadata.MetadataQuery{MediaType: "jav", Number: number}); err != nil {
		return Result{}, errors.New("请提供格式正确的作品番号")
	}
	return c.searchQuery(ctx, number, number)
}

// SearchQuery supports either a conventional work number or a free-text
// keyword. Search remains number-only for existing workbench entry points.
func (c *Client) SearchQuery(ctx context.Context, query string) (Result, error) {
	query = strings.TrimSpace(query)
	if !validMagnetQuery(query) {
		return Result{}, errors.New("请提供 1 到 200 个字符的搜索词")
	}
	number := metadata.NormalizeNumber(query)
	if metadata.ValidateQuery(metadata.MetadataQuery{MediaType: "jav", Number: number}) == nil {
		query = number
	} else {
		number = ""
	}
	return c.searchQuery(ctx, query, number)
}

func validMagnetQuery(query string) bool {
	if query == "" || utf8.RuneCountInString(query) > 200 {
		return false
	}
	for _, char := range query {
		if unicode.IsControl(char) {
			return false
		}
	}
	return true
}

func (c *Client) searchQuery(ctx context.Context, query, number string) (Result, error) {
	pattern := queryPattern(query)
	sources := []struct {
		id, label string
		search    func(context.Context, string, *stringMatcher) ([]Hit, error)
	}{
		{"bt4g", "BT4G", c.searchBT4G},
		{"sukebei", "Sukebei", c.searchSukebei},
	}
	found := make([]sourceOutcome, len(sources))
	var wg sync.WaitGroup
	for i, source := range sources {
		wg.Add(1)
		go func(i int, id, label string, search func(context.Context, string, *stringMatcher) ([]Hit, error)) {
			defer wg.Done()
			hits, err := search(ctx, number, pattern)
			found[i] = sourceOutcome{id: id, label: label, hits: hits, err: err}
		}(i, source.id, source.label, source.search)
	}
	wg.Wait()
	result := merge(query, found)
	result.Number = number
	return result, nil
}

type sourceOutcome struct {
	id, label string
	hits      []Hit
	err       error
}

func (c *Client) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 3 || !c.hostAllowed(req.URL) {
		return http.ErrUseLastResponse
	}
	return nil
}

func (c *Client) hostAllowed(target *url.URL) bool {
	if target == nil {
		return false
	}
	for _, raw := range []string{c.bt4gURL, c.sukebeiURL} {
		parsed, err := url.Parse(raw)
		if err != nil || !strings.EqualFold(parsed.Hostname(), target.Hostname()) {
			continue
		}
		if target.Scheme == "https" || (target.Scheme == "http" && parsed.Scheme == "http") {
			return true
		}
	}
	return false
}

func (c *Client) get(ctx context.Context, rawURL string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "AVDA/1.0")
	req.Header.Set("Accept", "application/rss+xml, application/xml, text/xml;q=0.9, */*;q=0.1")
	return c.do(req)
}

func (c *Client) do(req *http.Request) ([]byte, int, error) {
	if !c.hostAllowed(req.URL) {
		return nil, 0, errors.New("index host is not allowed")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, bodyLimit+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if len(body) > bodyLimit {
		return nil, resp.StatusCode, errors.New("index response is too large")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, errors.New("index returned an unexpected status")
	}
	return body, resp.StatusCode, nil
}

func sourceFailure(err error) string {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "查询超时"
	}
	return "暂时无法读取"
}
