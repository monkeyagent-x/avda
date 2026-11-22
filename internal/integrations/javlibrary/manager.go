package javlibrary

import (
	"context"
	"errors"
	"sync"
)

// Manager safely swaps JavLibrary credentials while workflows are running.
// It serializes replacement with in-flight requests so old cookies are not
// cleared while an HTTP operation is using them.
type Manager struct {
	mu     sync.Mutex
	client *Client
	closed bool
}

func NewManager(cookie string) (*Manager, error) {
	m := &Manager{}
	if cookie != "" {
		if err := m.Configure(cookie); err != nil {
			return nil, err
		}
	}
	return m, nil
}

func (m *Manager) Configure(cookie string) error {
	var next *Client
	var err error
	if cookie != "" {
		next, err = New(cookie)
		if err != nil {
			return err
		}
	}
	if m == nil {
		if next != nil {
			next.Close()
		}
		return errors.New("JavLibrary manager unavailable")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		if next != nil {
			next.Close()
		}
		return errors.New("JavLibrary manager is closed")
	}
	previous := m.client
	m.client = next
	if previous != nil {
		previous.Close()
	}
	return nil
}

func (m *Manager) Configured() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.closed && m.client != nil
}

func (m *Manager) SetOwned(ctx context.Context, code string) error {
	if m == nil {
		return errors.New("JavLibrary manager unavailable")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.client == nil {
		return ErrUnauthenticated
	}
	return m.client.SetOwned(ctx, code)
}

func (m *Manager) SetWanted(ctx context.Context, code string) error {
	if m == nil {
		return errors.New("JavLibrary manager unavailable")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.client == nil {
		return ErrUnauthenticated
	}
	return m.client.SetWanted(ctx, code)
}

func (m *Manager) Check(ctx context.Context) error {
	if m == nil {
		return errors.New("JavLibrary manager unavailable")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.client == nil {
		return ErrUnauthenticated
	}
	return m.client.Check(ctx)
}

func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	m.closed = true
	if m.client != nil {
		m.client.Close()
		m.client = nil
	}
}
