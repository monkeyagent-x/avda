package mediaserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// DefaultInstanceID identifies the instance that owns legacy, unqualified IDs.
const DefaultInstanceID = "default"

var validInstanceID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// InstanceConfig describes one independently configured media server.
type InstanceConfig struct {
	ID         string
	Name       string
	Enabled    bool
	Connection Config
}

// InstanceHealth reports the result of a bounded read-access check.
type InstanceHealth struct {
	ID     string
	Name   string
	Status string
	Err    error
}

// Fleet serves an ordered set of independently configured media servers.
type Fleet struct {
	registry *Registry
	updateMu sync.Mutex
	mu       sync.RWMutex
	ordered  []fleetInstance
	byID     map[string]int
	closed   bool
}

type fleetInstance struct {
	id       string
	name     string
	provider string
	url      string
	runtime  *Runtime
}

var (
	_ Adapter         = (*Fleet)(nil)
	_ ItemLinkBuilder = (*Fleet)(nil)
)

func NewFleet(registry *Registry, instances []InstanceConfig) (*Fleet, error) {
	fleet := &Fleet{registry: registry}
	if err := fleet.ConfigureInstances(instances); err != nil {
		return nil, err
	}
	return fleet, nil
}

// ConfigureInstances replaces the fleet after every enabled runtime is built.
// A failed replacement leaves the active fleet intact.
func (f *Fleet) ConfigureInstances(instances []InstanceConfig) error {
	if f == nil || f.registry == nil {
		return ErrProviderUnavailable
	}
	f.updateMu.Lock()
	defer f.updateMu.Unlock()
	if f.closed {
		return ErrRuntimeClosed
	}

	next := make([]fleetInstance, 0, len(instances))
	byID := make(map[string]int, len(instances))
	for _, config := range instances {
		if !validInstanceID.MatchString(config.ID) {
			closeInstances(next)
			return errors.New("invalid media server instance ID")
		}
		if _, exists := byID[config.ID]; exists {
			closeInstances(next)
			return fmt.Errorf("duplicate media server instance ID %q", config.ID)
		}
		instance := fleetInstance{id: config.ID, name: config.Name}
		if config.Enabled {
			runtime, err := NewRuntime(f.registry, config.Connection)
			if err != nil {
				closeInstances(next)
				return fmt.Errorf("media server instance %q: %w", config.ID, err)
			}
			instance.provider = strings.ToLower(strings.TrimSpace(config.Connection.Provider))
			instance.url = strings.TrimRight(strings.TrimSpace(config.Connection.URL), "/")
			instance.runtime = runtime
		}
		byID[config.ID] = len(next)
		next = append(next, instance)
	}

	f.mu.Lock()
	previous := f.ordered
	f.ordered, f.byID = next, byID
	f.mu.Unlock()
	closeInstances(previous)
	return nil
}

func (f *Fleet) Providers() []string {
	if f == nil {
		return []string{}
	}
	return f.registry.Providers()
}

func (f *Fleet) Close() {
	if f == nil {
		return
	}
	f.updateMu.Lock()
	defer f.updateMu.Unlock()
	f.mu.Lock()
	f.closed = true
	previous := f.ordered
	f.ordered, f.byID = nil, nil
	f.mu.Unlock()
	closeInstances(previous)
}

func closeInstances(instances []fleetInstance) {
	for _, instance := range instances {
		instance.runtime.Close()
	}
}

func (i *fleetInstance) Configured() bool {
	return i.runtime != nil && i.runtime.Configured()
}

