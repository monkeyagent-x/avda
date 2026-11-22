package store

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"avda/internal/workflowscan"
)

func TestWorkflowScanObservationReplaceIsTransactionalAndPreservesStableFirstSeen(t *testing.T) {
	s := openTest(t)
	workflow, err := s.CreateWorkflow(sampleWorkflow())
	if err != nil {
		t.Fatal(err)
	}
	firstSeen := time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC)
	modified := firstSeen.Add(-time.Hour)
	initial := []workflowscan.Observation{{
		Path:        "./folder//movie.mkv",
		Size:        100,
		ModTime:     modified,
		FirstSeenAt: firstSeen,
		LastSeenAt:  firstSeen,
	}}
	if err = s.ReplaceWorkflowScanObservations(workflow.ID, initial); err != nil {
		t.Fatal(err)
	}
	loaded, err := s.LoadWorkflowScanObservations(workflow.ID)
	if err != nil || len(loaded) != 1 {
		t.Fatalf("load observations: got=%v err=%v", loaded, err)
	}
	if loaded["folder/movie.mkv"].Path != "folder/movie.mkv" || !loaded["folder/movie.mkv"].FirstSeenAt.Equal(firstSeen) {
		t.Fatalf("observation path/time not normalized and stored: %+v", loaded)
	}

	secondSeen := firstSeen.Add(time.Minute)
	unchanged := []workflowscan.Observation{{
		Path:        "folder/movie.mkv",
		Size:        100,
		ModTime:     modified,
		FirstSeenAt: secondSeen,
		LastSeenAt:  secondSeen,
	}}
	if err = s.ReplaceWorkflowScanObservations(workflow.ID, unchanged); err != nil {
		t.Fatal(err)
	}
	loaded, err = s.LoadWorkflowScanObservations(workflow.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := loaded["folder/movie.mkv"]; !got.FirstSeenAt.Equal(firstSeen) || !got.LastSeenAt.Equal(secondSeen) {
		t.Fatalf("unchanged file stability window was reset: %+v", got)
	}

	invalidReplacement := []workflowscan.Observation{
		{Path: "folder/movie.mkv", Size: 1, ModTime: modified},
		{Path: "folder/../folder/movie.mkv", Size: 1, ModTime: modified},
	}
	if err = s.ReplaceWorkflowScanObservations(workflow.ID, invalidReplacement); !errors.Is(err, ErrInvalidWorkflow) {
		t.Fatalf("expected duplicate normalized path rejection, got %v", err)
	}
	loaded, err = s.LoadWorkflowScanObservations(workflow.ID)
	if err != nil || len(loaded) != 1 || loaded["folder/movie.mkv"].Size != 100 {
		t.Fatalf("failed replacement changed existing snapshot: %+v err=%v", loaded, err)
	}

	changed := []workflowscan.Observation{{Path: "new.mkv", Size: 200, ModTime: modified.Add(time.Minute)}}
	if err = s.ReplaceWorkflowScanObservations(workflow.ID, changed); err != nil {
		t.Fatal(err)
	}
	loaded, err = s.LoadWorkflowScanObservations(workflow.ID)
	if err != nil || len(loaded) != 1 || loaded["new.mkv"].Size != 200 || loaded["folder/movie.mkv"].Path != "" {
		t.Fatalf("complete replacement did not remove disappeared paths: %+v err=%v", loaded, err)
	}
	if err = s.ReplaceWorkflowScanObservations(workflow.ID, nil); err != nil {
		t.Fatal(err)
	}
	loaded, err = s.LoadWorkflowScanObservations(workflow.ID)
	if err != nil || len(loaded) != 0 {
		t.Fatalf("empty completed scan did not clear snapshot: %+v err=%v", loaded, err)
	}
}

