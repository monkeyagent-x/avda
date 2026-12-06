package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"avda/internal/domain"
)

const (
	maxWorkflowJSONBytes          = 1 << 20
	maxWorkflowConfig             = 256 << 10
	maxWorkflowSteps              = 100
	defaultWorkflowID             = "default-download-ingest"
	ActorDirectoryAuditWorkflowID = "actor-directory-audit"
	ActorDirectoryAuditRunSource  = "actor_directory_audit"
)

var (
	ErrInvalidWorkflow     = errors.New("invalid workflow definition")
	ErrWorkflowExists      = errors.New("workflow already exists")
	ErrWorkflowConflict    = errors.New("workflow run is not in a finishable state")
	ErrWorkflowUnavailable = errors.New("workflow is disabled for this run trigger")
)

// Workflow stores an editable workflow definition. Steps retain their order in
// the slice and every saved change is also written to workflow_versions.
type Workflow struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	BuiltinType string         `json:"builtin_type,omitempty"`
	Trigger     string         `json:"trigger"`
	Enabled     bool           `json:"enabled"`
	Deleted     bool           `json:"deleted,omitempty"`
	Version     int            `json:"version"`
	Steps       []WorkflowStep `json:"steps"`
	Scan        WorkflowScan   `json:"scan"`
	UpdatedAt   string         `json:"updated_at"`
}

type WorkflowStep struct {
	ID     string          `json:"id"`
	Kind   string          `json:"kind"`
	Mode   string          `json:"mode"`
	Config json.RawMessage `json:"config"`
}

type WorkflowScan struct {
	Enabled         bool `json:"enabled"`
	IntervalMinutes int  `json:"interval_minutes"`
	StableSeconds   int  `json:"stable_seconds"`
	Recursive       bool `json:"recursive"`
	Aria2Completed  bool `json:"aria2_completed_enabled"`
}

type WorkflowRun struct {
	ID              string                 `json:"id"`
	WorkflowID      string                 `json:"workflow_id"`
	WorkflowVersion int                    `json:"workflow_version"`
	Status          string                 `json:"status"`
	Trigger         string                 `json:"trigger"`
	Source          string                 `json:"source,omitempty"`
	CandidateCount  int                    `json:"candidate_count"`
	CreatedAt       string                 `json:"created_at"`
	StartedAt       string                 `json:"started_at"`
	FinishedAt      string                 `json:"finished_at"`
	UpdatedAt       string                 `json:"updated_at"`
	Error           string                 `json:"error"`
	ProgressMessage string                 `json:"progress_message,omitempty"`
	NextCheckAt     string                 `json:"next_check_at,omitempty"`
	SpecialStatus   string                 `json:"special_status,omitempty"`
	RecordCount     int                    `json:"record_count,omitempty"`
	PreviewCount    int                    `json:"preview_count,omitempty"`
	DirectoryConfig domain.DirectoryConfig `json:"-"`
}

const workflowRunColumns = `id,workflow_id,workflow_version,status,trigger,source,candidate_count,created_at,started_at,finished_at,updated_at,error,directory_config_json,progress_message,next_check_at`

type WorkflowRunCancellation struct {
	Run                     WorkflowRun `json:"run"`
	CancelledCandidateCount int         `json:"cancelled_candidate_count"`
	CancelledOperationCount int         `json:"cancelled_operation_count"`
	ClosedOperationCount    int         `json:"closed_operation_count"`
}

func (s *Store) ListWorkflows(includeDeleted ...bool) ([]Workflow, error) {
	all, err := queryAll(s.db, "SELECT snapshot_json FROM workflows ORDER BY updated_at DESC,id", func(r *sql.Rows) (Workflow, error) {
		item, scanErr := scanWorkflow(r)
		if scanErr != nil {
			return Workflow{}, fmt.Errorf("decode stored workflow snapshot: %w", scanErr)
		}
		return item, nil
	})
	if err != nil {
		return nil, err
	}
	wantDeleted := len(includeDeleted) > 0 && includeDeleted[0]
	items := make([]Workflow, 0, len(all))
	for _, item := range all {
		if item.BuiltinType == "" && (!item.Deleted || wantDeleted) {
			items = append(items, item)
		}
	}
	return items, nil
}

