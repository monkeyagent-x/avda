package javdb

import (
	"context"
	"testing"
	"time"
)

func TestJavDBRequestsWaitForTheConfiguredInterval(t *testing.T) {
	m, err := NewSessionManager(0)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	m.requestInterval = 40 * time.Millisecond

	if !m.acquire(context.Background()) {
		t.Fatal("first acquire failed")
	}
	m.release()

	start := time.Now()
	if !m.acquire(context.Background()) {
		t.Fatal("second acquire failed")
	}
	m.release()
	if waited := time.Since(start); waited < 30*time.Millisecond {
		t.Fatalf("second request waited %s, want at least the configured interval", waited)
	}
}
