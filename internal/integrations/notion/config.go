// Package notion provides a read-only client for the AVDA Notion records view.
// It intentionally exposes no page or database mutation methods.
package notion

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"
)

const (
	defaultAPIVersion = "2026-03-11"
	defaultTimeout    = 12 * time.Second
)

var (
	ErrNotConfigured    = errors.New("notion is not configured")
	ErrInvalidRequest   = errors.New("invalid notion request")
	ErrInvalidResponse  = errors.New("invalid notion response")
	ErrResponseTooLarge = errors.New("notion response exceeds the size limit")
)

// Config keeps the Notion credential private so callers cannot accidentally
// serialize it as part of application state or API responses.
type Config struct {
	DataSourceID string
	APIVersion   string
	token        string
}

// LoadConfig reads server-owned Notion configuration. An entirely empty
// configuration is valid and represents a disconnected integration.
func LoadConfig() (Config, error) {
	token := strings.TrimSpace(os.Getenv("AVDA_NOTION_TOKEN"))
	dataSourceID := strings.TrimSpace(os.Getenv("AVDA_NOTION_DATA_SOURCE_ID"))
	apiVersion := strings.TrimSpace(os.Getenv("AVDA_NOTION_API_VERSION"))
	if apiVersion == "" {
		apiVersion = defaultAPIVersion
	}

	return NewConfig(token, dataSourceID, apiVersion)
}

// NewConfig builds a validated client config from server-owned settings.
func NewConfig(token, dataSourceID, apiVersion string) (Config, error) {
	token = strings.TrimSpace(token)
	dataSourceID = strings.TrimSpace(dataSourceID)
	apiVersion = strings.TrimSpace(apiVersion)
	if apiVersion == "" {
		apiVersion = defaultAPIVersion
	}
	if token == "" && dataSourceID == "" {
		return Config{APIVersion: apiVersion}, nil
	}
	if token == "" {
		return Config{}, errors.New("Notion data source ID requires AVDA_NOTION_TOKEN")
	}
	if len(token) > 2048 {
		return Config{}, errors.New("notion token is invalid")
	}
	for _, r := range token {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return Config{}, errors.New("notion token is invalid")
		}
	}
	if _, err := time.Parse("2006-01-02", apiVersion); err != nil {
		return Config{}, errors.New("AVDA_NOTION_API_VERSION must be a YYYY-MM-DD date")
	}
	if dataSourceID != "" {
		id, err := normalizeUUID(dataSourceID)
		if err != nil {
			return Config{}, errors.New("AVDA_NOTION_DATA_SOURCE_ID must be a Notion data-source UUID")
		}
		dataSourceID = id
	}
	return Config{DataSourceID: dataSourceID, APIVersion: apiVersion, token: token}, nil
}

// Configured reports whether both required server-side values are available.
func (c Config) Configured() bool { return c.token != "" && c.DataSourceID != "" }

// HasToken reports whether the private token was provided without exposing it.
func (c Config) HasToken() bool { return c.token != "" }

// String and GoString deliberately omit the bearer token.
func (c Config) String() string {
	return fmt.Sprintf("NotionConfig{configured:%t data_source_id:%q api_version:%q}", c.Configured(), c.DataSourceID, c.APIVersion)
}

func (c Config) GoString() string { return c.String() }

func normalizeUUID(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if len(value) == 36 {
		for _, pos := range []int{8, 13, 18, 23} {
			if value[pos] != '-' {
				return "", ErrInvalidRequest
			}
		}
		value = strings.ReplaceAll(value, "-", "")
	} else if len(value) != 32 {
		return "", ErrInvalidRequest
	}
	for _, r := range value {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return "", ErrInvalidRequest
		}
	}
	return value[:8] + "-" + value[8:12] + "-" + value[12:16] + "-" + value[16:20] + "-" + value[20:], nil
}