// EnsureActorDirectoryAuditWorkflow registers the immutable task type used by
// the unified workflow-run history and backfills existing directory audits.
func (s *Store) EnsureActorDirectoryAuditWorkflow() error {
	return s.withTx(func(tx *sql.Tx) error {
		var raw string
		err := tx.QueryRow("SELECT snapshot_json FROM workflows WHERE id=?", ActorDirectoryAuditWorkflowID).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			item := Workflow{ID: ActorDirectoryAuditWorkflowID, Name: "演员目录核对", BuiltinType: "actor_directory_audit", Trigger: "media", Enabled: false, Version: 1, Steps: []WorkflowStep{}, UpdatedAt: stamp()}
			encoded, marshalErr := json.Marshal(item)
			if marshalErr != nil {
				return marshalErr
			}
			if _, err = tx.Exec("INSERT INTO workflows(id,name,enabled,version,snapshot_json,updated_at) VALUES(?,?,0,1,?,?)", item.ID, item.Name, string(encoded), item.UpdatedAt); err != nil {
				return err
			}
			if err = insertWorkflowVersion(tx, item, encoded); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else {
			var item Workflow
			if err = json.Unmarshal([]byte(raw), &item); err != nil {
				return err
			}
			if item.BuiltinType != "actor_directory_audit" {
				return fmt.Errorf("workflow id %q is reserved for the actor directory audit task", ActorDirectoryAuditWorkflowID)
			}
		}

		rows, err := tx.Query("SELECT task_json FROM actor_directory_audits")
		if err != nil {
			return err
		}
		tasks := make([]domain.ActorDirectoryAuditTask, 0)
		for rows.Next() {
			var taskRaw string
			var task domain.ActorDirectoryAuditTask
			if err = rows.Scan(&taskRaw); err != nil {
				rows.Close()
				return err
			}
			if err = json.Unmarshal([]byte(taskRaw), &task); err != nil {
				rows.Close()
				return err
			}
			tasks = append(tasks, task)
		}
		if err = rows.Err(); err != nil {
			rows.Close()
			return err
		}
		if err = rows.Close(); err != nil {
			return err
		}
		for _, task := range tasks {
			var exists int
			if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM workflow_runs WHERE id=?)", task.ID).Scan(&exists); err != nil {
				return err
			}
			if exists != 0 {
				continue
			}
			runStatus, progress, runError, finishedAt := actorDirectoryAuditRunState(task)
			startedAt := task.CreatedAt
			if startedAt == "" {
				startedAt = task.UpdatedAt
			}
			if runStatus == "running" {
				finishedAt = ""
			}
			if _, err = tx.Exec(`INSERT INTO workflow_runs(id,workflow_id,workflow_version,status,trigger,source,candidate_count,created_at,started_at,finished_at,updated_at,error,progress_message)
				VALUES(?,?,1,?,'manual',?,?,?,?,?,?,?,?)`, task.ID, ActorDirectoryAuditWorkflowID, runStatus, ActorDirectoryAuditRunSource, len(task.Directories), task.CreatedAt, startedAt, finishedAt, task.UpdatedAt, runError, progress); err != nil {
				return err
			}
		}
		return nil
	})
}

// EnsureDefaultWorkflow initializes the built-in starter workflow once. It is
// deliberately keyed by a stable ID so restarts never overwrite user edits or
// re-enable a workflow the user has disabled.
func (s *Store) EnsureDefaultWorkflow() error {
	item := Workflow{
		ID:      defaultWorkflowID,
		Name:    "下载后整理入库",
		Trigger: "media",
		Enabled: true,
		Steps: []WorkflowStep{
			{ID: "metadata", Kind: "metadata.lookup", Mode: "automatic", Config: json.RawMessage(`{}`)},
			{ID: "preview", Kind: "files.preview", Mode: "automatic", Config: json.RawMessage(`{}`)},
			{ID: "archive", Kind: "files.apply", Mode: "confirm", Config: json.RawMessage(`{}`)},
			{ID: "notion", Kind: "notion.upsert", Mode: "confirm", Config: json.RawMessage(`{}`)},
		},
		Scan: WorkflowScan{Enabled: false, IntervalMinutes: 30, StableSeconds: 60, Recursive: true},
	}
	if err := validateWorkflow(item); err != nil {
		return err
	}
	item.Version, item.UpdatedAt = 1, stamp()
	raw, err := marshalWorkflow(item)
	if err != nil {
		return err
	}
	return s.withTx(func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRow("SELECT 1 FROM workflows WHERE id=?", item.ID).Scan(&exists); err == nil {
			return nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := tx.Exec("INSERT INTO workflows(id,name,enabled,version,snapshot_json,updated_at) VALUES(?,?,?,?,?,?)", item.ID, item.Name, item.Enabled, item.Version, string(raw), item.UpdatedAt); err != nil {
			return err
		}
		return insertWorkflowVersion(tx, item, raw)
	})
}

