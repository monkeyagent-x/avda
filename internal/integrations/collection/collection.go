// Package collection defines the provider-neutral contract for importing
// followed entities from external catalog services.
package collection

import (
	"context"
	"errors"
	"sort"
	"strings"
)

type Kind string

const (
	KindActors Kind = "actors"
	KindCodes  Kind = "codes"
)

type Entry struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	URL        string `json:"url"`
	TargetType string `json:"target_type"`
	Target     string `json:"target_value"`
}

type Provider interface {
	ID() string
	Name() string
	Kinds() []Kind
	List(context.Context, Kind) ([]Entry, error)
}

type Registry struct {
	providers map[string]Provider
}

func NewRegistry(providers ...Provider) *Registry {
	registry := &Registry{providers: make(map[string]Provider)}
	for _, provider := range providers {
		registry.Register(provider)
	}
	return registry
}

func (r *Registry) Register(provider Provider) {
	if r == nil || provider == nil {
		return
	}
	id := strings.ToLower(strings.TrimSpace(provider.ID()))
	if id == "" {
		return
	}
	if r.providers == nil {
		r.providers = make(map[string]Provider)
	}
	r.providers[id] = provider
}

func (r *Registry) Get(id string) (Provider, bool) {
	if r == nil {
		return nil, false
	}
	provider, ok := r.providers[strings.ToLower(strings.TrimSpace(id))]
	return provider, ok
}

func (r *Registry) List() []Provider {
	if r == nil {
		return []Provider{}
	}
	items := make([]Provider, 0, len(r.providers))
	for _, provider := range r.providers {
		items = append(items, provider)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID() < items[j].ID() })
	return items
}

func ValidateKind(provider Provider, kind Kind) error {
	if provider == nil {
		return errors.New("collection provider is unavailable")
	}
	for _, supported := range provider.Kinds() {
		if supported == kind {
			return nil
		}
	}
	return errors.New("collection kind is not supported by provider")
}
