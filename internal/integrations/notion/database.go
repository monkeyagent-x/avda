package notion

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
)

type SchemaProperty struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type SchemaInfo struct {
	DataSourceID string           `json:"data_source_id"`
	Properties   []SchemaProperty `json:"properties"`
	Compatible   bool             `json:"compatible"`
}

type CreatedDatabase struct {
	DatabaseID   string `json:"database_id"`
	DataSourceID string `json:"data_source_id"`
	Title        string `json:"title"`
	URL          string `json:"url"`
}

type databaseResponse struct {
	Object      string `json:"object"`
	ID          string `json:"id"`
	URL         string `json:"url"`
	DataSources []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"data_sources"`
}

// Schema reads the selected data source's property names and types. It returns
// only a safe projection and never includes Notion's raw response.
func (c *Client) Schema(ctx context.Context) (SchemaInfo, error) {
	if !c.Configured() {
		return SchemaInfo{}, ErrNotConfigured
	}
	schema, err := c.retrieveDataSourceSchema(ctx)
	if err != nil {
		return SchemaInfo{}, err
	}
	info := SchemaInfo{DataSourceID: c.DataSourceID(), Properties: make([]SchemaProperty, 0, len(schema.Properties))}
	for name, property := range schema.Properties {
		info.Properties = append(info.Properties, SchemaProperty{Name: name, Type: property.Type})
	}
	numberType := schema.Properties["番号"].Type
	info.Compatible = (numberType == "rich_text" || numberType == "number") && schema.Properties["标题"].Type == "title"
	sort.Slice(info.Properties, func(i, j int) bool { return info.Properties[i].Name < info.Properties[j].Name })
	return info, nil
}

// CreateDatabase creates the user's explicitly requested database under an
// accessible page, using the compatible AVDA property template.
func (c *Client) CreateDatabase(ctx context.Context, parentPageID, title string) (CreatedDatabase, error) {
	if !c.CanAuthenticate() {
		return CreatedDatabase{}, ErrNotConfigured
	}
	parentID, err := normalizeUUID(parentPageID)
	if err != nil || ctx == nil {
		return CreatedDatabase{}, ErrInvalidRequest
	}
	title = strings.TrimSpace(title)
	if title == "" || len([]rune(title)) > 100 {
		return CreatedDatabase{}, ErrInvalidRequest
	}
	properties := map[string]any{
		"标题":  map[string]any{"title": map[string]any{}},
		"番号":  map[string]any{"rich_text": map[string]any{}},
		"演员":  map[string]any{"multi_select": map[string]any{}},
		"标签":  map[string]any{"multi_select": map[string]any{}},
		"日期":  map[string]any{"date": map[string]any{}},
		"下载过": map[string]any{"status": map[string]any{}},
	}
	payload := map[string]any{
		"parent":              map[string]string{"type": "page_id", "page_id": parentID},
		"title":               []map[string]any{{"type": "text", "text": map[string]string{"content": title}}},
		"is_inline":           false,
		"initial_data_source": map[string]any{"properties": properties},
	}
	data, _, err := c.request(ctx, http.MethodPost, "/databases", payload)
	if err != nil {
		return CreatedDatabase{}, err
	}
	var database databaseResponse
	if err = json.Unmarshal(data, &database); err != nil || database.Object != "database" || database.ID == "" {
		return CreatedDatabase{}, ErrInvalidResponse
	}
	if len(database.DataSources) == 0 {
		detail, _, getErr := c.request(ctx, http.MethodGet, "/databases/"+database.ID, nil)
		if getErr != nil {
			return CreatedDatabase{}, getErr
		}
		if err = json.Unmarshal(detail, &database); err != nil || database.Object != "database" {
			return CreatedDatabase{}, ErrInvalidResponse
		}
	}
	if len(database.DataSources) != 1 {
		return CreatedDatabase{}, errors.New("created Notion database did not return one data source")
	}
	dataSourceID, err := normalizeUUID(database.DataSources[0].ID)
	if err != nil {
		return CreatedDatabase{}, ErrInvalidResponse
	}
	databaseID, err := normalizeUUID(database.ID)
	if err != nil {
		return CreatedDatabase{}, ErrInvalidResponse
	}
	return CreatedDatabase{
		DatabaseID:   databaseID,
		DataSourceID: dataSourceID,
		Title:        title,
		URL:          database.URL,
	}, nil
}
