package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"avda/internal/domain"
)

var ErrActorDirectoryAuditNotFound = errors.New("actor directory audit not found")

func (s *Store) CreateActorDirectoryAudit(value domain.ActorDirectoryAuditTask) error {
	if !validWorkflowID(value.ID) || value.Status != "scanning" {
		return errors.New("invalid actor directory audit task")
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(raw) > 16<<20 {
		return errors.New("actor directory audit is too large")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err = tx.QueryRow("SELECT version FROM workflows WHERE id=? AND enabled=0", ActorDirectoryAuditWorkflowID).Scan(&version); err != nil || version < 1 {
		if err != nil {
			return err
		}
		return ErrWorkflowUnavailable
	}
	directories, err := s.workflowDirectoryConfig(tx)
	if err != nil {
		return err
	}
	encodedDirectories := ""
	if directories.Configured {
		encoded, encodeErr := json.Marshal(directories)
		if encodeErr != nil {
			return encodeErr
		}
		encodedDirectories = string(encoded)
	}
	if _, err = tx.Exec(`INSERT INTO workflow_runs(id,workflow_id,workflow_version,status,trigger,source,candidate_count,created_at,started_at,updated_at,directory_config_json,progress_message)
		VALUES(?,?,?,'running','manual',?,0,?,?,?,?,?)`, value.ID, ActorDirectoryAuditWorkflowID, version, ActorDirectoryAuditRunSource, value.CreatedAt, value.CreatedAt, value.UpdatedAt, encodedDirectories, "正在扫描演员目录"); err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO actor_directory_audits(id,status,task_json,created_at,updated_at) VALUES(?,?,?,?,?)`, value.ID, value.Status, string(raw), value.CreatedAt, value.UpdatedAt); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) SaveActorDirectoryAudit(value domain.ActorDirectoryAuditTask) error {
	if !validWorkflowID(value.ID) || value.Status == "" {
		return errors.New("invalid actor directory audit")
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(raw) > 16<<20 {
		return errors.New("actor directory audit is too large")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`INSERT INTO actor_directory_audits(id,status,task_json,created_at,updated_at)
		VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET status=excluded.status,task_json=excluded.task_json,updated_at=excluded.updated_at`,
		value.ID, value.Status, string(raw), value.CreatedAt, value.UpdatedAt)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return fmt.Errorf("save actor directory audit: no rows affected")
	}
	runStatus, progress, runError, finishedAt := actorDirectoryAuditRunState(value)
	updated, err := tx.Exec(`UPDATE workflow_runs SET status=?,candidate_count=?,updated_at=?,finished_at=?,error=?,progress_message=?,
		started_at=CASE WHEN started_at='' THEN ? ELSE started_at END
		WHERE id=? AND workflow_id=? AND source=?`, runStatus, len(value.Directories), value.UpdatedAt, finishedAt, runError, progress, value.CreatedAt, value.ID, ActorDirectoryAuditWorkflowID, ActorDirectoryAuditRunSource)
	if err != nil {
		return err
	}
	if count, _ := updated.RowsAffected(); count != 1 {
		return errors.New("actor directory audit workflow run is missing")
	}
	if _, err = tx.Exec(`DELETE FROM actor_directory_audits
		WHERE status NOT IN ('scanning','applying')
		AND id NOT IN (SELECT id FROM actor_directory_audits ORDER BY updated_at DESC,id DESC LIMIT 50)`); err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM workflow_runs WHERE source=? AND id NOT IN (SELECT id FROM actor_directory_audits)`, ActorDirectoryAuditRunSource); err != nil {
		return err
	}
	return tx.Commit()
}

func actorDirectoryAuditRunState(value domain.ActorDirectoryAuditTask) (string, string, string, string) {
	now := value.UpdatedAt
	switch value.Status {
	case "scanning":
		return "running", "正在扫描演员目录", "", ""
	case "applying":
		return "running", "正在合并演员目录", "", ""
	case "ready":
		if ActorDirectoryAuditDisplayStatus(value) == "completed" {
			return "succeeded", "演员目录核对已完成", "", now
		}
		return "succeeded", "扫描完成，等待核对目录和确认预览", "", now
	case "cancelled":
		return "cancelled", "目录核对任务已中止", value.Error, now
	case "interrupted":
		return "failed", "目录核对任务被服务重启中断，请重新扫描", value.Error, now
	default:
		return "failed", "目录核对任务失败", value.Error, now
	}
}

func ActorDirectoryAuditDisplayStatus(value domain.ActorDirectoryAuditTask) string {
	if value.Status != "ready" {
		return value.Status
	}
	if len(value.Groups) == 0 {
		return "ready"
	}
	for _, group := range value.Groups {
		if group.State != "completed" {
			return "ready"
		}
	}
	return "completed"
}

func (s *Store) ActorDirectoryAudit(id string) (domain.ActorDirectoryAuditTask, error) {
	var value domain.ActorDirectoryAuditTask
	var raw string
	err := s.db.QueryRow(`SELECT task_json FROM actor_directory_audits WHERE id=?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return value, ErrActorDirectoryAuditNotFound
	}
	if err != nil {
		return value, err
	}
	err = json.Unmarshal([]byte(raw), &value)
	return value, err
}

func (s *Store) ActorDirectoryAudits(limit int) ([]domain.ActorDirectoryAuditTask, error) {
	if limit < 1 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT task_json FROM actor_directory_audits ORDER BY updated_at DESC,id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.ActorDirectoryAuditTask, 0)
	for rows.Next() {
		var raw string
		var value domain.ActorDirectoryAuditTask
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			return nil, err
		}
		items = append(items, value)
	}
	return items, rows.Err()
}

func (s *Store) RecoverInterruptedActorDirectoryAudits() error {
	rows, err := s.db.Query(`SELECT task_json FROM actor_directory_audits WHERE status IN ('scanning','applying')`)
	if err != nil {
		return err
	}
	items := make([]domain.ActorDirectoryAuditTask, 0)
	for rows.Next() {
		var raw string
		var value domain.ActorDirectoryAuditTask
		if err := rows.Scan(&raw); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			rows.Close()
			return err
		}
		items = append(items, value)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for index := range items {
		value := items[index]
		value.Status = "interrupted"
		value.Error = "服务重启时任务未结束；扫描没有改动文件，移动任务可能已部分完成，请重新扫描核对。"
		for groupIndex := range value.Groups {
			if value.Groups[groupIndex].State == "applying" {
				value.Groups[groupIndex].State = "partial"
				value.Groups[groupIndex].Message = value.Error
			}
		}
		value.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		if err := s.SaveActorDirectoryAudit(value); err != nil {
			return err
		}
	}
	return nil
}
