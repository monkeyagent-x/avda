package workflowruntime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"avda/internal/domain"
	"avda/internal/store"
	"avda/internal/workflowscan"
)

func TestSchedulerUsesPersistedImportRootsWhenActiveCacheIsStale(t *testing.T) {
	st := openTestStore(t)
	oldRoot := t.TempDir()
	newRoot := t.TempDir()
	st.SetActiveDirectoryConfig(domain.DirectoryConfig{
		ImportRoot: oldRoot, ImportRoots: []string{oldRoot}, Configured: true,
	})
	if err := st.SaveDirectoryConfig(domain.DirectoryConfig{
		ImportRoot: newRoot, ImportRoots: []string{newRoot}, LibraryRoot: t.TempDir(), Configured: true,
	}); err != nil {
		t.Fatal(err)
	}

	scheduler := NewScheduler(st, oldRoot, nil)
	roots := scheduler.currentImportRoots()
	if len(roots) != 1 || roots[0].path != newRoot || roots[0].id != domain.ImportRootID(newRoot) {
		t.Fatalf("currentImportRoots() = %+v, want the persisted root %q", roots, newRoot)
	}
	if got := scheduler.currentImportRoot(); got != newRoot {
		t.Fatalf("currentImportRoot() = %q, want the persisted root %q", got, newRoot)
	}
}

