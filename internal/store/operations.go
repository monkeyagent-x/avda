package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"avda/internal/domain"
)

var ErrOperationConflict = errors.New("operation is not in a retryable state")
var ErrIdempotencyConflict = errors.New("idempotency key was reused with a different request")

type NewOperation struct {
	Kind                string
	MediaKey            string
	WorkContextID       string
	WorkflowCandidateID string
	GroupID             string
	RetryOf             string
	IdempotencyKey      string
	Input               json.RawMessage
	MaxAttempts         int
}

func (s *Store) CreateOperation(in NewOperation) (domain.Operation, error) {
	if !validOperationKind(in.Kind) {
		return domain.Operation{}, errors.New("invalid operation kind")
	}
	if len(in.Input) == 0 || len(in.Input) > 1<<20 || !json.Valid(in.Input) {
		return domain.Operation{}, errors.New("invalid operation input")
	}
	in.MediaKey = strings.TrimSpace(in.MediaKey)
	in.WorkContextID = strings.TrimSpace(in.WorkContextID)
	in.WorkflowCandidateID = strings.TrimSpace(in.WorkflowCandidateID)
	in.GroupID = strings.TrimSpace(in.GroupID)
	in.IdempotencyKey = strings.TrimSpace(in.IdempotencyKey)
	if len(in.MediaKey) > 256 || len(in.WorkContextID) > 128 || len(in.WorkflowCandidateID) > 128 || len(in.GroupID) > 128 || len(in.IdempotencyKey) > 256 {
		return domain.Operation{}, errors.New("operation reference is too long")
	}
	if in.WorkContextID != "" && in.WorkflowCandidateID != "" {
		return domain.Operation{}, errors.New("an operation must belong to either a work context or a workflow candidate")
	}
	if in.MaxAttempts < 1 || in.MaxAttempts > 10 {
		in.MaxAttempts = 3
	}
	id, err := newOperationID()
	if err != nil {
		return domain.Operation{}, err
	}
	now := stamp()
	tx, err := s.db.Begin()
	if err != nil {
		return domain.Operation{}, err
	}
	defer tx.Rollback()
	if in.IdempotencyKey != "" {
		var existing string
		var existingKind, existingInput, existingCandidateID, existingWorkContextID string
		err = tx.QueryRow("SELECT id,kind,input_json,workflow_candidate_id,COALESCE(work_context_id,'') FROM operations WHERE idempotency_key=?", in.IdempotencyKey).Scan(&existing, &existingKind, &existingInput, &existingCandidateID, &existingWorkContextID)
		if err == nil {
			_ = tx.Rollback()
			if existingKind != in.Kind || existingInput != string(in.Input) || existingCandidateID != in.WorkflowCandidateID || existingWorkContextID != in.WorkContextID {
				return domain.Operation{}, ErrIdempotencyConflict
			}
			return s.GetOperation(existing)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return domain.Operation{}, err
		}
	}
	if in.WorkflowCandidateID != "" {
		var candidateStatus, runStatus string
		err = tx.QueryRow(`SELECT c.status,r.status FROM workflow_candidates c
			JOIN workflow_runs r ON r.id=c.run_id WHERE c.id=?`, in.WorkflowCandidateID).Scan(&candidateStatus, &runStatus)
		if err != nil {
			return domain.Operation{}, err
		}
		if (candidateStatus != "discovered" && candidateStatus != "pending" && candidateStatus != "running") ||
			(runStatus != "pending" && runStatus != "running") {
			return domain.Operation{}, ErrOperationConflict
		}
	}
	if in.WorkContextID != "" {
		var exists int
		if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM work_contexts WHERE id=?)`, in.WorkContextID).Scan(&exists); err != nil {
			return domain.Operation{}, err
		}
		if exists != 1 {
			return domain.Operation{}, sql.ErrNoRows
		}
	}
	_, err = tx.Exec(`INSERT INTO operations(id,kind,status,media_key,work_context_id,workflow_candidate_id,group_id,retry_of,idempotency_key,input_json,max_attempts,created_at,updated_at)
		VALUES(?,?,'pending',?,NULLIF(?,''),?,?,?,?,?,?,?,?)`, id, in.Kind, in.MediaKey, in.WorkContextID, in.WorkflowCandidateID, in.GroupID, in.RetryOf, in.IdempotencyKey, string(in.Input), in.MaxAttempts, now, now)
	if err != nil {
		return domain.Operation{}, err
	}
	if _, err = tx.Exec("INSERT INTO operation_events(operation_id,type,message,created_at) VALUES(?,'created','操作已保存',?)", id, now); err != nil {
		return domain.Operation{}, err
	}
	if err = tx.Commit(); err != nil {
		return domain.Operation{}, err
	}
	return s.GetOperation(id)
}

func (s *Store) StartOperation(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := stamp()
	result, err := tx.Exec("UPDATE operations SET status='running',attempts=attempts+1,updated_at=? WHERE id=? AND status='pending'", now, id)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return ErrOperationConflict
	}
	if _, err = tx.Exec("INSERT INTO operation_events(operation_id,type,message,created_at) VALUES(?,'started','操作开始执行',?)", id, now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) CancelOperation(id string) (domain.Operation, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return domain.Operation{}, err
	}
	defer tx.Rollback()
	now := stamp()
	updated, err := tx.Exec(`UPDATE operations SET status='cancelled',error_code='cancelled',error_message='用户已中止此操作',updated_at=? WHERE id=? AND status IN ('pending','running')`, now, id)
	if err != nil {
		return domain.Operation{}, err
	}
	changed, err := updated.RowsAffected()
	if err != nil {
		return domain.Operation{}, err
	}
	if changed != 1 {
		var exists int
		if err = tx.QueryRow("SELECT 1 FROM operations WHERE id=?", id).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
			return domain.Operation{}, sql.ErrNoRows
		} else if err != nil {
			return domain.Operation{}, err
		}
		return domain.Operation{}, ErrOperationConflict
	}
	if _, err = tx.Exec(`INSERT INTO operation_events(operation_id,type,message,created_at) VALUES(?,'cancelled','用户已请求中止；检查是否有部分外部或文件操作完成',?)`, id, now); err != nil {
		return domain.Operation{}, err
	}
	if err = tx.Commit(); err != nil {
		return domain.Operation{}, err
	}
	return s.GetOperation(id)
}

// SetOperationInboxClosed dismisses or restores a terminal standalone
// operation in the attention queue without changing its execution status.
func (s *Store) SetOperationInboxClosed(id string, closed bool) (domain.Operation, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return domain.Operation{}, err
	}
	defer tx.Rollback()
	var status, closedAt, workflowCandidateID string
	if err = tx.QueryRow(`SELECT status,inbox_closed_at,workflow_candidate_id FROM operations WHERE id=?`, id).Scan(&status, &closedAt, &workflowCandidateID); err != nil {
		return domain.Operation{}, err
	}
	if workflowCandidateID != "" || (status != "failed" && status != "needs_review") {
		return domain.Operation{}, ErrOperationConflict
	}
	currentlyClosed := closedAt != ""
	if currentlyClosed == closed {
		if err = tx.Commit(); err != nil {
			return domain.Operation{}, err
		}
		return s.GetOperation(id)
	}
	now := stamp()
	nextClosedAt, eventType, message := "", "todo_reopened", "用户将此操作重新加入待办；操作状态和历史保持不变"
	if closed {
		nextClosedAt, eventType, message = now, "todo_closed", "用户关闭此操作的待办；操作状态和历史保持不变"
	}
	if _, err = tx.Exec(`UPDATE operations SET inbox_closed_at=? WHERE id=?`, nextClosedAt, id); err != nil {
		return domain.Operation{}, err
	}
	if _, err = tx.Exec(`INSERT INTO operation_events(operation_id,type,message,created_at) VALUES(?,?,?,?)`, id, eventType, message, now); err != nil {
		return domain.Operation{}, err
	}
	if err = tx.Commit(); err != nil {
		return domain.Operation{}, err
	}
	return s.GetOperation(id)
}

func (s *Store) FinishOperation(id, status, errorCode, errorMessage string, resultJSON json.RawMessage) error {
	if status != "succeeded" && status != "failed" && status != "needs_review" {
		return errors.New("invalid terminal operation status")
	}
	if len(resultJSON) > 4<<20 || (len(resultJSON) > 0 && !json.Valid(resultJSON)) {
		return errors.New("invalid operation result")
	}
	if len(errorCode) > 100 {
		errorCode = errorCode[:100]
	}
	if len(errorMessage) > 2000 {
		errorMessage = errorMessage[:2000]
	}
	resultText := ""
	if len(resultJSON) > 0 {
		resultText = string(resultJSON)
	}
	now := stamp()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	updated, err := tx.Exec(`UPDATE operations SET status=?,result_json=?,error_code=?,error_message=?,updated_at=? WHERE id=? AND status='running'`, status, resultText, errorCode, errorMessage, now, id)
	if err != nil {
		return err
	}
	changed, err := updated.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return ErrOperationConflict
	}
	message := "操作完成"
	if status != "succeeded" {
		message = errorMessage
		if message == "" {
			message = "操作需要处理"
		}
	}
	if _, err = tx.Exec("INSERT INTO operation_events(operation_id,type,message,created_at) VALUES(?,?,?,?)", id, status, message, now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) UpdateOperationProgress(id string, progressJSON json.RawMessage) error {
	if len(progressJSON) == 0 || len(progressJSON) > 16<<10 || !json.Valid(progressJSON) {
		return errors.New("invalid operation progress")
	}
	now := stamp()
	result, err := s.db.Exec("UPDATE operations SET progress_json=?,updated_at=? WHERE id=? AND status='running'", string(progressJSON), now, id)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return ErrOperationConflict
	}
	return nil
}

func (s *Store) ListOperations(limit, offset int) ([]domain.Operation, int, error) {
	return s.ListOperationsForMedia(limit, offset, "")
}

// ListOperationsForMedia returns standalone operation records. Workflow-owned
// operations belong to their candidate and are shown only on that run's page.
func (s *Store) ListOperationsForMedia(limit, offset int, mediaKey string) ([]domain.Operation, int, error) {
	if limit < 1 || limit > 200 || offset < 0 {
		return nil, 0, errors.New("invalid operation pagination")
	}
	mediaKey = strings.TrimSpace(mediaKey)
	if len(mediaKey) > 256 {
		return nil, 0, errors.New("invalid media key")
	}
	var total int
	countQuery := "SELECT COUNT(*) FROM operations WHERE workflow_candidate_id=''"
	listQuery := `SELECT id,kind,status,media_key,group_id,retry_of,idempotency_key,error_code,error_message,progress_json,attempts,max_attempts,created_at,updated_at,workflow_candidate_id,COALESCE(work_context_id,''),inbox_closed_at,
		COALESCE((SELECT c.workflow_id FROM workflow_candidates c WHERE c.id=operations.workflow_candidate_id),''),
		COALESCE((SELECT c.run_id FROM workflow_candidates c WHERE c.id=operations.workflow_candidate_id),''),
		COALESCE((SELECT c.source_root_id FROM workflow_candidates c WHERE c.id=operations.workflow_candidate_id),''),
		COALESCE((SELECT c.source_path FROM workflow_candidates c WHERE c.id=operations.workflow_candidate_id),'')
		FROM operations WHERE workflow_candidate_id='' ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?`
	args := []any{limit, offset}
	countArgs := []any{}
	if mediaKey != "" {
		countQuery += " AND UPPER(media_key)=UPPER(?)"
		listQuery = `SELECT id,kind,status,media_key,group_id,retry_of,idempotency_key,error_code,error_message,progress_json,attempts,max_attempts,created_at,updated_at,workflow_candidate_id,COALESCE(work_context_id,''),inbox_closed_at,
			COALESCE((SELECT c.workflow_id FROM workflow_candidates c WHERE c.id=operations.workflow_candidate_id),''),
			COALESCE((SELECT c.run_id FROM workflow_candidates c WHERE c.id=operations.workflow_candidate_id),''),
			COALESCE((SELECT c.source_root_id FROM workflow_candidates c WHERE c.id=operations.workflow_candidate_id),''),
			COALESCE((SELECT c.source_path FROM workflow_candidates c WHERE c.id=operations.workflow_candidate_id),'')
			FROM operations WHERE workflow_candidate_id='' AND UPPER(media_key)=UPPER(?) ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?`
		args = []any{mediaKey, limit, offset}
		countArgs = []any{mediaKey}
	}
	if err := s.db.QueryRow(countQuery, countArgs...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.Query(listQuery, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]domain.Operation, 0)
	for rows.Next() {
		item, err := scanOperationSummary(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, item)
	}
	return items, total, rows.Err()
}

// OperationCounts reports exact counts across the independent operation
// ledger. Workflow-owned steps are counted and shown on their run detail.
func (s *Store) OperationCounts() (map[string]int, error) {
	out := map[string]int{
		"pending":      0,
		"running":      0,
		"succeeded":    0,
		"failed":       0,
		"cancelled":    0,
		"needs_review": 0,
	}
	rows, err := s.db.Query("SELECT status,COUNT(*) FROM operations WHERE workflow_candidate_id='' GROUP BY status")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var count int
		if err = rows.Scan(&status, &count); err != nil {
			return nil, err
		}
		out[status] = count
	}
	return out, rows.Err()
}

// WorkbenchOperations returns the highest-priority open operations. Exact
// totals are provided separately by OperationCounts().
func (s *Store) WorkbenchOperations(limit int) ([]domain.Operation, error) {
	if limit < 1 || limit > 200 {
		return nil, errors.New("invalid workbench operation limit")
	}
	rows, err := s.db.Query(`SELECT id,kind,status,media_key,group_id,retry_of,idempotency_key,error_code,error_message,progress_json,attempts,max_attempts,created_at,updated_at,input_json,result_json,workflow_candidate_id,COALESCE(work_context_id,''),inbox_closed_at
		FROM operations
		WHERE status IN ('needs_review','failed','running','pending') AND inbox_closed_at='' AND workflow_candidate_id=''
		ORDER BY CASE status
			WHEN 'needs_review' THEN 0
			WHEN 'failed' THEN 1
			WHEN 'running' THEN 2
			ELSE 3 END,
			updated_at DESC,id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	items := make([]domain.Operation, 0, limit)
	for rows.Next() {
		item, scanErr := scanWorkbenchOperationSummary(rows)
		if scanErr != nil {
			rows.Close()
			return nil, scanErr
		}
		items = append(items, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	return items, nil
}

func scanWorkbenchOperationSummary(row operationScanner) (domain.Operation, error) {
	var item domain.Operation
	var progressJSON, inputJSON, resultJSON sql.NullString
	err := row.Scan(&item.ID, &item.Kind, &item.Status, &item.MediaKey, &item.GroupID, &item.RetryOf, &item.IdempotencyKey, &item.ErrorCode, &item.ErrorMessage, &progressJSON, &item.Attempts, &item.MaxAttempts, &item.CreatedAt, &item.UpdatedAt, &inputJSON, &resultJSON, &item.WorkflowCandidateID, &item.WorkContextID, &item.InboxClosedAt)
	if err != nil {
		return item, err
	}
	item.Progress = json.RawMessage(progressJSON.String)
	for _, raw := range []string{inputJSON.String, resultJSON.String} {
		var projection struct {
			Title     string `json:"title"`
			CoverURL  string `json:"cover_url"`
			PosterURL string `json:"poster_url"`
			Metadata  struct {
				Title     string `json:"title"`
				CoverURL  string `json:"cover_url"`
				PosterURL string `json:"poster_url"`
			} `json:"metadata"`
		}
		if raw == "" || json.Unmarshal([]byte(raw), &projection) != nil {
			continue
		}
		if item.Title == "" {
			item.Title = projection.Metadata.Title
			if item.Title == "" {
				item.Title = projection.Title
			}
		}
		if item.CoverURL == "" {
			item.CoverURL = projection.Metadata.CoverURL
			if item.CoverURL == "" {
				item.CoverURL = projection.Metadata.PosterURL
			}
			if item.CoverURL == "" {
				item.CoverURL = projection.CoverURL
			}
			if item.CoverURL == "" {
				item.CoverURL = projection.PosterURL
			}
		}
	}
	return item, nil
}

func (s *Store) GetOperation(id string) (domain.Operation, error) {
	return scanOperation(s.db.QueryRow(`SELECT id,kind,status,media_key,group_id,retry_of,idempotency_key,input_json,result_json,progress_json,error_code,error_message,attempts,max_attempts,created_at,updated_at,workflow_candidate_id,COALESCE(work_context_id,''),inbox_closed_at,
		COALESCE((SELECT c.workflow_id FROM workflow_candidates c WHERE c.id=operations.workflow_candidate_id),''),
		COALESCE((SELECT c.run_id FROM workflow_candidates c WHERE c.id=operations.workflow_candidate_id),''),
		COALESCE((SELECT c.source_root_id FROM workflow_candidates c WHERE c.id=operations.workflow_candidate_id),''),
		COALESCE((SELECT c.source_path FROM workflow_candidates c WHERE c.id=operations.workflow_candidate_id),'')
		FROM operations WHERE id=?`, id))
}

// LatestWorkflowOperationForCandidate uses only the explicit owner column;
// group IDs are reserved for operation-to-operation relationships.
func (s *Store) LatestWorkflowOperationForCandidate(candidateID, kind string) (domain.Operation, bool, error) {
	if strings.TrimSpace(candidateID) == "" || !validOperationKind(kind) {
		return domain.Operation{}, false, errors.New("invalid workflow operation reference")
	}
	var id string
	err := s.db.QueryRow(`SELECT id FROM operations WHERE workflow_candidate_id=? AND kind=? ORDER BY created_at DESC,id DESC LIMIT 1`, candidateID, kind).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Operation{}, false, nil
	}
	if err != nil {
		return domain.Operation{}, false, err
	}
	item, err := s.GetOperation(id)
	return item, err == nil, err
}

func (s *Store) GetFileApplyForPreview(previewID string) (domain.Operation, error) {
	return scanOperation(s.db.QueryRow(`SELECT id,kind,status,media_key,group_id,retry_of,idempotency_key,input_json,result_json,progress_json,error_code,error_message,attempts,max_attempts,created_at,updated_at,workflow_candidate_id,COALESCE(work_context_id,''),inbox_closed_at,
		COALESCE((SELECT c.workflow_id FROM workflow_candidates c WHERE c.id=operations.workflow_candidate_id),''),
		COALESCE((SELECT c.run_id FROM workflow_candidates c WHERE c.id=operations.workflow_candidate_id),''),
		COALESCE((SELECT c.source_root_id FROM workflow_candidates c WHERE c.id=operations.workflow_candidate_id),''),
		COALESCE((SELECT c.source_path FROM workflow_candidates c WHERE c.id=operations.workflow_candidate_id),'')
		FROM operations WHERE kind='files.apply' AND group_id=? ORDER BY created_at DESC LIMIT 1`, previewID))
}

// RequeueFileApply reuses the original operation ID so the file commit's
// receipt and private staging recovery remain idempotent across manual retries.
func (s *Store) RequeueFileApply(id string) (domain.Operation, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return domain.Operation{}, err
	}
	defer tx.Rollback()
	now := stamp()
	result, err := tx.Exec(`UPDATE operations SET status='pending',result_json='',progress_json='',error_code='',error_message='',max_attempts=MAX(max_attempts,attempts+1),updated_at=?
		WHERE id=? AND kind='files.apply' AND status='failed'`, now, id)
	if err != nil {
		return domain.Operation{}, err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return domain.Operation{}, err
	}
	if changed != 1 {
		return domain.Operation{}, ErrOperationConflict
	}
	if _, err = tx.Exec("INSERT INTO operation_events(operation_id,type,message,created_at) VALUES(?,'manual_retry','用户手动重试文件提交；沿用原提交编号恢复暂存或核对回执',?)", id, now); err != nil {
		return domain.Operation{}, err
	}
	if err = tx.Commit(); err != nil {
		return domain.Operation{}, err
	}
	return s.GetOperation(id)
}

