package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrAria2WorkflowEventAlreadyProcessed = errors.New("aria2 completion event was already processed")

const aria2EventSelect = `SELECT id,instance_id,gid,workflow_id,run_id,source_root_id,CASE WHEN source_path='' THEN path ELSE source_path END,expected_size,observed_size,observed_mtime,first_seen_at,last_seen_at,status,error FROM workflow_aria2_events`

type Aria2WorkflowFile struct {
	RootID       string
	Path         string
	ExpectedSize int64
}

type Aria2WorkflowEvent struct {
	ID            string
	InstanceID    string
	GID           string
	WorkflowID    string
	RunID         string
	SourceRootID  string
	Path          string
	ExpectedSize  int64
	ObservedSize  int64
	ObservedMTime time.Time
	FirstSeenAt   time.Time
	LastSeenAt    time.Time
	Status        string
	Error         string
}

func (s *Store) CreateAria2WorkflowRun(workflowID, instanceID, gid string, files []Aria2WorkflowFile) (WorkflowRun, bool, error) {
	if !validWorkflowID(workflowID) || !validWorkflowID(instanceID) || !validAria2GID(gid) || len(files) == 0 || len(files) > 50 {
		return WorkflowRun{}, false, fmt.Errorf("%w: invalid aria2 completion event", ErrInvalidWorkflow)
	}
	cleanFiles := make([]Aria2WorkflowFile, 0, len(files))
	seen := map[string]bool{}
	for _, file := range files {
		cleaned, err := NormalizeWorkflowScanPath(file.Path)
		if err != nil || file.ExpectedSize < 0 || file.RootID != "" && !validImportRootID(file.RootID) {
			return WorkflowRun{}, false, fmt.Errorf("%w: invalid aria2 completion file", ErrInvalidWorkflow)
		}
		key := file.RootID + "\x00" + cleaned
		if seen[key] {
			return WorkflowRun{}, false, fmt.Errorf("%w: duplicate aria2 completion file", ErrInvalidWorkflow)
		}
		seen[key] = true
		cleanFiles = append(cleanFiles, Aria2WorkflowFile{RootID: file.RootID, Path: cleaned, ExpectedSize: file.ExpectedSize})
	}

	var run WorkflowRun
	created := false
	err := s.withTx(func(tx *sql.Tx) error {
		var existingRunID string
		err := tx.QueryRow(`SELECT run_id FROM workflow_aria2_events WHERE instance_id=? AND gid=? AND workflow_id=? LIMIT 1`, instanceID, gid, workflowID).Scan(&existingRunID)
		if err == nil {
			run, err = scanWorkflowRun(tx.QueryRow(`SELECT `+workflowRunColumns+` FROM workflow_runs WHERE id=?`, existingRunID))
			return err
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var archived int
		if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM workflow_aria2_dedup WHERE instance_id=? AND gid=? AND workflow_id=?)`, instanceID, gid, workflowID).Scan(&archived); err != nil {
			return err
		}
		if archived != 0 {
			return ErrAria2WorkflowEventAlreadyProcessed
		}
		var version int
		var snapshot string
		if err = tx.QueryRow(`SELECT version,snapshot_json FROM workflows WHERE id=?`, workflowID).Scan(&version, &snapshot); err != nil {
			return err
		}
		var workflow Workflow
		if err = jsonUnmarshalWorkflow(snapshot, &workflow); err != nil {
			return err
		}
		if !workflow.Enabled || !workflow.Scan.Aria2Completed {
			return ErrWorkflowUnavailable
		}
		runID, err := newWorkflowID("run_")
		if err != nil {
			return err
		}
		directoryConfig, err := s.workflowDirectoryConfig(tx)
		if err != nil {
			return err
		}
		encodedDirectoryConfig := ""
		if directoryConfig.Configured {
			encoded, encodeErr := json.Marshal(directoryConfig)
			if encodeErr != nil {
				return encodeErr
			}
			encodedDirectoryConfig = string(encoded)
		}
		now := stamp()
		run = WorkflowRun{ID: runID, WorkflowID: workflowID, WorkflowVersion: version, Status: "pending", Trigger: "manual", Source: "aria2", DirectoryConfig: directoryConfig, CreatedAt: now, UpdatedAt: now}
		if _, err = tx.Exec(`INSERT INTO workflow_runs(id,workflow_id,workflow_version,status,trigger,source,candidate_count,created_at,updated_at,directory_config_json) VALUES(?,?,?,'pending','manual','aria2',0,?,?,?)`, run.ID, run.WorkflowID, run.WorkflowVersion, now, now, encodedDirectoryConfig); err != nil {
			return err
		}
		for _, file := range cleanFiles {
			id, idErr := newWorkflowID("ar2_")
			if idErr != nil {
				return idErr
			}
			uniquePath := file.Path
			if file.RootID != "" {
				uniquePath = file.RootID + "/" + file.Path
			}
			if _, err = tx.Exec(`INSERT INTO workflow_aria2_events(id,instance_id,gid,workflow_id,run_id,path,source_root_id,source_path,expected_size) VALUES(?,?,?,?,?,?,?,?,?)`, id, instanceID, gid, workflowID, run.ID, uniquePath, file.RootID, file.Path, file.ExpectedSize); err != nil {
				return err
			}
		}
		created = true
		return nil
	})
	if err != nil {
		return WorkflowRun{}, false, err
	}
	return run, created, nil
}

func jsonUnmarshalWorkflow(raw string, target *Workflow) error {
	if err := json.Unmarshal([]byte(raw), target); err != nil {
		return fmt.Errorf("decode stored workflow snapshot: %w", err)
	}
	return nil
}

func validAria2GID(value string) bool {
	if len(value) == 0 || len(value) > 64 {
		return false
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func (s *Store) ListAria2WorkflowEvents(runID string) ([]Aria2WorkflowEvent, error) {
	if !validWorkflowID(runID) {
		return nil, fmt.Errorf("%w: invalid workflow run id", ErrInvalidWorkflow)
	}
	return queryAll(s.db, aria2EventSelect+` WHERE run_id=? ORDER BY path`, func(r *sql.Rows) (Aria2WorkflowEvent, error) {
		var item Aria2WorkflowEvent
		var mtime int64
		var first, last string
		if err := r.Scan(&item.ID, &item.InstanceID, &item.GID, &item.WorkflowID, &item.RunID, &item.SourceRootID, &item.Path, &item.ExpectedSize, &item.ObservedSize, &mtime, &first, &last, &item.Status, &item.Error); err != nil {
			return item, err
		}
		if mtime != 0 {
			item.ObservedMTime = time.Unix(0, mtime).UTC()
		}
		var err error
		if first != "" {
			if item.FirstSeenAt, err = time.Parse(time.RFC3339Nano, first); err != nil {
				return item, fmt.Errorf("decode aria2 event first seen time: %w", err)
			}
		}
		if last != "" {
			if item.LastSeenAt, err = time.Parse(time.RFC3339Nano, last); err != nil {
				return item, fmt.Errorf("decode aria2 event last seen time: %w", err)
			}
		}
		return item, nil
	}, runID)
}

func (s *Store) ObserveAria2WorkflowEvent(id string, size int64, modTime, now time.Time, minStable time.Duration) (Aria2WorkflowEvent, bool, error) {
	if !validWorkflowID(id) || size < 0 || modTime.IsZero() || now.IsZero() || minStable < 0 {
		return Aria2WorkflowEvent{}, false, fmt.Errorf("%w: invalid aria2 event observation", ErrInvalidWorkflow)
	}
	var item Aria2WorkflowEvent
	stable := false
	err := s.withTx(func(tx *sql.Tx) error {
		var oldMtime int64
		var first, last string
		if err := tx.QueryRow(aria2EventSelect+` WHERE id=?`, id).
			Scan(&item.ID, &item.InstanceID, &item.GID, &item.WorkflowID, &item.RunID, &item.SourceRootID, &item.Path, &item.ExpectedSize, &item.ObservedSize, &oldMtime, &first, &last, &item.Status, &item.Error); err != nil {
			return err
		}
		if item.Status != "pending" {
			stable = item.Status == "candidate_created"
			return nil
		}
		now, modTime = now.UTC(), modTime.UTC()
		firstSeen := now
		unchangedSincePrior := item.ObservedSize == size && oldMtime == modTime.UnixNano() && first != ""
		if unchangedSincePrior {
			var err error
			if firstSeen, err = time.Parse(time.RFC3339Nano, first); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`UPDATE workflow_aria2_events SET observed_size=?,observed_mtime=?,first_seen_at=?,last_seen_at=? WHERE id=? AND status='pending'`, size, modTime.UnixNano(), firstSeen.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), id); err != nil {
			return err
		}
		item.ObservedSize, item.ObservedMTime = size, modTime
		item.FirstSeenAt, item.LastSeenAt = firstSeen, now
		stable = unchangedSincePrior && now.Sub(firstSeen) >= minStable
		return nil
	})
	return item, stable, err
}

func (s *Store) MarkAria2WorkflowEvent(id, status, message string) error {
	if !validWorkflowID(id) || status != "candidate_created" && status != "failed" || len(message) > 2000 || strings.ContainsRune(message, 0) {
		return fmt.Errorf("%w: invalid aria2 event status", ErrInvalidWorkflow)
	}
	result, err := s.db.Exec(`UPDATE workflow_aria2_events SET status=?,error=? WHERE id=? AND status='pending'`, status, message, id)
	if err != nil {
		return err
	}
	if changed, err := result.RowsAffected(); err != nil || changed == 1 {
		return err
	}
	var exists int
	if err = s.db.QueryRow(`SELECT 1 FROM workflow_aria2_events WHERE id=?`, id).Scan(&exists); err != nil {
		return err
	}
	return ErrWorkflowConflict
}

func (s *Store) HasPendingAria2WorkflowEvents(runID string) (bool, error) {
	if !validWorkflowID(runID) {
		return false, fmt.Errorf("%w: invalid workflow run id", ErrInvalidWorkflow)
	}
	var count int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM workflow_aria2_events WHERE run_id=? AND status='pending'`, runID).Scan(&count)
	return count > 0, err
}
