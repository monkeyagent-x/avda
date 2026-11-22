package notion

import (
	"context"
	"errors"
	"sync"
)

// Manager is a stable reference shared by API handlers and workers. Replacing
// settings waits for the current operation to finish, then atomically switches
// every caller to the newly constructed client.
type Manager struct {
	mu     sync.Mutex
	client *Client
	closed bool
}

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
		return ErrNotConfigured
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("Notion manager is closed")
	}
	m.client = next
	return nil
}
func (m *Manager) with(fn func(*Client) error) error {
	if m == nil {
		return ErrNotConfigured
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.client == nil {
		return ErrNotConfigured
	}
	return fn(m.client)
}
func (m *Manager) Configured() bool {
	ok := false
	_ = m.with(func(c *Client) error { ok = c.Configured(); return nil })
	return ok
}
func (m *Manager) CanAuthenticate() bool {
	ok := false
	_ = m.with(func(c *Client) error { ok = c.CanAuthenticate(); return nil })
	return ok
}
func (m *Manager) DataSourceID() string {
	value := ""
	_ = m.with(func(c *Client) error { value = c.DataSourceID(); return nil })
	return value
}
func (m *Manager) SetDataSourceID(value string) error {
	return m.with(func(c *Client) error { return c.SetDataSourceID(value) })
}
func (m *Manager) Recent(ctx context.Context, limit int) ([]Record, error) {
	var out []Record
	err := m.with(func(c *Client) error { var e error; out, e = c.Recent(ctx, limit); return e })
	return out, err
}
func (m *Manager) Search(ctx context.Context, query, cursor string, limit int) (SearchResult, error) {
	var out SearchResult
	err := m.with(func(c *Client) error { var e error; out, e = c.Search(ctx, query, cursor, limit); return e })
	return out, err
}
func (m *Manager) Schema(ctx context.Context) (SchemaInfo, error) {
	var out SchemaInfo
	err := m.with(func(c *Client) error { var e error; out, e = c.Schema(ctx); return e })
	return out, err
}
func (m *Manager) CreateDatabase(ctx context.Context, parent, title string) (CreatedDatabase, error) {
	var out CreatedDatabase
	err := m.with(func(c *Client) error { var e error; out, e = c.CreateDatabase(ctx, parent, title); return e })
	return out, err
}
func (m *Manager) FindByNumber(ctx context.Context, number string) (Record, bool, error) {
	var out Record
	var found bool
	err := m.with(func(c *Client) error { var e error; out, found, e = c.FindByNumber(ctx, number); return e })
	return out, found, err
}
func (m *Manager) UpsertByNumber(ctx context.Context, record WritableRecord) (SyncResult, error) {
	var out SyncResult
	err := m.with(func(c *Client) error { var e error; out, e = c.UpsertByNumber(ctx, record); return e })
	return out, err
}
func (m *Manager) UpdateByNumber(ctx context.Context, record WritableRecord) (SyncResult, error) {
	var out SyncResult
	err := m.with(func(c *Client) error { var e error; out, e = c.UpdateByNumber(ctx, record); return e })
	return out, err
}
func (m *Manager) ConfirmCreateOutcomeAbsent(number string, confirmed bool) error {
	return m.with(func(c *Client) error { return c.ConfirmCreateOutcomeAbsent(number, confirmed) })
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
