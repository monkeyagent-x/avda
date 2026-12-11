// Package javdb contains the authentication/session boundary for JavDB.
//
// This package authenticates against the JavDB App API via javdb-cli/sdk.
// App API JWT tokens are held in memory and may be persisted only as an
// encrypted vault payload. No operation in this package logs or returns tokens
// or raw response bodies.
package javdb
