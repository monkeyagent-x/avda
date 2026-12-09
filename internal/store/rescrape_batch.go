package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"avda/internal/domain"
)

type NewRescrapeBatchItem struct {
	ItemIndex         int
	TargetPath        string
	Number            string
	Status            string
	PlanVersion       string
	ErrorCode         string
	ErrorMessage      string
	Warnings          []string
	Blockers          []string
	PreviewResult     json.RawMessage
	ApplyStatus       string
	ApplyErrorCode    string
	ApplyErrorMessage string
	ApplyResult       json.RawMessage
}

func marshalStringSlice(values []string) string {
	if len(values) == 0 {
		return "[]"
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return "[]"
	}
	return string(encoded)
}

func unmarshalStringSlice(raw string) []string {
	if strings.TrimSpace(raw) == "" || raw == "[]" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

func (s *Store) CreateRescrapeBatchOperation(in NewOperation, items []NewRescrapeBatchItem, previewOperationID string) (domain.Operation, error) {
	if in.Kind != "library.rescrape_batch_preview" && in.Kind != "library.rescrape_batch_apply" {
		return domain.Operation{}, errors.New("invalid batch operation kind")
	}
	if len(in.Input) == 0 || len(in.Input) > 1<<20 || !json.Valid(in.Input) {
		return domain.Operation{}, errors.New("invalid operation input")
	}
	in.MediaKey = strings.TrimSpace(in.MediaKey)
	in.GroupID = strings.TrimSpace(in.GroupID)
	in.IdempotencyKey = strings.TrimSpace(in.IdempotencyKey)
	if in.MaxAttempts < 1 || in.MaxAttempts > 10 {
		in.MaxAttempts = 1
	}
	id, err := newOperationID()
	if err != nil {
		return domain.Operation{}, err
	}
	now := stamp()
	var existingID string
	err = s.withTx(func(tx *sql.Tx) error {
		if in.IdempotencyKey != "" {
			var existingKind, existingInput string
			qErr := tx.QueryRow("SELECT id,kind,input_json FROM operations WHERE idempotency_key=?", in.IdempotencyKey).Scan(&existingID, &existingKind, &existingInput)
			if qErr == nil {
				if existingKind != in.Kind || existingInput != string(in.Input) {
					return ErrIdempotencyConflict
				}
				return nil
			}
			if !errors.Is(qErr, sql.ErrNoRows) {
				return qErr
			}
		}
		if _, qErr := tx.Exec(`INSERT INTO operations(id,kind,status,media_key,group_id,retry_of,idempotency_key,input_json,max_attempts,created_at,updated_at)
			VALUES(?,?,'pending',?,?,?,?,?,?,?,?)`, id, in.Kind, in.MediaKey, in.GroupID, in.RetryOf, in.IdempotencyKey, string(in.Input), in.MaxAttempts, now, now); qErr != nil {
			return qErr
		}
		for _, item := range items {
			status := item.Status
			if status == "" {
				status = "pending"
			}
			if _, qErr := tx.Exec(`INSERT INTO rescrape_batch_items(
				operation_id,item_index,target_path,number,status,plan_version,error_code,error_message,
				warnings_json,blockers_json,preview_result_json,apply_status,apply_error_code,apply_error_message,apply_result_json,
				created_at,updated_at)
				VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				id, item.ItemIndex, item.TargetPath, item.Number, status, item.PlanVersion, item.ErrorCode, item.ErrorMessage,
				marshalStringSlice(item.Warnings), marshalStringSlice(item.Blockers), string(item.PreviewResult),
				item.ApplyStatus, item.ApplyErrorCode, item.ApplyErrorMessage, string(item.ApplyResult),
				now, now); qErr != nil {
				return qErr
			}
		}
		summary, qErr := computeBatchSummaryTx(tx, id, previewOperationID)
		if qErr != nil {
			return qErr
		}
		progressRaw, _ := json.Marshal(summary)
		if _, qErr = tx.Exec("UPDATE operations SET progress_json=? WHERE id=?", string(progressRaw), id); qErr != nil {
			return qErr
		}
		_, qErr = tx.Exec("INSERT INTO operation_events(operation_id,type,message,created_at) VALUES(?,'created','批量重新刮削操作已保存',?)", id, now)
		return qErr
	})
	if err != nil {
		return domain.Operation{}, err
	}
	if existingID != "" {
		return s.GetOperation(existingID)
	}
	return s.GetOperation(id)
}

func (s *Store) ListRescrapeBatchItems(operationID string) ([]domain.RescrapeBatchItem, error) {
	rows, err := s.db.Query(`SELECT id,operation_id,item_index,target_path,number,status,plan_version,error_code,error_message,
		warnings_json,blockers_json,preview_result_json,apply_status,apply_error_code,apply_error_message,apply_result_json,
		created_at,updated_at
		FROM rescrape_batch_items WHERE operation_id=? ORDER BY item_index ASC`, operationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.RescrapeBatchItem, 0)
	for rows.Next() {
		var item domain.RescrapeBatchItem
		var warningsRaw, blockersRaw, previewRaw, applyRaw string
		if err := rows.Scan(
			&item.ID, &item.OperationID, &item.ItemIndex, &item.TargetPath, &item.Number, &item.Status,
			&item.PlanVersion, &item.ErrorCode, &item.ErrorMessage, &warningsRaw, &blockersRaw, &previewRaw,
			&item.ApplyStatus, &item.ApplyErrorCode, &item.ApplyErrorMessage, &applyRaw, &item.CreatedAt, &item.UpdatedAt,
		); err != nil {
			return nil, err
		}
		item.Warnings = unmarshalStringSlice(warningsRaw)
		item.Blockers = unmarshalStringSlice(blockersRaw)
		if previewRaw != "" && json.Valid([]byte(previewRaw)) {
			item.PreviewResult = json.RawMessage(previewRaw)
		}
		if applyRaw != "" && json.Valid([]byte(applyRaw)) {
			item.ApplyResult = json.RawMessage(applyRaw)
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) SetRescrapeBatchItemRunning(operationID string, itemIndex int, isApply bool) error {
	now := stamp()
	return s.withTx(func(tx *sql.Tx) error {
		if isApply {
			if _, err := tx.Exec(`UPDATE rescrape_batch_items SET status='running',apply_status='running',apply_error_code='',apply_error_message='',updated_at=? WHERE operation_id=? AND item_index=?`, now, operationID, itemIndex); err != nil {
				return err
			}
		} else {
			if _, err := tx.Exec(`UPDATE rescrape_batch_items SET status='running',error_code='',error_message='',updated_at=? WHERE operation_id=? AND item_index=?`, now, operationID, itemIndex); err != nil {
				return err
			}
		}
		return refreshBatchProgressTx(tx, operationID)
	})
}

func (s *Store) FinishRescrapeBatchItemPreview(operationID string, itemIndex int, status, planVersion, errorCode, errorMessage string, warnings, blockers []string, previewResult json.RawMessage) error {
	now := stamp()
	return s.withTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE rescrape_batch_items
			SET status=?,plan_version=?,error_code=?,error_message=?,warnings_json=?,blockers_json=?,preview_result_json=?,updated_at=?
			WHERE operation_id=? AND item_index=?`,
			status, planVersion, errorCode, errorMessage, marshalStringSlice(warnings), marshalStringSlice(blockers), string(previewResult), now, operationID, itemIndex); err != nil {
			return err
		}
		return refreshBatchProgressTx(tx, operationID)
	})
}

func (s *Store) FinishRescrapeBatchItemApply(operationID string, itemIndex int, status, applyStatus, errorCode, errorMessage string, applyResult json.RawMessage) error {
	now := stamp()
	return s.withTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE rescrape_batch_items
			SET status=?,apply_status=?,apply_error_code=?,apply_error_message=?,apply_result_json=?,updated_at=?
			WHERE operation_id=? AND item_index=?`,
			status, applyStatus, errorCode, errorMessage, string(applyResult), now, operationID, itemIndex); err != nil {
			return err
		}
		return refreshBatchProgressTx(tx, operationID)
	})
}

func (s *Store) ComputeRescrapeBatchSummary(operationID, previewOperationID string) (domain.RescrapeBatchSummary, error) {
	var summary domain.RescrapeBatchSummary
	err := s.withTx(func(tx *sql.Tx) error {
		var qErr error
		summary, qErr = computeBatchSummaryTx(tx, operationID, previewOperationID)
		return qErr
	})
	return summary, err
}

func (s *Store) RetryRescrapeBatchOperation(previousID string) (domain.Operation, error) {
	old, err := s.GetOperation(previousID)
	if err != nil {
		return domain.Operation{}, err
	}
	if old.Kind != "library.rescrape_batch_preview" && old.Kind != "library.rescrape_batch_apply" {
		return domain.Operation{}, ErrOperationConflict
	}
	if old.Status != "failed" && old.Status != "needs_review" {
		return domain.Operation{}, ErrOperationConflict
	}
	oldItems, err := s.ListRescrapeBatchItems(previousID)
	if err != nil {
		return domain.Operation{}, err
	}
	retryItems := make([]NewRescrapeBatchItem, 0, len(oldItems))
	hasRetryable := false
	for _, item := range oldItems {
		next := NewRescrapeBatchItem{
			ItemIndex:     item.ItemIndex,
			TargetPath:    item.TargetPath,
			Number:        item.Number,
			Status:        item.Status,
			PlanVersion:   item.PlanVersion,
			Warnings:      item.Warnings,
			Blockers:      item.Blockers,
			PreviewResult: item.PreviewResult,
			ApplyStatus:   item.ApplyStatus,
			ApplyResult:   item.ApplyResult,
		}
		if old.Kind == "library.rescrape_batch_preview" {
			if item.Status != "succeeded" && item.Status != "skipped" {
				hasRetryable = true
				next.Status = "pending"
				next.PlanVersion = ""
				next.ErrorCode = ""
				next.ErrorMessage = ""
				next.Warnings = nil
				next.Blockers = nil
				next.PreviewResult = nil
			}
		} else {
			// Batch apply: keep already succeeded/skipped items; retry failed/pending/running/needs_review items.
			if item.Status != "succeeded" && item.Status != "skipped" {
				hasRetryable = true
				next.Status = "pending"
				next.ApplyStatus = "pending"
				next.ApplyErrorCode = ""
				next.ApplyErrorMessage = ""
				next.ApplyResult = nil
			}
		}
		retryItems = append(retryItems, next)
	}
	if !hasRetryable {
		return domain.Operation{}, ErrOperationConflict
	}
	previewID := ""
	if old.Kind == "library.rescrape_batch_apply" {
		previewID = old.GroupID
	}
	return s.CreateRescrapeBatchOperation(NewOperation{
		Kind:        old.Kind,
		MediaKey:    old.MediaKey,
		GroupID:     old.GroupID,
		RetryOf:     old.ID,
		Input:       old.Input,
		MaxAttempts: 1,
	}, retryItems, previewID)
}

func refreshBatchProgressTx(tx *sql.Tx, operationID string) error {
	var kind, groupID string
	if err := tx.QueryRow("SELECT kind,group_id FROM operations WHERE id=?", operationID).Scan(&kind, &groupID); err != nil {
		return err
	}
	previewID := ""
	if kind == "library.rescrape_batch_apply" {
		previewID = groupID
	}
	summary, err := computeBatchSummaryTx(tx, operationID, previewID)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(summary)
	if err != nil {
		return err
	}
	_, err = tx.Exec("UPDATE operations SET progress_json=?,updated_at=? WHERE id=?", string(raw), stamp(), operationID)
	return err
}

func computeBatchSummaryTx(tx *sql.Tx, operationID, previewOperationID string) (domain.RescrapeBatchSummary, error) {
	summary := domain.RescrapeBatchSummary{PreviewOperationID: previewOperationID}
	rows, err := tx.Query("SELECT status,apply_status FROM rescrape_batch_items WHERE operation_id=?", operationID)
	if err != nil {
		return summary, err
	}
	defer rows.Close()
	for rows.Next() {
		var status, applyStatus string
		if err := rows.Scan(&status, &applyStatus); err != nil {
			return summary, err
		}
		summary.Total++
		switch status {
		case "pending":
			summary.Pending++
		case "running":
			summary.Running++
		case "succeeded":
			summary.Succeeded++
		case "needs_review":
			summary.NeedsReview++
		case "failed":
			summary.Failed++
		case "skipped":
			summary.Skipped++
		}
		switch applyStatus {
		case "saved":
			summary.Saved++
		case "unchanged":
			summary.Unchanged++
		}
	}
	return summary, rows.Err()
}
