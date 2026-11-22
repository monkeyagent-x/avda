// Package mediaserver defines the provider-neutral media server contract used
// by AVDA. Provider-specific API types should be translated at the adapter
// boundary instead of escaping into application packages.
package mediaserver

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var ErrNotConfigured = errors.New("media server is not configured")

// Item is the safe, normalized subset of a media server item exposed by AVDA.
// Adapters must not populate server-local paths in this type.
type Item struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Type           string     `json:"type"`
	DateCreated    *time.Time `json:"date_created,omitempty"`
	ProductionYear *int       `json:"production_year,omitempty"`
	URL            string     `json:"url,omitempty"`
	Number         string     `json:"number,omitempty"`
	Overview       string     `json:"overview,omitempty"`
	Actors         []string   `json:"actors,omitempty"`
	Studios        []string   `json:"studios,omitempty"`
	Genres         []string   `json:"genres,omitempty"`
	PremiereDate   *time.Time `json:"premiere_date,omitempty"`
	Path           string     `json:"-"`
}

// Library describes a media collection without exposing its filesystem path.
type Library struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	CollectionType string `json:"collection_type,omitempty"`
	ServerName     string `json:"server_name,omitempty"`
}

// LibraryPage is one bounded page of media items.
type LibraryPage struct {
	Items []Item `json:"items"`
	Total int    `json:"total"`
}

// Image contains image bytes fetched through the server-side adapter.
type Image struct {
	Data        []byte
	ContentType string
}

// SearchHit is the safe, normalized subset used by AVDA's unified search.
// Filename must be a basename; full paths stay server-side.
type SearchHit struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Type           string     `json:"type"`
	Filename       string     `json:"filename,omitempty"`
	Number         string     `json:"number,omitempty"`
	Overview       string     `json:"overview,omitempty"`
	Actors         []string   `json:"actors,omitempty"`
	Genres         []string   `json:"genres,omitempty"`
	Director       string     `json:"director,omitempty"`
	Studios        []string   `json:"studios,omitempty"`
	SeriesName     string     `json:"series_name,omitempty"`
	RuntimeMinutes int        `json:"runtime_minutes,omitempty"`
	PremiereDate   *time.Time `json:"premiere_date,omitempty"`
	DateCreated    *time.Time `json:"date_created,omitempty"`
	ProductionYear *int       `json:"production_year,omitempty"`
	URL            string     `json:"url,omitempty"`
}

// Health is a provider-neutral connection check result.
type Health struct {
	Status     string `json:"status"`
	Connected  bool   `json:"connected"`
	ServerName string `json:"server_name,omitempty"`
	Version    string `json:"version,omitempty"`
}

// ChangeType is a filesystem change reported to a media server.
type ChangeType string

const (
	ChangeCreated  ChangeType = "Created"
	ChangeModified ChangeType = "Modified"
	ChangeDeleted  ChangeType = "Deleted"
)

// ErrorKind is the provider-neutral class of a remote media server failure.
type ErrorKind string

const (
	ErrorRequest          ErrorKind = "request_failed"
	ErrorAuthentication   ErrorKind = "authentication_failed"
	ErrorRateLimited      ErrorKind = "rate_limited"
	ErrorUnavailable      ErrorKind = "unavailable"
	ErrorTimeout          ErrorKind = "timeout"
	ErrorCancelled        ErrorKind = "cancelled"
	ErrorResponseTooLarge ErrorKind = "response_too_large"
	ErrorInvalidResponse  ErrorKind = "invalid_response"
	ErrorPathLookupLimit  ErrorKind = "path_lookup_limit"
)

// Error is a safe classified error. It intentionally carries no response
// body, request URL, or credentials.
type Error struct {
	Kind       ErrorKind
	StatusCode int
}

func (e *Error) Error() string {
	if e == nil {
		return "media server request failed"
	}
	switch e.Kind {
	case ErrorAuthentication:
		return "media server authentication failed"
	case ErrorRateLimited:
		return "media server rate limit reached"
	case ErrorUnavailable:
		return "media server is unavailable"
	case ErrorTimeout:
		return "media server request timed out"
	case ErrorCancelled:
		return "media server request was cancelled"
	case ErrorResponseTooLarge:
		return "media server response exceeds the configured size limit"
	case ErrorPathLookupLimit:
		return "media server path lookup exceeded its bounded search limits"
	case ErrorInvalidResponse:
		return "media server returned an invalid response"
	default:
		return "media server request failed"
	}
}

// String returns the non-secret machine-readable classification.
func (e *Error) String() string {
	if e == nil {
		return ""
	}
	if e.StatusCode != 0 {
		return fmt.Sprintf("%s (HTTP %d)", e.Kind, e.StatusCode)
	}
	return string(e.Kind)
}

// IsKind reports whether err (possibly wrapped) is a classified media server
// error of the requested kind.
func IsKind(err error, kind ErrorKind) bool {
	actual, ok := KindOf(err)
	return ok && actual == kind
}

// KindOf returns the provider-neutral classification for either a common
// media server error or a provider error that exposes MediaServerErrorKind.
func KindOf(err error) (ErrorKind, bool) {
	var classified *Error
	if errors.As(err, &classified) {
		return classified.Kind, true
	}
	var providerError interface{ MediaServerErrorKind() ErrorKind }
	if errors.As(err, &providerError) {
		return providerError.MediaServerErrorKind(), true
	}
	return "", false
}

// Connection exposes read-only connectivity state and recent items.
type Connection interface {
	Configured() bool
	ConfigStatus() string
	Health(context.Context) (Health, error)
	Recent(context.Context, int) ([]Item, error)
}

// Searcher provides bounded media search.
type Searcher interface {
	Search(context.Context, string, int) ([]SearchHit, error)
}

// LibraryBrowser lists libraries, pages through items, and reads item images.
type LibraryBrowser interface {
	Libraries(context.Context) ([]Library, error)
	BrowseLibrary(context.Context, string, string, int, int) (LibraryPage, error)
	PrimaryImage(context.Context, string) (Image, error)
}

// ItemLinkBuilder returns a credential-free URL for opening one item in its
// media server's web client. Adapters that cannot provide a stable link may
// omit this capability.
type ItemLinkBuilder interface {
	WebItemURL(context.Context, string) (string, error)
}

// ItemPathLookup resolves an item to a server-local path. Callers must verify
// that the path belongs to an AVDA-configured root before persisting or
// returning it.
type ItemPathLookup interface {
	ItemPath(context.Context, string) (string, error)
}

// FileIndexer reports a path change and can verify that the exact path was
// indexed. Providers may omit this capability if they cannot do both safely.
type FileIndexer interface {
	Configured() bool
	NotifyPathUpdated(context.Context, string, ChangeType) error
	FindByPath(context.Context, string) (*Item, error)
}

// Adapter is the complete set of media server capabilities currently used by
// AVDA. Consumers should depend on the narrower capability interfaces above
// whenever they need only a subset.
type Adapter interface {
	Connection
	Searcher
	LibraryBrowser
	ItemPathLookup
	FileIndexer
}
