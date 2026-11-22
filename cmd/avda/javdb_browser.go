package main

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"avda/internal/integrations/javdb"
	"avda/internal/integrations/javdb/chromium"
)

// managedJavDBBrowserFactory tracks candidates that have not yet transferred
// ownership to SessionManager. In particular, it makes a pending login
// browser close on process shutdown even though it is not an active session.
type managedJavDBBrowserFactory struct {
	config chromium.Config

	mu       sync.Mutex
	closed   bool
	sessions map[*managedJavDBBrowserSession]struct{}
}

func (f *managedJavDBBrowserFactory) Open(ctx context.Context) (javdb.InteractiveBrowserSession, error) {
	if f == nil {
		return nil, errors.New("JavDB browser factory is unavailable")
	}
	f.mu.Lock()
	closed := f.closed
	f.mu.Unlock()
	if closed {
		return nil, errors.New("JavDB browser factory is closed")
	}
	session, err := chromium.Open(ctx, f.config)
	if err != nil {
		return nil, err
	}
	managed := &managedJavDBBrowserSession{owner: f, session: session}
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		_ = managed.Close()
		return nil, errors.New("JavDB browser factory is closed")
	}
	if f.sessions == nil {
		f.sessions = make(map[*managedJavDBBrowserSession]struct{})
	}
	f.sessions[managed] = struct{}{}
	f.mu.Unlock()
	return managed, nil
}

func (f *managedJavDBBrowserFactory) CloseAll() {
	if f == nil {
		return
	}
	f.mu.Lock()
	f.closed = true
	sessions := make([]*managedJavDBBrowserSession, 0, len(f.sessions))
	for session := range f.sessions {
		sessions = append(sessions, session)
	}
	f.mu.Unlock()
	for _, session := range sessions {
		_ = session.Close()
	}
}

func (f *managedJavDBBrowserFactory) forget(session *managedJavDBBrowserSession) {
	f.mu.Lock()
	delete(f.sessions, session)
	f.mu.Unlock()
}

type managedJavDBBrowserSession struct {
	owner   *managedJavDBBrowserFactory
	session javdb.InteractiveBrowserSession
	once    sync.Once
	err     error
}

var _ javdb.InteractiveBrowserSession = (*managedJavDBBrowserSession)(nil)

func (s *managedJavDBBrowserSession) RoundTrip(req *http.Request) (*http.Response, error) {
	return s.session.RoundTrip(req)
}

func (s *managedJavDBBrowserSession) NavigateLogin(ctx context.Context) error {
	return s.session.NavigateLogin(ctx)
}

func (s *managedJavDBBrowserSession) Screenshot(ctx context.Context) ([]byte, error) {
	return s.session.Screenshot(ctx)
}

func (s *managedJavDBBrowserSession) Input(ctx context.Context, input javdb.BrowserInput) error {
	return s.session.Input(ctx, input)
}

func (s *managedJavDBBrowserSession) Close() error {
	if s == nil {
		return nil
	}
	s.once.Do(func() {
		s.err = s.session.Close()
		s.owner.forget(s)
	})
	return s.err
}
