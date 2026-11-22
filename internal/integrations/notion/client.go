package notion

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	apiBaseURL       = "https://api.notion.com/v1"
	maxPageSize      = 100
	defaultLimit     = 20
	maxRecentLimit   = 500
	maxResponseBytes = 8 << 20
	maxCursorBytes   = 4096
)

var requestedProperties = []string{"番号", "标题", "演员", "标签", "日期", "下载过"}

// APIError reports only the HTTP status. Notion's response body is intentionally
// excluded because it can contain user data or provider-supplied diagnostics.
type APIError struct{ StatusCode int }

func (e *APIError) Error() string {
	return fmt.Sprintf("notion request returned HTTP %d", e.StatusCode)
}

// Client can read records and synchronize AVDA-owned record properties in the
// configured data source.
type Client struct {
	config         Config
	httpClient     *http.Client
	baseURL        string
	syncMu         sync.Mutex
	dataSourceMu   sync.RWMutex
	dataSourceID   string
	unknownCreates map[string]struct{}
}

// New creates a Notion client. An empty config is accepted so callers can
// expose a not_configured integration state without special construction.
func New(config Config) (*Client, error) {
	if config.APIVersion == "" {
		config.APIVersion = defaultAPIVersion
	}
	if config.token == "" && config.DataSourceID == "" {
		return &Client{config: config, baseURL: apiBaseURL, httpClient: newHTTPClient()}, nil
	}
	if config.token == "" {
		return nil, errors.New("Notion access token is required")
	}
	if config.DataSourceID != "" {
		id, err := normalizeUUID(config.DataSourceID)
		if err != nil {
			return nil, errors.New("AVDA_NOTION_DATA_SOURCE_ID must be a Notion data-source UUID")
		}
		config.DataSourceID = id
	}
	if _, err := time.Parse("2006-01-02", config.APIVersion); err != nil {
		return nil, errors.New("AVDA_NOTION_API_VERSION must be a YYYY-MM-DD date")
	}
	return &Client{config: config, baseURL: apiBaseURL, httpClient: newHTTPClient(), dataSourceID: config.DataSourceID}, nil
}

func newHTTPClient() *http.Client {
	return &http.Client{
		Timeout: defaultTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// Configured reports whether a server-side token and data-source ID are set.
func (c *Client) Configured() bool { return c != nil && c.CanAuthenticate() && c.DataSourceID() != "" }

// CanAuthenticate indicates that a server-owned token is available for schema
// inspection or explicit database setup, even before a data source is chosen.
func (c *Client) CanAuthenticate() bool { return c != nil && c.config.token != "" }

func (c *Client) DataSourceID() string {
	if c == nil {
		return ""
	}
	c.dataSourceMu.RLock()
	defer c.dataSourceMu.RUnlock()
	return c.dataSourceID
}

func (c *Client) SetDataSourceID(value string) error {
	if c == nil || !c.CanAuthenticate() {
		return ErrNotConfigured
	}
	if strings.TrimSpace(value) == "" {
		c.dataSourceMu.Lock()
		c.dataSourceID = ""
		c.dataSourceMu.Unlock()
		return nil
	}
	id, err := normalizeUUID(value)
	if err != nil {
		return ErrInvalidRequest
	}
	c.dataSourceMu.Lock()
	c.dataSourceID = id
	c.dataSourceMu.Unlock()
	return nil
}

// Recent returns a bounded list of records sorted by Notion last-edited time,
// newest first. A zero limit uses the default of 20; the maximum is 500.
func (c *Client) Recent(ctx context.Context, limit int) ([]Record, error) {
	if c == nil || !c.Configured() {
		return nil, ErrNotConfigured
	}
	if ctx == nil {
		return nil, ErrInvalidRequest
	}
	if limit == 0 {
		limit = defaultLimit
	}
	if limit < 1 || limit > maxRecentLimit {
		return nil, ErrInvalidRequest
	}

	records := make([]Record, 0, limit)
	seenIDs := make(map[string]struct{}, limit)
	seenCursors := make(map[string]struct{})
	cursor := ""
	for len(records) < limit {
		pageSize := limit - len(records)
		if pageSize > maxPageSize {
			pageSize = maxPageSize
		}
		page, err := c.query(ctx, cursor, pageSize)
		if err != nil {
			return nil, err
		}
		for _, raw := range page.Results {
			if raw.Object != "page" {
				continue
			}
			record := mapRecord(raw)
			if record.ID == "" {
				return nil, ErrInvalidResponse
			}
			if _, exists := seenIDs[record.ID]; exists {
				continue
			}
			seenIDs[record.ID] = struct{}{}
			records = append(records, record)
			if len(records) == limit {
				break
			}
		}
		if !page.HasMore || len(records) >= limit {
			break
		}
		if page.NextCursor == "" || len(page.NextCursor) > maxCursorBytes {
			return nil, ErrInvalidResponse
		}
		if _, repeated := seenCursors[page.NextCursor]; repeated {
			return nil, ErrInvalidResponse
		}
		seenCursors[page.NextCursor] = struct{}{}
		cursor = page.NextCursor
	}
	return records, nil
}

func (c *Client) query(ctx context.Context, cursor string, pageSize int) (apiResponse, error) {
	endpoint, err := url.Parse(strings.TrimRight(c.baseURL, "/") + "/data_sources/" + c.DataSourceID() + "/query")
	if err != nil {
		return apiResponse{}, ErrInvalidRequest
	}
	query := endpoint.Query()
	for _, property := range requestedProperties {
		query.Add("filter_properties", property)
	}
	endpoint.RawQuery = query.Encode()

	body := queryRequest{
		PageSize:   pageSize,
		Sorts:      []querySort{{Timestamp: "last_edited_time", Direction: "descending"}},
		ResultType: "page",
	}
	if cursor != "" {
		body.StartCursor = cursor
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return apiResponse{}, ErrInvalidRequest
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(encoded))
	if err != nil {
		return apiResponse{}, ErrInvalidRequest
	}
	req.Header.Set("Authorization", "Bearer "+c.config.token)
	req.Header.Set("Notion-Version", c.config.APIVersion)
	req.Header.Set("Content-Type", "application/json")

	response, err := c.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return apiResponse{}, ctx.Err()
		}
		return apiResponse{}, errors.New("notion request failed")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return apiResponse{}, &APIError{StatusCode: response.StatusCode}
	}
	limited := io.LimitReader(response.Body, maxResponseBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return apiResponse{}, errors.New("notion response could not be read")
	}
	if len(data) > maxResponseBytes {
		return apiResponse{}, ErrResponseTooLarge
	}
	var result apiResponse
	if err := json.Unmarshal(data, &result); err != nil {
		return apiResponse{}, ErrInvalidResponse
	}
	if result.Object != "list" || result.Results == nil {
		return apiResponse{}, ErrInvalidResponse
	}
	return result, nil
}