func (s *Store) OperationEvents(id string) ([]domain.OperationEvent, error) {
	rows, err := s.db.Query("SELECT id,operation_id,type,message,created_at FROM operation_events WHERE operation_id=? ORDER BY id", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := make([]domain.OperationEvent, 0)
	for rows.Next() {
		var item domain.OperationEvent
		if err = rows.Scan(&item.ID, &item.OperationID, &item.Type, &item.Message, &item.CreatedAt); err != nil {
			return nil, err
		}
		events = append(events, item)
	}
	return events, rows.Err()
}

func (s *Store) RetryOperation(id string) (domain.Operation, error) {
	old, err := s.GetOperation(id)
	if err != nil {
		return domain.Operation{}, err
	}
	if old.WorkflowCandidateID != "" || (old.Status != "failed" && old.Status != "needs_review") {
		return domain.Operation{}, ErrOperationConflict
	}
	return s.CreateOperation(NewOperation{Kind: old.Kind, MediaKey: old.MediaKey, WorkContextID: old.WorkContextID, WorkflowCandidateID: old.WorkflowCandidateID, GroupID: old.GroupID, RetryOf: old.ID, Input: old.Input, MaxAttempts: old.MaxAttempts})
}

type operationScanner interface {
	Scan(dest ...any) error
}

func scanOperation(row operationScanner) (domain.Operation, error) {
	var item domain.Operation
	var inputJSON, resultJSON, progressJSON sql.NullString
	err := row.Scan(&item.ID, &item.Kind, &item.Status, &item.MediaKey, &item.GroupID, &item.RetryOf, &item.IdempotencyKey, &inputJSON, &resultJSON, &progressJSON, &item.ErrorCode, &item.ErrorMessage, &item.Attempts, &item.MaxAttempts, &item.CreatedAt, &item.UpdatedAt, &item.WorkflowCandidateID, &item.WorkContextID, &item.InboxClosedAt, &item.WorkflowID, &item.WorkflowRunID, &item.WorkflowSourceRootID, &item.WorkflowSourcePath)
	if err != nil {
		return item, err
	}
	item.Input = json.RawMessage(inputJSON.String)
	item.Result = json.RawMessage(resultJSON.String)
	item.Progress = json.RawMessage(progressJSON.String)
	return item, err
}

func scanOperationSummary(row operationScanner) (domain.Operation, error) {
	var item domain.Operation
	var progressJSON sql.NullString
	err := row.Scan(&item.ID, &item.Kind, &item.Status, &item.MediaKey, &item.GroupID, &item.RetryOf, &item.IdempotencyKey, &item.ErrorCode, &item.ErrorMessage, &progressJSON, &item.Attempts, &item.MaxAttempts, &item.CreatedAt, &item.UpdatedAt, &item.WorkflowCandidateID, &item.WorkContextID, &item.InboxClosedAt, &item.WorkflowID, &item.WorkflowRunID, &item.WorkflowSourceRootID, &item.WorkflowSourcePath)
	if err != nil {
		return item, err
	}
	item.Progress = json.RawMessage(progressJSON.String)
	return item, err
}

func newOperationID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func validOperationKind(value string) bool {
	switch value {
	case "metadata.lookup", "files.preview", "files.apply", "subtitles.search", "subtitles.download", "notion.upsert", "media_server.refresh", "javdb.remove_from_list", "javdb.add_to_list", "javlibrary.mark_owned", "javlibrary.add_to_wanted", "release_list.add", "release_list.remove":
		return true
	default:
		return false
	}
}
