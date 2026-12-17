package metadata

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"time"
)

type AdapterSelection struct {
	Adapter   string   `json:"adapter"`
	Upstreams []string `json:"upstreams,omitempty"`
}
type Override struct {
	Value  any  `json:"value"`
	Locked bool `json:"locked"`
}
type Selection struct {
	Adapters                  []AdapterSelection  `json:"adapters"`
	Overrides                 map[string]Override `json:"overrides,omitempty"`
	Normalization             NormalizationRules  `json:"normalization,omitempty"`
	RequireReviewOnDifference bool                `json:"require_review_on_difference,omitempty"`
}
type FieldAlternative struct {
	Value  any    `json:"value"`
	Source Source `json:"source"`
}
type Outcome struct {
	Adapter    string        `json:"adapter"`
	Candidates []Candidate   `json:"candidates,omitempty"`
	Error      *Error        `json:"error,omitempty"`
	Duration   time.Duration `json:"duration"`
}
type Result struct {
	Metadata             Metadata                      `json:"metadata"`
	IdentityOnly         bool                          `json:"identity_only,omitempty"`
	Provenance           map[string]Source             `json:"provenance"`
	Differences          map[string][]FieldAlternative `json:"differences"`
	Outcomes             []Outcome                     `json:"outcomes"`
	NeedsReview          bool                          `json:"needs_review"`
	Warnings             []string                      `json:"warnings,omitempty"`
	IndependentUpstreams []string                      `json:"independent_upstreams,omitempty"`
}
type Coordinator struct{ Adapters map[string]Adapter }

// Configured reports whether an adapter has operator-supplied configuration.
// Adapters without an explicit availability method are treated as configured;
// this keeps public, configuration-free sources such as R18.dev usable.
func (c Coordinator) Configured(id string) bool {
	adapter := c.Adapters[id]
	if adapter == nil {
		return false
	}
	if availability, ok := adapter.(interface{ Configured() bool }); ok {
		return availability.Configured()
	}
	return true
}

// PreferredSelection chooses the first configured source in AVDA's priority
// order for automatic lookups. Explicit workflow selections can query several
// sources for comparison. The returned selection retains provider options.
func (c Coordinator) PreferredSelection(selections []AdapterSelection) []AdapterSelection {
	if len(selections) == 0 {
		return nil
	}
	byID := make(map[string]AdapterSelection, len(selections))
	for _, selection := range selections {
		if _, exists := byID[selection.Adapter]; !exists {
			selection.Upstreams = append([]string(nil), selection.Upstreams...)
			byID[selection.Adapter] = selection
		}
	}
	for _, id := range []string{"metatube", "javdb", "dmm", "r18dev"} {
		if selection, exists := byID[id]; exists && c.Configured(id) {
			return []AdapterSelection{selection}
		}
	}
	// Preserve a clear unavailable result when none of the selected services is
	// configured, instead of silently switching to an unselected source.
	for _, selection := range selections {
		if c.Adapters[selection.Adapter] != nil {
			return []AdapterSelection{selection}
		}
	}
	return []AdapterSelection{selections[0]}
}

