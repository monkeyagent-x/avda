package jellyfin

import (
	"context"
	"errors"
	"sync"

	"avda/internal/integrations/mediaserver"
)

// Manager is a stable shared handle that applies saved Jellyfin settings to
// in-flight and future operations without restarting AVDA.
type Manager struct {
	mu     sync.Mutex
	client *Client
	closed bool
}

var _ mediaserver.Adapter = (*Manager)(nil)

func NewManager(config Config) (*Manager, error) {
	c, err := New(config)
	if err != nil {
		return nil, err
	}
	return &Manager{client: c}, nil
}
func (m *Manager) Configure(config Config) error {
	next, err := New(config)
	if err != nil {
		return err
	}
	if err = m.Replace(next); err != nil {
		return err
	}
	return nil
}
func (m *Manager) Replace(next *Client) error {
	if m == nil || next == nil {
		return ErrInvalidConfiguration
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("Jellyfin manager is closed")
	}
	m.client = next
	return nil
}
func (m *Manager) with(fn func(*Client) error) error {
	if m == nil {
		return ErrInvalidConfiguration
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.client == nil {
		return ErrInvalidConfiguration
	}
	return fn(m.client)
}
func (m *Manager) Configured() bool {
	ok := false
	_ = m.with(func(c *Client) error { ok = c.Configured(); return nil })
	return ok
}
func (m *Manager) UserIDConfigured() bool {
	ok := false
	_ = m.with(func(c *Client) error { ok = c.UserIDConfigured(); return nil })
	return ok
}
func (m *Manager) ConfigStatus() string {
	status := "not_configured"
	_ = m.with(func(c *Client) error { status = c.ConfigStatus(); return nil })
	return status
}
func (m *Manager) Recent(ctx context.Context, limit int) ([]Item, error) {
	var out []Item
	err := m.with(func(c *Client) error { var e error; out, e = c.Recent(ctx, limit); return e })
	return out, err
}
func (m *Manager) Search(ctx context.Context, q string, limit int) ([]SearchHit, error) {
	var out []SearchHit
	err := m.with(func(c *Client) error { var e error; out, e = c.Search(ctx, q, limit); return e })
	return out, err
}
func (m *Manager) Libraries(ctx context.Context) ([]Library, error) {
	var out []Library
	err := m.with(func(c *Client) error { var e error; out, e = c.Libraries(ctx); return e })
	return out, err
}
func (m *Manager) BrowseLibrary(ctx context.Context, id, itemType string, start, limit int) (LibraryPage, error) {
	var out LibraryPage
	err := m.with(func(c *Client) error {
		var e error
		out, e = c.BrowseLibrary(ctx, id, itemType, start, limit)
		return e
	})
	return out, err
}
func (m *Manager) ItemPath(ctx context.Context, id string) (string, error) {
	var out string
	err := m.with(func(c *Client) error { var e error; out, e = c.ItemPath(ctx, id); return e })
	return out, err
}
func (m *Manager) PrimaryImage(ctx context.Context, id string) (Image, error) {
	var out Image
	err := m.with(func(c *Client) error { var e error; out, e = c.PrimaryImage(ctx, id); return e })
	return out, err
}
func (m *Manager) Health(ctx context.Context) (Health, error) {
	var out Health
	err := m.with(func(c *Client) error { var e error; out, e = c.Health(ctx); return e })
	return out, err
}
func (m *Manager) NotifyPathUpdated(ctx context.Context, p string, t MediaUpdateType) error {
	return m.with(func(c *Client) error { return c.NotifyPathUpdated(ctx, p, t) })
}
func (m *Manager) FindByPath(ctx context.Context, p string) (*Item, error) {
	var out *Item
	err := m.with(func(c *Client) error { var e error; out, e = c.FindByPath(ctx, p); return e })
	return out, err
}
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	m.client = nil
}