func (s *Store) GetWorkflow(id string) (Workflow, error) {
	if !validWorkflowID(id) {
		return Workflow{}, fmt.Errorf("%w: invalid workflow id", ErrInvalidWorkflow)
	}
	return scanWorkflow(s.db.QueryRow("SELECT snapshot_json FROM workflows WHERE id=?", id))
}

func (s *Store) CreateWorkflow(item Workflow) (Workflow, error) {
	if item.ID == ActorDirectoryAuditWorkflowID || item.BuiltinType != "" {
		return Workflow{}, ErrWorkflowUnavailable
	}
	normalizeWorkflow(&item)
	if item.ID == "" {
		id, err := newWorkflowID("wf_")
		if err != nil {
			return Workflow{}, err
		}
		item.ID = id
	}
	if !validWorkflowID(item.ID) {
		return Workflow{}, fmt.Errorf("%w: invalid workflow id", ErrInvalidWorkflow)
	}
	item.Deleted = false
	if err := validateWorkflow(item); err != nil {
		return Workflow{}, err
	}
	item.Name = strings.TrimSpace(item.Name)
	item.Version, item.UpdatedAt = 1, stamp()
	raw, err := marshalWorkflow(item)
	if err != nil {
		return Workflow{}, err
	}
	err = s.withTx(func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRow("SELECT 1 FROM workflows WHERE id=?", item.ID).Scan(&exists); err == nil {
			return ErrWorkflowExists
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := tx.Exec("INSERT INTO workflows(id,name,enabled,version,snapshot_json,updated_at) VALUES(?,?,?,?,?,?)", item.ID, item.Name, item.Enabled, item.Version, string(raw), item.UpdatedAt); err != nil {
			return err
		}
		return insertWorkflowVersion(tx, item, raw)
	})
	if err != nil {
		return Workflow{}, err
	}
	return item, nil
}

func (s *Store) SaveWorkflow(item Workflow) (Workflow, error) {
	if item.ID == ActorDirectoryAuditWorkflowID || item.BuiltinType != "" {
		return Workflow{}, ErrWorkflowUnavailable
	}
	normalizeWorkflow(&item)
	if !validWorkflowID(item.ID) {
		return Workflow{}, fmt.Errorf("%w: invalid workflow id", ErrInvalidWorkflow)
	}
	item.Deleted = false
	if err := validateWorkflow(item); err != nil {
		return Workflow{}, err
	}
	item.Name = strings.TrimSpace(item.Name)
	err := s.withTx(func(tx *sql.Tx) error {
		var version int
		var snapshot string
		if err := tx.QueryRow("SELECT version,snapshot_json FROM workflows WHERE id=?", item.ID).Scan(&version, &snapshot); err != nil {
			return err
		}
		var existing Workflow
		if err := json.Unmarshal([]byte(snapshot), &existing); err != nil {
			return err
		}
		if existing.BuiltinType != "" || existing.Deleted {
			return ErrWorkflowUnavailable
		}
		item.Version, item.UpdatedAt = version+1, stamp()
		raw, err := marshalWorkflow(item)
		if err != nil {
			return err
		}
		result, err := tx.Exec("UPDATE workflows SET name=?,enabled=?,version=?,snapshot_json=?,updated_at=? WHERE id=? AND version=?", item.Name, item.Enabled, item.Version, string(raw), item.UpdatedAt, item.ID, version)
		if err != nil {
			return err
		}
		if changed, err := result.RowsAffected(); err != nil {
			return err
		} else if changed != 1 {
			return ErrConflict
		}
		return insertWorkflowVersion(tx, item, raw)
	})
	if err != nil {
		return Workflow{}, err
	}
	return item, nil
}

func (s *Store) DeleteWorkflow(id string) (Workflow, error) {
	if !validWorkflowID(id) {
		return Workflow{}, fmt.Errorf("%w: invalid workflow id", ErrInvalidWorkflow)
	}
	var item Workflow
	err := s.withTx(func(tx *sql.Tx) error {
		var err error
		item, err = scanWorkflow(tx.QueryRow("SELECT snapshot_json FROM workflows WHERE id=?", id))
		if err != nil {
			return err
		}
		if item.BuiltinType != "" {
			return ErrWorkflowUnavailable
		}
		if item.Deleted {
			return nil
		}
		item.Enabled, item.Deleted = false, true
		item.Version++
		item.UpdatedAt = stamp()
		raw, err := marshalWorkflow(item)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE workflows SET enabled=0,version=?,snapshot_json=?,updated_at=? WHERE id=?", item.Version, string(raw), item.UpdatedAt, id); err != nil {
			return err
		}
		return insertWorkflowVersion(tx, item, raw)
	})
	if err != nil {
		return Workflow{}, err
	}
	return item, nil
}

