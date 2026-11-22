package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"avda/internal/domain"
)

// CreateReleaseWorkflowCandidate creates one durable workflow run and candidate
// for a newly discovered release. The unique workflow/item index makes repeated
// polling idempotent while allowing different workflows to process the same work.
func (s *Store) CreateReleaseWorkflowCandidate(workflowID string, release domain.ReleaseItem) (WorkflowRun, WorkflowCandidate, bool, error) {
	workflowID = strings.TrimSpace(workflowID)
	if !validWorkflowID(workflowID) || strings.TrimSpace(release.ID) == "" || len(release.ID) > 128 {
		return WorkflowRun{}, WorkflowCandidate{}, false, fmt.Errorf("%w: invalid release workflow event", ErrInvalidWorkflow)
	}
	number := strings.TrimSpace(release.Number)
	if len(number) > 256 || strings.ContainsRune(number, 0) {
		return WorkflowRun{}, WorkflowCandidate{}, false, fmt.Errorf("%w: invalid release identity", ErrInvalidWorkflow)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return WorkflowRun{}, WorkflowCandidate{}, false, err
	}
	defer tx.Rollback()

	var existing WorkflowCandidate
	existing, err = scanWorkflowCandidate(tx.QueryRow(workflowCandidateSelect+` WHERE workflow_id=? AND release_item_id=?`, workflowID, release.ID))
	if err == nil {
		run, runErr := scanWorkflowRun(tx.QueryRow(`SELECT `+workflowRunColumns+` FROM workflow_runs WHERE id=?`, existing.RunID))
		if runErr != nil {
			return WorkflowRun{}, WorkflowCandidate{}, false, runErr
		}
		if err = tx.Commit(); err != nil {
			return WorkflowRun{}, WorkflowCandidate{}, false, err
		}
		return run, existing, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return WorkflowRun{}, WorkflowCandidate{}, false, err
	}
	var archived int
	if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM workflow_candidate_fingerprints WHERE workflow_id=? AND release_item_id=?)`, workflowID, release.ID).Scan(&archived); err != nil {
		return WorkflowRun{}, WorkflowCandidate{}, false, err
	}
	if archived != 0 {
		if err = tx.Commit(); err != nil {
			return WorkflowRun{}, WorkflowCandidate{}, false, err
		}
		return WorkflowRun{}, WorkflowCandidate{}, false, nil
	}

	var version int
	var snapshot string
	var enabled int
	if err = tx.QueryRow(`SELECT version,snapshot_json,enabled FROM workflows WHERE id=?`, workflowID).Scan(&version, &snapshot, &enabled); err != nil {
		return WorkflowRun{}, WorkflowCandidate{}, false, err
	}
	var workflow Workflow
	if err = json.Unmarshal([]byte(snapshot), &workflow); err != nil {
		return WorkflowRun{}, WorkflowCandidate{}, false, err
	}
	normalizeWorkflow(&workflow)
	if enabled == 0 || !workflow.Enabled || workflow.Trigger != "release_watch" {
		return WorkflowRun{}, WorkflowCandidate{}, false, ErrWorkflowUnavailable
	}

	runID, err := newWorkflowID("run_")
	if err != nil {
		return WorkflowRun{}, WorkflowCandidate{}, false, err
	}
	candidateID, err := newWorkflowID("cand_")
	if err != nil {
		return WorkflowRun{}, WorkflowCandidate{}, false, err
	}
	now := time.Now().UTC()
	nowStamp := now.Format(time.RFC3339Nano)
	sum := sha256.Sum256([]byte("release-watch\x00" + release.ID))
	fingerprint := hex.EncodeToString(sum[:])
	run := WorkflowRun{ID: runID, WorkflowID: workflowID, WorkflowVersion: version, Status: "pending", Trigger: "schedule", Source: "release_watch", CandidateCount: 1, CreatedAt: nowStamp, UpdatedAt: nowStamp}
	item := WorkflowCandidate{
		ID: candidateID, RunID: runID, WorkflowID: workflowID,
		ReleaseItemID: release.ID, ReleaseItemTitle: strings.TrimSpace(release.Title),
		Identity: number, Fingerprint: fingerprint, ModTime: now,
		Status: "discovered", CreatedAt: nowStamp, UpdatedAt: nowStamp,
	}
	if _, err = tx.Exec(`INSERT INTO workflow_runs(id,workflow_id,workflow_version,status,trigger,source,candidate_count,created_at,updated_at)
		VALUES(?,?,?,'pending','schedule','release_watch',1,?,?)`, run.ID, run.WorkflowID, run.WorkflowVersion, run.CreatedAt, run.UpdatedAt); err != nil {
		return WorkflowRun{}, WorkflowCandidate{}, false, err
	}
	if _, err = tx.Exec(`INSERT INTO workflow_candidates(id,run_id,workflow_id,source_root_id,source_path,release_item_id,release_item_title,identity,fingerprint,size,mtime,status,created_at,updated_at)
		VALUES(?,?,?,'','',?,?,?,?,0,?,'discovered',?,?)`, item.ID, item.RunID, item.WorkflowID, item.ReleaseItemID, item.ReleaseItemTitle, item.Identity, item.Fingerprint, item.ModTime.UnixNano(), item.CreatedAt, item.UpdatedAt); err != nil {
		return WorkflowRun{}, WorkflowCandidate{}, false, err
	}
	if err = tx.Commit(); err != nil {
		return WorkflowRun{}, WorkflowCandidate{}, false, err
	}
	return run, item, true, nil
}
