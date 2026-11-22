package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestIntegrationCredentialPersistenceAndLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credentials.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}

	first := []byte{0, 1, 2, 3, 255}
	if err = s.SaveIntegrationCredential("javdb.cookie", first); err != nil {
		t.Fatal(err)
	}
	first[0] = 99 // the store must have persisted its own copy
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}

	// Opening the same database again exercises persistence across restarts.
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.LoadIntegrationCredential("javdb.cookie")
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0, 1, 2, 3, 255}
	if !slices.Equal(got, want) {
		t.Fatalf("loaded ciphertext=%v, want %v", got, want)
	}

	// Returned bytes are caller-owned too.
	got[0] = 88
	got, err = s.LoadIntegrationCredential("javdb.cookie")
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("mutating returned blob changed stored value: got=%v err=%v", got, err)
	}

	replacement := []byte("replacement encrypted blob")
	if err = s.SaveIntegrationCredential("javdb.cookie", replacement); err != nil {
		t.Fatal(err)
	}
	got, err = s.LoadIntegrationCredential("javdb.cookie")
	if err != nil || !slices.Equal(got, replacement) {
		t.Fatalf("replace did not take effect: got=%q err=%v", got, err)
	}

	if err = s.DeleteIntegrationCredential("javdb.cookie"); err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteIntegrationCredential("javdb.cookie"); err != nil {
		t.Fatalf("repeated delete should be harmless: %v", err)
	}
	if _, err = s.LoadIntegrationCredential("javdb.cookie"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("load after delete error=%v, want sql.ErrNoRows", err)
	}
	if _, err = s.LoadIntegrationCredential("missing"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("load missing error=%v, want sql.ErrNoRows", err)
	}
}

func TestIntegrationCredentialTableIsAddedToExistingDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL)"); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}

	// Open runs the idempotent schema migration against databases created by
	// earlier versions, where this table did not exist yet.
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.SaveIntegrationCredential("javdb.cookie", []byte("ciphertext")); err != nil {
		t.Fatalf("credential table was not migrated into the existing database: %v", err)
	}
}

func TestIntegrationCredentialValidation(t *testing.T) {
	s := openTest(t)
	for _, name := range []string{"", "../cookie", "name with spaces", "名", strings.Repeat("a", maxIntegrationCredentialName+1)} {
		if err := s.SaveIntegrationCredential(name, []byte("ciphertext")); err == nil {
			t.Errorf("SaveIntegrationCredential(%q) succeeded for invalid name", name)
		}
		if _, err := s.LoadIntegrationCredential(name); err == nil {
			t.Errorf("LoadIntegrationCredential(%q) succeeded for invalid name", name)
		}
		if err := s.DeleteIntegrationCredential(name); err == nil {
			t.Errorf("DeleteIntegrationCredential(%q) succeeded for invalid name", name)
		}
	}

	for _, ciphertext := range [][]byte{nil, {}, make([]byte, maxIntegrationCredentialCiphertext+1)} {
		if err := s.SaveIntegrationCredential("javdb.cookie", ciphertext); err == nil {
			t.Errorf("SaveIntegrationCredential accepted ciphertext length %d", len(ciphertext))
		}
	}

	max := make([]byte, maxIntegrationCredentialCiphertext)
	if err := s.SaveIntegrationCredential("javdb.cookie", max); err != nil {
		t.Fatalf("maximum permitted ciphertext rejected: %v", err)
	}
}

func TestIntegrationCredentialAndModePreferenceChangeAtomically(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal("could not open integration preference database")
	}
	defer s.Close()
	if err := s.SaveIntegrationCredentialWithPreference("javdb_cookie", []byte("encrypted-cookie"), "javdb_auth_mode", "imported_cookie"); err != nil {
		t.Fatal("could not atomically save credential and selected mode")
	}
	mode, err := s.IntegrationPreference("javdb_auth_mode")
	if err != nil || mode != "imported_cookie" {
		t.Fatalf("selected mode=%q err=%v", mode, err)
	}
	if err := s.DeleteIntegrationCredentialAndPreference("javdb_cookie", "javdb_auth_mode"); err != nil {
		t.Fatal("could not atomically clear credential and mode")
	}
	if _, err := s.LoadIntegrationCredential("javdb_cookie"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("credential remains after clear: %v", err)
	}
	if _, err := s.IntegrationPreference("javdb_auth_mode"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("auth mode remains after clear: %v", err)
	}
}
