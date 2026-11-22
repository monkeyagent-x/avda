package notion

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

var (
	ErrDuplicateNumber      = errors.New("multiple Notion records have this number")
	ErrRecordNotFound       = errors.New("Notion record was not found")
	ErrArchivedRecord       = errors.New("an archived Notion record already has this number")
	ErrUnsupportedSchema    = errors.New("Notion data source schema is not supported for AVDA sync")
	ErrNoWritableProperties = errors.New("no AVDA-owned Notion properties were provided")
	ErrRequestFailed        = errors.New("notion request failed")
	ErrResponseReadFailed   = errors.New("notion response could not be read")
	ErrCreateOutcomeUnknown = errors.New("Notion page creation outcome is unknown; reconcile before retrying")
)

// Field distinguishes an omitted value (Set=false) from an explicit empty
// value that should clear an AVDA-owned property (Set=true).
type Field[T any] struct {
	Set   bool
	Value T
}

// WritableRecord contains only the fields AVDA is permitted to write. Number
// is the exact lookup key and is written on create; it is never changed on an
// existing page. Every other property is changed only when its Field.Set is
// true. This leaves all other Notion properties under manual ownership.
type WritableRecord struct {
	Number         string
	Title          Field[string]
	Actors         Field[[]string]
	Tags           Field[[]string]
	Date           Field[DateRange]
	DownloadStatus Field[string]
	URL            Field[string]
}

// SyncResult identifies the page selected or created by UpsertByNumber.
type SyncResult struct {
	PageID  string
	Created bool
}

type dataSourceSchema struct {
	Object     string                     `json:"object"`
	ID         string                     `json:"id"`
	Properties map[string]dataSourceField `json:"properties"`
}

type dataSourceField struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

type createPageRequest struct {
	Parent     map[string]string `json:"parent"`
	Properties map[string]any    `json:"properties"`
}

type updatePageRequest struct {
	Properties map[string]any `json:"properties"`
}

// FindByNumber returns the unique active record whose AVDA number property
// exactly equals number. Archived records are also checked to prevent an
// accidental duplicate from being created after a page was archived.
func (c *Client) FindByNumber(ctx context.Context, number string) (Record, bool, error) {
	if c == nil || !c.Configured() {
		return Record{}, false, ErrNotConfigured
	}
	number = strings.TrimSpace(number)
	if ctx == nil || number == "" || len(number) > 2000 {
		return Record{}, false, ErrInvalidRequest
	}
	schema, err := c.retrieveSchema(ctx)
	if err != nil {
		return Record{}, false, err
	}
	page, archived, err := c.findPageByNumber(ctx, schema, number)
	if err != nil {
		return Record{}, false, err
	}
	if page == nil {
		return Record{}, false, nil
	}
	if archived {
		return Record{}, false, ErrArchivedRecord
	}
	return mapRecord(*page), true, nil
}

// UpsertByNumber updates the unique page matching record.Number, or creates a
// new page when no active or archived page has that number. Calls are
// serialized within this client to close the in-process check-then-create race.
// Notion does not provide a unique constraint, so external concurrent writers
// can still race.
func (c *Client) UpsertByNumber(ctx context.Context, record WritableRecord) (SyncResult, error) {
	if c == nil || !c.Configured() {
		return SyncResult{}, ErrNotConfigured
	}
	record.Number = strings.TrimSpace(record.Number)
	if ctx == nil || record.Number == "" || len(record.Number) > 2000 {
		return SyncResult{}, ErrInvalidRequest
	}
	c.syncMu.Lock()
	defer c.syncMu.Unlock()

	schema, err := c.retrieveSchema(ctx)
	if err != nil {
		return SyncResult{}, err
	}
	page, archived, err := c.findPageByNumber(ctx, schema, record.Number)
	if err != nil {
		return SyncResult{}, err
	}
	if archived {
		return SyncResult{}, ErrArchivedRecord
	}
	if page != nil {
		delete(c.unknownCreates, record.Number)
		properties, err := writableProperties(schema, record, false)
		if err != nil {
			return SyncResult{}, err
		}
		if len(properties) == 0 {
			return SyncResult{PageID: page.ID}, nil
		}
		if err := c.updatePage(ctx, page.ID, properties); err != nil {
			return SyncResult{}, err
		}
		return SyncResult{PageID: page.ID}, nil
	}
	if _, unresolved := c.unknownCreates[record.Number]; unresolved {
		return SyncResult{}, ErrCreateOutcomeUnknown
	}

	properties, err := writableProperties(schema, record, true)
	if err != nil {
		return SyncResult{}, err
	}
	pageID, err := c.createPage(ctx, properties)
	if err != nil {
		if errors.Is(err, ErrCreateOutcomeUnknown) {
			if c.unknownCreates == nil {
				c.unknownCreates = make(map[string]struct{})
			}
			c.unknownCreates[record.Number] = struct{}{}
		}
		return SyncResult{}, err
	}
	return SyncResult{PageID: pageID, Created: true}, nil
}

