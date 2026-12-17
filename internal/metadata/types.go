// Package metadata defines the service-independent metadata contract.
package metadata

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
)

type ErrorKind string

const (
	InvalidQuery     ErrorKind = "invalid_query"
	Authentication   ErrorKind = "authentication"
	RateLimited      ErrorKind = "rate_limited"
	NotFound         ErrorKind = "not_found"
	IdentityConflict ErrorKind = "identity_conflict"
	Protocol         ErrorKind = "protocol"
	Unavailable      ErrorKind = "unavailable"
	Cancelled        ErrorKind = "cancelled"
)

// Error contains only safe application messages, never remote bodies, URLs or tokens.
type Error struct {
	Kind       ErrorKind     `json:"kind"`
	Message    string        `json:"message"`
	Retryable  bool          `json:"retryable"`
	RetryAfter time.Duration `json:"retry_after,omitempty"`
	Status     int           `json:"status,omitempty"`
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %s", e.Kind, e.Message) }
func NewError(k ErrorKind, message string, retryable bool) *Error {
	return &Error{Kind: k, Message: message, Retryable: retryable}
}

type Capabilities struct {
	ID                string   `json:"id"`
	Lookup            bool     `json:"lookup"`
	MediaTypes        []string `json:"media_types"`
	UpstreamSelection bool     `json:"upstream_selection"`
}
type MetadataQuery struct {
	MediaType string        `json:"media_type"`
	Number    string        `json:"number"`
	SourceID  string        `json:"source_id,omitempty"`
	SourceURL string        `json:"source_url,omitempty"`
	Upstreams []string      `json:"upstreams,omitempty"`
	Timeout   time.Duration `json:"timeout,omitempty"`
	Force     bool          `json:"force,omitempty"`
}
type Rating struct {
	Score  float64 `json:"score"`
	Scale  float64 `json:"scale,omitempty"`
	Source string  `json:"source"`
}
type TextReplacement struct {
	From      string `json:"from"`
	To        string `json:"to"`
	MatchMode string `json:"match_mode"`
}
type GenreReplacement struct {
	From string `json:"from"`
	To   string `json:"to"`
}
type NormalizationRules struct {
	WordReplacements  []TextReplacement  `json:"word_replacements,omitempty"`
	GenreReplacements []GenreReplacement `json:"genre_replacements,omitempty"`
	IgnoredGenres     []string           `json:"ignored_genres,omitempty"`
	FavoriteGenres    []string           `json:"favorite_genres,omitempty"`
}
type Metadata struct {
	Number      string            `json:"number"`
	Title       string            `json:"title"`
	Description string            `json:"description,omitempty"`
	ReleaseDate string            `json:"release_date,omitempty"`
	Runtime     int               `json:"runtime,omitempty"`
	Director    string            `json:"director,omitempty"`
	Maker       string            `json:"maker,omitempty"`
	Label       string            `json:"label,omitempty"`
	Series      string            `json:"series,omitempty"`
	Actors      []string          `json:"actors,omitempty"`
	ActorLinks  map[string]string `json:"actor_links,omitempty"`
	Genres      []string          `json:"genres,omitempty"`
	CoverURL    string            `json:"cover_url,omitempty"`
	PosterURL   string            `json:"poster_url,omitempty"`
	Screenshots []string          `json:"screenshots,omitempty"`
	MediaLinks  []MediaLink       `json:"media_links,omitempty"`
	Rating      *Rating           `json:"rating,omitempty"`
}

// MediaLink describes a source-provided video or download URL without tying
// the release-watch model to a specific catalog.
type MediaLink struct {
	Kind  string `json:"kind"`
	Label string `json:"label,omitempty"`
	URL   string `json:"url"`
}

type Source struct {
	Adapter    string `json:"adapter"`
	Upstream   string `json:"upstream"`
	UpstreamID string `json:"upstream_id,omitempty"`
	URL        string `json:"url,omitempty"`
	Manual     bool   `json:"manual,omitempty"`
	Locked     bool   `json:"locked,omitempty"`
}
type Candidate struct {
	RequestedIdentity string   `json:"requested_identity"`
	ReportedIdentity  string   `json:"reported_identity"`
	Source            Source   `json:"source"`
	Metadata          Metadata `json:"metadata"`
	Warnings          []string `json:"warnings,omitempty"`
}
type Adapter interface {
	Capabilities() Capabilities
	Check(context.Context) error
	Lookup(context.Context, MetadataQuery) ([]Candidate, error)
}
type MetadataAdapter = Adapter

// ActorIdentity carries provider-backed current and former display names for
// one person. Provider and ID are scoped to the upstream; they must not be
// compared across different providers.
type ActorIdentity struct {
	Name     string   `json:"name"`
	Aliases  []string `json:"aliases,omitempty"`
	Provider string   `json:"provider,omitempty"`
	ID       string   `json:"id,omitempty"`
	Homepage string   `json:"homepage,omitempty"`
}

// ActorIdentityLookup is an optional capability implemented by sources that
// expose performer profiles in addition to movie metadata.
type ActorIdentityLookup interface {
	LookupActorIdentities(context.Context, string) ([]ActorIdentity, error)
}

// NormalizeNumber deliberately does not remove zeroes or suffixes, or interpret content IDs.
func NormalizeNumber(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

var conventionalNumber = regexp.MustCompile(`^[A-Z0-9]*[A-Z][A-Z0-9]*-[0-9]+(?:[A-Z0-9-]*)$`)

func ValidateQuery(q MetadataQuery) error {
	if q.MediaType != "" && q.MediaType != "jav" {
		return NewError(InvalidQuery, "media type is not supported", false)
	}
	if !conventionalNumber.MatchString(NormalizeNumber(q.Number)) {
		return NewError(InvalidQuery, "public number requires manual identity verification", false)
	}
	return nil
}
func ValidateCandidate(q MetadataQuery, c Candidate) error {
	if NormalizeNumber(c.ReportedIdentity) != NormalizeNumber(q.Number) || NormalizeNumber(c.Metadata.Number) != NormalizeNumber(q.Number) {
		return NewError(IdentityConflict, "reported public number does not match requested number", false)
	}
	return nil
}
