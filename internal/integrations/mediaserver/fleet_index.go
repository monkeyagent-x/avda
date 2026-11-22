package mediaserver

import "context"

// IndexTarget holds the local paths that belong to one indexer.
type IndexTarget struct {
	Name    string
	Indexer FileIndexer
	Paths   []string
}

// WithIndexTargets keeps the matching runtimes active while run uses them.
// Indexers are only valid during the callback. Paths remain local so each
// runtime applies its mapping once when calling its provider.
func (f *Fleet) WithIndexTargets(paths []string, run func([]IndexTarget) error) error {
	if f == nil {
		return ErrNotConfigured
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	if f.closed {
		return ErrRuntimeClosed
	}
	targets := make([]IndexTarget, 0, len(f.ordered))
	for index := range f.ordered {
		instance := &f.ordered[index]
		if !instance.Configured() {
			continue
		}
		var matches []string
		for _, path := range paths {
			if instance.runtime.pathMapping.matchesLocalPath(path) {
				matches = append(matches, path)
			}
		}
		if len(matches) != 0 {
			targets = append(targets, IndexTarget{Name: instance.name, Indexer: instance, Paths: matches})
		}
	}
	return run(targets)
}

func (i *fleetInstance) NotifyPathUpdated(ctx context.Context, mediaPath string, change ChangeType) error {
	if !i.runtime.pathMapping.matchesLocalPath(mediaPath) {
		return ErrNotConfigured
	}
	return i.runtime.NotifyPathUpdated(ctx, mediaPath, change)
}

func (i *fleetInstance) FindByPath(ctx context.Context, mediaPath string) (*Item, error) {
	if !i.runtime.pathMapping.matchesLocalPath(mediaPath) {
		return nil, ErrNotConfigured
	}
	item, err := i.runtime.FindByPath(ctx, mediaPath)
	if err != nil || item == nil {
		return nil, err
	}
	result := i.publicItem(*item)
	return &result, nil
}

func (i *fleetInstance) RefreshPath(ctx context.Context, directory string) (bool, error) {
	if !i.runtime.pathMapping.matchesLocalPath(directory) {
		return false, ErrNotConfigured
	}
	return i.runtime.RefreshPath(ctx, directory)
}

func (f *Fleet) NotifyPathUpdated(ctx context.Context, mediaPath string, change ChangeType) error {
	paths := [...]string{mediaPath}
	return f.WithIndexTargets(paths[:], func(targets []IndexTarget) error {
		if len(targets) == 0 {
			return ErrNotConfigured
		}
		var firstErr error
		for _, target := range targets {
			if err := target.Indexer.NotifyPathUpdated(ctx, mediaPath, change); firstErr == nil {
				firstErr = err
			}
		}
		return firstErr
	})
}

func (f *Fleet) FindByPath(ctx context.Context, mediaPath string) (*Item, error) {
	paths := [...]string{mediaPath}
	var result *Item
	err := f.WithIndexTargets(paths[:], func(targets []IndexTarget) error {
		if len(targets) == 0 {
			return ErrNotConfigured
		}
		var firstErr error
		foundEmpty := false
		for _, target := range targets {
			item, err := target.Indexer.FindByPath(ctx, mediaPath)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			if item != nil {
				result = item
				return nil
			}
			foundEmpty = true
		}
		if foundEmpty {
			return nil
		}
		return firstErr
	})
	return result, err
}

func (f *Fleet) RefreshPath(ctx context.Context, directory string) (bool, error) {
	paths := [...]string{directory}
	started := false
	err := f.WithIndexTargets(paths[:], func(targets []IndexTarget) error {
		if len(targets) == 0 {
			return ErrNotConfigured
		}
		var firstErr error
		for _, target := range targets {
			if refresher, ok := target.Indexer.(interface {
				RefreshPath(context.Context, string) (bool, error)
			}); ok {
				s, err := refresher.RefreshPath(ctx, directory)
				if s {
					started = true
				}
				if err != nil && firstErr == nil {
					firstErr = err
				}
			}
		}
		return firstErr
	})
	return started, err
}
