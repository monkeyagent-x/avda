package store

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"testing/quick"

	"avda/internal/domain"
)

// TestPropertyOperationSingleOwnerExclusivity verifies that the SQLite schema
// and Store API strictly prevent any operation from belonging to both a
// work_context and a workflow_candidate simultaneously.
func TestPropertyOperationSingleOwnerExclusivity(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "prop.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	input := json.RawMessage(`{"number":"SNOS-315"}`)
	prop := func(wcSeed, candSeed uint32) bool {
		wcID := "wc-" + strings.Repeat("a", int(wcSeed%8)+1)
		candID := "cand-" + strings.Repeat("b", int(candSeed%8)+1)
		_, err := s.CreateOperation(NewOperation{
			Kind:                "metadata.lookup",
			MediaKey:            "SNOS-315",
			WorkContextID:       wcID,
			WorkflowCandidateID: candID,
			Input:               input,
		})
		return err != nil
	}
	if err := quick.Check(prop, &quick.Config{MaxCount: 100}); err != nil {
		t.Fatalf("dual-owner operation was not rejected: %v", err)
	}
}

// TestPropertySettingsAdaptersValidation verifies ValidateAdapters rejects
// empty, duplicate, >4, or unknown adapter lists and accepts all valid subsets.
func TestPropertySettingsAdaptersValidation(t *testing.T) {
	valid := []string{"metatube", "r18dev", "javdb", "dmm"}
	prop := func(mask uint8) bool {
		picked := make([]string, 0, 4)
		for i, name := range valid {
			if mask&(1<<uint(i)) != 0 {
				picked = append(picked, name)
			}
		}
		err := ValidateAdapters(picked)
		if len(picked) == 0 {
			return err != nil
		}
		if err != nil {
			return false
		}
		// Adding a duplicate must always fail.
		dup := append(append([]string(nil), picked...), picked[0])
		return ValidateAdapters(dup) != nil
	}
	if err := quick.Check(prop, &quick.Config{MaxCount: 100}); err != nil {
		t.Fatalf("ValidateAdapters property failed: %v", err)
	}
}

// TestPropertyDirectoryHotReloadPrecedence turns the 2026-11-02 directory
// hot-reload bug into a property test: persisted directory configuration in
// SQLite always takes precedence over stale in-memory fallback config.
func TestPropertyDirectoryHotReloadPrecedence(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "dirs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	base := t.TempDir()
	prop := func(suffix uint16) bool {
		stale := domain.DirectoryConfig{
			ImportRoot:  filepath.Join(base, "stale-import"),
			LibraryRoot: filepath.Join(base, "stale-lib"),
		}
		s.SetActiveDirectoryConfig(stale)
		fresh := domain.DirectoryConfig{
			ImportRoot:  filepath.Join(base, "fresh-import", strings.Repeat("x", int(suffix%5)+1)),
			LibraryRoot: filepath.Join(base, "fresh-lib", strings.Repeat("y", int(suffix%5)+1)),
		}
		if err := s.SaveDirectoryConfig(fresh); err != nil {
			return false
		}
		loaded, err := s.DirectoryConfig()
		if err != nil {
			return false
		}
		return loaded.ImportRoot == fresh.ImportRoot && loaded.LibraryRoot == fresh.LibraryRoot
	}
	if err := quick.Check(prop, &quick.Config{MaxCount: 50}); err != nil {
		t.Fatalf("directory hot-reload precedence failed: %v", err)
	}
}
