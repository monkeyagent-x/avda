// Package integrationconfig defines the server-side settings for external
// services. Secrets are stored as an authenticated encrypted blob.
package integrationconfig

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"avda/internal/integrations/javlibrary"
	"avda/internal/integrations/mediaserver"
)

const credentialName = "integration_settings"

var ErrInvalid = errors.New("invalid integration configuration")

var validMediaServerProvider = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
var validMediaServerInstanceID = regexp.MustCompile(`^ms_[a-z0-9_-]{1,61}$`)

func ValidMediaServerInstanceID(id string) bool {
	return id == mediaserver.DefaultInstanceID || validMediaServerInstanceID.MatchString(id)
}

const (
	ProviderJellyfin = "jellyfin"
	ProviderEmby     = "emby"
	MaxMediaServers  = 16
)

type MediaServerConfig struct {
	Provider      string                    `json:"provider"`
	URL           string                    `json:"url"`
	APIKey        string                    `json:"api_key"`
	UserID        string                    `json:"user_id"`
	PathMapping   mediaserver.PathMapping   `json:"path_mapping"`
	LibraryFilter mediaserver.LibraryFilter `json:"library_filter,omitempty"`
}

func (c MediaServerConfig) RuntimeConfig() mediaserver.Config {
	return mediaserver.Config{
		Provider:      c.Provider,
		URL:           c.URL,
		APIKey:        c.APIKey,
		UserID:        c.UserID,
		PathMapping:   c.PathMapping,
		LibraryFilter: c.LibraryFilter,
	}
}

func (c MediaServerConfig) Equal(other MediaServerConfig) bool {
	return c.Provider == other.Provider &&
		c.URL == other.URL &&
		c.APIKey == other.APIKey &&
		c.UserID == other.UserID &&
		c.PathMapping == other.PathMapping &&
		c.LibraryFilter.Equal(other.LibraryFilter)
}

type MediaServerInstance struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	MediaServerConfig
}

func (i MediaServerInstance) Equal(other MediaServerInstance) bool {
	return i.ID == other.ID &&
		i.Name == other.Name &&
		i.Enabled == other.Enabled &&
		i.MediaServerConfig.Equal(other.MediaServerConfig)
}

type Config struct {
	Notion struct {
		Token        string `json:"token"`
		DataSourceID string `json:"data_source_id"`
		APIVersion   string `json:"api_version"`
	} `json:"notion"`
	Jellyfin struct {
		URL    string `json:"url"`
		APIKey string `json:"api_key"`
		UserID string `json:"user_id"`
	} `json:"jellyfin"`
	MediaServer  MediaServerConfig     `json:"media_server,omitempty"`
	MediaServers []MediaServerInstance `json:"media_servers,omitzero"`
	MetaTube     struct {
		URL   string `json:"url"`
		Token string `json:"token"`
	} `json:"metatube"`
	JavLibrary struct {
		Cookie string `json:"cookie"`
	} `json:"javlibrary"`
}

func DefaultsFromEnv(getenv func(string) string) Config {
	var c Config
	c.Notion.Token = strings.TrimSpace(getenv("AVDA_NOTION_TOKEN"))
	c.Notion.DataSourceID = strings.TrimSpace(getenv("AVDA_NOTION_DATA_SOURCE_ID"))
	c.Notion.APIVersion = strings.TrimSpace(getenv("AVDA_NOTION_API_VERSION"))
	c.Jellyfin.URL = strings.TrimSpace(getenv("AVDA_JELLYFIN_URL"))
	c.Jellyfin.APIKey = strings.TrimSpace(getenv("AVDA_JELLYFIN_API_KEY"))
	c.Jellyfin.UserID = strings.TrimSpace(getenv("AVDA_JELLYFIN_USER_ID"))
	c.MetaTube.URL = strings.TrimSpace(getenv("AVDA_METATUBE_URL"))
	c.MetaTube.Token = strings.TrimSpace(getenv("AVDA_METATUBE_TOKEN"))
	c.JavLibrary.Cookie = strings.TrimSpace(getenv("AVDA_JAVLIBRARY_COOKIE"))
	return Normalize(c)
}

