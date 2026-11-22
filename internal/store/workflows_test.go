package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func sampleWorkflow() Workflow {
	return Workflow{
		Name:    "Import and catalog",
		Enabled: true,
		Steps: []WorkflowStep{
			{ID: "lookup", Kind: "metadata.lookup", Mode: "automatic", Config: json.RawMessage(`{"providers":["metatube"]}`)},
			{ID: "preview", Kind: "files.preview", Mode: "confirm", Config: json.RawMessage(`{"layout":"actor"}`)},
		},
		Scan: WorkflowScan{Enabled: true, IntervalMinutes: 30, StableSeconds: 120, Recursive: true},
	}
}

func TestEnsureDefaultWorkflowIsIdempotentAndPreservesDisable(t *testing.T) {
	s := openTest(t)
	if err := s.EnsureDefaultWorkflow(); err != nil {
		t.Fatal(err)
	}
	created, err := s.GetWorkflow(defaultWorkflowID)
	if err != nil {
		t.Fatal(err)
	}
	if !created.Enabled || created.Scan.Enabled || len(created.Steps) != 4 || created.Steps[0].Kind != "metadata.lookup" || created.Steps[2].Mode != "confirm" {
		t.Fatalf("unexpected default workflow: %+v", created)
	}
	if err = s.EnsureDefaultWorkflow(); err != nil {
		t.Fatal(err)
	}
	versions, err := s.WorkflowVersions(defaultWorkflowID)
	if err != nil || len(versions) != 1 {
		t.Fatalf("restart added another default version: %+v err=%v", versions, err)
	}
	if _, err = s.DeleteWorkflow(defaultWorkflowID); err != nil {
		t.Fatal(err)
	}
	if err = s.EnsureDefaultWorkflow(); err != nil {
		t.Fatal(err)
	}
	disabled, err := s.GetWorkflow(defaultWorkflowID)
	if err != nil || disabled.Enabled || disabled.Version != 2 {
		t.Fatalf("default workflow was recreated or re-enabled: %+v err=%v", disabled, err)
	}
}

func TestWorkflowVersionsRunsAndSoftDeletePreserveReferences(t *testing.T) {
	s := openTest(t)
	created, err := s.CreateWorkflow(sampleWorkflow())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.ID, "wf_") || created.Version != 1 || created.UpdatedAt == "" {
		t.Fatalf("unexpected created workflow: %+v", created)
	}

	updatedInput := created
	updatedInput.Name = "Revised import"
	updatedInput.Steps = []WorkflowStep{
		{ID: "lookup", Kind: "metadata.lookup", Mode: "confirm", Config: json.RawMessage(`{"providers":["r18dev"]}`)},
	}
	updated, err := s.SaveWorkflow(updatedInput)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Version != 2 || updated.Name != "Revised import" || updated.Steps[0].Mode != "confirm" {
		t.Fatalf("workflow update did not advance snapshot: %+v", updated)
	}

	run, err := s.CreateWorkflowRun(created.ID, "manual")
	if err != nil {
		t.Fatal(err)
	}
	if run.WorkflowVersion != 2 || run.Status != "pending" || run.Trigger != "manual" {
		t.Fatalf("run did not capture current workflow version: %+v", run)
	}
	if err = s.StartWorkflowRun(run.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.FinishWorkflowRun(run.ID, "succeeded", 4, ""); err != nil {
		t.Fatal(err)
	}
	finished, err := s.GetWorkflowRun(run.ID)
	if err != nil || finished.Status != "succeeded" || finished.CandidateCount != 4 || finished.StartedAt == "" || finished.FinishedAt == "" {
		t.Fatalf("unexpected finished run: %+v err=%v", finished, err)
	}

	disabled, err := s.DeleteWorkflow(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if disabled.Enabled || disabled.Version != 3 {
		t.Fatalf("delete did not create a disabled version: %+v", disabled)
	}
	got, err := s.GetWorkflow(created.ID)
	if err != nil || got.Enabled || got.Version != 3 {
		t.Fatalf("soft-disabled workflow was not retained: %+v err=%v", got, err)
	}
	versions, err := s.WorkflowVersions(created.ID)
	if err != nil || len(versions) != 3 || versions[0].Version != 1 || versions[1].Version != 2 || versions[2].Version != 3 {
		t.Fatalf("workflow snapshots not preserved: %+v err=%v", versions, err)
	}
	oldVersion, err := s.GetWorkflowVersion(created.ID, 1)
	if err != nil || oldVersion.Name != "Import and catalog" || oldVersion.Enabled != true {
		t.Fatalf("old workflow version was not retrievable: %+v err=%v", oldVersion, err)
	}
	runs, total, err := s.ListWorkflowRuns(created.ID, 20, 0)
	if err != nil || total != 1 || len(runs) != 1 || runs[0].ID != run.ID || runs[0].WorkflowVersion != 2 {
		t.Fatalf("run reference not preserved after disable: %+v total=%d err=%v", runs, total, err)
	}
	if _, err = s.CreateWorkflowRun(created.ID, "manual"); !errors.Is(err, ErrWorkflowUnavailable) {
		t.Fatalf("disabled workflow accepted a new run: %v", err)
	}
	// A repeated DELETE is idempotent and does not add a spurious version.
	again, err := s.DeleteWorkflow(created.ID)
	if err != nil || again.Version != 3 {
		t.Fatalf("repeated delete changed workflow version: %+v err=%v", again, err)
	}
}

func TestCreateWorkflowRejectsInvalidDefinitions(t *testing.T) {
	cases := map[string]func(*Workflow){
		"invalid workflow id": func(w *Workflow) { w.ID = "../escape" },
		"empty name":          func(w *Workflow) { w.Name = "  " },
		"duplicate step ids":  func(w *Workflow) { w.Steps[1].ID = w.Steps[0].ID },
		"unsupported kind":    func(w *Workflow) { w.Steps[0].Kind = "files.delete" },
		"unsupported mode":    func(w *Workflow) { w.Steps[0].Mode = "always" },
		"invalid interval":    func(w *Workflow) { w.Scan.IntervalMinutes = 10081 },
		"missing interval":    func(w *Workflow) { w.Scan.Enabled = true; w.Scan.IntervalMinutes = 0 },
		"oversized config": func(w *Workflow) {
			w.Steps[0].Config = json.RawMessage(`{"value":"` + strings.Repeat("x", maxWorkflowConfig) + `"}`)
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			w := sampleWorkflow()
			w.Scan.Enabled = false
			mutate(&w)
			if _, err := openWorkflowStoreAndCreate(t, w); !errors.Is(err, ErrInvalidWorkflow) {
				t.Fatalf("expected invalid workflow, got %v", err)
			}
		})
	}
}