// ConfirmCreateOutcomeAbsent clears the process-local guard left by an
// ambiguous create only after the caller has obtained an explicit human
// confirmation that the exact number currently has no Notion record. It does
// not contact Notion; the next UpsertByNumber still performs an exact-number
// lookup before it can create. It is idempotent so a confirmed retry also
// works after a service restart, when the in-memory guard no longer exists.
func (c *Client) ConfirmCreateOutcomeAbsent(number string, confirmedAbsent bool) error {
	if c == nil || !c.Configured() {
		return ErrNotConfigured
	}
	number = strings.TrimSpace(number)
	if number == "" || len(number) > 2000 || !confirmedAbsent {
		return ErrInvalidRequest
	}
	c.syncMu.Lock()
	delete(c.unknownCreates, number)
	c.syncMu.Unlock()
	return nil
}

// UpdateByNumber updates only explicitly set AVDA-owned fields on the unique
// active page identified by number. It never creates a page.
func (c *Client) UpdateByNumber(ctx context.Context, record WritableRecord) (SyncResult, error) {
	if c == nil || !c.Configured() {
		return SyncResult{}, ErrNotConfigured
	}
	record.Number = strings.TrimSpace(record.Number)
	if ctx == nil || record.Number == "" || len(record.Number) > 2000 {
		return SyncResult{}, ErrInvalidRequest
	}
	c.syncMu.Lock()
	defer c.syncMu.Unlock()

	schema, err := c.retrieveSchema(ctx)
	if err != nil {
		return SyncResult{}, err
	}
	page, archived, err := c.findPageByNumber(ctx, schema, record.Number)
	if err != nil {
		return SyncResult{}, err
	}
	if archived {
		return SyncResult{}, ErrArchivedRecord
	}
	if page == nil {
		return SyncResult{}, ErrRecordNotFound
	}
	delete(c.unknownCreates, record.Number)
	properties, err := writableProperties(schema, record, false)
	if err != nil {
		return SyncResult{}, err
	}
	if len(properties) == 0 {
		return SyncResult{}, ErrNoWritableProperties
	}
	if err := c.updatePage(ctx, page.ID, properties); err != nil {
		return SyncResult{}, err
	}
	return SyncResult{PageID: page.ID}, nil
}

func (c *Client) retrieveSchema(ctx context.Context) (dataSourceSchema, error) {
	schema, err := c.retrieveDataSourceSchema(ctx)
	if err != nil {
		return dataSourceSchema{}, err
	}
	if _, ok := schema.Properties["番号"]; !ok {
		return dataSourceSchema{}, ErrUnsupportedSchema
	}
	if titleProperty(schema) == "" {
		return dataSourceSchema{}, ErrUnsupportedSchema
	}
	return schema, nil
}

func (c *Client) retrieveDataSourceSchema(ctx context.Context) (dataSourceSchema, error) {
	dataSourceID := c.DataSourceID()
	data, _, err := c.request(ctx, http.MethodGet, "/data_sources/"+dataSourceID, nil)
	if err != nil {
		return dataSourceSchema{}, err
	}
	var schema dataSourceSchema
	if err := json.Unmarshal(data, &schema); err != nil || schema.Object != "data_source" || schema.Properties == nil {
		return dataSourceSchema{}, ErrInvalidResponse
	}
	if strings.ToLower(strings.ReplaceAll(schema.ID, "-", "")) != strings.ToLower(strings.ReplaceAll(dataSourceID, "-", "")) {
		return dataSourceSchema{}, ErrInvalidResponse
	}
	return schema, nil
}

