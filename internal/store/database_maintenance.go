package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type DatabaseMaintenanceStats struct {
	DatabaseFile                  string                `json:"database_file"`
	DatabaseBytes                 int64                 `json:"database_bytes"`
	WALBytes                      int64                 `json:"wal_bytes"`
	PageCount                     int64                 `json:"page_count"`
	PageSize                      int64                 `json:"page_size"`
	FreePages                     int64                 `json:"free_pages"`
	EstimatedReclaimableBytes     int64                 `json:"estimated_reclaimable_bytes"`
	LastCleanupAttemptAt          string                `json:"last_cleanup_attempt_at,omitempty"`
	LastCleanupAt                 string                `json:"last_cleanup_at,omitempty"`
	LastCleanupSource             string                `json:"last_cleanup_source,omitempty"`
	LastCleanupError              string                `json:"last_cleanup_error,omitempty"`
	LastAutomaticCleanupAttemptAt string                `json:"last_automatic_cleanup_attempt_at,omitempty"`
	LastAutomaticCleanupAt        string                `json:"last_automatic_cleanup_at,omitempty"`
	LastAutomaticRetentionDays    int                   `json:"last_automatic_cleanup_retention_days"`
	LastCleanupResult             *HistoryCleanupResult `json:"last_cleanup_result,omitempty"`
	LastCompactionAt              string                `json:"last_compaction_at,omitempty"`
	LastCompactionAttemptAt       string                `json:"last_compaction_attempt_at,omitempty"`
	LastCompactionBeforeBytes     int64                 `json:"last_compaction_before_bytes"`
	LastCompactionAfterBytes      int64                 `json:"last_compaction_after_bytes"`
	LastCompactionBackup          string                `json:"last_compaction_backup,omitempty"`
	LastCompactionError           string                `json:"last_compaction_error,omitempty"`
}

type HistoryCleanupPreview struct {
	RetentionDays            int    `json:"retention_days"`
	Cutoff                   string `json:"cutoff"`
	Operations               int    `json:"operations"`
	OperationEvents          int    `json:"operation_events"`
	WorkflowRuns             int    `json:"workflow_runs"`
	WorkflowCandidates       int    `json:"workflow_candidates"`
	WorkflowVersions         int    `json:"workflow_versions"`
	WorkflowScanObservations int    `json:"workflow_scan_observations"`
	WorkflowAria2Events      int    `json:"workflow_aria2_events"`
}

type HistoryCleanupResult struct {
	HistoryCleanupPreview
	Source      string `json:"source"`
	CompletedAt string `json:"completed_at"`
}

type DatabaseCompactionResult struct {
	BeforeBytes int64  `json:"before_bytes"`
	AfterBytes  int64  `json:"after_bytes"`
	FreedBytes  int64  `json:"freed_bytes"`
	BackupFile  string `json:"backup_file"`
	CompletedAt string `json:"completed_at"`
}

type maintenanceState struct {
	lastCleanupAttemptAt          string
	lastCleanupAt                 string
	lastCleanupSource             string
	lastCleanupResultJSON         string
	lastCleanupError              string
	lastAutomaticCleanupAttemptAt string
	lastAutomaticCleanupAt        string
	lastAutomaticRetentionDays    int
	lastCompactionAt              string
	lastCompactionAttemptAt       string
	lastCompactionBeforeBytes     int64
	lastCompactionAfterBytes      int64
	lastCompactionBackupName      string
	lastCompactionError           string
}

type cleanupQuerier interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

type cleanupPlan struct {
	preview        HistoryCleanupPreview
	operationIDs   []string
	workflowRunIDs []string
	candidateIDs   []string
	aria2EventIDs  []string
}

func (s *Store) PreviewHistoryCleanup(retentionDays int) (HistoryCleanupPreview, error) {
	if err := validateRetentionDays(retentionDays); err != nil {
		return HistoryCleanupPreview{}, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return HistoryCleanupPreview{}, err
	}
	defer tx.Rollback()
	plan, err := buildCleanupPlan(tx, retentionDays)
	if err != nil {
		return HistoryCleanupPreview{}, err
	}
	if err = tx.Commit(); err != nil {
		return HistoryCleanupPreview{}, err
	}
	return plan.preview, nil
}

func validateRetentionDays(days int) error {
	if days < 30 || days > 3650 {
		return errors.New("历史保留天数必须在 30 到 3650 天之间")
	}
	return nil
}