func TestWorkflowAcceptsOptionalExternalTargetSteps(t *testing.T) {
	workflow := sampleWorkflow()
	workflow.Steps = []WorkflowStep{
		{ID: "archive", Kind: "files.apply", Mode: "confirm", Config: json.RawMessage(`{}`)},
		{ID: "jellyfin", Kind: "media_server.refresh", Mode: "automatic", Config: json.RawMessage(`{}`)},
		{ID: "javdb", Kind: "javdb.remove_from_list", Mode: "confirm", Config: json.RawMessage(`{"list_id":"my-list"}`)},
		{ID: "javlibrary", Kind: "javlibrary.mark_owned", Mode: "confirm", Config: json.RawMessage(`{}`)},
	}
	created, err := openWorkflowStoreAndCreate(t, workflow)
	if err != nil {
		t.Fatal(err)
	}
	if len(created.Steps) != 4 || created.Steps[1].Kind != "media_server.refresh" || created.Steps[2].Kind != "javdb.remove_from_list" || created.Steps[3].Kind != "javlibrary.mark_owned" {
		t.Fatalf("new external steps were not persisted: %+v", created.Steps)
	}
}

func openWorkflowStoreAndCreate(t *testing.T, workflow Workflow) (Workflow, error) {
	t.Helper()
	s := openTest(t)
	return s.CreateWorkflow(workflow)
}

func TestWorkflowRunValidationAndMissingReferences(t *testing.T) {
	s := openTest(t)
	if _, err := s.CreateWorkflowRun("missing", "manual"); !errors.Is(err, errNoRows()) {
		t.Fatalf("expected missing workflow, got %v", err)
	}
	workflow, err := s.CreateWorkflow(sampleWorkflow())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateWorkflowRun(workflow.ID, "timer"); !errors.Is(err, ErrInvalidWorkflow) {
		t.Fatalf("expected invalid trigger, got %v", err)
	}
	run, err := s.CreateWorkflowRun(workflow.ID, "schedule")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.FinishWorkflowRun(run.ID, "succeeded", -1, ""); !errors.Is(err, ErrInvalidWorkflow) {
		t.Fatalf("expected invalid result, got %v", err)
	}
	if err = s.FinishWorkflowRun(run.ID, "failed", 0, "bad input"); err != nil {
		t.Fatal(err)
	}
	if err = s.FinishWorkflowRun(run.ID, "failed", 0, "again"); !errors.Is(err, ErrWorkflowConflict) {
		t.Fatalf("expected terminal run conflict, got %v", err)
	}
}

func errNoRows() error { return sql.ErrNoRows }