func (c *Client) findPageByNumber(ctx context.Context, schema dataSourceSchema, number string) (*apiPage, bool, error) {
	field := schema.Properties["番号"]
	filter, err := numberFilter(field.Type, number)
	if err != nil {
		return nil, false, err
	}
	var found *apiPage
	for _, archived := range []bool{false, true} {
		page, err := c.queryNumber(ctx, schema, filter, archived)
		if err != nil {
			return nil, false, err
		}
		// A filtered query that still has more results is ambiguous; do not
		// create or update when uniqueness cannot be established.
		if page.HasMore || len(page.Results) > 1 {
			return nil, false, ErrDuplicateNumber
		}
		for i := range page.Results {
			candidate := page.Results[i]
			if candidate.Object != "page" || candidate.ID == "" {
				return nil, false, ErrInvalidResponse
			}
			actual := mapRecord(candidate).Number
			matches, err := numberEquals(field.Type, number, actual)
			if err != nil {
				return nil, false, err
			}
			if !matches {
				// Defend against incomplete or unexpectedly broad filter behavior.
				continue
			}
			if found != nil {
				return nil, false, ErrDuplicateNumber
			}
			found = &candidate
			if archived {
				return found, true, nil
			}
		}
	}
	return found, false, nil
}

func (c *Client) queryNumber(ctx context.Context, schema dataSourceSchema, filter map[string]any, archived bool) (apiResponse, error) {
	body := struct {
		PageSize   int            `json:"page_size"`
		ResultType string         `json:"result_type"`
		Filter     map[string]any `json:"filter"`
		IsArchived bool           `json:"is_archived"`
	}{PageSize: 2, ResultType: "page", Filter: filter, IsArchived: archived}
	data, err := json.Marshal(body)
	if err != nil {
		return apiResponse{}, ErrInvalidRequest
	}
	endpoint, err := url.Parse(strings.TrimRight(c.baseURL, "/") + "/data_sources/" + c.DataSourceID() + "/query")
	if err != nil {
		return apiResponse{}, ErrInvalidRequest
	}
	query := endpoint.Query()
	for _, property := range []string{"番号", "标题", "演员", "标签", "日期", "下载过"} {
		if _, ok := schema.Properties[property]; ok {
			query.Add("filter_properties", property)
		}
	}
	endpoint.RawQuery = query.Encode()
	data, _, err = c.requestURL(ctx, http.MethodPost, endpoint.String(), data)
	if err != nil {
		return apiResponse{}, err
	}
	var response apiResponse
	if err := json.Unmarshal(data, &response); err != nil || response.Object != "list" || response.Results == nil {
		return apiResponse{}, ErrInvalidResponse
	}
	return response, nil
}

func numberFilter(propertyType, number string) (map[string]any, error) {
	switch propertyType {
	case "title", "rich_text":
		return map[string]any{"property": "番号", propertyType: map[string]any{"equals": number}}, nil
	case "number":
		parsed, err := strconv.ParseFloat(number, 64)
		if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) || strconv.FormatFloat(parsed, 'f', -1, 64) != number {
			return nil, ErrInvalidRequest
		}
		return map[string]any{"property": "番号", "number": map[string]any{"equals": parsed}}, nil
	default:
		return nil, ErrUnsupportedSchema
	}
}

func numberEquals(propertyType, requested, actual string) (bool, error) {
	if propertyType != "number" {
		return actual == requested, nil
	}
	want, err := strconv.ParseFloat(requested, 64)
	if err != nil {
		return false, ErrInvalidRequest
	}
	got, err := strconv.ParseFloat(actual, 64)
	if err != nil {
		return false, ErrInvalidResponse
	}
	return want == got, nil
}