// Normalize migrates legacy settings and mirrors the default instance for
// legacy callers. An explicit instance list takes precedence over legacy fields.
func Normalize(c Config) Config {
	if c.MediaServers == nil {
		c.MediaServer = c.MediaServer.normalized()
		if c.MediaServer.Provider == "" {
			c.MediaServer.Provider = ProviderJellyfin
			if c.MediaServer.URL == "" && c.MediaServer.APIKey == "" && c.MediaServer.UserID == "" {
				c.MediaServer.URL = c.Jellyfin.URL
				c.MediaServer.APIKey = c.Jellyfin.APIKey
				c.MediaServer.UserID = c.Jellyfin.UserID
			}
		}
		if c.MediaServer.URL != "" || c.MediaServer.APIKey != "" || c.MediaServer.UserID != "" || c.MediaServer.PathMapping != (mediaserver.PathMapping{}) || !c.MediaServer.LibraryFilter.Equal(mediaserver.LibraryFilter{}) {
			c.MediaServers = []MediaServerInstance{{
				ID:                mediaserver.DefaultInstanceID,
				Name:              c.MediaServer.Provider,
				Enabled:           true,
				MediaServerConfig: c.MediaServer,
			}}
		}
	} else {
		c.MediaServer = MediaServerConfig{Provider: ProviderJellyfin}
		cloned := false
		for i, instance := range c.MediaServers {
			normalized := instance.MediaServerConfig.normalized()
			if !normalized.Equal(instance.MediaServerConfig) {
				if !cloned {
					c.MediaServers = slices.Clone(c.MediaServers)
					cloned = true
				}
				c.MediaServers[i].MediaServerConfig = normalized
			}
			if instance.ID == mediaserver.DefaultInstanceID {
				c.MediaServer = normalized
			}
		}
	}
	c.Jellyfin.URL, c.Jellyfin.APIKey, c.Jellyfin.UserID = "", "", ""
	if c.MediaServer.Provider == ProviderJellyfin {
		c.Jellyfin.URL = c.MediaServer.URL
		c.Jellyfin.APIKey = c.MediaServer.APIKey
		c.Jellyfin.UserID = c.MediaServer.UserID
	}
	return c
}

func (c MediaServerConfig) normalized() MediaServerConfig {
	c.Provider = strings.ToLower(strings.TrimSpace(c.Provider))
	c.PathMapping = c.PathMapping.Normalize()
	c.LibraryFilter = c.LibraryFilter.Normalize()
	return c
}

func (c Config) MediaServerInstances() []mediaserver.InstanceConfig {
	c = Normalize(c)
	instances := make([]mediaserver.InstanceConfig, len(c.MediaServers))
	for i, instance := range c.MediaServers {
		instances[i] = mediaserver.InstanceConfig{
			ID:         instance.ID,
			Name:       instance.Name,
			Enabled:    instance.Enabled,
			Connection: instance.RuntimeConfig(),
		}
	}
	return instances
}

func Validate(c Config) error {
	c = Normalize(c)
	if len(c.MediaServers) > MaxMediaServers || !c.MediaServer.valid() {
		return ErrInvalid
	}
	ids := make(map[string]struct{}, len(c.MediaServers))
	for _, instance := range c.MediaServers {
		if !ValidMediaServerInstanceID(instance.ID) {
			return ErrInvalid
		}
		if _, exists := ids[instance.ID]; exists {
			return ErrInvalid
		}
		ids[instance.ID] = struct{}{}
		if strings.TrimSpace(instance.Name) == "" || utf8.RuneCountInString(instance.Name) > 64 || strings.ContainsFunc(instance.Name, unicode.IsControl) || !instance.MediaServerConfig.valid() {
			return ErrInvalid
		}
	}
	if len(c.Notion.Token) > 2048 || len(c.MetaTube.Token) > 4096 || len(c.JavLibrary.Cookie) > 64<<10 {
		return ErrInvalid
	}
	for _, s := range []string{c.Notion.Token, c.MetaTube.Token, c.JavLibrary.Cookie} {
		if strings.ContainsAny(s, "\r\n\x00") {
			return ErrInvalid
		}
	}
	if c.JavLibrary.Cookie != "" {
		if _, err := javlibrary.New(c.JavLibrary.Cookie); err != nil {
			return ErrInvalid
		}
	}
	return nil
}

func (c MediaServerConfig) valid() bool {
	return validMediaServerProvider.MatchString(c.Provider) && c.PathMapping.Valid() && c.LibraryFilter.Valid() &&
		len(c.APIKey) <= 4096 && !strings.ContainsAny(c.APIKey, "\r\n\x00")
}

// Encrypt returns an opaque, versioned AES-GCM blob. The key must be the
// existing 32-byte AVDA integration encryption key.
func Encrypt(c Config, key []byte) ([]byte, error) {
	c = Normalize(c)
	if len(key) != 32 || Validate(c) != nil {
		return nil, ErrInvalid
	}
	plain, err := json.Marshal(c)
	if err != nil {
		return nil, ErrInvalid
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrInvalid
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrInvalid
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err = io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, ErrInvalid
	}
	return append([]byte{1}, gcm.Seal(nonce, nonce, plain, []byte(credentialName))...), nil
}

func Decrypt(blob, key []byte) (Config, error) {
	var c Config
	if len(key) != 32 || len(blob) < 1+12+16 || blob[0] != 1 {
		return c, ErrInvalid
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return c, ErrInvalid
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || len(blob) < 1+gcm.NonceSize()+gcm.Overhead() {
		return c, ErrInvalid
	}
	nonceStart := 1
	nonceEnd := nonceStart + gcm.NonceSize()
	plain, err := gcm.Open(nil, blob[nonceStart:nonceEnd], blob[nonceEnd:], []byte(credentialName))
	if err != nil || json.Unmarshal(plain, &c) != nil || Validate(c) != nil {
		return Config{}, ErrInvalid
	}
	return Normalize(c), nil
}
