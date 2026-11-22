// Package search coordinates read-only searches across independent sources.
// A slow or unavailable source does not prevent results from other sources.
package search

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"
)

const ResultLimit = 25

var ErrNotConfigured = errors.New("search source is not configured")

type Source string

const (
	SourceJavDB       Source = "javdb"
	SourceMetaTube    Source = "metatube"
	SourceR18Dev      Source = "r18dev"
	SourceJellyfin    Source = "jellyfin"
	SourceMediaServer Source = "media_server"
	SourceLocal       Source = "local"
	SourceNotion      Source = "notion"
)

var Sources = []Source{SourceJavDB, SourceMetaTube, SourceR18Dev, SourceJellyfin, SourceMediaServer, SourceLocal, SourceNotion}
var DefaultSources = []Source{SourceJavDB, SourceR18Dev, SourceJellyfin, SourceNotion}

type Item struct {
	ID          string            `json:"id"`
	Title       string            `json:"title"`
	Number      string            `json:"number,omitempty"`
	Kind        string            `json:"kind,omitempty"`
	Summary     string            `json:"summary,omitempty"`
	Actors      []string          `json:"actors,omitempty"`
	ActorLinks  map[string]string `json:"actor_links,omitempty"`
	Genres      []string          `json:"genres,omitempty"`
	Description string            `json:"description,omitempty"`
	Director    string            `json:"director,omitempty"`
	Studio      string            `json:"studio,omitempty"`
	Series      string            `json:"series,omitempty"`
	Runtime     int               `json:"runtime,omitempty"`
	RootLabel   string            `json:"root_label,omitempty"`
	RootKey     string            `json:"root_key,omitempty"`
	SourcePath  string            `json:"source_path,omitempty"`
	Date        string            `json:"date,omitempty"`
	URL         string            `json:"url,omitempty"`
	Thumbnail   string            `json:"thumbnail,omitempty"`
	StatusLabel string            `json:"status_label,omitempty"`
}

type SourceResult struct {
	Source    Source     `json:"source"`
	Status    string     `json:"status"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	ElapsedMS int64      `json:"elapsed_ms"`
	Items     []Item     `json:"items"`
	Error     string     `json:"error,omitempty"`
}

type AdapterError struct {
	Status  string
	Message string
}

func (e *AdapterError) Error() string {
	if e == nil || e.Message == "" {
		return "查询失败"
	}
	return e.Message
}

type Response struct {
	Query     string         `json:"query"`
	CheckedAt time.Time      `json:"checked_at"`
	Sources   []SourceResult `json:"sources"`
}

type Adapter interface {
	Search(context.Context, string, int) ([]Item, error)
}

type AdapterFunc func(context.Context, string, int) ([]Item, error)

func (f AdapterFunc) Search(ctx context.Context, query string, limit int) ([]Item, error) {
	return f(ctx, query, limit)
}

type Service struct {
	adapters map[Source]Adapter
	timeout  time.Duration
}

func New(adapters map[Source]Adapter, timeout time.Duration) *Service {
	if timeout <= 0 || timeout > 30*time.Second {
		timeout = 12 * time.Second
	}
	copyOfAdapters := make(map[Source]Adapter, len(adapters))
	for source, adapter := range adapters {
		copyOfAdapters[source] = adapter
	}
	return &Service{adapters: copyOfAdapters, timeout: timeout}
}

func (s *Service) Search(ctx context.Context, query string, selected []Source) Response {
	query = strings.TrimSpace(query)
	if ctx == nil {
		ctx = context.Background()
	}
	if len(selected) == 0 {
		selected = DefaultSources
	}
	selected = append([]Source(nil), selected...)
	sort.Slice(selected, func(i, j int) bool { return selected[i] < selected[j] })
	unique := selected[:0]
	for _, source := range selected {
		if len(unique) == 0 || unique[len(unique)-1] != source {
			unique = append(unique, source)
		}
	}
	selected = unique

	results := make([]SourceResult, len(selected))
	type completion struct {
		index  int
		result SourceResult
	}
	done := make(chan completion, len(selected))
	for index, source := range selected {
		index, source := index, source
		go func() {
			result := SourceResult{Source: source, Status: "not_configured", Items: []Item{}}
			adapter := s.adapters[source]
			if adapter == nil {
				done <- completion{index: index, result: result}
				return
			}
			started := time.Now()
			callCtx, cancel := context.WithTimeout(ctx, s.timeout)
			defer cancel()
			items, err := adapter.Search(callCtx, query, ResultLimit)
			result.ElapsedMS = time.Since(started).Milliseconds()
			switch {
			case errors.Is(err, ErrNotConfigured):
				result.Status = "not_configured"
			case errors.Is(err, context.DeadlineExceeded) || errors.Is(callCtx.Err(), context.DeadlineExceeded):
				result.Status = "timeout"
				result.Error = "查询超时"
			case errors.Is(err, context.Canceled) || errors.Is(callCtx.Err(), context.Canceled):
				result.Status = "cancelled"
				result.Error = "查询已取消"
			case err != nil:
				result.Status = "error"
				var adapterError *AdapterError
				if errors.As(err, &adapterError) && adapterError.Status != "" {
					result.Status = adapterError.Status
				}
				result.Error = err.Error()
			default:
				result.Status = "ok"
				if items == nil {
					items = []Item{}
				}
				result.Items = items
			}
			if result.Status != "not_configured" {
				checkedAt := time.Now().UTC()
				result.CheckedAt = &checkedAt
			}
			done <- completion{index: index, result: result}
		}()
	}
	timer := time.NewTimer(s.timeout)
	defer timer.Stop()
	completed := make([]bool, len(selected))
	remaining := len(selected)
	for remaining > 0 {
		select {
		case item := <-done:
			if completed[item.index] {
				continue
			}
			completed[item.index] = true
			results[item.index] = item.result
			remaining--
		case <-ctx.Done():
			markPendingSources(results, selected, completed, "cancelled", "查询已取消", s.timeout)
			remaining = 0
		case <-timer.C:
			markPendingSources(results, selected, completed, "timeout", "查询超时", s.timeout)
			remaining = 0
		}
	}
	// Adapter workers send into a channel sized for every selected source, so a
	// provider blocked in an uninterruptible syscall cannot block this response
	// or race with the results slice after the service returns.
	return Response{Query: query, CheckedAt: time.Now().UTC(), Sources: results}
}

func markPendingSources(results []SourceResult, sources []Source, completed []bool, status, message string, timeout time.Duration) {
	checkedAt := time.Now().UTC()
	for index, source := range sources {
		if completed[index] {
			continue
		}
		results[index] = SourceResult{
			Source: source, Status: status, CheckedAt: &checkedAt,
			ElapsedMS: timeout.Milliseconds(), Items: []Item{}, Error: message,
		}
	}
}
