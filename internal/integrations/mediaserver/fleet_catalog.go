package mediaserver

import (
	"context"
	"slices"
	"strings"
)

const (
	defaultFleetItemLimit = 20
	maxFleetItemLimit     = 50
	maxLibrariesPerServer = 1000
)

func (f *Fleet) Recent(ctx context.Context, limit int) ([]Item, error) {
	if limit <= 0 {
		limit = defaultFleetItemLimit
	}
	limit = min(limit, maxFleetItemLimit)
	results, err := readFleet(f, func(runtime *Runtime) ([]Item, error) {
		return runtime.Recent(ctx, limit)
	})
	if err != nil {
		return nil, err
	}
	count := 0
	for _, result := range results {
		if result.err == nil {
			count += min(limit, len(result.value))
		}
	}
	items := make([]Item, 0, count)
	for _, result := range results {
		if result.err != nil {
			continue
		}
		for _, item := range result.value[:min(limit, len(result.value))] {
			items = append(items, result.instance.publicItem(item))
		}
	}
	if len(results) > 1 {
		slices.SortStableFunc(items, compareRecentItems)
	}
	return items[:min(limit, len(items))], nil
}

func compareRecentItems(left, right Item) int {
	switch {
	case left.DateCreated == nil && right.DateCreated == nil:
		return 0
	case left.DateCreated == nil:
		return 1
	case right.DateCreated == nil:
		return -1
	default:
		return right.DateCreated.Compare(*left.DateCreated)
	}
}

func (f *Fleet) Search(ctx context.Context, query string, limit int) ([]SearchHit, error) {
	if limit <= 0 || limit > maxFleetItemLimit {
		limit = defaultFleetItemLimit
	}
	results, err := readFleet(f, func(runtime *Runtime) ([]SearchHit, error) {
		return runtime.Search(ctx, query, limit)
	})
	if err != nil {
		return nil, err
	}
	count, ranks := 0, 0
	for _, result := range results {
		if result.err == nil {
			count += min(limit, len(result.value))
			ranks = max(ranks, min(limit, len(result.value)))
		}
	}
	// Alternate servers while preserving each server's relevance order.
	hits := make([]SearchHit, 0, min(limit, count))
	for rank := 0; rank < ranks && len(hits) < limit; rank++ {
		for _, result := range results {
			if result.err != nil || rank >= len(result.value) {
				continue
			}
			hit := result.value[rank]
			hit.ID = result.instance.qualify(hit.ID)
			hit.Filename = hit.Filename[strings.LastIndexAny(hit.Filename, "/\\")+1:]
			hits = append(hits, hit)
			if len(hits) == limit {
				return hits, nil
			}
		}
	}
	return hits, nil
}

func (f *Fleet) Libraries(ctx context.Context) ([]Library, error) {
	results, err := readFleet(f, func(runtime *Runtime) ([]Library, error) {
		return runtime.Libraries(ctx)
	})
	if err != nil {
		return nil, err
	}
	count := 0
	for _, result := range results {
		if result.err == nil {
			count += min(maxLibrariesPerServer, len(result.value))
		}
	}
	libraries := make([]Library, 0, count)
	for _, result := range results {
		if result.err != nil {
			continue
		}
		for _, library := range result.value[:min(maxLibrariesPerServer, len(result.value))] {
			library.ID = result.instance.qualify(library.ID)
			library.ServerName = result.instance.name
			libraries = append(libraries, library)
		}
	}
	return libraries, nil
}

func (f *Fleet) BrowseLibrary(ctx context.Context, libraryID, itemType string, start, limit int) (LibraryPage, error) {
	return withFleetInstance(f, libraryID, func(instance *fleetInstance, remoteID string) (LibraryPage, error) {
		page, err := instance.runtime.BrowseLibrary(ctx, remoteID, itemType, start, limit)
		if err != nil {
			return LibraryPage{}, err
		}
		items := slices.Clone(page.Items)
		for index := range items {
			items[index] = instance.publicItem(items[index])
		}
		return LibraryPage{Items: items, Total: page.Total}, nil
	})
}
