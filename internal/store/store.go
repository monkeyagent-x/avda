package store

import (
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"avda/internal/domain"
	"avda/internal/metadata"
	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string
var ErrConflict = errors.New("state conflict")

type Store struct {
	db            *sql.DB
	path          string
	lock          *os.File
	pathsMu       sync.RWMutex
	activeDirs    domain.DirectoryConfig
	maintenanceMu sync.Mutex
}

func (s *Store) SetActiveDirectoryConfig(value domain.DirectoryConfig) {
	s.pathsMu.Lock()
	s.activeDirs = value
	s.pathsMu.Unlock()
}

func (s *Store) ActiveDirectoryConfig() domain.DirectoryConfig {
	s.pathsMu.RLock()
	defer s.pathsMu.RUnlock()
	return s.activeDirs
}

func stamp() string { return time.Now().UTC().Format(time.RFC3339Nano) }
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf("another AVDA instance owns this database: %w", err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		lock.Close()
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, path: path, lock: lock}
	startupSQL := []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA foreign_keys=ON",
		"PRAGMA synchronous=NORMAL",
		"PRAGMA cache_size=-16000",
		"PRAGMA temp_store=MEMORY",
		"PRAGMA busy_timeout=5000",
		schema,
		"DROP TABLE IF EXISTS work_context_operations",
	}
	for _, q := range startupSQL {
		if _, err = db.Exec(q); err != nil {
			s.Close()
			return nil, err
		}
	}
	if err = dropLegacyTaskTables(db); err != nil {
		s.Close()
		return nil, err
	}
	columnMigrations := []struct{ table, name, def string }{
		{"release_items", "actors_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"release_items", "gallery_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"release_items", "gallery_checked_at", "TEXT NOT NULL DEFAULT ''"},
		{"release_items", "media_links_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"release_items", "media_checked_at", "TEXT NOT NULL DEFAULT ''"},
		{"operations", "progress_json", "TEXT NOT NULL DEFAULT ''"},
		{"operations", "work_context_id", "TEXT REFERENCES work_contexts(id) ON DELETE SET NULL"},
		{"operations", "workflow_candidate_id", "TEXT NOT NULL DEFAULT ''"},
		{"operations", "inbox_closed_at", "TEXT NOT NULL DEFAULT ''"},
		{"workflow_runs", "source", "TEXT NOT NULL DEFAULT ''"},
		{"workflow_runs", "directory_config_json", "TEXT NOT NULL DEFAULT ''"},
		{"workflow_runs", "progress_message", "TEXT NOT NULL DEFAULT ''"},
		{"workflow_runs", "next_check_at", "TEXT NOT NULL DEFAULT ''"},
		{"workflow_aria2_events", "source_root_id", "TEXT NOT NULL DEFAULT ''"},
		{"workflow_aria2_events", "source_path", "TEXT NOT NULL DEFAULT ''"},
		{"workflow_candidates", "source_root_id", "TEXT NOT NULL DEFAULT ''"},
		{"workflow_candidates", "release_item_id", "TEXT NOT NULL DEFAULT ''"},
		{"workflow_candidates", "release_item_title", "TEXT NOT NULL DEFAULT ''"},
		{"workflow_candidates", "overrides_json", "TEXT NOT NULL DEFAULT '{}'"},
		{"workflow_candidates", "retry_count", "INTEGER NOT NULL DEFAULT 0"},
		{"workflow_candidates", "step_attempts_json", "TEXT NOT NULL DEFAULT '{}'"},
		{"workflow_candidates", "review_accepted_step", "TEXT NOT NULL DEFAULT ''"},
		{"release_subscriptions", "workflow_id", "TEXT NOT NULL DEFAULT ''"},
		{"release_subscriptions", "external_provider", "TEXT NOT NULL DEFAULT ''"},
		{"release_subscriptions", "external_type", "TEXT NOT NULL DEFAULT ''"},
		{"release_subscriptions", "external_id", "TEXT NOT NULL DEFAULT ''"},
	}
	for _, col := range columnMigrations {
		if err = ensureColumn(db, col.table, col.name, col.def); err != nil {
			s.Close()
			return nil, err
		}
	}
	postMigrationDDL := []string{
		`CREATE INDEX IF NOT EXISTS operations_workflow_candidate ON operations(workflow_candidate_id,status,updated_at DESC)`,
		`CREATE INDEX IF NOT EXISTS operations_work_context ON operations(work_context_id,updated_at DESC)`,
		`CREATE TRIGGER IF NOT EXISTS operations_owner_insert BEFORE INSERT ON operations
			WHEN NEW.work_context_id IS NOT NULL AND NEW.workflow_candidate_id!=''
			BEGIN SELECT RAISE(ABORT,'operation has multiple owners'); END`,
		`CREATE TRIGGER IF NOT EXISTS operations_owner_update BEFORE UPDATE OF work_context_id,workflow_candidate_id ON operations
			WHEN NEW.work_context_id IS NOT NULL AND NEW.workflow_candidate_id!=''
			BEGIN SELECT RAISE(ABORT,'operation has multiple owners'); END`,
		`CREATE INDEX IF NOT EXISTS release_subscriptions_workflow ON release_subscriptions(workflow_id,enabled)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS release_subscriptions_external_identity ON release_subscriptions(external_provider,external_type,external_id) WHERE external_id!=''`,
		`CREATE UNIQUE INDEX IF NOT EXISTS workflow_candidates_release_item ON workflow_candidates(workflow_id,release_item_id) WHERE release_item_id!=''`,
	}
	for _, ddl := range postMigrationDDL {
		if _, err = db.Exec(ddl); err != nil {
			s.Close()
			return nil, err
		}
	}
	// Work interrupted during shutdown is retained for explicit review. Reads
	// and writes from different operation types may have different retry rules.
	interruptedAt := stamp()
	if _, err = db.Exec(`UPDATE rescrape_batch_items
		SET status=CASE WHEN status='running' THEN 'failed' ELSE status END,
			error_code=CASE WHEN status='running' THEN 'interrupted' ELSE error_code END,
			error_message=CASE WHEN status='running' THEN '服务重启时处理被中断' ELSE error_message END,
			apply_status=CASE WHEN apply_status='running' THEN 'failed' ELSE apply_status END,
			apply_error_code=CASE WHEN apply_status='running' THEN 'interrupted' ELSE apply_error_code END,
			apply_error_message=CASE WHEN apply_status='running' THEN '服务重启时应用被中断' ELSE apply_error_message END,
			updated_at=?
		WHERE operation_id IN (SELECT id FROM operations WHERE kind IN ('library.rescrape_batch_preview','library.rescrape_batch_apply') AND status IN ('pending','running'))
		  AND (status='running' OR apply_status='running')`, interruptedAt); err != nil {
		s.Close()
		return nil, err
	}
	if _, err = db.Exec(`UPDATE operations
		SET status='needs_review',error_code='interrupted',error_message='服务重启时批量操作被中断；可重试未完成作品',updated_at=?
		WHERE kind IN ('library.rescrape_batch_preview','library.rescrape_batch_apply') AND status IN ('pending','running')`, interruptedAt); err != nil {
		s.Close()
		return nil, err
	}
	if _, err = db.Exec("UPDATE operations SET status='failed',error_code='interrupted',error_message='服务重启时操作被中断；请核对后重新发起',updated_at=? WHERE status IN ('pending','running')", interruptedAt); err != nil {
		s.Close()
		return nil, err
	}
	if _, err = db.Exec(`INSERT INTO operation_events(operation_id,type,message,created_at)
		SELECT id,'interrupted','服务重启时操作被中断；请核对后重新发起',? FROM operations WHERE error_code='interrupted' AND updated_at=?`, interruptedAt, interruptedAt); err != nil {
		s.Close()
		return nil, err
	}
	if err = s.EnsureDefaultReleaseList(); err != nil {
		s.Close()
		return nil, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func ensureColumn(db *sql.DB, table, column, definition string) error {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, typ string
		var defaultValue any
		if err = rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &primaryKey); err != nil {
			rows.Close()
			return err
		}
		if name == column {
			found = true
		}
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if found {
		return nil
	}
	_, err = db.Exec("ALTER TABLE " + table + " ADD COLUMN " + column + " " + definition)
	return err
}

func dropLegacyTaskTables(db *sql.DB) error {
	for _, table := range []string{"task_events", "task_steps", "tasks", "app_migrations"} {
		if _, err := db.Exec("DROP TABLE IF EXISTS " + table); err != nil {
			return fmt.Errorf("drop obsolete %s table: %w", table, err)
		}
	}
	return nil
}

func (s *Store) withTx(fn func(*sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func queryAll[T any](db *sql.DB, query string, scan func(*sql.Rows) (T, error), args ...any) ([]T, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]T, 0)
	for rows.Next() {
		item, err := scan(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) Close() error {
	err := s.db.Close()
	syscall.Flock(int(s.lock.Fd()), syscall.LOCK_UN)
	s.lock.Close()
	return err
}
func ValidateAdapters(a []string) error {
	if len(a) < 1 || len(a) > 4 {
		return errors.New("请选择一到四个元数据来源")
	}
	seen := map[string]bool{}
	for _, v := range a {
		if (v != "metatube" && v != "r18dev" && v != "javdb" && v != "dmm") || seen[v] {
			return errors.New("元数据服务无效或重复")
		}
		seen[v] = true
	}
	return nil
}
func (s *Store) Settings() (domain.Settings, error) {
	var raw string
	err := s.db.QueryRow("SELECT value FROM settings WHERE key='app'").Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Settings{EnabledAdapters: []string{"metatube", "javdb", "dmm", "r18dev"}, DirectoryLayout: "actor", MaxAttempts: 3, Processing: DefaultProcessingSettings(), Runtime: DefaultRuntimeSettings(), ReleaseWatch: DefaultReleaseWatchSettings(), DatabaseMaintenance: DefaultDatabaseMaintenanceSettings(), ImageCache: DefaultImageCacheSettings()}, nil
	}
	var v domain.Settings
	if err == nil {
		err = json.Unmarshal([]byte(raw), &v)
	}
	if err == nil {
		var saved map[string]json.RawMessage
		if json.Unmarshal([]byte(raw), &saved) == nil {
			if cacheRaw, exists := saved["image_cache"]; !exists || string(cacheRaw) == "null" {
				v.ImageCache = DefaultImageCacheSettings()
			} else {
				defaults := DefaultImageCacheSettings()
				var cacheFields map[string]json.RawMessage
				if json.Unmarshal(cacheRaw, &cacheFields) == nil {
					if _, ok := cacheFields["memory_enabled"]; !ok {
						v.ImageCache.MemoryEnabled = defaults.MemoryEnabled
					}
					if _, ok := cacheFields["disk_enabled"]; !ok {
						v.ImageCache.DiskEnabled = defaults.DiskEnabled
					}
					if _, ok := cacheFields["stale_on_error"]; !ok {
						v.ImageCache.StaleOnError = defaults.StaleOnError
					}
				}
			}
			maintenanceRaw, hasMaintenance := saved["database_maintenance"]
			if !hasMaintenance || string(maintenanceRaw) == "null" {
				v.DatabaseMaintenance = DefaultDatabaseMaintenanceSettings()
			} else {
				var maintenanceFields map[string]json.RawMessage
				if json.Unmarshal(maintenanceRaw, &maintenanceFields) == nil {
					if _, hasAutomaticSetting := maintenanceFields["automatic_cleanup_enabled"]; !hasAutomaticSetting {
						v.DatabaseMaintenance.AutomaticCleanupEnabled = true
					}
					if _, hasCompactionSetting := maintenanceFields["automatic_compaction_enabled"]; !hasCompactionSetting {
						v.DatabaseMaintenance.AutomaticCompactionEnabled = true
					}
				}
			}
		}
		seen := map[string]bool{}
		migrated := make([]string, 0, len(v.EnabledAdapters))
		for _, adapter := range v.EnabledAdapters {
			if adapter == "javinizer" {
				adapter = "r18dev"
			}
			if (adapter == "metatube" || adapter == "r18dev" || adapter == "javdb" || adapter == "dmm") && !seen[adapter] {
				seen[adapter] = true
				migrated = append(migrated, adapter)
			}
		}
		if len(migrated) == 0 {
			migrated = []string{"metatube", "javdb", "dmm", "r18dev"}
		}
		v.EnabledAdapters = migrated
		v.Processing = NormalizeProcessingSettings(v.Processing)
		v.Runtime = NormalizeRuntimeSettings(v.Runtime)
		v.ReleaseWatch = NormalizeReleaseWatchSettings(v.ReleaseWatch)
		v.DatabaseMaintenance = NormalizeDatabaseMaintenanceSettings(v.DatabaseMaintenance)
		v.ImageCache = NormalizeImageCacheSettings(v.ImageCache)
	}
	return v, err
}
func (s *Store) SaveSettings(v domain.Settings) error {
	raw, err := encodeSettings(v)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("INSERT INTO settings(key,value) VALUES('app',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", string(raw))
	return err
}

func encodeSettings(v domain.Settings) ([]byte, error) {
	if err := ValidateAdapters(v.EnabledAdapters); err != nil {
		return nil, err
	}
	if v.DirectoryLayout != "actor" && v.DirectoryLayout != "identity" {
		return nil, errors.New("目录模式无效")
	}
	if v.MaxAttempts < 1 || v.MaxAttempts > 10 {
		return nil, errors.New("尝试次数必须在 1 到 10 之间")
	}
	v.Processing = NormalizeProcessingSettings(v.Processing)
	if err := ValidateProcessingSettings(v.Processing); err != nil {
		return nil, err
	}
	v.Runtime = NormalizeRuntimeSettings(v.Runtime)
	if err := ValidateRuntimeSettings(v.Runtime); err != nil {
		return nil, err
	}
	v.ReleaseWatch = NormalizeReleaseWatchSettings(v.ReleaseWatch)
	if err := ValidateReleaseWatchSettings(v.ReleaseWatch); err != nil {
		return nil, err
	}
	v.DatabaseMaintenance = NormalizeDatabaseMaintenanceSettings(v.DatabaseMaintenance)
	if err := ValidateDatabaseMaintenanceSettings(v.DatabaseMaintenance); err != nil {
		return nil, err
	}
	v.ImageCache = NormalizeImageCacheSettings(v.ImageCache)
	if err := ValidateImageCacheSettings(v.ImageCache); err != nil {
		return nil, err
	}
	return json.Marshal(v)
}
func validateOverrides(identity string, overrides map[string]metadata.Override) error {
	if len(overrides) > 20 {
		return errors.New("人工字段过多")
	}
	known := map[string]bool{"number": true, "title": true, "description": true, "release_date": true, "runtime": true, "director": true, "maker": true, "label": true, "series": true, "actors": true, "genres": true, "cover_url": true, "poster_url": true, "screenshots": true, "media_links": true, "rating": true}
	values := map[string]any{}
	for k, v := range overrides {
		if !known[k] {
			return errors.New("人工字段无效")
		}
		values[k] = v.Value
		if k == "number" {
			n, ok := v.Value.(string)
			if !ok || metadata.NormalizeNumber(n) != identity {
				return errors.New("人工编号不能改变作品身份")
			}
		}
	}
	b, err := json.Marshal(values)
	if err != nil {
		return errors.New("人工字段无效")
	}
	var m metadata.Metadata
	if json.Unmarshal(b, &m) != nil {
		return errors.New("人工字段类型无效")
	}
	return nil
}