func TestWorkflowCandidateDeduplicatesAndKeepsFirstRun(t *testing.T) {
	s := openTest(t)
	workflow, err := s.CreateWorkflow(sampleWorkflow())
	if err != nil {
		t.Fatal(err)
	}
	firstRun, err := s.CreateWorkflowRun(workflow.ID, "schedule")
	if err != nil {
		t.Fatal(err)
	}
	modTime := time.Date(2026, 10, 22, 8, 30, 0, 123, time.UTC)
	input := workflowscan.Candidate{
		Observation: workflowscan.Observation{Path: "./inbox/movie.mp4", Size: 1234, ModTime: modTime},
		JAVNumber:   "abc-123",
	}
	created, inserted, err := s.CreateWorkflowCandidate(firstRun.ID, input)
	if err != nil || !inserted {
		t.Fatalf("create candidate: inserted=%v candidate=%+v err=%v", inserted, created, err)
	}
	if created.ID == "" || created.RunID != firstRun.ID || created.WorkflowID != workflow.ID || created.SourcePath != "inbox/movie.mp4" || created.Identity != "abc-123" || created.Status != "discovered" || created.Fingerprint == "" {
		t.Fatalf("unexpected candidate record: %+v", created)
	}
	if !created.ModTime.Equal(modTime) {
		t.Fatalf("modification time lost precision: got %s want %s", created.ModTime, modTime)
	}
	emptyIdentityInput := workflowscan.Candidate{
		Observation: workflowscan.Observation{Path: "inbox/unlabeled.mp4", Size: 44, ModTime: modTime},
	}
	emptyIdentity, inserted, err := s.CreateWorkflowCandidate(firstRun.ID, emptyIdentityInput)
	if err != nil || !inserted || emptyIdentity.Identity != "" {
		t.Fatalf("empty candidate identity should be valid: inserted=%v candidate=%+v err=%v", inserted, emptyIdentity, err)
	}
	firstRun, err = s.GetWorkflowRun(firstRun.ID)
	if err != nil || firstRun.CandidateCount != 2 {
		t.Fatalf("candidate count should update before a run finishes: run=%+v err=%v", firstRun, err)
	}
	if err = s.UpdateWorkflowCandidate(created.ID, "running", "lookup", "operation-1", ""); err != nil {
		t.Fatal(err)
	}
	if err = s.SetWorkflowCandidateIdentity(created.ID, "ABC-123"); err != nil {
		t.Fatal(err)
	}

	secondRun, err := s.CreateWorkflowRun(workflow.ID, "manual")
	if err != nil {
		t.Fatal(err)
	}
	input.JAVNumber = "DIFFERENT-999"
	duplicate, inserted, err := s.CreateWorkflowCandidate(secondRun.ID, input)
	if err != nil || inserted {
		t.Fatalf("duplicate candidate created: inserted=%v candidate=%+v err=%v", inserted, duplicate, err)
	}
	if duplicate.ID != created.ID || duplicate.RunID != firstRun.ID || duplicate.Identity != "ABC-123" {
		t.Fatalf("dedup did not preserve original record: %+v", duplicate)
	}
	got, err := s.GetWorkflowCandidate(created.ID)
	if err != nil || got.Status != "running" || got.CurrentStep != "lookup" || got.OperationID != "operation-1" || got.Identity != "ABC-123" {
		t.Fatalf("candidate update not durable: %+v err=%v", got, err)
	}
	firstCandidates, err := s.ListWorkflowCandidates(firstRun.ID)
	foundFirst := false
	for _, item := range firstCandidates {
		foundFirst = foundFirst || item.ID == created.ID
	}
	if err != nil || len(firstCandidates) != 2 || !foundFirst {
		t.Fatalf("candidate not listed under first run: %+v err=%v", firstCandidates, err)
	}
	secondCandidates, err := s.ListWorkflowCandidates(secondRun.ID)
	if err != nil || len(secondCandidates) != 0 {
		t.Fatalf("duplicate candidate was reassigned to later run: %+v err=%v", secondCandidates, err)
	}
	secondRun, err = s.GetWorkflowRun(secondRun.ID)
	if err != nil || secondRun.CandidateCount != 0 {
		t.Fatalf("duplicate candidate incorrectly increased later run count: run=%+v err=%v", secondRun, err)
	}
	if err = s.UpdateWorkflowCandidate(created.ID, "unknown", "lookup", "", ""); !errors.Is(err, ErrInvalidWorkflow) {
		t.Fatalf("unsupported candidate status accepted: %v", err)
	}
}

func TestConfirmWorkflowCandidateIsAtomicAndSingleUse(t *testing.T) {
	s := openTest(t)
	workflow, err := s.CreateWorkflow(sampleWorkflow())
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.CreateWorkflowRun(workflow.ID, "manual")
	if err != nil {
		t.Fatal(err)
	}
	item, inserted, err := s.CreateWorkflowCandidate(run.ID, workflowscan.Candidate{
		Observation: workflowscan.Observation{Path: "inbox/movie.mkv", Size: 10, ModTime: time.Now().UTC()},
	})
	if err != nil || !inserted {
		t.Fatalf("create candidate: inserted=%t item=%+v err=%v", inserted, item, err)
	}
	if err = s.UpdateWorkflowCandidate(item.ID, "needs_confirmation", "apply", "operation-1", ""); err != nil {
		t.Fatal(err)
	}

	results := make(chan error, 2)
	for range 2 {
		go func() { results <- s.ConfirmWorkflowCandidate(item.ID) }()
	}
	first, second := <-results, <-results
	if (first == nil) == (second == nil) {
		t.Fatalf("exactly one concurrent confirmation should succeed: first=%v second=%v", first, second)
	}
	conflict := first
	if conflict == nil {
		conflict = second
	}
	if !errors.Is(conflict, ErrWorkflowConflict) {
		t.Fatalf("second confirmation should conflict, got %v", conflict)
	}
	updated, err := s.GetWorkflowCandidate(item.ID)
	if err != nil || updated.Status != "pending" || updated.CurrentStep != "apply" || updated.OperationID != "operation-1" || updated.Error != "" {
		t.Fatalf("confirmation did not preserve the exact resume checkpoint: %+v err=%v", updated, err)
	}
}