func buildCleanupPlan(q cleanupQuerier, retentionDays int) (cleanupPlan, error) {
	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays).Format(time.RFC3339Nano)
	plan := cleanupPlan{preview: HistoryCleanupPreview{RetentionDays: retentionDays, Cutoff: cutoff}}
	var err error
	if plan.workflowRunIDs, err = selectStrings(q, `SELECT r.id FROM workflow_runs r
		WHERE r.source!='actor_directory_audit' AND r.status IN ('succeeded','failed','cancelled')
		AND julianday(CASE WHEN r.finished_at='' THEN r.updated_at ELSE r.finished_at END)<julianday(?)
		AND NOT EXISTS(SELECT 1 FROM workflow_candidates c WHERE c.run_id=r.id
			AND c.status NOT IN ('succeeded','failed','cancelled','skipped'))
		AND NOT EXISTS(SELECT 1 FROM workflow_candidates c JOIN operations o
			ON o.workflow_candidate_id=c.id
			WHERE c.run_id=r.id AND o.status NOT IN ('succeeded','failed','cancelled'))
		AND NOT EXISTS(SELECT 1 FROM workflow_aria2_events e WHERE e.run_id=r.id AND e.status='pending')
		ORDER BY r.id`, cutoff); err != nil {
		return cleanupPlan{}, err
	}
	plan.preview.WorkflowRuns = len(plan.workflowRunIDs)
	if err = q.QueryRow(`SELECT COUNT(*) FROM workflow_versions v JOIN workflows w ON w.id=v.workflow_id
		WHERE v.version<w.version AND julianday(v.created_at)<julianday(?)
		AND NOT EXISTS(SELECT 1 FROM workflow_runs r WHERE r.workflow_id=v.workflow_id AND r.workflow_version=v.version)`, cutoff).Scan(&plan.preview.WorkflowVersions); err != nil {
		return cleanupPlan{}, err
	}
	if err = q.QueryRow(`SELECT COUNT(*) FROM workflow_scan_observations o
		WHERE julianday(o.last_seen_at)<julianday(?)
		AND NOT EXISTS(SELECT 1 FROM workflow_runs r WHERE r.workflow_id=o.workflow_id AND r.status IN ('pending','running'))`, cutoff).Scan(&plan.preview.WorkflowScanObservations); err != nil {
		return cleanupPlan{}, err
	}
	if len(plan.workflowRunIDs) > 0 {
		if plan.candidateIDs, err = selectStringsIn(q, `SELECT id FROM workflow_candidates WHERE run_id IN (%s)`, plan.workflowRunIDs); err != nil {
			return cleanupPlan{}, err
		}
		if plan.aria2EventIDs, err = selectStringsIn(q, `SELECT id FROM workflow_aria2_events WHERE run_id IN (%s)`, plan.workflowRunIDs); err != nil {
			return cleanupPlan{}, err
		}
		plan.preview.WorkflowCandidates = len(plan.candidateIDs)
		plan.preview.WorkflowAria2Events = len(plan.aria2EventIDs)
		if plan.operationIDs, err = selectStringsIn(q, `SELECT o.id FROM operations o
			WHERE o.workflow_candidate_id IN (SELECT c.id FROM workflow_candidates c WHERE c.run_id IN (%s))`, plan.workflowRunIDs); err != nil {
			return cleanupPlan{}, err
		}
	}

	cutoff = plan.preview.Cutoff
	standaloneIDs, err := eligibleStandaloneOperations(q, cutoff)
	if err != nil {
		return cleanupPlan{}, err
	}
	plan.operationIDs = append(plan.operationIDs, standaloneIDs...)
	plan.operationIDs = uniqueStrings(plan.operationIDs)
	plan.preview.Operations = len(plan.operationIDs)
	plan.preview.OperationEvents, err = countStringsIn(q, `SELECT COUNT(*) FROM operation_events WHERE operation_id IN (%s)`, plan.operationIDs)
	if err != nil {
		return cleanupPlan{}, err
	}
	return plan, nil
}