func (f *Fleet) Configured() bool {
	if f == nil {
		return false
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	for index := range f.ordered {
		if f.ordered[index].Configured() {
			return true
		}
	}
	return false
}

func (f *Fleet) ConfigStatus() string {
	if f == nil {
		return "not_configured"
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	status := "not_configured"
	for index := range f.ordered {
		instance := &f.ordered[index]
		if !instance.Configured() {
			continue
		}
		instanceStatus := instance.runtime.ConfigStatus()
		if instanceStatus == "configured" {
			return instanceStatus
		}
		status = instanceStatus
	}
	return status
}

// CheckInstances checks read access for each enabled, configured instance.
func (f *Fleet) CheckInstances(ctx context.Context) []InstanceHealth {
	if f == nil {
		return []InstanceHealth{}
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	results := make([]InstanceHealth, len(f.ordered))
	var pending sync.WaitGroup
	for index := range f.ordered {
		instance := &f.ordered[index]
		result := &results[index]
		result.ID, result.Name = instance.id, instance.name
		switch {
		case instance.runtime == nil:
			result.Status = "disabled"
		case !instance.Configured():
			result.Status = "not_configured"
		default:
			pending.Add(1)
			go func(inst *fleetInstance, res *InstanceHealth) {
				defer pending.Done()
				_, res.Err = inst.runtime.Recent(ctx, 1)
				switch {
				case res.Err != nil:
					res.Status = "error"
				case inst.runtime.ConfigStatus() == "user_id_missing":
					res.Status = "user_id_missing"
				default:
					res.Status = "connected"
				}
			}(instance, result)
		}
	}
	pending.Wait()
	return results
}

func (f *Fleet) Health(ctx context.Context) (Health, error) {
	results, err := readFleet(f, func(runtime *Runtime) (Health, error) {
		return runtime.Health(ctx)
	})
	if errors.Is(err, ErrNotConfigured) {
		return Health{Status: "not_configured"}, nil
	}
	if err != nil {
		return Health{}, err
	}
	var first Health
	for _, result := range results {
		if result.instance == nil || result.err != nil {
			continue
		}
		if result.value.Connected {
			return result.value, nil
		}
		if first == (Health{}) {
			first = result.value
		}
	}
	return first, nil
}

type fleetReadResult[T any] struct {
	instance *fleetInstance
	value    T
	err      error
}

func readFleet[T any](f *Fleet, read func(*Runtime) (T, error)) ([]fleetReadResult[T], error) {
	if f == nil {
		return nil, ErrNotConfigured
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	if f.closed {
		return nil, ErrRuntimeClosed
	}

	results := make([]fleetReadResult[T], 0, len(f.ordered))
	for index := range f.ordered {
		instance := &f.ordered[index]
		if instance.Configured() {
			results = append(results, fleetReadResult[T]{instance: instance})
		}
	}
	switch len(results) {
	case 0:
		return nil, ErrNotConfigured
	case 1:
		result := &results[0]
		result.value, result.err = read(result.instance.runtime)
	default:
		var pending sync.WaitGroup
		for index := range results {
			result := &results[index]
			pending.Add(1)
			go func(res *fleetReadResult[T]) {
				defer pending.Done()
				res.value, res.err = read(res.instance.runtime)
			}(result)
		}
		pending.Wait()
	}
	for _, result := range results {
		if result.err == nil {
			return results, nil
		}
	}
	return nil, results[0].err
}

func (i *fleetInstance) qualify(remoteID string) string {
	if i.id == DefaultInstanceID || remoteID == "" {
		return remoteID
	}
	return i.id + ":" + remoteID
}

func (i *fleetInstance) publicItem(item Item) Item {
	item.ID = i.qualify(item.ID)
	item.Path = ""
	return item
}

func withFleetInstance[T any](f *Fleet, ref string, read func(*fleetInstance, string) (T, error)) (T, error) {
	var zero T
	if f == nil {
		return zero, ErrNotConfigured
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	if f.closed {
		return zero, ErrRuntimeClosed
	}
	id, remoteID, qualified := strings.Cut(ref, ":")
	if !qualified {
		id, remoteID = DefaultInstanceID, ref
	}
	index, exists := f.byID[id]
	if !exists || !f.ordered[index].Configured() {
		return zero, ErrNotConfigured
	}
	if remoteID == "" {
		return zero, &Error{Kind: ErrorInvalidResponse}
	}
	return read(&f.ordered[index], remoteID)
}

func (f *Fleet) ItemPath(ctx context.Context, itemID string) (string, error) {
	return withFleetInstance(f, itemID, func(instance *fleetInstance, remoteID string) (string, error) {
		return instance.runtime.ItemPath(ctx, remoteID)
	})
}

func (f *Fleet) PrimaryImage(ctx context.Context, itemID string) (Image, error) {
	return withFleetInstance(f, itemID, func(instance *fleetInstance, remoteID string) (Image, error) {
		return instance.runtime.PrimaryImage(ctx, remoteID)
	})
}

func (f *Fleet) WebItemURL(ctx context.Context, itemID string) (string, error) {
	return withFleetInstance(f, itemID, func(instance *fleetInstance, remoteID string) (string, error) {
		return instance.runtime.WebItemURL(ctx, remoteID)
	})
}

// ImageCacheKey identifies an image by the owning instance and connection.
func (f *Fleet) ImageCacheKey(itemID string) (string, error) {
	return withFleetInstance(f, itemID, func(instance *fleetInstance, remoteID string) (string, error) {
		return instance.imageCacheKey(remoteID), nil
	})
}

// WithImageSource keeps the cache key and image fetch on the same connection
// while use runs. The fetch function is valid only during that call.
func (f *Fleet) WithImageSource(itemID string, use func(key string, fetch func(context.Context) (Image, error)) error) error {
	_, err := withFleetInstance(f, itemID, func(instance *fleetInstance, remoteID string) (struct{}, error) {
		err := use(instance.imageCacheKey(remoteID), func(ctx context.Context) (Image, error) {
			return instance.runtime.PrimaryImage(ctx, remoteID)
		})
		return struct{}{}, err
	})
	return err
}

func (i *fleetInstance) imageCacheKey(remoteID string) string {
	sum := sha256.Sum256([]byte(i.id + "\x00" + i.provider + "\x00" + i.url + "\x00" + remoteID))
	return "media-server-primary:" + hex.EncodeToString(sum[:])
}
