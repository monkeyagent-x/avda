package metadatapi

import (
	"context"
	"net/http"
	"sync"

	"avda/internal/integrationconfig"
	"avda/internal/integrations/javdb"
	"avda/internal/metadata"
)

// Runtime keeps stable adapter handles shared by the HTTP API and workflow
// coordinator while swapping their underlying server-owned clients on save.
type Runtime struct {
	mu       sync.RWMutex
	adapters map[string]*switchingAdapter
	infos    []adapterInfo
	javdb    *javdb.SessionManager
}

type switchingAdapter struct {
	mu         sync.RWMutex
	adapter    metadata.Adapter
	configured bool
}

func (a *switchingAdapter) current() metadata.Adapter {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.adapter
}
func (a *switchingAdapter) replace(v metadata.Adapter, configured bool) {
	a.mu.Lock()
	a.adapter = v
	a.configured = configured
	a.mu.Unlock()
}
func (a *switchingAdapter) Configured() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if dynamic, ok := a.adapter.(interface{ Configured() bool }); ok {
		return dynamic.Configured()
	}
	return a.configured
}
func (a *switchingAdapter) Capabilities() metadata.Capabilities { return a.current().Capabilities() }
func (a *switchingAdapter) Check(ctx context.Context) error {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.adapter.Check(ctx)
}
func (a *switchingAdapter) Lookup(ctx context.Context, q metadata.MetadataQuery) ([]metadata.Candidate, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.adapter.Lookup(ctx, q)
}
func (a *switchingAdapter) LookupActorIdentities(ctx context.Context, name string) ([]metadata.ActorIdentity, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	lookup, ok := a.adapter.(metadata.ActorIdentityLookup)
	if !ok {
		return nil, metadata.NewError(metadata.Unavailable, "actor identity lookup is unsupported", false)
	}
	return lookup.LookupActorIdentities(ctx, name)
}

func NewRuntime(config integrationconfig.Config, javdbSessions ...*javdb.SessionManager) (*Runtime, error) {
	var javdbSession *javdb.SessionManager
	if len(javdbSessions) > 0 {
		javdbSession = javdbSessions[0]
	}
	registry, infos, err := RegistryFromConfig(config, javdbSession)
	if err != nil {
		return nil, err
	}
	configured := make(map[string]bool, len(infos))
	for _, info := range infos {
		configured[info.ID] = info.Configured
	}
	r := &Runtime{adapters: make(map[string]*switchingAdapter, len(registry)), infos: infos, javdb: javdbSession}
	for id, adapter := range registry {
		proxy := &switchingAdapter{adapter: adapter, configured: configured[id]}
		r.adapters[id] = proxy
	}
	return r, nil
}
func (r *Runtime) Configure(config integrationconfig.Config) error {
	if r == nil {
		return nil
	}
	registry, infos, err := RegistryFromConfig(config, r.javdb)
	if err != nil {
		return err
	}
	configured := make(map[string]bool, len(infos))
	for _, info := range infos {
		configured[info.ID] = info.Configured
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, proxy := range r.adapters {
		if next := registry[id]; next != nil {
			proxy.replace(next, configured[id])
		}
	}
	r.infos = infos
	return nil
}
func (r *Runtime) Adapters() map[string]metadata.Adapter {
	out := make(map[string]metadata.Adapter)
	if r == nil {
		return out
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for id, adapter := range r.adapters {
		out[id] = adapter
	}
	return out
}
func (r *Runtime) Handler() http.Handler {
	if r == nil {
		return New(nil, nil)
	}
	return (&handler{registry: r.Adapters(), runtime: r}).routes()
}
func (r *Runtime) adapterInfos() []adapterInfo {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]adapterInfo, len(r.infos))
	copy(out, r.infos)
	for i := range out {
		out[i].Upstreams = append([]string(nil), out[i].Upstreams...)
		if adapter := r.adapters[out[i].ID]; adapter != nil {
			out[i].Configured = adapter.Configured()
		}
	}
	return out
}
