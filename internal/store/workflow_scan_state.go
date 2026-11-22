package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"avda/internal/metadata"
	"avda/internal/workflowscan"
)

// Scan observation keys may include an opaque import-root prefix before a
// source-relative path, so permit that small prefix beyond normal path limits.
const maxWorkflowScanPathBytes = 8192

var workflowCandidateStatuses = map[string]struct{}{
	"discovered":         {},
	"pending":            {},
	"running":            {},
	"needs_confirmation": {},
	"succeeded":          {},
	"failed":             {},
	"cancelled":          {},
	"skipped":            {},
	"needs_review":       {},
}

var ErrWorkflowCandidateConflict = errors.New("workflow candidate cannot be closed in its current state")

// WorkflowCandidate is a durable record of a stable file found by a scan.
// Fingerprint is unique within one workflow, so repeat scans retain the first
// run association and processing history.
type WorkflowCandidate struct {
	ID                 string                       `json:"id"`
	RunID              string                       `json:"run_id"`
	WorkflowID         string                       `json:"workflow_id"`
	SourceRootID       string                       `json:"source_root_id,omitempty"`
	SourcePath         string                       `json:"source_path"`
	ReleaseItemID      string                       `json:"release_item_id,omitempty"`
	ReleaseItemTitle   string                       `json:"release_item_title,omitempty"`
	Identity           string                       `json:"identity"`
	Fingerprint        string                       `json:"fingerprint"`
	Size               int64                        `json:"size"`
	ModTime            time.Time                    `json:"mtime"`
	Status             string                       `json:"status"`
	CurrentStep        string                       `json:"current_step"`
	OperationID        string                       `json:"operation_id"`
	Overrides          map[string]metadata.Override `json:"overrides,omitempty"`
	RetryCount         int                          `json:"retry_count"`
	StepAttempts       map[string]int               `json:"-"`
	ReviewAcceptedStep string                       `json:"-"`
	Error              string                       `json:"error"`
	CreatedAt          string                       `json:"created_at"`
	UpdatedAt          string                       `json:"updated_at"`
}