func writableProperties(schema dataSourceSchema, record WritableRecord, includeNumber bool) (map[string]any, error) {
	properties := make(map[string]any, 7)
	if includeNumber {
		value, err := encodeValue(schema, "番号", record.Number)
		if err != nil {
			return nil, err
		}
		properties["番号"] = value
	}
	if record.Title.Set {
		if _, exists := schema.Properties["标题"]; exists {
			value, err := encodeValue(schema, "标题", record.Title.Value)
			if err != nil {
				return nil, err
			}
			properties["标题"] = value
		}
	}
	if record.Actors.Set {
		if _, exists := schema.Properties["演员"]; exists {
			value, err := encodeOptions(schema, "演员", record.Actors.Value)
			if err != nil {
				return nil, err
			}
			properties["演员"] = value
		}
	}
	if record.Tags.Set {
		if _, exists := schema.Properties["标签"]; exists {
			value, err := encodeOptions(schema, "标签", record.Tags.Value)
			if err != nil {
				return nil, err
			}
			properties["标签"] = value
		}
	}
	if record.Date.Set {
		if _, exists := schema.Properties["日期"]; exists {
			value, err := encodeDate(schema, record.Date.Value)
			if err != nil {
				return nil, err
			}
			properties["日期"] = value
		}
	}
	if record.DownloadStatus.Set {
		if _, exists := schema.Properties["下载过"]; exists {
			value, err := encodeDownloadStatus(schema, record.DownloadStatus.Value)
			if err != nil {
				return nil, err
			}
			properties["下载过"] = value
		}
	}
	if record.URL.Set {
		if _, exists := schema.Properties["url"]; exists {
			value, err := encodeURL(schema, record.URL.Value)
			if err != nil {
				return nil, err
			}
			properties["url"] = value
		}
	}
	if includeNumber {
		title := titleProperty(schema)
		if title != "番号" && title != "标题" {
			return nil, ErrUnsupportedSchema
		}
		if title == "标题" && (!record.Title.Set || strings.TrimSpace(record.Title.Value) == "") {
			return nil, ErrInvalidRequest
		}
	}
	return properties, nil
}

func titleProperty(schema dataSourceSchema) string {
	for name, property := range schema.Properties {
		if property.Type == "title" {
			return name
		}
	}
	return ""
}

func encodeValue(schema dataSourceSchema, name, value string) (map[string]any, error) {
	field, ok := schema.Properties[name]
	if !ok {
		return nil, ErrUnsupportedSchema
	}
	switch field.Type {
	case "title":
		if len([]rune(value)) > 2000 {
			return nil, ErrInvalidRequest
		}
		return map[string]any{"title": textArray(value)}, nil
	case "rich_text":
		if len([]rune(value)) > 2000 {
			return nil, ErrInvalidRequest
		}
		return map[string]any{"rich_text": textArray(value)}, nil
	case "number":
		parsed, err := strconv.ParseFloat(value, 64)
		if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) || strconv.FormatFloat(parsed, 'f', -1, 64) != value {
			return nil, ErrInvalidRequest
		}
		return map[string]any{"number": parsed}, nil
	default:
		return nil, ErrUnsupportedSchema
	}
}

func textArray(value string) []map[string]any {
	if value == "" {
		return []map[string]any{}
	}
	return []map[string]any{{"text": map[string]string{"content": value}}}
}

func encodeOptions(schema dataSourceSchema, name string, values []string) (map[string]any, error) {
	field, ok := schema.Properties[name]
	if !ok {
		return nil, ErrUnsupportedSchema
	}
	clean := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		if len([]rune(value)) > 100 || len(clean) >= 100 {
			return nil, ErrInvalidRequest
		}
		seen[value] = struct{}{}
		clean = append(clean, value)
	}
	switch field.Type {
	case "multi_select":
		options := make([]map[string]string, 0, len(clean))
		for _, value := range clean {
			options = append(options, map[string]string{"name": value})
		}
		return map[string]any{"multi_select": options}, nil
	case "select":
		if len(clean) > 1 {
			return nil, ErrUnsupportedSchema
		}
		if len(clean) == 0 {
			return map[string]any{"select": nil}, nil
		}
		return map[string]any{"select": map[string]string{"name": clean[0]}}, nil
	default:
		return nil, ErrUnsupportedSchema
	}
}

func encodeDate(schema dataSourceSchema, value DateRange) (map[string]any, error) {
	field, ok := schema.Properties["日期"]
	if !ok || field.Type != "date" {
		return nil, ErrUnsupportedSchema
	}
	value.Start = strings.TrimSpace(value.Start)
	value.End = strings.TrimSpace(value.End)
	if value.Start == "" {
		if value.End != "" {
			return nil, ErrInvalidRequest
		}
		return map[string]any{"date": nil}, nil
	}
	if len(value.Start) > 100 || len(value.End) > 100 {
		return nil, ErrInvalidRequest
	}
	date := map[string]string{"start": value.Start}
	if value.End != "" {
		date["end"] = value.End
	}
	return map[string]any{"date": date}, nil
}

