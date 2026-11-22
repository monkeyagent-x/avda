package javdb

import "context"

// BrowserInput describes one narrowly-scoped user interaction with the
// dedicated JavDB login tab. Printable input is sent as text; key carries a
// DOM KeyboardEvent.key name such as Enter, Tab, or Backspace.
type BrowserInput struct {
	Type string  `json:"type"`
	X    float64 `json:"x,omitempty"`
	Y    float64 `json:"y,omitempty"`
	Text string  `json:"text,omitempty"`
	Key  string  `json:"key,omitempty"`
}

// InteractiveBrowserSession extends the authenticated request boundary with
// the minimal controls needed to complete a login in a remote headless
// Chromium instance. Screenshot and input routes must be protected by the
// application's normal admin and secure-transport checks.
type InteractiveBrowserSession interface {
	BrowserSession
	NavigateLogin(ctx context.Context) error
	Screenshot(ctx context.Context) ([]byte, error)
	Input(ctx context.Context, input BrowserInput) error
}
