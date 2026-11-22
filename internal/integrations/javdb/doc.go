// Package javdb contains the authentication/session boundary for JavDB.
//
// This package supports importing an existing Cookie header (or a copied cURL
// request containing one) and using an exclusive browser session backend.
// Imported credentials are held in memory and may be persisted only as an
// encrypted vault payload. No operation in this package logs or returns
// cookie values, tokens, or raw response bodies.
//
// A BrowserSession implementation represents one persistent Chromium profile.
// Its backend must acquire an operating-system-level exclusive lock for the
// profile before exposing the session, keep that lock for the lifetime of the
// object, and release it from Close. Chromium and other AVDA instances must
// never open the same profile concurrently. This package serializes HTTP calls
// made through one browser-session object; the chromium subpackage supplies a
// concrete backend and holds the profile lock across processes.
//
// Search reads the JavDB result page through that same active session and
// returns a bounded, sanitized candidate list. Collection reads and removal
// require a user-supplied exact video URL and list ID; removal is followed by
// a readback before it is reported as successful.
package javdb