func (s *Store) WorkflowVersions(id string) ([]Workflow, error) {
	if !validWorkflowID(id) {
		return nil, fmt.Errorf("%w: invalid workflow id", ErrInvalidWorkflow)
	}
	return queryAll(s.db, "SELECT snapshot_json FROM workflow_versions WHERE workflow_id=? ORDER BY version", func(r *sql.Rows) (Workflow, error) {
		return scanWorkflow(r)
	}, id)
}

func (s *Store) GetWorkflowVersion(id string, version int) (Workflow, error) {
	if !validWorkflowID(id) || version < 1 {
		return Workflow{}, fmt.Errorf("%w: invalid workflow version reference", ErrInvalidWorkflow)
	}
	return scanWorkflow(s.db.QueryRow("SELECT snapshot_json FROM workflow_versions WHERE workflow_id=? AND version=?", id, version))
}

func (s *Store) CreateWorkflowRun(workflowID, trigger string) (WorkflowRun, error) {
	return s.CreateWorkflowRunWithSource(workflowID, trigger, "")
}

func (s *Store) CreateWorkflowRunWithSource(workflowID, trigger, source string) (WorkflowRun, error) {
	if !validWorkflowID(workflowID) {
		return WorkflowRun{}, fmt.Errorf("%w: invalid workflow id", ErrInvalidWorkflow)
	}
	if trigger != "manual" && trigger != "schedule" || source != "" && source != "aria2" {
		return WorkflowRun{}, fmt.Errorf("%w: invalid workflow run trigger", ErrInvalidWorkflow)
	}
	if source != "" && trigger != "manual" {
		return WorkflowRun{}, fmt.Errorf("%w: invalid workflow run source", ErrInvalidWorkflow)
	}
	id, err := newWorkflowID("run_")
	if err != nil {
		return WorkflowRun{}, err
	}
	var run WorkflowRun
	err = s.withTx(func(tx *sql.Tx) error {
		var version int
		var snapshot string
		if err := tx.QueryRow("SELECT version,snapshot_json FROM workflows WHERE id=?", workflowID).Scan(&version, &snapshot); err != nil {
			return err
		}
		var workflow Workflow
		if err := json.Unmarshal([]byte(snapshot), &workflow); err != nil {
			return err
		}
		normalizeWorkflow(&workflow)
		if !workflow.Enabled || workflow.Trigger != "media" || (trigger == "schedule" && !workflow.Scan.Enabled) || (source == "aria2" && !workflow.Scan.Aria2Completed) {
			return ErrWorkflowUnavailable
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
		run = WorkflowRun{ID: id, WorkflowID: workflowID, WorkflowVersion: version, Status: "pending", Trigger: trigger, Source: source, DirectoryConfig: directoryConfig, CreatedAt: now, UpdatedAt: now}
		_, err = tx.Exec(`INSERT INTO workflow_runs(id,workflow_id,workflow_version,status,trigger,source,candidate_count,created_at,updated_at,directory_config_json)
			VALUES(?,?,?,'pending',?,?,0,?,?,?)`, run.ID, run.WorkflowID, run.WorkflowVersion, run.Trigger, run.Source, run.CreatedAt, run.UpdatedAt, encodedDirectoryConfig)
		return err
	})
	if err != nil {
		return WorkflowRun{}, err
	}
	return run, nil
}

func (s *Store) workflowDirectoryConfig(tx *sql.Tx) (domain.DirectoryConfig, error) {
	var raw string
	err := tx.QueryRow("SELECT value FROM settings WHERE key='directories'").Scan(&raw)
	if err == nil {
		var value domain.DirectoryConfig
		if err = json.Unmarshal([]byte(raw), &value); err != nil {
			return domain.DirectoryConfig{}, err
		}
		value = domain.NormalizeDirectoryConfig(value)
		if value.Configured {
			return value, nil
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return domain.DirectoryConfig{}, err
	}
	return domain.NormalizeDirectoryConfig(s.ActiveDirectoryConfig()), nil
}

func (s *Store) StartWorkflowRun(id string) error {
	if !validWorkflowID(id) {
		return fmt.Errorf("%w: invalid workflow run id", ErrInvalidWorkflow)
	}
	now := stamp()
	result, err := s.db.Exec("UPDATE workflow_runs SET status='running',started_at=?,updated_at=?,progress_message='',next_check_at='' WHERE id=? AND status='pending'", now, now, id)
	if err != nil {
		return err
	}
	if changed, err := result.RowsAffected(); err != nil {
		return err
	} else if changed != 1 {
		return ErrWorkflowConflict
	}
	return nil
}

func (s *Store) ReopenWorkflowRun(id string) error {
	if !validWorkflowID(id) {
		return fmt.Errorf("%w: invalid workflow run id", ErrInvalidWorkflow)
	}
	now := stamp()
	result, err := s.db.Exec(`UPDATE workflow_runs SET status='running',started_at=CASE WHEN started_at='' THEN ? ELSE started_at END,
		finished_at='',updated_at=?,error='',progress_message='',next_check_at='' WHERE id=? AND status IN ('succeeded','failed')
		AND EXISTS(SELECT 1 FROM workflow_candidates WHERE workflow_candidates.run_id=workflow_runs.id AND workflow_candidates.status='pending')`, now, now, id)
	if err != nil {
		return err
	}
	if changed, err := result.RowsAffected(); err != nil || changed == 1 {
		return err
	}
	run, err := s.GetWorkflowRun(id)
	if err != nil {
		return err
	}
	if run.Status == "pending" || run.Status == "running" {
		return nil
	}
	return ErrWorkflowConflict
}

func (s *Store) ListWorkflowRuns(workflowID string, limit, offset int) ([]WorkflowRun, int, error) {
	if !validWorkflowID(workflowID) || limit < 1 || limit > 200 || offset < 0 {
		return nil, 0, fmt.Errorf("%w: invalid workflow run query", ErrInvalidWorkflow)
	}
	var exists int
	if err := s.db.QueryRow("SELECT 1 FROM workflows WHERE id=?", workflowID).Scan(&exists); err != nil {
		return nil, 0, err
	}
	return s.ListAllWorkflowRuns(workflowID, limit, offset)
}

func (s *Store) ListAllWorkflowRuns(workflowID string, limit, offset int) ([]WorkflowRun, int, error) {
	if workflowID != "" && !validWorkflowID(workflowID) || limit < 1 || limit > 200 || offset < 0 {
		return nil, 0, fmt.Errorf("%w: invalid workflow run query", ErrInvalidWorkflow)
	}
	where := ""
	args := make([]any, 0, 3)
	if workflowID != "" {
		where = " WHERE workflow_id=?"
		args = append(args, workflowID)
	}
	var total int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM workflow_runs"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	queryArgs := append(append([]any(nil), args...), limit, offset)
	items, err := queryAll(s.db, `SELECT `+workflowRunColumns+` FROM workflow_runs`+where+` ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?`, func(r *sql.Rows) (WorkflowRun, error) {
		return scanWorkflowRun(r)
	}, queryArgs...)
	return items, total, err
}

func (s *Store) GetWorkflowRun(id string) (WorkflowRun, error) {
	if !validWorkflowID(id) {
		return WorkflowRun{}, fmt.Errorf("%w: invalid workflow run id", ErrInvalidWorkflow)
	}
	return scanWorkflowRun(s.db.QueryRow(`SELECT `+workflowRunColumns+` FROM workflow_runs WHERE id=?`, id))
}

func (s *Store) CancelWorkflowRun(id string) (WorkflowRunCancellation, error) {
	if !validWorkflowID(id) {
		return WorkflowRunCancellation{}, fmt.Errorf("%w: invalid workflow run id", ErrInvalidWorkflow)
	}
	var cancellation WorkflowRunCancellation
	alreadyCancelled := false
	err := s.withTx(func(tx *sql.Tx) error {
		var status string
		if err := tx.QueryRow(`SELECT status FROM workflow_runs WHERE id=?`, id).Scan(&status); err != nil {
			return err
		}
		if status == "cancelled" {
			alreadyCancelled = true
			return nil
		}
		if status == "succeeded" {
			var openCandidates int
			if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM workflow_candidates WHERE run_id=? AND status NOT IN ('succeeded','skipped','cancelled'))`, id).Scan(&openCandidates); err != nil {
				return err
			}
			if openCandidates == 0 {
				return ErrWorkflowConflict
			}
		}
		if status != "pending" && status != "running" && status != "failed" && status != "succeeded" {
			return ErrWorkflowConflict
		}

		rows, err := tx.Query(`WITH RECURSIVE related(id,status,inbox_closed_at) AS (
			SELECT o.id,o.status,o.inbox_closed_at FROM operations o
			WHERE o.workflow_candidate_id IN (SELECT id FROM workflow_candidates WHERE run_id=?)
				OR o.group_id IN (SELECT id FROM workflow_candidates WHERE run_id=?)
				OR o.id IN (SELECT operation_id FROM workflow_candidates WHERE run_id=? AND operation_id!='')
			UNION
			SELECT child.id,child.status,child.inbox_closed_at FROM operations child JOIN related parent ON child.retry_of=parent.id
		)
		SELECT id,status,inbox_closed_at FROM related ORDER BY id`, id, id, id)
		if err != nil {
			return err
		}
		type relatedOperation struct{ id, status, inboxClosedAt string }
		operations := make([]relatedOperation, 0)
		for rows.Next() {
			var op relatedOperation
			if err = rows.Scan(&op.id, &op.status, &op.inboxClosedAt); err != nil {
				rows.Close()
				return err
			}
			operations = append(operations, op)
		}
		if err = rows.Err(); err != nil {
			rows.Close()
			return err
		}
		if err = rows.Close(); err != nil {
			return err
		}

		now := stamp()
		message := "用户关闭了整次流程任务"
		updated, err := tx.Exec(`UPDATE workflow_runs SET status='cancelled',progress_message='',next_check_at='',
			started_at=CASE WHEN started_at='' THEN ? ELSE started_at END,finished_at=?,updated_at=?,error=?
			WHERE id=? AND status=?`, now, now, now, message, id, status)
		if err != nil {
			return err
		}
		if changed, err := updated.RowsAffected(); err != nil {
			return err
		} else if changed != 1 {
			return ErrWorkflowConflict
		}

		for _, op := range operations {
			opChanged := int64(0)
			if op.status == "pending" || op.status == "running" {
				result, updateErr := tx.Exec(`UPDATE operations SET status='cancelled',error_code='workflow_run_cancelled',error_message=?,inbox_closed_at=CASE WHEN inbox_closed_at='' THEN ? ELSE inbox_closed_at END,updated_at=? WHERE id=? AND status IN ('pending','running')`, message, now, now, op.id)
				if updateErr != nil {
					return updateErr
				}
				if opChanged, err = result.RowsAffected(); err != nil {
					return err
				}
				cancellation.CancelledOperationCount += int(opChanged)
				if op.inboxClosedAt == "" && opChanged == 1 {
					cancellation.ClosedOperationCount++
				}
			}
			if op.inboxClosedAt == "" && opChanged == 0 {
				closed, closeErr := tx.Exec(`UPDATE operations SET inbox_closed_at=?,updated_at=? WHERE id=? AND inbox_closed_at=''`, now, now, op.id)
				if closeErr != nil {
					return closeErr
				}
				if closedRows, rowsErr := closed.RowsAffected(); rowsErr != nil {
					return rowsErr
				} else {
					cancellation.ClosedOperationCount += int(closedRows)
				}
			}
			if _, err = tx.Exec(`INSERT INTO operation_events(operation_id,type,message,created_at) VALUES(?,'workflow_run_cancelled',?,?)`, op.id, message+"；操作历史与既有结果保留", now); err != nil {
				return err
			}
		}

		updated, err = tx.Exec(`UPDATE workflow_candidates SET status='cancelled',
			error=CASE WHEN status IN ('discovered','pending','running','needs_confirmation') THEN ? ELSE error END,updated_at=?
			WHERE run_id=? AND status NOT IN ('succeeded','skipped','cancelled')`, message, now, id)
		if err != nil {
			return err
		}
		changed, err := updated.RowsAffected()
		if err != nil {
			return err
		}
		cancellation.CancelledCandidateCount = int(changed)
		_, err = tx.Exec(`UPDATE workflow_aria2_events SET status='failed',error=? WHERE run_id=? AND status='pending'`, message, id)
		return err
	})
	if err != nil {
		return WorkflowRunCancellation{}, err
	}
	cancellation.Run, err = s.GetWorkflowRun(id)
	if err != nil {
		return WorkflowRunCancellation{}, err
	}
	if alreadyCancelled {
		return WorkflowRunCancellation{Run: cancellation.Run}, nil
	}
	return cancellation, nil
}

func (s *Store) FinishWorkflowRun(id, status string, candidateCount int, runError string) error {
	if !validWorkflowID(id) || (status != "succeeded" && status != "failed" && status != "cancelled") || candidateCount < 0 || len(runError) > 2000 {
		return fmt.Errorf("%w: invalid workflow run result", ErrInvalidWorkflow)
	}
	now := stamp()
	result, err := s.db.Exec(`UPDATE workflow_runs SET status=?,candidate_count=?,started_at=CASE WHEN started_at='' THEN ? ELSE started_at END,
		finished_at=?,updated_at=?,error=?,next_check_at='' WHERE id=? AND status IN ('pending','running')`, status, candidateCount, now, now, now, runError, id)
	if err != nil {
		return err
	}
	if changed, err := result.RowsAffected(); err != nil || changed == 1 {
		return err
	}
	var exists int
	if err := s.db.QueryRow("SELECT 1 FROM workflow_runs WHERE id=?", id).Scan(&exists); err != nil {
		return err
	}
	return ErrWorkflowConflict
}

func (s *Store) UpdateWorkflowRunProgress(id, message, nextCheckAt string) error {
	if !validWorkflowID(id) || len(message) > 1000 || len(nextCheckAt) > 64 {
		return fmt.Errorf("%w: invalid workflow run progress", ErrInvalidWorkflow)
	}
	now := stamp()
	result, err := s.db.Exec(`UPDATE workflow_runs SET progress_message=?,next_check_at=?,updated_at=?
		WHERE id=? AND status IN ('pending','running')`, message, nextCheckAt, now, id)
	if err != nil {
		return err
	}
	if changed, err := result.RowsAffected(); err != nil || changed == 1 {
		return err
	}
	var status string
	if err = s.db.QueryRow("SELECT status FROM workflow_runs WHERE id=?", id).Scan(&status); err != nil {
		return err
	}
	if status == "succeeded" || status == "failed" || status == "cancelled" {
		return nil
	}
	return ErrWorkflowConflict
}

type workflowScanner interface{ Scan(...any) error }

func scanWorkflow(row workflowScanner) (Workflow, error) {
	var raw string
	if err := row.Scan(&raw); err != nil {
		return Workflow{}, err
	}
	var item Workflow
	if err := json.Unmarshal([]byte(raw), &item); err != nil {
		return Workflow{}, err
	}
	normalizeWorkflow(&item)
	return item, nil
}

func normalizeWorkflow(item *Workflow) {
	if item != nil && item.Trigger == "" {
		item.Trigger = "media"
	}
}

func scanWorkflowRun(row workflowScanner) (WorkflowRun, error) {
	var item WorkflowRun
	var directoryConfigJSON string
	err := row.Scan(&item.ID, &item.WorkflowID, &item.WorkflowVersion, &item.Status, &item.Trigger, &item.Source, &item.CandidateCount, &item.CreatedAt, &item.StartedAt, &item.FinishedAt, &item.UpdatedAt, &item.Error, &directoryConfigJSON, &item.ProgressMessage, &item.NextCheckAt)
	if err == nil && directoryConfigJSON != "" {
		err = json.Unmarshal([]byte(directoryConfigJSON), &item.DirectoryConfig)
		if err == nil {
			item.DirectoryConfig = domain.NormalizeDirectoryConfig(item.DirectoryConfig)
		}
	}
	return item, err
}

func validateWorkflow(item Workflow) error {
	item.Name = strings.TrimSpace(item.Name)
	if item.Name == "" || len(item.Name) > 160 {
		return fmt.Errorf("%w: name must contain 1-160 bytes", ErrInvalidWorkflow)
	}
	if item.Trigger == "" {
		item.Trigger = "media"
	}
	if item.Trigger != "media" && item.Trigger != "release_watch" {
		return fmt.Errorf("%w: unsupported workflow trigger %q", ErrInvalidWorkflow, item.Trigger)
	}
	if len(item.Steps) == 0 || len(item.Steps) > maxWorkflowSteps {
		return fmt.Errorf("%w: workflow must contain 1-%d steps", ErrInvalidWorkflow, maxWorkflowSteps)
	}
	seen := make(map[string]struct{}, len(item.Steps))
	metadataLookupSeen := false
	lastApplyIndex, lastSubtitleSearchIndex := -1, -1
	for i := range item.Steps {
		step := &item.Steps[i]
		step.ID = strings.TrimSpace(step.ID)
		if !validStepID(step.ID) {
			return fmt.Errorf("%w: invalid step id", ErrInvalidWorkflow)
		}
		if _, ok := seen[step.ID]; ok {
			return fmt.Errorf("%w: duplicate step id %q", ErrInvalidWorkflow, step.ID)
		}
		seen[step.ID] = struct{}{}
		if !validWorkflowStepKind(step.Kind) {
			return fmt.Errorf("%w: unsupported step kind %q", ErrInvalidWorkflow, step.Kind)
		}
		if item.Trigger == "release_watch" && !releaseWatchStepKind(step.Kind) {
			return fmt.Errorf("%w: step %q is not available for release-watch workflows", ErrInvalidWorkflow, step.Kind)
		}
		if item.Trigger == "release_watch" && step.Kind == "notion.upsert" && !metadataLookupSeen {
			return fmt.Errorf("%w: release-watch Notion steps require an earlier metadata.lookup step", ErrInvalidWorkflow)
		}
		if step.Kind == "metadata.lookup" {
			metadataLookupSeen = true
		}
		if item.Trigger == "media" && (step.Kind == "release_list.add" || step.Kind == "release_list.remove" || step.Kind == "javdb.add_to_list") {
			return fmt.Errorf("%w: step %q is only available for release-watch workflows", ErrInvalidWorkflow, step.Kind)
		}
		if step.Kind == "files.apply" {
			lastApplyIndex = i
		}
		if step.Kind == "subtitles.search" && lastSubtitleSearchIndex < 0 {
			lastSubtitleSearchIndex = i
		}
		if step.Mode != "automatic" && step.Mode != "confirm" {
			return fmt.Errorf("%w: unsupported step mode %q", ErrInvalidWorkflow, step.Mode)
		}
		if len(step.Config) == 0 {
			step.Config = json.RawMessage(`{}`)
		}
		if len(step.Config) > maxWorkflowConfig || !json.Valid(step.Config) {
			return fmt.Errorf("%w: invalid or oversized step config", ErrInvalidWorkflow)
		}
		var config map[string]json.RawMessage
		if err := json.Unmarshal(step.Config, &config); err != nil || config == nil {
			return fmt.Errorf("%w: step config must be a JSON object", ErrInvalidWorkflow)
		}
	}
	if lastApplyIndex >= 0 && lastSubtitleSearchIndex >= 0 && lastSubtitleSearchIndex < lastApplyIndex {
		return fmt.Errorf("%w: subtitles.search must follow files.apply so downloads target the archived media", ErrInvalidWorkflow)
	}
	if item.Scan.IntervalMinutes < 0 || item.Scan.IntervalMinutes > 10080 || (item.Scan.Enabled && item.Scan.IntervalMinutes == 0) {
		return fmt.Errorf("%w: scan interval must be 1-10080 minutes when enabled", ErrInvalidWorkflow)
	}
	if item.Trigger == "release_watch" && (item.Scan.Enabled || item.Scan.Aria2Completed) {
		return fmt.Errorf("%w: release-watch workflows cannot scan local media or receive aria2 events", ErrInvalidWorkflow)
	}
	if item.Scan.StableSeconds < 0 || item.Scan.StableSeconds > 86400 {
		return fmt.Errorf("%w: stable_seconds must be between 0 and 86400", ErrInvalidWorkflow)
	}
	return nil
}

func marshalWorkflow(item Workflow) ([]byte, error) {
	item.Name = strings.TrimSpace(item.Name)
	normalizeWorkflow(&item)
	for i := range item.Steps {
		item.Steps[i].ID = strings.TrimSpace(item.Steps[i].ID)
		if len(item.Steps[i].Config) == 0 {
			item.Steps[i].Config = json.RawMessage(`{}`)
		}
	}
	raw, err := json.Marshal(item)
	if err != nil {
		return nil, err
	}
	if len(raw) > maxWorkflowJSONBytes {
		return nil, fmt.Errorf("%w: workflow JSON exceeds %d bytes", ErrInvalidWorkflow, maxWorkflowJSONBytes)
	}
	return raw, nil
}

func insertWorkflowVersion(tx *sql.Tx, item Workflow, raw []byte) error {
	_, err := tx.Exec("INSERT INTO workflow_versions(workflow_id,version,snapshot_json,created_at) VALUES(?,?,?,?)", item.ID, item.Version, string(raw), item.UpdatedAt)
	return err
}

func validWorkflowStepKind(kind string) bool {
	switch kind {
	case "metadata.lookup", "files.preview", "files.apply", "subtitles.search", "notion.upsert", "media_server.refresh", "javdb.remove_from_list", "javdb.add_to_list", "javlibrary.mark_owned", "release_list.add", "release_list.remove":
		return true
	default:
		return false
	}
}

func releaseWatchStepKind(kind string) bool {
	switch kind {
	case "metadata.lookup", "notion.upsert", "javdb.add_to_list", "javlibrary.mark_owned", "release_list.add", "release_list.remove":
		return true
	default:
		return false
	}
}

func validWorkflowID(value string) bool { return validASCIIIdentifier(value, 64) }
func validStepID(value string) bool     { return validASCIIIdentifier(value, 64) }

func validASCIIIdentifier(value string, max int) bool {
	if len(value) == 0 || len(value) > max {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func newWorkflowID(prefix string) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b), nil
}
