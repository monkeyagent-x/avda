package mediaserver

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
)

var (
	ErrProviderUnavailable = errors.New("media server provider is not registered")
	ErrRuntimeClosed       = errors.New("media server runtime is closed")
	ErrItemLinkUnavailable = errors.New("media server item link is unavailable")
)

var validProviderID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// Config contains provider selection and the common connection fields passed
// to provider factories. Secrets are held only by the server runtime.
type Config struct {
	Provider      string
	URL           string
	APIKey        string
	UserID        string
	PathMapping   PathMapping
	LibraryFilter LibraryFilter
}

// Factory creates a provider adapter from normalized media server settings.
type Factory func(Config) (Adapter, error)

// Configurer applies provider-neutral connection settings to a running
// runtime. Runtime is the usual implementation.
type Configurer interface {
	Configure(Config) error
}

// Registry maps stable provider IDs to adapter constructors.
type Registry struct {
	mu        sync.RWMutex
	factories map[string]Factory
}

func NewRegistry() *Registry {
	return &Registry{factories: make(map[string]Factory)}
}

func (r *Registry) Register(provider string, factory Factory) error {
	provider = strings.TrimSpace(strings.ToLower(provider))
	if r == nil || !validProviderID.MatchString(provider) || factory == nil {
		return errors.New("invalid media server provider registration")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.factories == nil {
		r.factories = make(map[string]Factory)
	}
	if _, exists := r.factories[provider]; exists {
		return fmt.Errorf("media server provider %q is already registered", provider)
	}
	r.factories[provider] = factory
	return nil
}

func (r *Registry) Create(config Config) (Adapter, error) {
	if r == nil {
		return nil, ErrProviderUnavailable
	}
	config.Provider = strings.TrimSpace(strings.ToLower(config.Provider))
	if !validProviderID.MatchString(config.Provider) {
		return nil, ErrProviderUnavailable
	}
	r.mu.RLock()
	factory := r.factories[config.Provider]
	r.mu.RUnlock()
	if factory == nil {
		return nil, fmt.Errorf("%w: %s", ErrProviderUnavailable, config.Provider)
	}
	adapter, err := factory(config)
	if err != nil {
		return nil, err
	}
	if adapter == nil {
		return nil, errors.New("media server provider returned an empty adapter")
	}
	return adapter, nil
}

func (r *Registry) Providers() []string {
	if r == nil {
		return []string{}
	}
	r.mu.RLock()
	providers := make([]string, 0, len(r.factories))
	for provider := range r.factories {
		providers = append(providers, provider)
	}
	r.mu.RUnlock()
	sort.Strings(providers)
	return providers
}

// Runtime provides a stable application handle while adapters are created or
// replaced from the provider registry. Active calls finish before an adapter
// is closed or replaced.
type Runtime struct {
	mu            sync.RWMutex
	registry      *Registry
	adapter       Adapter
	pathMapping   PathMapping
	libraryFilter LibraryFilter
	closed        bool
}

var _ Adapter = (*Runtime)(nil)

func NewRuntime(registry *Registry, config Config) (*Runtime, error) {
	if registry == nil {
		return nil, ErrProviderUnavailable
	}
	if !config.PathMapping.Valid() {
		return nil, ErrInvalidPathMapping
	}
	if !config.LibraryFilter.Valid() {
		return nil, ErrInvalidLibraryFilter
	}
	adapter, err := registry.Create(config)
	if err != nil {
		return nil, err
	}
	return &Runtime{
		registry:      registry,
		adapter:       adapter,
		pathMapping:   config.PathMapping.Normalize(),
		libraryFilter: config.LibraryFilter.Normalize(),
	}, nil
}

func (r *Runtime) Configure(config Config) error {
	if r == nil || r.registry == nil {
		return ErrProviderUnavailable
	}
	if !config.PathMapping.Valid() {
		return ErrInvalidPathMapping
	}
	if !config.LibraryFilter.Valid() {
		return ErrInvalidLibraryFilter
	}
	next, err := r.registry.Create(config)
	if err != nil {
		return err
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		closeAdapter(next)
		return ErrRuntimeClosed
	}
	previous := r.adapter
	r.adapter = next
	r.pathMapping = config.PathMapping.Normalize()
	r.libraryFilter = config.LibraryFilter.Normalize()
	r.mu.Unlock()
	closeAdapter(previous)
	return nil
}

func (r *Runtime) Providers() []string {
	if r == nil || r.registry == nil {
		return []string{}
	}
	return r.registry.Providers()
}

func (r *Runtime) with(fn func(Adapter) error) error {
	if r == nil {
		return ErrProviderUnavailable
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed || r.adapter == nil {
		return ErrRuntimeClosed
	}
	return fn(r.adapter)
}

func (r *Runtime) Configured() bool {
	configured := false
	_ = r.with(func(adapter Adapter) error { configured = adapter.Configured(); return nil })
	return configured
}

func (r *Runtime) ConfigStatus() string {
	status := "not_configured"
	_ = r.with(func(adapter Adapter) error { status = adapter.ConfigStatus(); return nil })
	return status
}

func (r *Runtime) Health(ctx context.Context) (Health, error) {
	var result Health
	err := r.with(func(adapter Adapter) error { var err error; result, err = adapter.Health(ctx); return err })
	return result, err
}

func (r *Runtime) Recent(ctx context.Context, limit int) ([]Item, error) {
	var result []Item
	err := r.with(func(adapter Adapter) error {
		var err error
		if !r.libraryFilter.Active() {
			result, err = adapter.Recent(ctx, limit)
			return err
		}
		if limit <= 0 {
			limit = 20
		}
		limit = min(limit, 50)
		allLibs, err := adapter.Libraries(ctx)
		if err != nil {
			return err
		}
		allowed := r.libraryFilter.FilterLibraries(allLibs)
		if len(allowed) == 0 {
			result = []Item{}
			return nil
		}
		scoped, ok := adapter.(interface {
			RecentInLibrary(context.Context, string, int) ([]Item, error)
		})
		if !ok {
			result, err = adapter.Recent(ctx, limit)
			return err
		}
		seen := make(map[string]struct{}, limit)
		collected := make([]Item, 0, limit)
		for _, lib := range allowed {
			items, libErr := scoped.RecentInLibrary(ctx, lib.ID, limit)
			if libErr != nil {
				return libErr
			}
			for _, item := range items {
				if _, exists := seen[item.ID]; exists {
					continue
				}
				seen[item.ID] = struct{}{}
				collected = append(collected, item)
			}
		}
		sort.SliceStable(collected, func(i, j int) bool {
			a, b := collected[i].DateCreated, collected[j].DateCreated
			switch {
			case a != nil && b != nil && !a.Equal(*b):
				return a.After(*b)
			case a != nil && b == nil:
				return true
			case a == nil && b != nil:
				return false
			default:
				return collected[i].ID < collected[j].ID
			}
		})
		if len(collected) > limit {
			collected = collected[:limit]
		}
		result = collected
		return nil
	})
	return result, err
}

func (r *Runtime) Search(ctx context.Context, query string, limit int) ([]SearchHit, error) {
	var result []SearchHit
	err := r.with(func(adapter Adapter) error {
		var err error
		if !r.libraryFilter.Active() {
			result, err = adapter.Search(ctx, query, limit)
			return err
		}
		if limit <= 0 || limit > 50 {
			limit = 20
		}
		allLibs, err := adapter.Libraries(ctx)
		if err != nil {
			return err
		}
		allowed := r.libraryFilter.FilterLibraries(allLibs)
		if len(allowed) == 0 {
			result = []SearchHit{}
			return nil
		}
		scoped, ok := adapter.(interface {
			SearchInLibrary(context.Context, string, string, int) ([]SearchHit, error)
		})
		if !ok {
			result, err = adapter.Search(ctx, query, limit)
			return err
		}
		seen := make(map[string]struct{}, limit)
		collected := make([]SearchHit, 0, limit)
		for _, lib := range allowed {
			hits, libErr := scoped.SearchInLibrary(ctx, lib.ID, query, limit)
			if libErr != nil {
				return libErr
			}
			for _, hit := range hits {
				if _, exists := seen[hit.ID]; exists {
					continue
				}
				seen[hit.ID] = struct{}{}
				collected = append(collected, hit)
				if len(collected) >= limit {
					result = collected
					return nil
				}
			}
		}
		result = collected
		return nil
	})
	return result, err
}

// AllLibraries returns all libraries reported by the underlying server without
// applying the configured LibraryFilter.
func (r *Runtime) AllLibraries(ctx context.Context) ([]Library, error) {
	var result []Library
	err := r.with(func(adapter Adapter) error { var err error; result, err = adapter.Libraries(ctx); return err })
	return result, err
}

func (r *Runtime) Libraries(ctx context.Context) ([]Library, error) {
	var result []Library
	err := r.with(func(adapter Adapter) error {
		libraries, err := adapter.Libraries(ctx)
		if err != nil {
			return err
		}
		result = r.libraryFilter.FilterLibraries(libraries)
		return nil
	})
	return result, err
}

func (r *Runtime) BrowseLibrary(ctx context.Context, libraryID, itemType string, start, limit int) (LibraryPage, error) {
	var result LibraryPage
	err := r.with(func(adapter Adapter) error {
		if !r.libraryFilter.Allows(libraryID) {
			result = LibraryPage{Items: []Item{}, Total: 0}
			return nil
		}
		var err error
		result, err = adapter.BrowseLibrary(ctx, libraryID, itemType, start, limit)
		return err
	})
	return result, err
}

func (r *Runtime) PrimaryImage(ctx context.Context, itemID string) (Image, error) {
	var result Image
	err := r.with(func(adapter Adapter) error {
		var err error
		result, err = adapter.PrimaryImage(ctx, itemID)
		return err
	})
	return result, err
}

func (r *Runtime) WebItemURL(ctx context.Context, itemID string) (string, error) {
	var result string
	err := r.with(func(adapter Adapter) error {
		linkBuilder, ok := adapter.(ItemLinkBuilder)
		if !ok {
			return ErrItemLinkUnavailable
		}
		var err error
		result, err = linkBuilder.WebItemURL(ctx, itemID)
		return err
	})
	return result, err
}

func (r *Runtime) ItemPath(ctx context.Context, itemID string) (string, error) {
	var result string
	err := r.with(func(adapter Adapter) error {
		mediaPath, err := adapter.ItemPath(ctx, itemID)
		if err == nil {
			result = r.pathMapping.mediaServerToLocal(mediaPath)
		}
		return err
	})
	return result, err
}

func (r *Runtime) NotifyPathUpdated(ctx context.Context, mediaPath string, change ChangeType) error {
	return r.with(func(adapter Adapter) error {
		return adapter.NotifyPathUpdated(ctx, r.pathMapping.localToMediaServer(mediaPath), change)
	})
}

func (r *Runtime) FindByPath(ctx context.Context, mediaPath string) (*Item, error) {
	var result *Item
	err := r.with(func(adapter Adapter) error {
		var err error
		result, err = adapter.FindByPath(ctx, r.pathMapping.localToMediaServer(mediaPath))
		return err
	})
	return result, err
}

// RefreshPath runs an optional provider-specific scan of a media directory.
// Providers without this capability rely on NotifyPathUpdated alone.
func (r *Runtime) RefreshPath(ctx context.Context, directory string) (bool, error) {
	started := false
	err := r.with(func(adapter Adapter) error {
		if refresher, ok := adapter.(interface {
			RefreshPath(context.Context, string) error
		}); ok {
			started = true
			return refresher.RefreshPath(ctx, r.pathMapping.localToMediaServer(directory))
		}
		return nil
	})
	return started, err
}

func (r *Runtime) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	adapter := r.adapter
	r.adapter = nil
	r.mu.Unlock()
	closeAdapter(adapter)
}

func closeAdapter(adapter Adapter) {
	if closer, ok := adapter.(interface{ Close() }); ok {
		closer.Close()
	}
}