func encodeDownloadStatus(schema dataSourceSchema, value string) (map[string]any, error) {
	field, ok := schema.Properties["下载过"]
	if !ok {
		return nil, ErrUnsupportedSchema
	}
	value = strings.TrimSpace(value)
	switch field.Type {
	case "checkbox":
		switch strings.ToLower(value) {
		case "true", "1", "yes", "y", "downloaded", "已下载", "已下载过", "下载过", "是":
			return map[string]any{"checkbox": true}, nil
		case "false", "0", "no", "n", "not downloaded", "未下载", "未下载过", "否":
			return map[string]any{"checkbox": false}, nil
		default:
			return nil, ErrInvalidRequest
		}
	case "select":
		if value == "" {
			return map[string]any{"select": nil}, nil
		}
		return map[string]any{"select": map[string]string{"name": value}}, nil
	case "status":
		if value == "" {
			return map[string]any{"status": nil}, nil
		}
		return map[string]any{"status": map[string]string{"name": value}}, nil
	case "rich_text":
		return map[string]any{"rich_text": textArray(value)}, nil
	default:
		return nil, ErrUnsupportedSchema
	}
}

func encodeURL(schema dataSourceSchema, value string) (map[string]any, error) {
	field, ok := schema.Properties["url"]
	if !ok || field.Type != "url" {
		return nil, ErrUnsupportedSchema
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return map[string]any{"url": nil}, nil
	}
	parsed, err := url.ParseRequestURI(value)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, ErrInvalidRequest
	}
	return map[string]any{"url": value}, nil
}

func (c *Client) createPage(ctx context.Context, properties map[string]any) (string, error) {
	body := createPageRequest{
		Parent:     map[string]string{"data_source_id": c.DataSourceID()},
		Properties: properties,
	}
	data, _, err := c.request(ctx, http.MethodPost, "/pages", body)
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			if apiErr.StatusCode == http.StatusRequestTimeout || apiErr.StatusCode >= 500 {
				return "", fmt.Errorf("%w: %v", ErrCreateOutcomeUnknown, err)
			}
			return "", err
		}
		if errors.Is(err, ErrInvalidRequest) {
			return "", err
		}
		return "", fmt.Errorf("%w: %v", ErrCreateOutcomeUnknown, err)
	}
	var page apiPage
	if err := json.Unmarshal(data, &page); err != nil || page.Object != "page" || page.ID == "" {
		return "", fmt.Errorf("%w: %w", ErrCreateOutcomeUnknown, ErrInvalidResponse)
	}
	return page.ID, nil
}

func (c *Client) updatePage(ctx context.Context, pageID string, properties map[string]any) error {
	pageID, err := normalizeUUID(pageID)
	if err != nil {
		return ErrInvalidResponse
	}
	body := updatePageRequest{Properties: properties}
	_, _, err = c.request(ctx, http.MethodPatch, "/pages/"+pageID, body)
	return err
}

func (c *Client) request(ctx context.Context, method, path string, body any) ([]byte, int, error) {
	if ctx == nil {
		return nil, 0, ErrInvalidRequest
	}
	encoded, err := json.Marshal(body)
	if body == nil {
		encoded = nil
	} else if err != nil {
		return nil, 0, ErrInvalidRequest
	}
	return c.requestURL(ctx, method, strings.TrimRight(c.baseURL, "/")+path, encoded)
}

func (c *Client) requestURL(ctx context.Context, method, endpoint string, encoded []byte) ([]byte, int, error) {
	var body io.Reader
	if encoded != nil {
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, 0, ErrInvalidRequest
	}
	req.Header.Set("Authorization", "Bearer "+c.config.token)
	req.Header.Set("Notion-Version", c.config.APIVersion)
	if encoded != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := c.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		return nil, 0, ErrRequestFailed
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, response.StatusCode, &APIError{StatusCode: response.StatusCode}
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return nil, response.StatusCode, ErrResponseReadFailed
	}
	if len(data) > maxResponseBytes {
		return nil, response.StatusCode, ErrResponseTooLarge
	}
	return data, response.StatusCode, nil
}