func TestManualScanDeduplicatesAndResumesConfirmation(t *testing.T) {
	st := openTestStore(t)
	importRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(importRoot, "ABP-123.strm"), []byte("https://media.example.invalid/stream\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	workflow, err := st.CreateWorkflow(store.Workflow{
		Name:    "manual scan",
		Enabled: true,
		Steps: []store.WorkflowStep{{
			ID: "metadata", Kind: "metadata.lookup", Mode: "confirm", Config: []byte(`{}`),
		}},
		Scan: store.WorkflowScan{StableSeconds: 0},
	})
	if err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	processor := CandidateProcessorFunc(func(_ context.Context, wf store.Workflow, run store.WorkflowRun, candidate workflowscan.Candidate, item store.WorkflowCandidate) error {
		calls.Add(1)
		if wf.Version != run.WorkflowVersion {
			return fmt.Errorf("workflow version %d does not match run version %d", wf.Version, run.WorkflowVersion)
		}
		if candidate.Path != "ABP-123.strm" || item.SourcePath != candidate.Path {
			return fmt.Errorf("candidate path mismatch: %q / %q", candidate.Path, item.SourcePath)
		}
		switch item.Status {
		case "running":
			return st.UpdateWorkflowCandidate(item.ID, "needs_confirmation", "metadata", "", "")
		case "pending":
			if item.CurrentStep != "metadata" {
				return fmt.Errorf("resume step = %q, want metadata", item.CurrentStep)
			}
			return st.UpdateWorkflowCandidate(item.ID, "succeeded", item.CurrentStep, "", "")
		default:
			return fmt.Errorf("unexpected candidate status %q", item.Status)
		}
	})

	run := createManualRun(t, st, workflow.ID)
	scheduler := NewScheduler(st, importRoot, processor)
	if err = scheduler.processRun(context.Background(), run); err != nil {
		t.Fatal(err)
	}
	if observed, err := st.ListWorkflowCandidates(run.ID); err != nil || len(observed) != 0 {
		t.Fatalf("first STRM observation created candidates=%+v err=%v", observed, err)
	}
	if err = scheduler.TriggerWorkflowScan(context.Background(), workflow, run); err != nil {
		t.Fatal(err)
	}
	cancel, done := startScheduler(t, scheduler)
	waitForCandidateStatus(t, st, run.ID, "needs_confirmation")
	pausedRun, err := st.GetWorkflowRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if pausedRun.Status != "running" {
		t.Fatalf("run awaiting confirmation = %q, want running", pausedRun.Status)
	}
	stopScheduler(t, cancel, done)
	items, err := st.ListWorkflowCandidates(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || calls.Load() != 1 {
		t.Fatalf("scan candidates=%+v processor calls=%d, want one candidate and one call", items, calls.Load())
	}

	duplicateRun := createManualRun(t, st, workflow.ID)
	duplicateScheduler := NewScheduler(st, importRoot, processor)
	if err = duplicateScheduler.TriggerWorkflowScan(context.Background(), workflow, duplicateRun); err != nil {
		t.Fatal(err)
	}
	duplicateCancel, duplicateDone := startScheduler(t, duplicateScheduler)
	waitForRunStatus(t, st, duplicateRun.ID, "succeeded")
	stopScheduler(t, duplicateCancel, duplicateDone)
	duplicateItems, err := st.ListWorkflowCandidates(duplicateRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(duplicateItems) != 0 || calls.Load() != 1 {
		t.Fatalf("duplicate scan created/reprocessed a candidate: rows=%+v calls=%d", duplicateItems, calls.Load())
	}

	if err = st.UpdateWorkflowCandidate(items[0].ID, "pending", "metadata", "", ""); err != nil {
		t.Fatal(err)
	}
	resumeScheduler := NewScheduler(st, importRoot, processor)
	resumeCancel, resumeDone := startScheduler(t, resumeScheduler)
	if err = resumeScheduler.ResumeCandidate(context.Background(), run.ID, items[0].ID); err != nil {
		t.Fatal(err)
	}
	waitForRunStatus(t, st, run.ID, "succeeded")
	stopScheduler(t, resumeCancel, resumeDone)
	resumed, err := st.GetWorkflowCandidate(items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Status != "succeeded" || calls.Load() != 2 {
		t.Fatalf("resumed candidate=%+v processor calls=%d, want succeeded and 2 calls", resumed, calls.Load())
	}
	finishedRun, err := st.GetWorkflowRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finishedRun.Status != "succeeded" {
		t.Fatalf("resumed run status = %q, want succeeded", finishedRun.Status)
	}
}

func TestAria2CompletionWaitsForStableFileBeforeCreatingCandidate(t *testing.T) {
	for _, mismatch := range []bool{false, true} {
		name := "stable matching size"
		if mismatch {
			name = "stable size mismatch"
		}
		t.Run(name, func(t *testing.T) {
			st := openTestStore(t)
			importRoot := t.TempDir()
			path := filepath.Join(importRoot, "ABP-789.mkv")
			if err := os.WriteFile(path, []byte("media"), 0o600); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			workflow, err := st.CreateWorkflow(store.Workflow{
				Name:    "aria2 completion",
				Enabled: true,
				Steps:   []store.WorkflowStep{{ID: "lookup", Kind: "metadata.lookup", Mode: "confirm", Config: []byte(`{}`)}},
				Scan:    store.WorkflowScan{StableSeconds: 0, Aria2Completed: true},
			})
			if err != nil {
				t.Fatal(err)
			}
			expectedSize := info.Size()
			if mismatch {
				expectedSize++
			}
			run, _, err := st.CreateAria2WorkflowRun(workflow.ID, "aria2-main", "gid789", []store.Aria2WorkflowFile{{Path: "ABP-789.mkv", ExpectedSize: expectedSize}})
			if err != nil {
				t.Fatal(err)
			}
			if err = st.StartWorkflowRun(run.ID); err != nil {
				t.Fatal(err)
			}
			processor := CandidateProcessorFunc(func(_ context.Context, _ store.Workflow, _ store.WorkflowRun, _ workflowscan.Candidate, item store.WorkflowCandidate) error {
				return st.UpdateWorkflowCandidate(item.ID, "succeeded", item.CurrentStep, item.OperationID, "")
			})
			scheduler := NewScheduler(st, importRoot, processor)
			if err = scheduler.processAria2Run(context.Background(), workflow, run); err != nil {
				t.Fatal(err)
			}
			items, err := st.ListWorkflowCandidates(run.ID)
			if err != nil || len(items) != 0 {
				t.Fatalf("first observation created candidates=%+v err=%v", items, err)
			}
			if err = scheduler.processAria2Run(context.Background(), workflow, run); err != nil {
				t.Fatal(err)
			}
			items, err = st.ListWorkflowCandidates(run.ID)
			if err != nil {
				t.Fatal(err)
			}
			events, err := st.ListAria2WorkflowEvents(run.ID)
			if err != nil {
				t.Fatal(err)
			}
			if mismatch {
				if len(items) != 0 || len(events) != 1 || events[0].Status != "failed" {
					t.Fatalf("mismatched file was not stopped safely: candidates=%+v events=%+v", items, events)
				}
				return
			}
			if len(items) != 1 || items[0].SourcePath != "ABP-789.mkv" || items[0].Identity != "ABP-789" || items[0].Status != "succeeded" || len(events) != 1 || events[0].Status != "candidate_created" {
				t.Fatalf("stable aria2 file was not converted into one candidate: candidates=%+v events=%+v", items, events)
			}
		})
	}
}

func TestTriggerWorkflowScanReportsQueueBackpressure(t *testing.T) {
	st := openTestStore(t)
	scheduler := NewScheduler(st, t.TempDir(), nil)
	workflow := store.Workflow{ID: "wf"}
	for index := 0; index < defaultQueueCapacity; index++ {
		run := store.WorkflowRun{ID: fmt.Sprintf("run-%02d", index), WorkflowID: workflow.ID, Trigger: "manual"}
		if err := scheduler.TriggerWorkflowScan(context.Background(), workflow, run); err != nil {
			t.Fatalf("enqueue run %s: %v", run.ID, err)
		}
	}
	overflow := store.WorkflowRun{ID: "run-overflow", WorkflowID: workflow.ID, Trigger: "manual"}
	if err := scheduler.TriggerWorkflowScan(context.Background(), workflow, overflow); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("queue overflow = %v, want ErrQueueFull", err)
	}
	duplicate := store.WorkflowRun{ID: "run-00", WorkflowID: workflow.ID, Trigger: "manual"}
	if err := scheduler.TriggerWorkflowScan(context.Background(), workflow, duplicate); err != nil {
		t.Fatalf("duplicate trigger = %v, want idempotent success", err)
	}
}

func TestScheduleDuePersistsOnceAndUsesLastScheduledRun(t *testing.T) {
	st := openTestStore(t)
	workflow, err := st.CreateWorkflow(store.Workflow{
		Name:    "scheduled scan",
		Enabled: true,
		Steps: []store.WorkflowStep{{
			ID: "metadata", Kind: "metadata.lookup", Mode: "automatic", Config: []byte(`{}`),
		}},
		Scan: store.WorkflowScan{Enabled: true, IntervalMinutes: 1, StableSeconds: 30},
	})
	if err != nil {
		t.Fatal(err)
	}
	scheduler := NewScheduler(st, t.TempDir(), nil)
	now := time.Now().UTC()
	if err = scheduler.scheduleDue(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	if err = scheduler.scheduleDue(context.Background(), now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	runs, total, err := st.ListWorkflowRuns(workflow.ID, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(runs) != 1 || runs[0].Trigger != "schedule" || runs[0].Status != "pending" {
		t.Fatalf("after duplicate due check: runs=%+v total=%d, want one pending scheduled run", runs, total)
	}
	createdAt, err := time.Parse(time.RFC3339Nano, runs[0].CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	if err = st.StartWorkflowRun(runs[0].ID); err != nil {
		t.Fatal(err)
	}
	if err = st.FinishWorkflowRun(runs[0].ID, "succeeded", 0, ""); err != nil {
		t.Fatal(err)
	}
	if err = scheduler.scheduleDue(context.Background(), createdAt.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	_, total, err = st.ListWorkflowRuns(workflow.ID, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 {
		t.Fatalf("scheduled runs after interval elapsed = %d, want 2", total)
	}
}

func TestStartupRecoversUnfinishedRun(t *testing.T) {
	st := openTestStore(t)
	importRoot := t.TempDir()
	path := filepath.Join(importRoot, "ABP-456.mkv")
	if err := os.WriteFile(path, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	workflow, err := st.CreateWorkflow(store.Workflow{
		Name:    "recover scan",
		Enabled: true,
		Steps:   []store.WorkflowStep{{ID: "metadata", Kind: "metadata.lookup", Mode: "automatic", Config: []byte(`{}`)}},
		Scan:    store.WorkflowScan{StableSeconds: 0},
	})
	if err != nil {
		t.Fatal(err)
	}
	run := createManualRun(t, st, workflow.ID)
	if err = st.StartWorkflowRun(run.ID); err != nil {
		t.Fatal(err)
	}
	item, _, err := st.CreateWorkflowCandidate(run.ID, workflowscan.Candidate{
		Observation: workflowscan.Observation{Path: "ABP-456.mkv", Size: info.Size(), ModTime: info.ModTime()},
		JAVNumber:   "ABP-456",
		RootID:      domain.ImportRootID(importRoot),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = st.UpdateWorkflowCandidate(item.ID, "running", "metadata", "op-recovered", ""); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	processor := CandidateProcessorFunc(func(_ context.Context, _ store.Workflow, _ store.WorkflowRun, candidate workflowscan.Candidate, persisted store.WorkflowCandidate) error {
		calls.Add(1)
		if candidate.Path != "ABP-456.mkv" || persisted.Status != "running" || persisted.CurrentStep != "metadata" || persisted.OperationID != "op-recovered" {
			return fmt.Errorf("recovered candidate state = path %q, status %q, step %q, operation %q", candidate.Path, persisted.Status, persisted.CurrentStep, persisted.OperationID)
		}
		return st.UpdateWorkflowCandidate(persisted.ID, "succeeded", persisted.CurrentStep, persisted.OperationID, "")
	})
	scheduler := NewScheduler(st, importRoot, processor)
	seenAt := time.Now().Add(-time.Minute)
	if err = st.ReplaceWorkflowScanObservations(workflow.ID, []workflowscan.Observation{{
		Path: domain.ImportRootID(importRoot) + "/ABP-456.mkv", Size: info.Size(), ModTime: info.ModTime(),
		FirstSeenAt: seenAt, LastSeenAt: seenAt,
	}}); err != nil {
		t.Fatal(err)
	}
	cancel, done := startScheduler(t, scheduler)
	waitForRunStatus(t, st, run.ID, "succeeded")
	stopScheduler(t, cancel, done)
	if calls.Load() != 1 {
		t.Fatalf("recovered processor calls = %d, want 1", calls.Load())
	}
}

func TestBusyResumeIsAcceptedAndRequeuedAfterActiveRun(t *testing.T) {
	st := openTestStore(t)
	importRoot := t.TempDir()
	workflow, err := st.CreateWorkflow(store.Workflow{
		Name:    "concurrent confirmations",
		Enabled: true,
		Steps:   []store.WorkflowStep{{ID: "metadata", Kind: "metadata.lookup", Mode: "confirm", Config: []byte(`{}`)}},
		Scan:    store.WorkflowScan{StableSeconds: 0},
	})
	if err != nil {
		t.Fatal(err)
	}
	run := createManualRun(t, st, workflow.ID)
	first, _, err := st.CreateWorkflowCandidate(run.ID, workflowscan.Candidate{Observation: workflowscan.Observation{Path: "A.mkv", Size: 1, ModTime: time.Now().UTC()}})
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := st.CreateWorkflowCandidate(run.ID, workflowscan.Candidate{Observation: workflowscan.Observation{Path: "B.mkv", Size: 1, ModTime: time.Now().UTC()}})
	if err != nil {
		t.Fatal(err)
	}
	items, err := st.ListWorkflowCandidates(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("precreated candidate count = %d, want 2", len(items))
	}
	activeItem, waitingItem := items[0], items[1]
	if activeItem.ID != first.ID && activeItem.ID != second.ID {
		t.Fatalf("unexpected first candidate: %+v", activeItem)
	}
	if err = st.UpdateWorkflowCandidate(waitingItem.ID, "needs_confirmation", "metadata", "", ""); err != nil {
		t.Fatal(err)
	}

	entered := make(chan struct{})
	continueFirst := make(chan struct{})
	var calls atomic.Int32
	processor := CandidateProcessorFunc(func(ctx context.Context, _ store.Workflow, _ store.WorkflowRun, _ workflowscan.Candidate, persisted store.WorkflowCandidate) error {
		switch persisted.ID {
		case activeItem.ID:
			if calls.Add(1) == 1 {
				close(entered)
				select {
				case <-continueFirst:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return st.UpdateWorkflowCandidate(persisted.ID, "succeeded", persisted.CurrentStep, "", "")
		case waitingItem.ID:
			if persisted.Status != "pending" || persisted.CurrentStep != "metadata" {
				return fmt.Errorf("confirmed candidate state = %q/%q, want pending/metadata", persisted.Status, persisted.CurrentStep)
			}
			calls.Add(1)
			return st.UpdateWorkflowCandidate(persisted.ID, "succeeded", persisted.CurrentStep, "", "")
		default:
			return fmt.Errorf("unexpected candidate %s", persisted.ID)
		}
	})
	scheduler := NewScheduler(st, importRoot, processor)
	if err = scheduler.TriggerWorkflowScan(context.Background(), workflow, run); err != nil {
		t.Fatal(err)
	}
	cancel, done := startScheduler(t, scheduler)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("first candidate processor did not start")
	}
	if err = st.ConfirmWorkflowCandidate(waitingItem.ID); err != nil {
		t.Fatal(err)
	}
	if err = scheduler.ResumeCandidate(context.Background(), run.ID, waitingItem.ID); err != nil {
		t.Fatalf("busy confirmation should be durably accepted: %v", err)
	}
	close(continueFirst)
	waitForRunStatus(t, st, run.ID, "succeeded")
	stopScheduler(t, cancel, done)
	resumed, err := st.GetWorkflowCandidate(waitingItem.ID)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Status != "succeeded" || calls.Load() != 2 {
		t.Fatalf("resumed candidate=%+v processor calls=%d, want succeeded and 2 calls", resumed, calls.Load())
	}
}

func TestProcessorFailurePreservesPersistedOperationID(t *testing.T) {
	st := openTestStore(t)
	workflow, err := st.CreateWorkflow(store.Workflow{
		Name:    "processor failure progress",
		Enabled: true,
		Steps:   []store.WorkflowStep{{ID: "metadata", Kind: "metadata.lookup", Mode: "automatic", Config: []byte(`{}`)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	run := createManualRun(t, st, workflow.ID)
	item, _, err := st.CreateWorkflowCandidate(run.ID, workflowscan.Candidate{
		Observation: workflowscan.Observation{Path: "ABP-789.mkv", Size: 42, ModTime: time.Now().UTC()},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = st.UpdateWorkflowCandidate(item.ID, "running", "prepare", "op-before", ""); err != nil {
		t.Fatal(err)
	}

	processor := CandidateProcessorFunc(func(_ context.Context, _ store.Workflow, _ store.WorkflowRun, _ workflowscan.Candidate, current store.WorkflowCandidate) error {
		if err := st.UpdateWorkflowCandidate(current.ID, "failed", "encode", "op-exact", "persisted processor failure"); err != nil {
			return err
		}
		return errors.New("processor reported failure")
	})
	scheduler := NewScheduler(st, t.TempDir(), processor)
	if err = scheduler.processCandidateID(context.Background(), workflow, run, item.ID); err != nil {
		t.Fatalf("processCandidateID returned %v after processor persisted a terminal failure", err)
	}

	updated, err := st.GetWorkflowCandidate(item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status != "failed" || updated.CurrentStep != "encode" || updated.OperationID != "op-exact" || updated.Error != "persisted processor failure" {
		t.Fatalf("persisted processor failure was overwritten: status=%q step=%q operation=%q error=%q", updated.Status, updated.CurrentStep, updated.OperationID, updated.Error)
	}
}

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close test store: %v", err)
		}
	})
	return st
}

func createManualRun(t *testing.T, st *store.Store, workflowID string) store.WorkflowRun {
	t.Helper()
	run, err := st.CreateWorkflowRun(workflowID, "manual")
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func startScheduler(t *testing.T, scheduler *Scheduler) (context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(ctx) }()
	return cancel, done
}

func stopScheduler(t *testing.T, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("scheduler Run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("scheduler did not stop after cancellation")
	}
}

func waitForRunStatus(t *testing.T, st *store.Store, runID, status string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-deadline:
			run, err := st.GetWorkflowRun(runID)
			t.Fatalf("run did not reach %q status; last run=%+v err=%v", status, run, err)
		case <-ticker.C:
			run, err := st.GetWorkflowRun(runID)
			if err != nil {
				t.Fatal(err)
			}
			if run.Status == status {
				return
			}
		}
	}
}

func waitForCandidateStatus(t *testing.T, st *store.Store, runID, status string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-deadline:
			items, err := st.ListWorkflowCandidates(runID)
			t.Fatalf("candidate did not reach %q status; items=%+v err=%v", status, items, err)
		case <-ticker.C:
			items, err := st.ListWorkflowCandidates(runID)
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range items {
				if item.Status == status {
					return
				}
			}
		}
	}
}
