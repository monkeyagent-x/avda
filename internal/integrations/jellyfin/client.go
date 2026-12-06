package jellyfin

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"avda/internal/integrations/mediaserver"
)

var (
	// ErrNotConfigured is returned when the server URL or API key is missing.
	ErrNotConfigured = errors.New("Jellyfin is not configured")
	// ErrInvalidConfiguration indicates invalid operator-supplied settings.
	ErrInvalidConfiguration = errors.New("invalid Jellyfin configuration")
	// ErrInvalidPath indicates a media path that is not a safe absolute path.
	ErrInvalidPath = errors.New("invalid Jellyfin media path")
	// ErrInvalidMediaUpdate indicates an unsupported filesystem change kind.
	ErrInvalidMediaUpdate = errors.New("invalid Jellyfin media update type")
)

type Config = mediaserver.MediaBrowserConfig

type Item = mediaserver.Item
type Library = mediaserver.Library
type LibraryPage = mediaserver.LibraryPage
type Image = mediaserver.Image
type SearchHit = mediaserver.SearchHit
type Health = mediaserver.Health
type MediaUpdateType = mediaserver.ChangeType

const (
	MediaCreated  = mediaserver.ChangeCreated
	MediaModified = mediaserver.ChangeModified
	MediaDeleted  = mediaserver.ChangeDeleted
)

// ConfigFromEnv reads the Jellyfin settings used by the AVDA server process.
func ConfigFromEnv() Config {
	return Config{
		URL:    strings.TrimSpace(os.Getenv("AVDA_JELLYFIN_URL")),
		APIKey: strings.TrimSpace(os.Getenv("AVDA_JELLYFIN_API_KEY")),
		UserID: strings.TrimSpace(os.Getenv("AVDA_JELLYFIN_USER_ID")),
	}
}

// Client reads Jellyfin state and can send explicit media path-change notifications.
type Client struct {
	*mediaserver.MediaBrowserClient
}

var _ mediaserver.Adapter = (*Client)(nil)

// New constructs a client. Missing URL/key are allowed so callers can report
// not_configured without preventing AVDA from starting.
func New(config Config) (*Client, error) {
	base, err := mediaserver.NewMediaBrowserClient(config, mediaserver.MediaBrowserDialect{
		DirectItemPathEndpoint: true,
		LowercaseQueryKeys:     true,
		ErrNotConfigured:       ErrNotConfigured,
		ErrInvalidConfig:       ErrInvalidConfiguration,
		ErrInvalidPath:         ErrInvalidPath,
		ErrInvalidChangeType:   ErrInvalidMediaUpdate,
		WrapError: func(err error) error {
			var msErr *mediaserver.Error
			if errors.As(err, &msErr) {
				return &Error{Kind: msErr.Kind, StatusCode: msErr.StatusCode}
			}
			return err
		},
		WebItemURL: func(u url.URL, id, serverID string) string {
			u.Path += "/web/"
			u.RawQuery = ""
			u.Fragment = ""
			return u.String() + "#/details?id=" + url.QueryEscape(id) + "&serverId=" + url.QueryEscape(serverID)
		},
	})
	if err != nil {
		return nil, err
	}
	return &Client{MediaBrowserClient: base}, nil
}

// NewFromEnv constructs a client using ConfigFromEnv.
func NewFromEnv() (*Client, error) { return New(ConfigFromEnv()) }

func (c *Client) Configured() bool       { return c != nil && c.MediaBrowserClient.Configured() }
func (c *Client) UserIDConfigured() bool { return c != nil && c.MediaBrowserClient.UserIDConfigured() }
func (c *Client) ConfigStatus() string {
	if c == nil {
		return "not_configured"
	}
	return c.MediaBrowserClient.ConfigStatus()
}

// Error is a safe, classified Jellyfin error. It intentionally omits response
// bodies, request URLs, and credentials.
type Error struct {
	Kind       ErrorKind
	StatusCode int
}

func (e *Error) Error() string {
	if e == nil {
		return "Jellyfin request failed"
	}
	switch e.Kind {
	case ErrorAuthentication:
		return "Jellyfin authentication failed"
	case ErrorRateLimited:
		return "Jellyfin rate limit reached"
	case ErrorUnavailable:
		return "Jellyfin is unavailable or the request timed out"
	case ErrorTimeout:
		return "Jellyfin request timed out"
	case ErrorCancelled:
		return "Jellyfin request was cancelled"
	case ErrorResponseTooLarge:
		return "Jellyfin response exceeds the configured size limit"
	case ErrorPathLookupLimit:
		return "Jellyfin path lookup exceeded its bounded search limits"
	case ErrorInvalidResponse:
		return "Jellyfin returned an invalid response"
	default:
		return "Jellyfin request failed"
	}
}

func (e *Error) MediaServerErrorKind() mediaserver.ErrorKind { return e.Kind }

type ErrorKind = mediaserver.ErrorKind

const (
	ErrorRequest          = mediaserver.ErrorRequest
	ErrorAuthentication   = mediaserver.ErrorAuthentication
	ErrorRateLimited      = mediaserver.ErrorRateLimited
	ErrorUnavailable      = mediaserver.ErrorUnavailable
	ErrorTimeout          = mediaserver.ErrorTimeout
	ErrorCancelled        = mediaserver.ErrorCancelled
	ErrorResponseTooLarge = mediaserver.ErrorResponseTooLarge
	ErrorInvalidResponse  = mediaserver.ErrorInvalidResponse
	ErrorPathLookupLimit  = mediaserver.ErrorPathLookupLimit
)

func (e *Error) String() string {
	if e == nil {
		return ""
	}
	if e.StatusCode != 0 {
		return fmt.Sprintf("%s (HTTP %d)", e.Kind, e.StatusCode)
	}
	return string(e.Kind)
}
