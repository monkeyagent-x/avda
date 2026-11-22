package notion

import (
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Record is the small public projection used by AVDA's recent-records view.
// Unknown Notion properties and raw page payloads are intentionally omitted.
type Record struct {
	ID             string     `json:"id"`
	URL            string     `json:"url"`
	Title          string     `json:"title"`
	Number         string     `json:"number"`
	Actors         []string   `json:"actors,omitempty"`
	Tags           []string   `json:"tags,omitempty"`
	Date           *DateRange `json:"date,omitempty"`
	DownloadStatus string     `json:"download_status"`
	LastEditedTime string     `json:"last_edited_time"`
}

// DateRange retains both endpoints of Notion's date property when present.
type DateRange struct {
	Start string `json:"start"`
	End   string `json:"end,omitempty"`
}

type apiResponse struct {
	Object     string    `json:"object"`
	HasMore    bool      `json:"has_more"`
	NextCursor string    `json:"next_cursor"`
	Results    []apiPage `json:"results"`
}

type apiPage struct {
	Object         string                     `json:"object"`
	ID             string                     `json:"id"`
	URL            string                     `json:"url"`
	LastEditedTime string                     `json:"last_edited_time"`
	Properties     map[string]json.RawMessage `json:"properties"`
}

type queryRequest struct {
	PageSize    int         `json:"page_size"`
	StartCursor string      `json:"start_cursor,omitempty"`
	Sorts       []querySort `json:"sorts"`
	ResultType  string      `json:"result_type"`
}

type querySort struct {
	Timestamp string `json:"timestamp"`
	Direction string `json:"direction"`
}

type apiProperty struct {
	Type        string        `json:"type"`
	Title       []apiRichText `json:"title"`
	RichText    []apiRichText `json:"rich_text"`
	Text        []apiRichText `json:"text"`
	Number      *float64      `json:"number"`
	MultiSelect []apiOption   `json:"multi_select"`
	Date        *apiDate      `json:"date"`
	Status      *apiOption    `json:"status"`
	Select      *apiOption    `json:"select"`
	Formula     *apiFormula   `json:"formula"`
}

type apiRichText struct {
	PlainText string `json:"plain_text"`
	Text      struct {
		Content string `json:"content"`
	} `json:"text"`
}

type apiOption struct {
	Name string `json:"name"`
}

type apiDate struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

type apiFormula struct {
	String string   `json:"string"`
	Number *float64 `json:"number"`
}

func mapRecord(page apiPage) Record {
	number := propertyText(page.Properties, "番号")
	title := propertyText(page.Properties, "标题")
	if title == "" {
		for _, raw := range page.Properties {
			property := decodeProperty(raw)
			if property.Type == "title" {
				title = richTextValue(property.Title)
				break
			}
		}
	}
	if title == "" {
		title = number
	}

	return Record{
		ID:             page.ID,
		URL:            page.URL,
		Title:          concise(title, 180),
		Number:         number,
		Actors:         propertyOptions(page.Properties, "演员"),
		Tags:           propertyOptions(page.Properties, "标签"),
		Date:           propertyDate(page.Properties, "日期"),
		DownloadStatus: propertyStatus(page.Properties, "下载过"),
		LastEditedTime: page.LastEditedTime,
	}
}

func decodeProperty(raw json.RawMessage) apiProperty {
	var property apiProperty
	if len(raw) == 0 {
		return property
	}
	_ = json.Unmarshal(raw, &property)
	return property
}

func propertyText(properties map[string]json.RawMessage, name string) string {
	property := decodeProperty(properties[name])
	if value := richTextValue(property.Title); value != "" {
		return value
	}
	if value := richTextValue(property.RichText); value != "" {
		return value
	}
	if value := richTextValue(property.Text); value != "" {
		return value
	}
	if property.Formula != nil {
		if property.Formula.String != "" {
			return property.Formula.String
		}
		if property.Formula.Number != nil {
			return numberString(*property.Formula.Number)
		}
	}
	if property.Number != nil {
		return numberString(*property.Number)
	}
	return ""
}

func propertyOptions(properties map[string]json.RawMessage, name string) []string {
	property := decodeProperty(properties[name])
	options := property.MultiSelect
	if len(options) == 0 && property.Type == "select" && property.Select != nil {
		options = []apiOption{*property.Select}
	}
	values := make([]string, 0, len(options))
	for _, option := range options {
		if value := strings.TrimSpace(option.Name); value != "" {
			values = append(values, value)
		}
	}
	if len(values) == 0 {
		return nil
	}
	return values
}

func propertyDate(properties map[string]json.RawMessage, name string) *DateRange {
	property := decodeProperty(properties[name])
	if property.Date == nil || (property.Date.Start == "" && property.Date.End == "") {
		return nil
	}
	return &DateRange{Start: property.Date.Start, End: property.Date.End}
}

func propertyStatus(properties map[string]json.RawMessage, name string) string {
	property := decodeProperty(properties[name])
	if property.Status != nil {
		return property.Status.Name
	}
	if property.Select != nil {
		return property.Select.Name
	}
	return ""
}

func richTextValue(items []apiRichText) string {
	var builder strings.Builder
	for _, item := range items {
		if item.PlainText != "" {
			builder.WriteString(item.PlainText)
		} else {
			builder.WriteString(item.Text.Content)
		}
	}
	return strings.TrimSpace(builder.String())
}

func concise(value string, maxRunes int) string {
	value = strings.Join(strings.Fields(value), " ")
	if utf8.RuneCountInString(value) <= maxRunes {
		return value
	}
	runes := []rune(value)
	return string(runes[:maxRunes-1]) + "…"
}

func numberString(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}