func eligibleStandaloneOperations(q cleanupQuerier, cutoff string) ([]string, error) {
	rows, err := q.Query(`SELECT id,group_id,retry_of,status,inbox_closed_at,workflow_candidate_id,updated_at FROM operations ORDER BY id`)
	if err != nil {
		return nil, err
	}
	type operationLink struct {
		id, groupID, retryOf, status, inboxClosedAt, workflowCandidateID, updatedAt string
	}
	items := make([]operationLink, 0)
	byID := make(map[string]int)
	for rows.Next() {
		var item operationLink
		if err = rows.Scan(&item.id, &item.groupID, &item.retryOf, &item.status, &item.inboxClosedAt, &item.workflowCandidateID, &item.updatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		byID[item.id] = len(items)
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err = rows.Close(); err != nil {
		return nil, err
	}
	parent := make([]int, len(items))
	for i := range parent {
		parent[i] = i
	}
	var root func(int) int
	root = func(i int) int {
		if parent[i] != i {
			parent[i] = root(parent[i])
		}
		return parent[i]
	}
	union := func(a, b int) {
		ra, rb := root(a), root(b)
		if ra != rb {
			parent[rb] = ra
		}
	}
	for i, item := range items {
		for _, linkedID := range []string{item.groupID, item.retryOf} {
			if linked, ok := byID[linkedID]; ok {
				union(i, linked)
			}
		}
	}
	componentEligible := make(map[int]bool)
	componentSeen := make(map[int]bool)
	for i, item := range items {
		r := root(i)
		eligible := item.workflowCandidateID == "" && item.inboxClosedAt != "" &&
			(item.status == "succeeded" || item.status == "failed" || item.status == "cancelled") &&
			before(item.updatedAt, cutoff)
		if !componentSeen[r] {
			componentSeen[r] = true
			componentEligible[r] = eligible
		} else if !eligible {
			componentEligible[r] = false
		}
	}
	result := make([]string, 0)
	for i, item := range items {
		if componentEligible[root(i)] {
			result = append(result, item.id)
		}
	}
	return result, nil
}

func before(value, cutoff string) bool {
	if value == "" {
		return false
	}
	valueTime, valueErr := time.Parse(time.RFC3339Nano, value)
	cutoffTime, cutoffErr := time.Parse(time.RFC3339Nano, cutoff)
	return valueErr == nil && cutoffErr == nil && valueTime.Before(cutoffTime)
}

func (s *Store) CleanupHistory(retentionDays int, source string) (result HistoryCleanupResult, retErr error) {
	if err := validateRetentionDays(retentionDays); err != nil {
		return HistoryCleanupResult{}, err
	}
	if source != "manual" && source != "automatic" {
		return HistoryCleanupResult{}, errors.New("清理来源无效")
	}
	s.maintenanceMu.Lock()
	defer s.maintenanceMu.Unlock()
	defer func() {
		if retErr != nil {
			s.recordCleanupFailure(stamp(), source, retentionDays, retErr)
		}
	}()

	tx, err := s.db.Begin()
	if err != nil {
		return HistoryCleanupResult{}, err
	}
	defer tx.Rollback()
	plan, err := buildCleanupPlan(tx, retentionDays)
	if err != nil {
		return HistoryCleanupResult{}, err
	}
	completedAt := stamp()
	if len(plan.workflowRunIDs) > 0 {
		if err = execStringsIn(tx, `INSERT OR IGNORE INTO workflow_candidate_fingerprints(workflow_id,fingerprint,release_item_id,archived_at)
			SELECT workflow_id,fingerprint,release_item_id,? FROM workflow_candidates WHERE run_id IN (%s)`, plan.workflowRunIDs, completedAt); err != nil {
			return HistoryCleanupResult{}, err
		}
		if err = execStringsIn(tx, `INSERT OR IGNORE INTO workflow_aria2_dedup(instance_id,gid,workflow_id,archived_at)
			SELECT DISTINCT instance_id,gid,workflow_id,? FROM workflow_aria2_events WHERE run_id IN (%s)`, plan.workflowRunIDs, completedAt); err != nil {
			return HistoryCleanupResult{}, err
		}
	}
	if err = execStringsIn(tx, `DELETE FROM operation_events WHERE operation_id IN (%s)`, plan.operationIDs); err != nil {
		return HistoryCleanupResult{}, err
	}
	if err = execStringsIn(tx, `DELETE FROM operations WHERE id IN (%s)`, plan.operationIDs); err != nil {
		return HistoryCleanupResult{}, err
	}
	if err = execStringsIn(tx, `DELETE FROM workflow_aria2_events WHERE id IN (%s)`, plan.aria2EventIDs); err != nil {
		return HistoryCleanupResult{}, err
	}
	if _, err = tx.Exec(`DELETE FROM workflow_versions WHERE version < (SELECT w.version FROM workflows w WHERE w.id=workflow_versions.workflow_id)
		AND julianday(created_at)<julianday(?)
		AND NOT EXISTS(SELECT 1 FROM workflow_runs r WHERE r.workflow_id=workflow_versions.workflow_id AND r.workflow_version=workflow_versions.version)`, plan.preview.Cutoff); err != nil {
		return HistoryCleanupResult{}, err
	}
	if _, err = tx.Exec(`DELETE FROM workflow_scan_observations
		WHERE julianday(last_seen_at)<julianday(?)
		AND NOT EXISTS(SELECT 1 FROM workflow_runs r WHERE r.workflow_id=workflow_scan_observations.workflow_id AND r.status IN ('pending','running'))`, plan.preview.Cutoff); err != nil {
		return HistoryCleanupResult{}, err
	}
	if err = execStringsIn(tx, `DELETE FROM workflow_candidates WHERE id IN (%s)`, plan.candidateIDs); err != nil {
		return HistoryCleanupResult{}, err
	}
	if err = execStringsIn(tx, `DELETE FROM workflow_runs WHERE id IN (%s)`, plan.workflowRunIDs); err != nil {
		return HistoryCleanupResult{}, err
	}
	if err = execStringsIn(tx, `DELETE FROM work_context_candidates WHERE candidate_id IN (%s)`, plan.candidateIDs); err != nil {
		return HistoryCleanupResult{}, err
	}
	result = HistoryCleanupResult{HistoryCleanupPreview: plan.preview, Source: source, CompletedAt: completedAt}
	raw, err := json.Marshal(result)
	if err != nil {
		return HistoryCleanupResult{}, err
	}
	if _, err = tx.Exec(`UPDATE database_maintenance_state SET last_cleanup_attempt_at=?,last_cleanup_at=?,last_cleanup_source=?,last_cleanup_result_json=?,last_cleanup_error='',
		last_automatic_cleanup_attempt_at=CASE WHEN ?='automatic' THEN ? ELSE last_automatic_cleanup_attempt_at END,
		last_automatic_cleanup_at=CASE WHEN ?='automatic' THEN ? ELSE last_automatic_cleanup_at END,
		last_automatic_cleanup_retention_days=CASE WHEN ?='automatic' THEN ? ELSE last_automatic_cleanup_retention_days END WHERE id=1`, completedAt, completedAt, source, string(raw), source, completedAt, source, completedAt, source, retentionDays); err != nil {
		return HistoryCleanupResult{}, err
	}
	if err = tx.Commit(); err != nil {
		return HistoryCleanupResult{}, err
	}
	return result, nil
}

func (s *Store) recordCleanupFailure(at, source string, retentionDays int, cause error) {
	_, _ = s.db.Exec(`UPDATE database_maintenance_state SET last_cleanup_attempt_at=?,last_cleanup_error=?,
		last_automatic_cleanup_attempt_at=CASE WHEN ?='automatic' THEN ? ELSE last_automatic_cleanup_attempt_at END,
		last_automatic_cleanup_retention_days=CASE WHEN ?='automatic' THEN ? ELSE last_automatic_cleanup_retention_days END WHERE id=1`, at, cause.Error(), source, at, source, retentionDays)
}

func (s *Store) DatabaseMaintenanceStatus() (DatabaseMaintenanceStats, error) {
	status := DatabaseMaintenanceStats{DatabaseFile: filepath.Base(s.path)}
	for _, item := range []struct {
		query  string
		target *int64
	}{{"PRAGMA page_count", &status.PageCount}, {"PRAGMA page_size", &status.PageSize}, {"PRAGMA freelist_count", &status.FreePages}} {
		if err := s.db.QueryRow(item.query).Scan(item.target); err != nil {
			return DatabaseMaintenanceStats{}, err
		}
	}
	if stat, err := os.Stat(s.path); err == nil {
		status.DatabaseBytes = stat.Size()
	} else if !errors.Is(err, os.ErrNotExist) {
		return DatabaseMaintenanceStats{}, err
	}
	if stat, err := os.Stat(s.path + "-wal"); err == nil {
		status.WALBytes = stat.Size()
	} else if !errors.Is(err, os.ErrNotExist) {
		return DatabaseMaintenanceStats{}, err
	}
	status.EstimatedReclaimableBytes = status.PageSize * status.FreePages
	var state maintenanceState
	err := s.db.QueryRow(`SELECT last_cleanup_attempt_at,last_cleanup_at,last_cleanup_source,last_cleanup_result_json,last_cleanup_error,last_automatic_cleanup_attempt_at,last_automatic_cleanup_at,last_automatic_cleanup_retention_days,
		last_compaction_at,last_compaction_attempt_at,last_compaction_before_bytes,last_compaction_after_bytes,last_compaction_backup_name,last_compaction_error
		FROM database_maintenance_state WHERE id=1`).Scan(&state.lastCleanupAttemptAt, &state.lastCleanupAt, &state.lastCleanupSource,
		&state.lastCleanupResultJSON, &state.lastCleanupError, &state.lastAutomaticCleanupAttemptAt, &state.lastAutomaticCleanupAt, &state.lastAutomaticRetentionDays,
		&state.lastCompactionAt, &state.lastCompactionAttemptAt, &state.lastCompactionBeforeBytes, &state.lastCompactionAfterBytes, &state.lastCompactionBackupName, &state.lastCompactionError)
	if err != nil {
		return DatabaseMaintenanceStats{}, err
	}
	status.LastCleanupAttemptAt = state.lastCleanupAttemptAt
	status.LastCleanupAt = state.lastCleanupAt
	status.LastCleanupSource = state.lastCleanupSource
	status.LastCleanupError = state.lastCleanupError
	status.LastAutomaticCleanupAttemptAt = state.lastAutomaticCleanupAttemptAt
	status.LastAutomaticCleanupAt = state.lastAutomaticCleanupAt
	status.LastAutomaticRetentionDays = state.lastAutomaticRetentionDays
	status.LastCompactionAt = state.lastCompactionAt
	status.LastCompactionAttemptAt = state.lastCompactionAttemptAt
	status.LastCompactionBeforeBytes = state.lastCompactionBeforeBytes
	status.LastCompactionAfterBytes = state.lastCompactionAfterBytes
	status.LastCompactionBackup = state.lastCompactionBackupName
	status.LastCompactionError = state.lastCompactionError
	if state.lastCleanupResultJSON != "" && state.lastCleanupResultJSON != "{}" {
		var result HistoryCleanupResult
		if err = json.Unmarshal([]byte(state.lastCleanupResultJSON), &result); err != nil {
			return DatabaseMaintenanceStats{}, err
		}
		status.LastCleanupResult = &result
	}
	return status, nil
}

func (s *Store) CompactDatabase() (DatabaseCompactionResult, error) {
	s.maintenanceMu.Lock()
	defer s.maintenanceMu.Unlock()
	before, err := s.DatabaseMaintenanceStatus()
	if err != nil {
		return DatabaseCompactionResult{}, err
	}
	attemptAt := stamp()
	if _, err = s.db.Exec(`UPDATE database_maintenance_state SET last_compaction_attempt_at=?,last_compaction_error='' WHERE id=1`, attemptAt); err != nil {
		return DatabaseCompactionResult{}, err
	}
	checkpoint, err := s.checkpointWAL("TRUNCATE")
	if err != nil {
		s.recordCompactionFailure(err)
		return DatabaseCompactionResult{}, err
	}
	if checkpoint.busy != 0 {
		err = errors.New("数据库仍有连接正在读取；请稍后重试压缩")
		s.recordCompactionFailure(err)
		return DatabaseCompactionResult{}, err
	}

	backupName := filepath.Base(s.path) + ".pre-vacuum"
	backupPath := s.path + ".pre-vacuum"
	tempPath := backupPath + ".tmp"
	_ = os.Remove(tempPath)
	backupSQL := "VACUUM INTO '" + strings.ReplaceAll(tempPath, "'", "''") + "'"
	if _, err = s.db.Exec(backupSQL); err != nil {
		_ = os.Remove(tempPath)
		s.recordCompactionFailure(err)
		return DatabaseCompactionResult{}, fmt.Errorf("创建压缩前备份失败: %w", err)
	}
	if err = os.Chmod(tempPath, 0600); err != nil {
		_ = os.Remove(tempPath)
		s.recordCompactionFailure(err)
		return DatabaseCompactionResult{}, err
	}
	if err = os.Rename(tempPath, backupPath); err != nil {
		_ = os.Remove(tempPath)
		s.recordCompactionFailure(err)
		return DatabaseCompactionResult{}, fmt.Errorf("保存压缩前备份失败: %w", err)
	}
	if _, err = s.db.Exec("VACUUM"); err != nil {
		s.recordCompactionFailure(err)
		return DatabaseCompactionResult{}, fmt.Errorf("压缩数据库失败，压缩前备份已保留: %w", err)
	}
	checkpoint, err = s.checkpointWAL("TRUNCATE")
	if err != nil {
		s.recordCompactionFailure(err)
		return DatabaseCompactionResult{}, fmt.Errorf("压缩已完成，但 WAL 检查点失败: %w", err)
	}
	if checkpoint.busy != 0 {
		err = errors.New("压缩已完成，但 WAL 仍有活动读取；请稍后重新压缩")
		s.recordCompactionFailure(err)
		return DatabaseCompactionResult{}, err
	}
	after, err := s.DatabaseMaintenanceStatus()
	if err != nil {
		return DatabaseCompactionResult{}, err
	}
	completedAt := stamp()
	beforeBytes := before.DatabaseBytes + before.WALBytes
	afterBytes := after.DatabaseBytes + after.WALBytes
	result := DatabaseCompactionResult{BeforeBytes: beforeBytes, AfterBytes: afterBytes, FreedBytes: max(int64(0), beforeBytes-afterBytes), BackupFile: backupName, CompletedAt: completedAt}
	_, err = s.db.Exec(`UPDATE database_maintenance_state SET last_compaction_at=?,last_compaction_attempt_at=?,last_compaction_before_bytes=?,last_compaction_after_bytes=?,last_compaction_backup_name=?,last_compaction_error='' WHERE id=1`, completedAt, completedAt, result.BeforeBytes, result.AfterBytes, backupName)
	if err != nil {
		return DatabaseCompactionResult{}, err
	}
	return result, nil
}

type walCheckpoint struct{ busy, logFrames, checkpointedFrames int }

func (s *Store) checkpointWAL(mode string) (walCheckpoint, error) {
	if mode != "TRUNCATE" && mode != "PASSIVE" {
		return walCheckpoint{}, errors.New("invalid WAL checkpoint mode")
	}
	var result walCheckpoint
	err := s.db.QueryRow("PRAGMA wal_checkpoint("+mode+")").Scan(&result.busy, &result.logFrames, &result.checkpointedFrames)
	return result, err
}

func (s *Store) recordCompactionFailure(cause error) {
	_, _ = s.db.Exec(`UPDATE database_maintenance_state SET last_compaction_attempt_at=?,last_compaction_error=? WHERE id=1`, stamp(), cause.Error())
}

func selectStrings(q cleanupQuerier, query string, args ...any) ([]string, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := make([]string, 0)
	for rows.Next() {
		var value string
		if err = rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

func selectStringsIn(q cleanupQuerier, query string, values []string) ([]string, error) {
	if len(values) == 0 {
		return []string{}, nil
	}
	result := make([]string, 0)
	for start := 0; start < len(values); start += 500 {
		end := min(start+500, len(values))
		statement, args := withIn(query, values[start:end])
		items, err := selectStrings(q, statement, args...)
		if err != nil {
			return nil, err
		}
		result = append(result, items...)
	}
	return result, nil
}

func countStringsIn(q cleanupQuerier, query string, values []string) (int, error) {
	if len(values) == 0 {
		return 0, nil
	}
	total := 0
	for start := 0; start < len(values); start += 500 {
		end := min(start+500, len(values))
		statement, args := withIn(query, values[start:end])
		var count int
		if err := q.QueryRow(statement, args...).Scan(&count); err != nil {
			return 0, err
		}
		total += count
	}
	return total, nil
}

func execStringsIn(tx *sql.Tx, query string, values []string, prefixArgs ...any) error {
	if len(values) == 0 {
		return nil
	}
	for start := 0; start < len(values); start += 500 {
		end := min(start+500, len(values))
		statement, ids := withIn(query, values[start:end])
		args := append(append([]any(nil), prefixArgs...), ids...)
		if _, err := tx.Exec(statement, args...); err != nil {
			return err
		}
	}
	return nil
}

func withIn(query string, values []string) (string, []any) {
	marks := make([]string, len(values))
	args := make([]any, len(values))
	for i, value := range values {
		marks[i], args[i] = "?", value
	}
	return fmt.Sprintf(query, strings.Join(marks, ",")), args
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}