func TestWorkflowScanFingerprintAndRunQueueHelpers(t *testing.T) {
	modTime := time.Date(2026, 10, 24, 8, 0, 0, 0, time.UTC)
	first, err := WorkflowScanFingerprint("./folder//movie.mkv", 100, modTime)
	if err != nil {
		t.Fatal(err)
	}
	normalized, err := WorkflowScanFingerprint("folder/movie.mkv", 100, modTime)
	if err != nil || normalized != first {
		t.Fatalf("normalized paths produced different fingerprints: %s %s err=%v", first, normalized, err)
	}
	changedSize, _ := WorkflowScanFingerprint("folder/movie.mkv", 101, modTime)
	changedModTime, _ := WorkflowScanFingerprint("folder/movie.mkv", 100, modTime.Add(time.Second))
	if changedSize == first || changedModTime == first {
		t.Fatal("size or mtime changes did not change fingerprint")
	}
	if _, err = WorkflowScanFingerprint("../outside.mkv", 1, modTime); err == nil {
		t.Fatal("path escaping the scan root was accepted")
	}
	if _, err = WorkflowScanFingerprint("movie.mkv", -1, modTime); err == nil {
		t.Fatal("negative file size was accepted")
	}

	s := openTest(t)
	workflow, err := s.CreateWorkflow(sampleWorkflow())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.LatestScheduledWorkflowRun(workflow.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected no scheduled run, got %v", err)
	}
	scheduled, err := s.CreateWorkflowRun(workflow.ID, "schedule")
	if err != nil {
		t.Fatal(err)
	}
	manual, err := s.CreateWorkflowRun(workflow.ID, "manual")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.StartWorkflowRun(scheduled.ID); err != nil {
		t.Fatal(err)
	}
	pending, err := s.ListPendingWorkflowRuns()
	if err != nil || len(pending) != 1 || pending[0].ID != manual.ID {
		t.Fatalf("pending queue included wrong runs: %+v err=%v", pending, err)
	}
	unfinished, err := s.ListUnfinishedWorkflowRuns()
	if err != nil || len(unfinished) != 2 {
		t.Fatalf("unfinished runs omitted restart state: %+v err=%v", unfinished, err)
	}
	latest, err := s.LatestScheduledWorkflowRun(workflow.ID)
	if err != nil || latest.ID != scheduled.ID || latest.Status != "running" {
		t.Fatalf("latest scheduled run lookup failed: %+v err=%v", latest, err)
	}
}

func TestAria2WorkflowRunDeduplicatesAndPersistsStableObservations(t *testing.T) {
	s := openTest(t)
	workflowDraft := sampleWorkflow()
	workflowDraft.Scan.Aria2Completed = true
	workflow, err := s.CreateWorkflow(workflowDraft)
	if err != nil {
		t.Fatal(err)
	}

	files := []Aria2WorkflowFile{{Path: "incoming/ABP-123.mkv", ExpectedSize: 4}}
	run, inserted, err := s.CreateAria2WorkflowRun(workflow.ID, "aria2-main", "gid123", files)
	if err != nil || !inserted || run.Source != "aria2" || run.Trigger != "manual" {
		t.Fatalf("created aria2 run=%+v inserted=%t err=%v", run, inserted, err)
	}
	duplicate, inserted, err := s.CreateAria2WorkflowRun(workflow.ID, "aria2-main", "gid123", files)
	if err != nil || inserted || duplicate.ID != run.ID {
		t.Fatalf("duplicate aria2 event run=%+v inserted=%t err=%v", duplicate, inserted, err)
	}

	events, err := s.ListAria2WorkflowEvents(run.ID)
	if err != nil || len(events) != 1 || events[0].ExpectedSize != 4 || events[0].Path != files[0].Path {
		t.Fatalf("aria2 events=%+v err=%v", events, err)
	}
	first := time.Date(2026, 10, 28, 1, 0, 0, 0, time.UTC)
	mtime := first.Add(-time.Minute)
	if observed, stable, observeErr := s.ObserveAria2WorkflowEvent(events[0].ID, 3, mtime, first, 0); observeErr != nil || stable || observed.FirstSeenAt.IsZero() {
		t.Fatalf("first observation=%+v stable=%t err=%v", observed, stable, observeErr)
	}
	observed, stable, err := s.ObserveAria2WorkflowEvent(events[0].ID, 3, mtime, first.Add(time.Second), 0)
	if err != nil || !stable || observed.ObservedSize != 3 || observed.ExpectedSize != 4 {
		t.Fatalf("unchanged mismatch observation=%+v stable=%t err=%v", observed, stable, err)
	}
	if err = s.MarkAria2WorkflowEvent(events[0].ID, "failed", "size mismatch"); err != nil {
		t.Fatal(err)
	}
	events, err = s.ListAria2WorkflowEvents(run.ID)
	if err != nil || events[0].Status != "failed" || events[0].Error != "size mismatch" {
		t.Fatalf("failed aria2 event=%+v err=%v", events, err)
	}
}
