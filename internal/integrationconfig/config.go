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
	"strings"

	"avda/internal/integrations/javlibrary"
)

const credentialName = "integration_settings"

var ErrInvalid = errors.New("invalid integration configuration")

var validMediaServerProvider = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

const ProviderJellyfin = "jellyfin"

type MediaServerConfig struct {
	Provider string `json:"provider"`
	URL      string `json:"url"`
	APIKey   string `json:"api_key"`
	UserID   string `json:"user_id"`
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
	MediaServer MediaServerConfig `json:"media_server,omitempty"`
	MetaTube    struct {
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

// Normalize folds the legacy Jellyfin-only settings into the generic media
// server settings. The legacy fields remain mirrored for old callers and old
// encrypted configuration blobs.
func Normalize(c Config) Config {
	c.MediaServer.Provider = strings.ToLower(strings.TrimSpace(c.MediaServer.Provider))
	if c.MediaServer.Provider == "" {
		c.MediaServer = MediaServerConfig{Provider: ProviderJellyfin, URL: c.Jellyfin.URL, APIKey: c.Jellyfin.APIKey, UserID: c.Jellyfin.UserID}
	}
	if c.MediaServer.Provider == ProviderJellyfin {
		c.Jellyfin.URL = c.MediaServer.URL
		c.Jellyfin.APIKey = c.MediaServer.APIKey
		c.Jellyfin.UserID = c.MediaServer.UserID
	}
	return c
}

func Validate(c Config) error {
	c = Normalize(c)
	if c.MediaServer.Provider != "" && !validMediaServerProvider.MatchString(c.MediaServer.Provider) {
		return ErrInvalid
	}
	if len(c.Notion.Token) > 2048 || len(c.MediaServer.APIKey) > 4096 || len(c.MetaTube.Token) > 4096 || len(c.JavLibrary.Cookie) > 64<<10 {
		return ErrInvalid
	}
	for _, s := range []string{c.Notion.Token, c.MediaServer.APIKey, c.MetaTube.Token, c.JavLibrary.Cookie} {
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
