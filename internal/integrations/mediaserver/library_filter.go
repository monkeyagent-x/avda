package mediaserver

import (
	"errors"
	"slices"
	"strings"
	"unicode"
)

// ErrInvalidLibraryFilter indicates an unsupported library filter mode or ID.
var ErrInvalidLibraryFilter = errors.New("invalid media server library filter")

// LibraryFilterMode determines how LibraryFilter.LibraryIDs is applied.
type LibraryFilterMode string

const (
	LibraryFilterAll     LibraryFilterMode = ""
	LibraryFilterInclude LibraryFilterMode = "include"
	LibraryFilterExclude LibraryFilterMode = "exclude"
)

const (
	maxLibraryFilterIDs = 200
	maxLibraryFilterLen = 128
)

// LibraryFilter restricts which media libraries on a server instance AVDA
// includes in catalog aggregation, actor indexing, browsing, search, and
// recent items.
type LibraryFilter struct {
	Mode       LibraryFilterMode `json:"mode,omitempty"`
	LibraryIDs []string          `json:"library_ids,omitempty"`
}

// Normalize canonicalizes mode and deduplicates library IDs.
func (f LibraryFilter) Normalize() LibraryFilter {
	mode := LibraryFilterMode(strings.ToLower(strings.TrimSpace(string(f.Mode))))
	if mode == "all" {
		mode = LibraryFilterAll
	}
	if mode == LibraryFilterAll {
		return LibraryFilter{}
	}
	if len(f.LibraryIDs) == 0 {
		return LibraryFilter{Mode: mode}
	}
	seen := make(map[string]struct{}, len(f.LibraryIDs))
	ids := make([]string, 0, len(f.LibraryIDs))
	for _, raw := range f.LibraryIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return LibraryFilter{Mode: mode}
	}
	return LibraryFilter{Mode: mode, LibraryIDs: ids}
}

// Valid reports whether the filter mode and library IDs are well-formed.
func (f LibraryFilter) Valid() bool {
	n := f.Normalize()
	switch n.Mode {
	case LibraryFilterAll:
		return true
	case LibraryFilterInclude, LibraryFilterExclude:
	default:
		return false
	}
	if len(n.LibraryIDs) > maxLibraryFilterIDs {
		return false
	}
	for _, id := range n.LibraryIDs {
		if len(id) > maxLibraryFilterLen || strings.ContainsFunc(id, func(r rune) bool {
			return unicode.IsControl(r) || unicode.IsSpace(r)
		}) {
			return false
		}
	}
	return true
}

// Active reports whether the filter restricts the set of libraries.
func (f LibraryFilter) Active() bool {
	n := f.Normalize()
	return n.Mode == LibraryFilterInclude || (n.Mode == LibraryFilterExclude && len(n.LibraryIDs) > 0)
}

// Equal reports whether two library filters are equivalent after normalization.
func (f LibraryFilter) Equal(other LibraryFilter) bool {
	a, b := f.Normalize(), other.Normalize()
	return a.Mode == b.Mode && slices.Equal(a.LibraryIDs, b.LibraryIDs)
}

// Allows reports whether the given remote library ID is permitted.
func (f LibraryFilter) Allows(libraryID string) bool {
	n := f.Normalize()
	switch n.Mode {
	case LibraryFilterInclude:
		return slices.Contains(n.LibraryIDs, libraryID)
	case LibraryFilterExclude:
		return !slices.Contains(n.LibraryIDs, libraryID)
	default:
		return true
	}
}

// FilterLibraries returns only the libraries permitted by this filter.
func (f LibraryFilter) FilterLibraries(libraries []Library) []Library {
	if !f.Active() {
		return libraries
	}
	out := make([]Library, 0, len(libraries))
	for _, library := range libraries {
		if f.Allows(library.ID) {
			out = append(out, library)
		}
	}
	return out
}