// Lookup runs a small bounded set of adapters concurrently. Individual failures are retained in
// Outcomes; only an invalid selection/query or caller cancellation is returned as error.
func (c Coordinator) Lookup(ctx context.Context, q MetadataQuery, s Selection) (Result, error) {
	result := Result{Provenance: map[string]Source{}, Differences: map[string][]FieldAlternative{}}
	if err := ValidateQuery(q); err != nil {
		return result, err
	}
	if len(s.Adapters) < 1 || len(s.Adapters) > 4 {
		return result, NewError(InvalidQuery, "select one to four adapters", false)
	}
	seen := map[string]bool{}
	for _, sel := range s.Adapters {
		if seen[sel.Adapter] || c.Adapters[sel.Adapter] == nil {
			return result, NewError(InvalidQuery, "unknown or repeated adapter", false)
		}
		seen[sel.Adapter] = true
	}
	result.Outcomes = make([]Outcome, len(s.Adapters))
	var wg sync.WaitGroup
	for i, sel := range s.Adapters {
		wg.Add(1)
		go func(i int, sel AdapterSelection) {
			defer wg.Done()
			start := time.Now()
			query := q
			query.Upstreams = append([]string(nil), sel.Upstreams...)
			cs, err := c.Adapters[sel.Adapter].Lookup(ctx, query)
			out := Outcome{Adapter: sel.Adapter, Candidates: cs, Duration: time.Since(start)}
			if err != nil {
				var classified *Error
				if errors.As(err, &classified) {
					out.Error = classified
				} else {
					out.Error = NewError(Unavailable, "adapter lookup failed", false)
				}
			}
			requested := NormalizeNumber(q.Number)
			hasExact := false
			var firstStreaming *Candidate
			for idx := range cs {
				candidate := &cs[idx]
				if isExactIdentityCandidate(requested, *candidate) {
					hasExact = true
					continue
				}
				if isStreamingEditionCandidate(requested, *candidate) {
					if firstStreaming == nil {
						firstStreaming = candidate
					}
					continue
				}
				if e := ValidateCandidate(q, *candidate); e != nil {
					out.Error = e.(*Error)
					break
				}
			}
			if out.Error == nil && !hasExact && firstStreaming != nil {
				if e := ValidateCandidate(q, *firstStreaming); e != nil {
					out.Error = e.(*Error)
				}
			}
			result.Outcomes[i] = out
		}(i, sel)
	}
	wg.Wait()
	if ctx.Err() != nil {
		return result, NewError(Cancelled, "lookup cancelled", false)
	}
	requested := NormalizeNumber(q.Number)
	blocked := false
	for _, out := range result.Outcomes {
		if out.Error != nil {
			warning := out.Adapter + ": " + string(out.Error.Kind)
			if out.Error.Kind == Protocol && strings.TrimSpace(out.Error.Message) != "" {
				warning += " (" + strings.TrimSpace(out.Error.Message) + ")"
			}
			result.Warnings = append(result.Warnings, warning)
			if out.Error.Kind == IdentityConflict {
				blocked = true
				result.NeedsReview = true
			}
		}
		if len(out.Candidates) > 1 {
			result.NeedsReview = true
			result.Warnings = append(result.Warnings, out.Adapter+": multiple candidates require review")
			if !sameCandidateIdentityOrStreaming(requested, out.Candidates) {
				blocked = true
			}
		}
	}
	if blocked {
		result.Warnings = append(result.Warnings, "automatic merge blocked by ambiguous identity")
		return result, nil
	}
	values := map[string]any{}
	alternatives := map[string][]FieldAlternative{}
	evidence := map[string]bool{}
	for _, out := range result.Outcomes {
		if out.Error != nil {
			continue
		}
		for _, candidate := range out.Candidates {
			if !isExactIdentityCandidate(requested, candidate) {
				continue
			}
			for _, w := range candidate.Warnings {
				result.Warnings = append(result.Warnings, w)
				result.NeedsReview = true
			}
			upstream := strings.ToLower(strings.TrimSpace(candidate.Source.Upstream))
			if upstream != "" && !evidence[upstream] {
				evidence[upstream] = true
				result.IndependentUpstreams = append(result.IndependentUpstreams, upstream)
			}
			for field, value := range fields(candidate.Metadata) {
				if empty(value) {
					continue
				}
				alternatives[field] = append(alternatives[field], FieldAlternative{Value: value, Source: candidate.Source})
				if _, ok := values[field]; !ok {
					values[field] = value
					result.Provenance[field] = candidate.Source
				}
			}
		}
	}
	for field, override := range s.Overrides {
		if field == "number" {
			n, ok := override.Value.(string)
			if !ok || NormalizeNumber(n) != NormalizeNumber(q.Number) {
				return result, NewError(IdentityConflict, "manual public number does not match requested number", false)
			}
		}
		if _, ok := fields(Metadata{})[field]; !ok {
			return result, NewError(InvalidQuery, "unknown manual field", false)
		}
		values[field] = override.Value
		result.Provenance[field] = Source{Manual: true, Locked: override.Locked}
		alternatives[field] = append(alternatives[field], FieldAlternative{Value: override.Value, Source: result.Provenance[field]})
	}
	b, _ := json.Marshal(values)
	if err := json.Unmarshal(b, &result.Metadata); err != nil {
		return result, NewError(InvalidQuery, "manual field has an invalid type", false)
	}
	if normalized, changed := Normalize(result.Metadata, s.Normalization); changed {
		result.Metadata = normalized
		result.Warnings = append(result.Warnings, "已应用页面配置的词语与类型规范化规则。")
	}
	for field, alts := range alternatives {
		if len(alts) < 2 {
			continue
		}
		different := false
		for _, alt := range alts {
			if !reflect.DeepEqual(alts[0].Value, alt.Value) {
				different = true
			}
		}
		if different {
			result.Differences[field] = alts
			if s.RequireReviewOnDifference {
				result.NeedsReview = true
			}
		}
	}
	if strings.TrimSpace(result.Metadata.Title) == "" || result.Metadata.Number == "" {
		result.NeedsReview = true
		result.Warnings = append(result.Warnings, "required public number or title missing")
	}
	return result, nil
}
func sameCandidateIdentity(candidates []Candidate) bool {
	if len(candidates) == 0 {
		return true
	}
	first := NormalizeNumber(candidates[0].ReportedIdentity)
	if first == "" {
		return false
	}
	for _, candidate := range candidates[1:] {
		if NormalizeNumber(candidate.ReportedIdentity) != first {
			return false
		}
	}
	return true
}

func isExactIdentityCandidate(requested string, candidate Candidate) bool {
	return requested != "" &&
		NormalizeNumber(candidate.ReportedIdentity) == requested &&
		NormalizeNumber(candidate.Metadata.Number) == requested
}

func isStreamingEditionCandidate(requested string, candidate Candidate) bool {
	reported := NormalizeNumber(candidate.ReportedIdentity)
	metaNum := NormalizeNumber(candidate.Metadata.Number)
	return requested != "" && reported == "DG"+requested && (metaNum == "" || metaNum == reported)
}

func sameCandidateIdentityOrStreaming(requested string, candidates []Candidate) bool {
	if sameCandidateIdentity(candidates) {
		return true
	}
	hasExact := false
	for _, candidate := range candidates {
		if isExactIdentityCandidate(requested, candidate) {
			hasExact = true
			continue
		}
		if !isStreamingEditionCandidate(requested, candidate) {
			return false
		}
	}
	return hasExact
}

func fields(m Metadata) map[string]any {
	return map[string]any{"number": m.Number, "title": m.Title, "description": m.Description, "release_date": m.ReleaseDate, "runtime": m.Runtime, "director": m.Director, "maker": m.Maker, "label": m.Label, "series": m.Series, "actors": m.Actors, "actor_links": m.ActorLinks, "genres": m.Genres, "cover_url": m.CoverURL, "poster_url": m.PosterURL, "screenshots": m.Screenshots, "media_links": m.MediaLinks, "rating": m.Rating}
}
func empty(v any) bool {
	rv := reflect.ValueOf(v)
	if !rv.IsValid() {
		return true
	}
	switch rv.Kind() {
	case reflect.String, reflect.Slice, reflect.Map:
		return rv.Len() == 0
	case reflect.Ptr:
		return rv.IsNil()
	default:
		return rv.IsZero()
	}
}
