package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestOpenDropsLegacyTaskTablesWithoutImportingRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`CREATE TABLE tasks(id TEXT PRIMARY KEY, status TEXT NOT NULL)`,
		`CREATE TABLE task_steps(id TEXT PRIMARY KEY, task_id TEXT NOT NULL)`,
		`CREATE TABLE task_events(id INTEGER PRIMARY KEY, task_id TEXT NOT NULL)`,
		`CREATE TABLE app_migrations(version INTEGER PRIMARY KEY)`,
		`INSERT INTO tasks(id,status) VALUES('legacy-task','pending')`,
	} {
		if _, err = db.Exec(statement); err != nil {
			db.Close()
			t.Fatal(err)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}

	state, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()

	for _, table := range []string{"tasks", "task_steps", "task_events", "app_migrations"} {
		var exists int
		if err = state.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if exists != 0 {
			t.Errorf("legacy table %q was retained", table)
		}
	}
}

func TestOpenAddsOperationOwnerColumnBeforeCreatingItsIndex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pre-owner-column.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE operations (
		id TEXT PRIMARY KEY,
		kind TEXT NOT NULL,
		status TEXT NOT NULL,
		media_key TEXT NOT NULL DEFAULT '',
		workflow_candidate_id TEXT NOT NULL DEFAULT '',
		inbox_closed_at TEXT NOT NULL DEFAULT '',
		group_id TEXT NOT NULL DEFAULT '',
		retry_of TEXT NOT NULL DEFAULT '',
		idempotency_key TEXT NOT NULL DEFAULT '',
		input_json TEXT NOT NULL,
		result_json TEXT NOT NULL DEFAULT '',
		progress_json TEXT NOT NULL DEFAULT '',
		error_code TEXT NOT NULL DEFAULT '',
		error_message TEXT NOT NULL DEFAULT '',
		attempts INTEGER NOT NULL DEFAULT 0,
		max_attempts INTEGER NOT NULL DEFAULT 3,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	);
	CREATE TABLE operation_events (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		operation_id TEXT NOT NULL,
		type TEXT NOT NULL,
		message TEXT NOT NULL,
		created_at TEXT NOT NULL
	);`)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}

	state, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()

	var hasOwnerColumn, hasOwnerIndex int
	if err = state.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('operations') WHERE name='work_context_id'`).Scan(&hasOwnerColumn); err != nil {
		t.Fatal(err)
	}
	if err = state.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='operations_work_context'`).Scan(&hasOwnerIndex); err != nil {
		t.Fatal(err)
	}
	if hasOwnerColumn != 1 || hasOwnerIndex != 1 {
		t.Fatalf("owner schema was not initialized in order: column=%d index=%d", hasOwnerColumn, hasOwnerIndex)
	}
}
