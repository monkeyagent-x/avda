package files

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAcquireStagingLockBoundsShardFilesAndRejectsSameKey(t *testing.T) {
	stageDir := filepath.Join(t.TempDir(), ".avda-staging")
	if err := os.MkdirAll(stageDir, 0700); err != nil {
		t.Fatal(err)
	}
	stages, err := os.Open(stageDir)
	if err != nil {
		t.Fatal(err)
	}
	defer stages.Close()

	busyErr := errors.New("busy")
	release, err := acquireStagingLock(stages, "task-same", busyErr)
	if err != nil {
		t.Fatalf("first acquire failed: %v", err)
	}
	if _, err := acquireStagingLock(stages, "task-same", busyErr); !errors.Is(err, busyErr) {
		t.Fatalf("expected busyErr for same key, got %v", err)
	}
	release()
	// Re-acquire after release must succeed.
	release2, err := acquireStagingLock(stages, "task-same", busyErr)
	if err != nil {
		t.Fatalf("re-acquire after release failed: %v", err)
	}
	release2()

	// Acquiring 200 distinct keys must never create more than stagingLockShards files.
	for i := 0; i < 200; i++ {
		rel, err := acquireStagingLock(stages, fmt.Sprintf("work-%d", i), busyErr)
		if err != nil {
			t.Fatalf("acquire work-%d failed: %v", i, err)
		}
		rel()
	}
	entries, err := os.ReadDir(stageDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) > stagingLockShards {
		t.Fatalf("expected at most %d shard lock files, got %d", stagingLockShards, len(entries))
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "shard-") || !strings.HasSuffix(entry.Name(), ".lock") {
			t.Fatalf("unexpected lock filename: %q", entry.Name())
		}
	}
}
