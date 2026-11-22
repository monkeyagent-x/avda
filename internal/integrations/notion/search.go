package notion

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type SearchResult struct {
	Records    []Record `json:"records"`
	HasMore    bool     `json:"has_more"`
	NextCursor string   `json:"next_cursor,omitempty"`
}

// Search performs a read-only keyword search over the configured number and
// title properties. Pagination uses Notion's opaque cursor.
func (c *Client) Search(ctx context.Context, query, cursor string, limit int) (SearchResult, error) {
	if !c.Configured() {
		return SearchResult{}, ErrNotConfigured
	}
	query = strings.TrimSpace(query)
	if ctx == nil || query == "" || len([]rune(query)) > 200 || len(cursor) > maxCursorBytes || limit < 1 || limit > maxPageSize {
		return SearchResult{}, ErrInvalidRequest
	}
	schema, err := c.retrieveSchema(ctx)
	if err != nil {
		return SearchResult{}, err
	}
	filters := make([]map[string]any, 0, 2)
	numberField, hasNumber := schema.Properties["番号"]
	if hasNumber {
		switch numberField.Type {
		case "title", "rich_text":
			filters = append(filters, map[string]any{"property": "番号", numberField.Type: map[string]any{"contains": query}})
		case "number":
			if number, parseErr := strconv.ParseFloat(query, 64); parseErr == nil && !math.IsNaN(number) && !math.IsInf(number, 0) {
				filters = append(filters, map[string]any{"property": "番号", "number": map[string]any{"equals": number}})
			}
		}
	}
	if titleName := titleProperty(schema); titleName != "" {
		filters = append(filters, map[string]any{"property": titleName, "title": map[string]any{"contains": query}})
	}
	if len(filters) == 0 {
		return SearchResult{}, ErrUnsupportedSchema
	}
	var filter map[string]any
	if len(filters) == 1 {
		filter = filters[0]
	} else {
		filter = map[string]any{"or": filters}
	}
	body := map[string]any{
		"page_size":   limit,
		"filter":      filter,
		"sorts":       []map[string]string{{"timestamp": "last_edited_time", "direction": "descending"}},
		"result_type": "page",
	}
	if cursor != "" {
		body["start_cursor"] = cursor
	}
	endpoint, err := url.Parse(strings.TrimRight(c.baseURL, "/") + "/data_sources/" + c.DataSourceID() + "/query")
	if err != nil {
		return SearchResult{}, ErrInvalidRequest
	}
	queryValues := endpoint.Query()
	for name := range schema.Properties {
		queryValues.Add("filter_properties", name)
	}
	endpoint.RawQuery = queryValues.Encode()
	encoded, err := json.Marshal(body)
	if err != nil {
		return SearchResult{}, ErrInvalidRequest
	}
	data, _, err := c.requestURL(ctx, http.MethodPost, endpoint.String(), encoded)
	if err != nil {
		return SearchResult{}, err
	}
	var response apiResponse
	if err = json.Unmarshal(data, &response); err != nil || response.Object != "list" || response.Results == nil {
		return SearchResult{}, ErrInvalidResponse
	}
	result := SearchResult{Records: make([]Record, 0, len(response.Results)), HasMore: response.HasMore}
	for _, page := range response.Results {
		if page.Object != "page" || page.ID == "" {
			return SearchResult{}, ErrInvalidResponse
		}
		result.Records = append(result.Records, mapRecord(page))
	}
	if response.HasMore {
		if response.NextCursor == "" || len(response.NextCursor) > maxCursorBytes {
			return SearchResult{}, ErrInvalidResponse
		}
		result.NextCursor = response.NextCursor
	}
	return result, nil
}
