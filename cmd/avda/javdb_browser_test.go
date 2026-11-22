package main

import (
	"context"
	"io"
	"net/http"
	"sync/atomic"
	"testing"

	"avda/internal/integrations/javdb"
)

type closeTrackedBrowser struct{ closes atomic.Int32 }

func (*closeTrackedBrowser) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, io.EOF
}
func (*closeTrackedBrowser) NavigateLogin(context.Context) error { return nil }
func (*closeTrackedBrowser) Screenshot(context.Context) ([]byte, error) {
	return []byte("image"), nil
}
func (*closeTrackedBrowser) Input(context.Context, javdb.BrowserInput) error { return nil }
func (b *closeTrackedBrowser) Close() error {
	b.closes.Add(1)
	return nil
}

func TestCloseAllClosesUnclaimedBrowserSessions(t *testing.T) {
	factory := &managedJavDBBrowserFactory{}
	browser := &closeTrackedBrowser{}
	managed := &managedJavDBBrowserSession{owner: factory, session: browser}
	factory.sessions = map[*managedJavDBBrowserSession]struct{}{managed: {}}

	factory.CloseAll()
	factory.CloseAll()
	if browser.closes.Load() != 1 {
		t.Fatalf("pending browser close count = %d, want 1", browser.closes.Load())
	}
	if len(factory.sessions) != 0 {
		t.Fatalf("closed browser remains tracked: %d sessions", len(factory.sessions))
	}
	if _, err := factory.Open(context.Background()); err == nil {
		t.Fatal("closed factory unexpectedly opened a browser")
	}
}

func TestJavDBLoginBrowserSelection(t *testing.T) {
	t.Setenv("AVDA_JAVDB_BROWSER_MODE", "")
	t.Setenv("AVDA_JAVDB_BROWSER_URL", "")
	if mode, url := javdbLoginBrowser(); mode != "system" || url != "" {
		t.Fatalf("default mode = %s %s", mode, url)
	}
	t.Setenv("AVDA_JAVDB_BROWSER_URL", "http://127.0.0.1:9222")
	if mode, url := javdbLoginBrowser(); mode != "docker" || url != "http://127.0.0.1:9222" {
		t.Fatalf("url mode = %s %s", mode, url)
	}
	t.Setenv("AVDA_JAVDB_BROWSER_MODE", "system")
	if mode, url := javdbLoginBrowser(); mode != "system" || url != "" {
		t.Fatalf("explicit system mode = %s %s", mode, url)
	}
	t.Setenv("AVDA_JAVDB_BROWSER_MODE", "docker")
	t.Setenv("AVDA_JAVDB_BROWSER_URL", "")
	if mode, url := javdbLoginBrowser(); mode != "docker" || url != "http://127.0.0.1:9222" {
		t.Fatalf("docker default url = %s %s", mode, url)
	}
}