// NormalizeWorkflowScanPath returns a clean slash-separated path within the
// configured scan root. It rejects absolute paths and paths that escape the
// root after normalization.
func NormalizeWorkflowScanPath(relativePath string) (string, error) {
	if relativePath == "" || len(relativePath) > maxWorkflowScanPathBytes || strings.ContainsRune(relativePath, 0) || strings.Contains(relativePath, `\`) {
		return "", errors.New("invalid workflow scan path")
	}
	cleaned := path.Clean(relativePath)
	if path.IsAbs(cleaned) || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", errors.New("workflow scan path must stay inside the scan root")
	}
	return cleaned, nil
}

// WorkflowScanFingerprint hashes the normalized relative path, size, and
// modification time (Unix nanoseconds) to deduplicate stable files per
// workflow across scans.
func WorkflowScanFingerprint(relativePath string, size int64, modTime time.Time) (string, error) {
	cleaned, err := NormalizeWorkflowScanPath(relativePath)
	if err != nil {
		return "", err
	}
	if size < 0 {
		return "", errors.New("workflow scan file size cannot be negative")
	}
	var input strings.Builder
	input.Grow(len(cleaned) + 48)
	input.WriteString(cleaned)
	input.WriteByte(0)
	input.WriteString(strconv.FormatInt(size, 10))
	input.WriteByte(0)
	input.WriteString(strconv.FormatInt(modTime.UTC().UnixNano(), 10))
	sum := sha256.Sum256([]byte(input.String()))
	return hex.EncodeToString(sum[:]), nil
}

// LoadWorkflowScanObservations reads the last completed scan snapshot as a
// map keyed by normalized root-relative path.
func (s *Store) LoadWorkflowScanObservations(workflowID string) (map[string]workflowscan.Observation, error) {
	if !validWorkflowID(workflowID) {
		return nil, fmt.Errorf("%w: invalid workflow id", ErrInvalidWorkflow)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var exists int
	if err = tx.QueryRow("SELECT 1 FROM workflows WHERE id=?", workflowID).Scan(&exists); err != nil {
		return nil, err
	}
	rows, err := tx.Query(`SELECT path,size,mtime,first_seen_at,last_seen_at
		FROM workflow_scan_observations WHERE workflow_id=? ORDER BY path`, workflowID)
	if err != nil {
		return nil, err
	}
	observations := make(map[string]workflowscan.Observation)
	for rows.Next() {
		var item workflowscan.Observation
		var modTime int64
		var firstSeenAt, lastSeenAt string
		if err = rows.Scan(&item.Path, &item.Size, &modTime, &firstSeenAt, &lastSeenAt); err != nil {
			rows.Close()
			return nil, err
		}
		item.ModTime = time.Unix(0, modTime).UTC()
		if item.FirstSeenAt, err = time.Parse(time.RFC3339Nano, firstSeenAt); err != nil {
			rows.Close()
			return nil, fmt.Errorf("decode workflow observation first_seen_at: %w", err)
		}
		if item.LastSeenAt, err = time.Parse(time.RFC3339Nano, lastSeenAt); err != nil {
			rows.Close()
			return nil, fmt.Errorf("decode workflow observation last_seen_at: %w", err)
		}
		item.FirstSeenAt = item.FirstSeenAt.UTC()
		item.LastSeenAt = item.LastSeenAt.UTC()
		observations[item.Path] = item
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err = rows.Close(); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return observations, nil
}

// ReplaceWorkflowScanObservations atomically replaces the prior complete scan
// snapshot. Callers should use it only when workflowscan.Result.Complete is
// true. A matching path, size, and mtime retains its original first-seen time.
func (s *Store) ReplaceWorkflowScanObservations(workflowID string, input []workflowscan.Observation) error {
	if !validWorkflowID(workflowID) {
		return fmt.Errorf("%w: invalid workflow id", ErrInvalidWorkflow)
	}
	items := make([]workflowscan.Observation, len(input))
	seen := make(map[string]struct{}, len(input))
	for i, item := range input {
		cleaned, err := NormalizeWorkflowScanPath(item.Path)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidWorkflow, err)
		}
		if item.Size < 0 {
			return fmt.Errorf("%w: workflow scan file size cannot be negative", ErrInvalidWorkflow)
		}
		if _, exists := seen[cleaned]; exists {
			return fmt.Errorf("%w: duplicate workflow scan path %q", ErrInvalidWorkflow, cleaned)
		}
		seen[cleaned] = struct{}{}
		item.Path = cleaned
		item.ModTime = item.ModTime.UTC()
		item.FirstSeenAt = item.FirstSeenAt.UTC()
		item.LastSeenAt = item.LastSeenAt.UTC()
		items[i] = item
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists int
	if err = tx.QueryRow("SELECT 1 FROM workflows WHERE id=?", workflowID).Scan(&exists); err != nil {
		return err
	}
	prior := make(map[string]workflowscan.Observation)
	rows, err := tx.Query(`SELECT path,size,mtime,first_seen_at,last_seen_at
		FROM workflow_scan_observations WHERE workflow_id=?`, workflowID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var item workflowscan.Observation
		var modTime int64
		var firstSeenAt, lastSeenAt string
		if err = rows.Scan(&item.Path, &item.Size, &modTime, &firstSeenAt, &lastSeenAt); err != nil {
			rows.Close()
			return err
		}
		item.ModTime = time.Unix(0, modTime).UTC()
		if item.FirstSeenAt, err = time.Parse(time.RFC3339Nano, firstSeenAt); err != nil {
			rows.Close()
			return fmt.Errorf("decode workflow observation first_seen_at: %w", err)
		}
		if item.LastSeenAt, err = time.Parse(time.RFC3339Nano, lastSeenAt); err != nil {
			rows.Close()
			return fmt.Errorf("decode workflow observation last_seen_at: %w", err)
		}
		prior[item.Path] = item
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err = rows.Close(); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM workflow_scan_observations WHERE workflow_id=?", workflowID); err != nil {
		return err
	}
	now := time.Now().UTC()
	for i := range items {
		item := &items[i]
		firstSeenAt := item.FirstSeenAt
		if old, ok := prior[item.Path]; ok && old.Size == item.Size && old.ModTime.Equal(item.ModTime) {
			firstSeenAt = old.FirstSeenAt
		}
		if firstSeenAt.IsZero() {
			firstSeenAt = now
		}
		lastSeenAt := item.LastSeenAt
		if lastSeenAt.IsZero() {
			lastSeenAt = now
		}
		_, err = tx.Exec(`INSERT INTO workflow_scan_observations(workflow_id,path,size,mtime,first_seen_at,last_seen_at)
			VALUES(?,?,?,?,?,?)`, workflowID, item.Path, item.Size, item.ModTime.UnixNano(), firstSeenAt.UTC().Format(time.RFC3339Nano), lastSeenAt.UTC().Format(time.RFC3339Nano))
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CreateWorkflowCandidate creates a stable-file record once per workflow and
// fingerprint. Later runs reuse the original record except when an explicit
// manual scan rediscovers a candidate cancelled with its whole prior run; that
// retry gets a run-scoped fingerprint so both runs retain their own history.
func (s *Store) CreateWorkflowCandidate(runID string, input workflowscan.Candidate) (WorkflowCandidate, bool, error) {
	if !validWorkflowID(runID) {
		return WorkflowCandidate{}, false, fmt.Errorf("%w: invalid workflow run id", ErrInvalidWorkflow)
	}
	sourcePath, err := NormalizeWorkflowScanPath(input.Path)
	if err != nil {
		return WorkflowCandidate{}, false, fmt.Errorf("%w: %v", ErrInvalidWorkflow, err)
	}
	fingerprint, err := WorkflowScanFingerprint(sourcePath, input.Size, input.ModTime)
	if err != nil {
		return WorkflowCandidate{}, false, fmt.Errorf("%w: %v", ErrInvalidWorkflow, err)
	}
	if input.RootID != "" && !validImportRootID(input.RootID) {
		return WorkflowCandidate{}, false, fmt.Errorf("%w: invalid candidate import root", ErrInvalidWorkflow)
	}
	if input.RootID != "" {
		sum := sha256.Sum256([]byte(input.RootID + "\x00" + fingerprint))
		fingerprint = hex.EncodeToString(sum[:])
	}
	identity := strings.TrimSpace(input.JAVNumber)
	if len(identity) > 256 || strings.ContainsRune(identity, 0) {
		return WorkflowCandidate{}, false, fmt.Errorf("%w: invalid candidate identity", ErrInvalidWorkflow)
	}
	id, err := newWorkflowID("cand_")
	if err != nil {
		return WorkflowCandidate{}, false, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return WorkflowCandidate{}, false, err
	}
	defer tx.Rollback()
	var workflowID, runStatus, runTrigger, runSource string
	if err = tx.QueryRow("SELECT workflow_id,status,trigger,source FROM workflow_runs WHERE id=?", runID).Scan(&workflowID, &runStatus, &runTrigger, &runSource); err != nil {
		return WorkflowCandidate{}, false, err
	}
	if runStatus != "pending" && runStatus != "running" {
		return WorkflowCandidate{}, false, ErrWorkflowConflict
	}
	var existing WorkflowCandidate
	existing, err = scanWorkflowCandidate(tx.QueryRow(workflowCandidateSelect+" WHERE workflow_id=? AND fingerprint=?", workflowID, fingerprint))
	if err == nil {
		// Closing an entire run cancels its unfinished candidates, but must not
		// make their files look successfully processed forever. A later explicit
		// manual directory scan can create a fresh candidate while preserving the
		// cancelled run's original candidate and history. Successful, skipped,
		// failed, review, and active candidates continue to deduplicate normally.
		if existing.Status == "cancelled" && runTrigger == "manual" && runSource == "" {
			rows, queryErr := tx.Query(`SELECT id,status,run_id FROM workflow_candidates
				WHERE workflow_id=? AND source_root_id=? AND source_path=? AND size=? AND mtime=?
				ORDER BY created_at DESC,id DESC`, workflowID, input.RootID, sourcePath, input.Size, input.ModTime.UTC().UnixNano())
			if queryErr != nil {
				return WorkflowCandidate{}, false, queryErr
			}
			sameRunID, priorNonCancelledID := "", ""
			for rows.Next() {
				var candidateID, candidateStatus, candidateRunID string
				if err = rows.Scan(&candidateID, &candidateStatus, &candidateRunID); err != nil {
					rows.Close()
					return WorkflowCandidate{}, false, err
				}
				if candidateRunID == runID {
					sameRunID = candidateID
				}
				if candidateStatus != "cancelled" {
					priorNonCancelledID = candidateID
				}
			}
			if err = rows.Err(); err != nil {
				rows.Close()
				return WorkflowCandidate{}, false, err
			}
			if err = rows.Close(); err != nil {
				return WorkflowCandidate{}, false, err
			}
			if sameRunID != "" || priorNonCancelledID != "" {
				id := sameRunID
				if id == "" {
					id = priorNonCancelledID
				}
				existing, err = scanWorkflowCandidate(tx.QueryRow(workflowCandidateSelect+" WHERE id=?", id))
				if err != nil {
					return WorkflowCandidate{}, false, err
				}
				if err = tx.Commit(); err != nil {
					return WorkflowCandidate{}, false, err
				}
				return existing, false, nil
			}
			sum := sha256.Sum256([]byte("cancelled-candidate-retry\x00" + runID + "\x00" + fingerprint))
			fingerprint = hex.EncodeToString(sum[:])
			// Continue through the insert path below. The original lookup found
			// a cancelled candidate, but this run-scoped fingerprint is new.
			err = sql.ErrNoRows
		} else {
			if err = tx.Commit(); err != nil {
				return WorkflowCandidate{}, false, err
			}
			return existing, false, nil
		}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return WorkflowCandidate{}, false, err
	}
	var archived int
	if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM workflow_candidate_fingerprints WHERE workflow_id=? AND fingerprint=?)`, workflowID, fingerprint).Scan(&archived); err != nil {
		return WorkflowCandidate{}, false, err
	}
	if archived != 0 {
		if err = tx.Commit(); err != nil {
			return WorkflowCandidate{}, false, err
		}
		return WorkflowCandidate{}, false, nil
	}
	now := stamp()
	item := WorkflowCandidate{
		ID:           id,
		RunID:        runID,
		WorkflowID:   workflowID,
		SourceRootID: input.RootID,
		SourcePath:   sourcePath,
		Identity:     identity,
		Fingerprint:  fingerprint,
		Size:         input.Size,
		ModTime:      input.ModTime.UTC(),
		Status:       "discovered",
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	_, err = tx.Exec(`INSERT INTO workflow_candidates(id,run_id,workflow_id,source_root_id,source_path,release_item_id,release_item_title,identity,fingerprint,size,mtime,status,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, item.ID, item.RunID, item.WorkflowID, item.SourceRootID, item.SourcePath, item.ReleaseItemID, item.ReleaseItemTitle, item.Identity, item.Fingerprint, item.Size, item.ModTime.UnixNano(), item.Status, item.CreatedAt, item.UpdatedAt)
	if err != nil {
		return WorkflowCandidate{}, false, err
	}
	if _, err = tx.Exec("UPDATE workflow_runs SET candidate_count=candidate_count+1,updated_at=? WHERE id=?", item.CreatedAt, runID); err != nil {
		return WorkflowCandidate{}, false, err
	}
	if err = tx.Commit(); err != nil {
		return WorkflowCandidate{}, false, err
	}
	return item, true, nil
}

func (s *Store) ListWorkflowCandidates(runID string) ([]WorkflowCandidate, error) {
	if !validWorkflowID(runID) {
		return nil, fmt.Errorf("%w: invalid workflow run id", ErrInvalidWorkflow)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var exists int
	if err = tx.QueryRow("SELECT 1 FROM workflow_runs WHERE id=?", runID).Scan(&exists); err != nil {
		return nil, err
	}
	rows, err := tx.Query(workflowCandidateSelect+" WHERE run_id=? ORDER BY created_at,id", runID)
	if err != nil {
		return nil, err
	}
	items := make([]WorkflowCandidate, 0)
	for rows.Next() {
		item, scanErr := scanWorkflowCandidate(rows)
		if scanErr != nil {
			rows.Close()
			return nil, scanErr
		}
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err = rows.Close(); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return items, nil
}

func (s *Store) GetWorkflowCandidate(id string) (WorkflowCandidate, error) {
	if !validWorkflowID(id) {
		return WorkflowCandidate{}, fmt.Errorf("%w: invalid workflow candidate id", ErrInvalidWorkflow)
	}
	return scanWorkflowCandidate(s.db.QueryRow(workflowCandidateSelect+" WHERE id=?", id))
}

func (s *Store) UpdateWorkflowCandidate(id, status, currentStep, operationID, errorMessage string) error {
	if !validWorkflowID(id) || !validWorkflowCandidateStatus(status) || !validCandidateField(currentStep, 64) || !validCandidateField(operationID, 128) || len(errorMessage) > 2000 || strings.ContainsRune(errorMessage, 0) {
		return fmt.Errorf("%w: invalid workflow candidate progress", ErrInvalidWorkflow)
	}
	result, err := s.db.Exec(`UPDATE workflow_candidates SET status=?,current_step=?,operation_id=?,error=?,updated_at=? WHERE id=? AND status!='cancelled'`,
		status, currentStep, operationID, errorMessage, stamp(), id)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return sql.ErrNoRows
	}
	return nil
}

// SkipWorkflowCandidate closes one paused workflow candidate while preserving
// the current operation and all of its audit history.
func (s *Store) SkipWorkflowCandidate(id string) error {
	if !validWorkflowID(id) {
		return fmt.Errorf("%w: invalid workflow candidate id", ErrInvalidWorkflow)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status, operationID string
	if err = tx.QueryRow(`SELECT status,operation_id FROM workflow_candidates WHERE id=?`, id).Scan(&status, &operationID); err != nil {
		return err
	}
	if status != "needs_confirmation" && status != "needs_review" && status != "failed" {
		return ErrWorkflowCandidateConflict
	}
	now := stamp()
	updated, err := tx.Exec(`UPDATE workflow_candidates SET status='skipped',updated_at=? WHERE id=? AND status=?`, now, id, status)
	if err != nil {
		return err
	}
	changed, err := updated.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return ErrWorkflowCandidateConflict
	}
	if operationID != "" {
		if _, err = tx.Exec(`INSERT INTO operation_events(operation_id,type,message,created_at) VALUES(?,'workflow_candidate_skipped','用户关闭此工作流候选待办；操作记录保留',?)`, operationID, now); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return nil
}

// ConfirmWorkflowCandidate atomically consumes a user's confirmation. A
// repeated request cannot return the same candidate to pending a second time.
func (s *Store) ConfirmWorkflowCandidate(id string) error {
	if !validWorkflowID(id) {
		return fmt.Errorf("%w: invalid workflow candidate id", ErrInvalidWorkflow)
	}
	result, err := s.db.Exec(`UPDATE workflow_candidates SET status='pending',error='',updated_at=?
		WHERE id=? AND status='needs_confirmation'`, stamp(), id)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed == 1 {
		return nil
	}
	var exists int
	if err := s.db.QueryRow("SELECT 1 FROM workflow_candidates WHERE id=?", id).Scan(&exists); err != nil {
		return err
	}
	return ErrWorkflowConflict
}

// RepairWorkflowCandidate saves human corrections for a metadata review and
// returns the candidate to the durable queue. Accepting a manual title is an
// explicit authorization to proceed with that metadata result.
func (s *Store) RepairWorkflowCandidate(id, expectedStep, identity string, overrides map[string]metadata.Override, acceptManualMetadata bool) error {
	identity = metadata.NormalizeNumber(identity)
	if !validWorkflowID(id) || !validCandidateField(expectedStep, 64) || len(identity) > 256 || metadata.ValidateQuery(metadata.MetadataQuery{MediaType: "jav", Number: identity}) != nil {
		return fmt.Errorf("%w: invalid workflow candidate identity", ErrInvalidWorkflow)
	}
	if len(overrides) > 2 {
		return fmt.Errorf("%w: too many candidate metadata overrides", ErrInvalidWorkflow)
	}
	for field := range overrides {
		if field != "title" && field != "actors" {
			return fmt.Errorf("%w: unsupported candidate metadata override", ErrInvalidWorkflow)
		}
	}
	if override, ok := overrides["title"]; ok {
		title, valid := override.Value.(string)
		if !valid || len(title) > 1000 || !validCandidateField(title, 1000) {
			return fmt.Errorf("%w: invalid candidate title override", ErrInvalidWorkflow)
		}
	}
	if override, ok := overrides["actors"]; ok {
		actors, valid := override.Value.([]string)
		if !valid || len(actors) > 100 {
			return fmt.Errorf("%w: invalid candidate actors override", ErrInvalidWorkflow)
		}
		for _, actor := range actors {
			if len(actor) > 256 || !validCandidateField(actor, 256) {
				return fmt.Errorf("%w: invalid candidate actor override", ErrInvalidWorkflow)
			}
		}
	}
	if err := validateOverrides(identity, overrides); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidWorkflow, err)
	}
	if acceptManualMetadata {
		title, ok := overrides["title"].Value.(string)
		if !ok || strings.TrimSpace(title) == "" {
			return fmt.Errorf("%w: accepting manual metadata requires a title", ErrInvalidWorkflow)
		}
	}
	encoded, err := json.Marshal(overrides)
	if err != nil {
		return fmt.Errorf("%w: invalid candidate metadata overrides", ErrInvalidWorkflow)
	}
	// Workflow step kinds are stored in an immutable JSON snapshot; the API
	// validates the pinned step before calling this atomic candidate transition.
	return s.transitionWorkflowCandidateForRetry(id, expectedStep, "needs_review", identity, string(encoded), true, acceptManualMetadata)
}

// RetryWorkflowCandidate makes a failed or preview-review candidate eligible
// for another attempt after the API has checked the pinned step is safe to rerun.
func (s *Store) RetryWorkflowCandidate(id, expectedStep, expectedStatus string) error {
	if !validWorkflowID(id) || !validCandidateField(expectedStep, 64) || (expectedStatus != "failed" && expectedStatus != "needs_review") {
		return fmt.Errorf("%w: invalid workflow candidate id", ErrInvalidWorkflow)
	}
	return s.transitionWorkflowCandidateForRetry(id, expectedStep, expectedStatus, "", "", false, false)
}

// RecoverWorkflowCandidateOperation requeues an already reviewed side-effect
// operation in place and makes its workflow candidate resumable from that step.
// The operation keeps its durable identity so file staging and idempotency
// receipts remain attached to the original attempt.
func (s *Store) RecoverWorkflowCandidateOperation(candidateID, expectedStep, expectedCandidateStatus, operationID, kind, expectedOperationStatus, expectedErrorCode string) error {
	if !validWorkflowID(candidateID) || !validCandidateField(expectedStep, 64) || !validWorkflowID(operationID) {
		return fmt.Errorf("%w: invalid workflow operation recovery reference", ErrInvalidWorkflow)
	}
	if kind != "files.apply" && kind != "notion.upsert" {
		return fmt.Errorf("%w: unsupported workflow operation recovery kind", ErrInvalidWorkflow)
	}
	if expectedCandidateStatus != "failed" && expectedCandidateStatus != "needs_review" {
		return fmt.Errorf("%w: invalid candidate recovery status", ErrInvalidWorkflow)
	}
	if kind == "files.apply" {
		failedOperationRecoverable := expectedCandidateStatus == "failed" && expectedOperationStatus == "failed" &&
			expectedErrorCode != "stale_plan" && expectedErrorCode != "blocked_plan" && expectedErrorCode != "target_exists" &&
			expectedErrorCode != "metadata_invalid" && expectedErrorCode != "plan_reconfirmation_required"
		publishedCleanupRecoverable := expectedCandidateStatus == "needs_review" && expectedOperationStatus == "needs_review" &&
			expectedErrorCode == "plan_reconfirmation_required"
		if !failedOperationRecoverable && !publishedCleanupRecoverable {
			return ErrWorkflowConflict
		}
	}
	if kind == "notion.upsert" && !((expectedCandidateStatus == "failed" && expectedOperationStatus == "failed") ||
		(expectedCandidateStatus == "needs_review" && expectedOperationStatus == "needs_review" && expectedErrorCode == "notion_reconciliation_required")) {
		return ErrWorkflowConflict
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var candidateStatus, currentStep, currentOperationID string
	if err = tx.QueryRow(`SELECT status,current_step,operation_id FROM workflow_candidates WHERE id=?`, candidateID).
		Scan(&candidateStatus, &currentStep, &currentOperationID); err != nil {
		return err
	}
	if candidateStatus != expectedCandidateStatus || currentStep != expectedStep || currentOperationID != operationID {
		return ErrWorkflowConflict
	}
	var operationKind, operationStatus, errorCode, groupID string
	if err = tx.QueryRow(`SELECT kind,status,error_code,group_id FROM operations WHERE id=?`, operationID).
		Scan(&operationKind, &operationStatus, &errorCode, &groupID); err != nil {
		return err
	}
	if operationKind != kind || operationStatus != expectedOperationStatus || errorCode != expectedErrorCode || kind == "notion.upsert" && groupID != candidateID {
		return ErrWorkflowConflict
	}
	now := stamp()
	updated, err := tx.Exec(`UPDATE operations SET status='pending',result_json='',progress_json='',error_code='',error_message='',
		max_attempts=MAX(max_attempts,attempts+1),updated_at=? WHERE id=? AND kind=? AND status=? AND error_code=?`, now, operationID, kind, expectedOperationStatus, expectedErrorCode)
	if err != nil {
		return err
	}
	changed, err := updated.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return ErrWorkflowConflict
	}
	if _, err = tx.Exec(`INSERT INTO operation_events(operation_id,type,message,created_at) VALUES(?,'workflow_recovery','用户通过工作流候选恢复此操作',?)`, operationID, now); err != nil {
		return err
	}
	updated, err = tx.Exec(`UPDATE workflow_candidates SET status='pending',error='',retry_count=retry_count+1,updated_at=?
		WHERE id=? AND status=? AND current_step=? AND operation_id=?`, now, candidateID, expectedCandidateStatus, expectedStep, operationID)
	if err != nil {
		return err
	}
	changed, err = updated.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return ErrWorkflowConflict
	}
	return tx.Commit()
}

// ReconcileWorkflowJavDBRemoval consumes an exact authenticated readback. It
// completes the operation when the configured list no longer contains the
// video; a second removal can only be queued after explicit confirmation and
// a readback that still shows that exact list checked.
func (s *Store) ReconcileWorkflowJavDBRemoval(candidateID, expectedStep, operationID, number, videoID, listID string, absent, confirmRetry bool) error {
	if !validWorkflowID(candidateID) || !validWorkflowID(operationID) || !validCandidateField(expectedStep, 64) || !validCandidateField(number, 256) || !validCandidateField(videoID, 64) || !validCandidateField(listID, 128) {
		return fmt.Errorf("%w: invalid JavDB reconciliation reference", ErrInvalidWorkflow)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var candidateStatus, currentStep, currentOperationID, identity string
	if err = tx.QueryRow(`SELECT status,current_step,operation_id,identity FROM workflow_candidates WHERE id=?`, candidateID).
		Scan(&candidateStatus, &currentStep, &currentOperationID, &identity); err != nil {
		return err
	}
	if candidateStatus != "needs_review" || currentStep != expectedStep || currentOperationID != operationID || strings.ToUpper(identity) != strings.ToUpper(number) {
		return ErrWorkflowConflict
	}
	var operationKind, operationStatus, errorCode, inputJSON, resultJSON string
	if err = tx.QueryRow(`SELECT kind,status,error_code,input_json FROM operations WHERE id=?`, operationID).
		Scan(&operationKind, &operationStatus, &errorCode, &inputJSON); err != nil {
		return err
	}
	if err = tx.QueryRow(`SELECT result_json FROM operations WHERE id=?`, operationID).Scan(&resultJSON); err != nil {
		return err
	}
	if operationKind != "javdb.remove_from_list" || operationStatus != "needs_review" || errorCode != "javdb_removal_uncertain" {
		return ErrWorkflowConflict
	}
	var input struct {
		Number string `json:"number"`
		ListID string `json:"list_id"`
	}
	if err = json.Unmarshal([]byte(inputJSON), &input); err != nil || strings.ToUpper(input.Number) != strings.ToUpper(number) || input.ListID != listID {
		return ErrWorkflowConflict
	}
	var result struct {
		Number    string `json:"number"`
		VideoID   string `json:"video_id"`
		ListID    string `json:"list_id"`
		Outcome   string `json:"outcome"`
		Attempted bool   `json:"attempted"`
	}
	if err = json.Unmarshal([]byte(resultJSON), &result); err != nil || strings.ToUpper(result.Number) != strings.ToUpper(number) || result.VideoID != videoID || result.ListID != listID || result.Outcome != "uncertain" || !result.Attempted {
		return ErrWorkflowConflict
	}
	now := stamp()
	if absent {
		result, marshalErr := json.Marshal(map[string]any{"number": number, "video_id": videoID, "list_id": listID, "outcome": "reconciled_absent", "attempted": true})
		if marshalErr != nil {
			return marshalErr
		}
		updated, updateErr := tx.Exec(`UPDATE operations SET status='succeeded',result_json=?,error_code='',error_message='',updated_at=? WHERE id=? AND status='needs_review' AND error_code='javdb_removal_uncertain'`, string(result), now, operationID)
		if updateErr != nil {
			return updateErr
		}
		changed, updateErr := updated.RowsAffected()
		if updateErr != nil || changed != 1 {
			if updateErr != nil {
				return updateErr
			}
			return ErrWorkflowConflict
		}
		if _, err = tx.Exec(`UPDATE workflow_candidates SET status='pending',error='',updated_at=? WHERE id=? AND status='needs_review' AND current_step=? AND operation_id=?`, now, candidateID, expectedStep, operationID); err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT INTO operation_events(operation_id,type,message,created_at) VALUES(?,'javdb_reconciled','JavDB 已认证核对指定清单未勾选；将移除步骤记为完成，未再次发送请求',?)`, operationID, now); err != nil {
			return err
		}
		return tx.Commit()
	}
	if !confirmRetry {
		return ErrWorkflowConflict
	}
	updated, err := tx.Exec(`UPDATE operations SET status='pending',result_json='',error_code='',error_message='',max_attempts=MAX(max_attempts,attempts+1),updated_at=? WHERE id=? AND status='needs_review' AND error_code='javdb_removal_uncertain'`, now, operationID)
	if err != nil {
		return err
	}
	changed, err := updated.RowsAffected()
	if err != nil || changed != 1 {
		if err != nil {
			return err
		}
		return ErrWorkflowConflict
	}
	if _, err = tx.Exec(`UPDATE workflow_candidates SET status='pending',error='',retry_count=retry_count+1,updated_at=? WHERE id=? AND status='needs_review' AND current_step=? AND operation_id=?`, now, candidateID, expectedStep, operationID); err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO operation_events(operation_id,type,message,created_at) VALUES(?,'javdb_retry_confirmed','JavDB 已认证核对指定清单仍为勾选；用户明确确认后仅重新执行该清单移除步骤',?)`, operationID, now); err != nil {
		return err
	}
	return tx.Commit()
}

// RestartWorkflowCandidateAtStep returns a stale file-apply review to its
// preceding preview node, generating a fresh preview and apply operation.
func (s *Store) RestartWorkflowCandidateAtStep(candidateID, expectedStep, expectedOperationID, targetStep string) error {
	if !validWorkflowID(candidateID) || !validCandidateField(expectedStep, 64) || !validWorkflowID(expectedOperationID) || !validCandidateField(targetStep, 64) {
		return fmt.Errorf("%w: invalid workflow candidate restart reference", ErrInvalidWorkflow)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status, currentStep, currentOperationID, attemptsJSON string
	var retryCount int
	if err = tx.QueryRow(`SELECT status,current_step,operation_id,retry_count,step_attempts_json FROM workflow_candidates WHERE id=?`, candidateID).
		Scan(&status, &currentStep, &currentOperationID, &retryCount, &attemptsJSON); err != nil {
		return err
	}
	if status != "needs_review" || currentStep != expectedStep || currentOperationID != expectedOperationID {
		return ErrWorkflowConflict
	}
	var operationKind, operationStatus, errorCode string
	if err = tx.QueryRow(`SELECT kind,status,error_code FROM operations WHERE id=?`, expectedOperationID).
		Scan(&operationKind, &operationStatus, &errorCode); err != nil {
		return err
	}
	if operationKind != "files.apply" || operationStatus != "needs_review" || errorCode != "plan_reconfirmation_required" {
		return ErrWorkflowConflict
	}
	var attempts map[string]int
	if err = json.Unmarshal([]byte(attemptsJSON), &attempts); err != nil {
		return fmt.Errorf("decode workflow candidate retry attempts: %w", err)
	}
	if attempts == nil {
		attempts = make(map[string]int)
	}
	attempts[targetStep]++
	encoded, err := json.Marshal(attempts)
	if err != nil {
		return err
	}
	updated, err := tx.Exec(`UPDATE workflow_candidates SET status='pending',current_step=?,operation_id='',error='',retry_count=?,step_attempts_json=?,updated_at=?
		WHERE id=? AND status='needs_review' AND current_step=? AND operation_id=?`, targetStep, retryCount+1, string(encoded), stamp(), candidateID, expectedStep, expectedOperationID)
	if err != nil {
		return err
	}
	changed, err := updated.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return ErrWorkflowConflict
	}
	return tx.Commit()
}

func (s *Store) transitionWorkflowCandidateForRetry(id, stepID, expectedStatus, identity, overridesJSON string, replaceMetadata, acceptManualMetadata bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var attemptsJSON string
	var currentStep, status string
	var retryCount int
	if err = tx.QueryRow(`SELECT status,current_step,retry_count,step_attempts_json FROM workflow_candidates WHERE id=?`, id).
		Scan(&status, &currentStep, &retryCount, &attemptsJSON); err != nil {
		return err
	}
	if status != expectedStatus || currentStep != stepID {
		return ErrWorkflowConflict
	}
	var attempts map[string]int
	if err = json.Unmarshal([]byte(attemptsJSON), &attempts); err != nil {
		return fmt.Errorf("decode workflow candidate retry attempts: %w", err)
	}
	if attempts == nil {
		attempts = make(map[string]int)
	}
	attempts[stepID]++
	encoded, err := json.Marshal(attempts)
	if err != nil {
		return err
	}
	var result sql.Result
	if replaceMetadata {
		result, err = tx.Exec(`UPDATE workflow_candidates SET identity=?,overrides_json=?,review_accepted_step=CASE WHEN ? THEN current_step ELSE '' END,
			status='pending',operation_id='',error='',retry_count=?,step_attempts_json=?,updated_at=?
			WHERE id=? AND status=? AND current_step=?`, identity, overridesJSON, acceptManualMetadata, retryCount+1, string(encoded), stamp(), id, expectedStatus, stepID)
	} else {
		result, err = tx.Exec(`UPDATE workflow_candidates SET status='pending',operation_id='',review_accepted_step='',error='',retry_count=?,step_attempts_json=?,updated_at=?
			WHERE id=? AND status=? AND current_step=?`, retryCount+1, string(encoded), stamp(), id, expectedStatus, stepID)
	}
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return ErrWorkflowConflict
	}
	return tx.Commit()
}

func (s *Store) SetWorkflowCandidateIdentity(id, identity string) error {
	identity = strings.TrimSpace(identity)
	if !validWorkflowID(id) || len(identity) > 256 || strings.ContainsRune(identity, 0) {
		return fmt.Errorf("%w: invalid workflow candidate identity", ErrInvalidWorkflow)
	}
	result, err := s.db.Exec("UPDATE workflow_candidates SET identity=?,updated_at=? WHERE id=?", identity, stamp(), id)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) ListPendingWorkflowRuns() ([]WorkflowRun, error) {
	return s.listWorkflowRunsByStatus("pending")
}

// ListUnfinishedWorkflowRuns returns pending and running runs for startup
// recovery. The caller must use StartWorkflowRun only for pending rows; running
// rows are already claimed and can be resumed from their candidate records.
func (s *Store) ListUnfinishedWorkflowRuns() ([]WorkflowRun, error) {
	return s.listWorkflowRunsByStatus("pending", "running")
}

func (s *Store) listWorkflowRunsByStatus(statuses ...string) ([]WorkflowRun, error) {
	for _, status := range statuses {
		if status != "pending" && status != "running" {
			return nil, fmt.Errorf("%w: invalid unfinished workflow run status", ErrInvalidWorkflow)
		}
	}
	if len(statuses) == 0 {
		return []WorkflowRun{}, nil
	}
	marks := strings.TrimRight(strings.Repeat("?,", len(statuses)), ",")
	args := make([]any, 0, len(statuses))
	for _, status := range statuses {
		args = append(args, status)
	}
	rows, err := s.db.Query(`SELECT `+workflowRunColumns+` FROM workflow_runs WHERE status IN (`+marks+`) ORDER BY created_at,id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]WorkflowRun, 0)
	for rows.Next() {
		item, err := scanWorkflowRun(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// LatestScheduledWorkflowRun returns sql.ErrNoRows when the workflow has no
// scheduled run yet. It returns the most recently created schedule run in any
// status so callers can check both in-flight and completed scan intervals.
func (s *Store) LatestScheduledWorkflowRun(workflowID string) (WorkflowRun, error) {
	if !validWorkflowID(workflowID) {
		return WorkflowRun{}, fmt.Errorf("%w: invalid workflow id", ErrInvalidWorkflow)
	}
	return scanWorkflowRun(s.db.QueryRow(`SELECT `+workflowRunColumns+` FROM workflow_runs WHERE workflow_id=? AND trigger='schedule' ORDER BY created_at DESC,id DESC LIMIT 1`, workflowID))
}

const workflowCandidateSelect = `SELECT id,run_id,workflow_id,source_root_id,source_path,release_item_id,release_item_title,identity,fingerprint,size,mtime,status,current_step,operation_id,overrides_json,retry_count,step_attempts_json,review_accepted_step,error,created_at,updated_at FROM workflow_candidates`

type workflowCandidateScanner interface{ Scan(...any) error }

func scanWorkflowCandidate(row workflowCandidateScanner) (WorkflowCandidate, error) {
	var item WorkflowCandidate
	var modTime int64
	var overrides, attempts string
	err := row.Scan(&item.ID, &item.RunID, &item.WorkflowID, &item.SourceRootID, &item.SourcePath, &item.ReleaseItemID, &item.ReleaseItemTitle, &item.Identity, &item.Fingerprint, &item.Size, &modTime, &item.Status, &item.CurrentStep, &item.OperationID, &overrides, &item.RetryCount, &attempts, &item.ReviewAcceptedStep, &item.Error, &item.CreatedAt, &item.UpdatedAt)
	if err == nil {
		item.ModTime = time.Unix(0, modTime).UTC()
		if err = json.Unmarshal([]byte(overrides), &item.Overrides); err != nil {
			return WorkflowCandidate{}, fmt.Errorf("decode workflow candidate overrides: %w", err)
		}
		if err = json.Unmarshal([]byte(attempts), &item.StepAttempts); err != nil {
			return WorkflowCandidate{}, fmt.Errorf("decode workflow candidate retry attempts: %w", err)
		}
	}
	return item, err
}

func validImportRootID(value string) bool {
	if len(value) != 20 || !strings.HasPrefix(value, "imp_") {
		return false
	}
	for _, char := range value[4:] {
		if !(char >= '0' && char <= '9' || char >= 'a' && char <= 'f') {
			return false
		}
	}
	return true
}

func validWorkflowCandidateStatus(status string) bool {
	_, ok := workflowCandidateStatuses[status]
	return ok
}

func validCandidateField(value string, max int) bool {
	if len(value) > max || strings.ContainsRune(value, 0) {
		return false
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}
