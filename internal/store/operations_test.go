package store

import (
	"encoding/json"
	"testing"
	"time"

	"avda/internal/domain"
	"avda/internal/workflowscan"
)

func TestOperationJSONFieldsRoundTripThroughSQLite(t *testing.T) {
	s := openTest(t)
	input := json.RawMessage(`{"number":"IPX-535"}`)
	operation, err := s.CreateOperation(NewOperation{
		Kind: "metadata.lookup", MediaKey: "IPX-535", Input: input, MaxAttempts: 1,
	})
	if err != nil {
		t.Fatalf("create operation: %v", err)
	}
	if string(operation.Input) != string(input) {
		t.Fatalf("created operation input = %s, want %s", operation.Input, input)
	}
	if err = s.StartOperation(operation.ID); err != nil {
		t.Fatalf("start operation: %v", err)
	}
	progress := json.RawMessage(`{"phase":"lookup","bytes_done":0,"bytes_total":0}`)
	if err = s.UpdateOperationProgress(operation.ID, progress); err != nil {
		t.Fatalf("update operation progress: %v", err)
	}
	result := json.RawMessage(`{"title":"Acceptance Sample"}`)
	if err = s.FinishOperation(operation.ID, "succeeded", "", "", result); err != nil {
		t.Fatalf("finish operation: %v", err)
	}

	loaded, err := s.GetOperation(operation.ID)
	if err != nil {
		t.Fatalf("get operation: %v", err)
	}
	assertOperationJSON(t, loaded, input, result, progress)

	items, total, err := s.ListOperations(10, 0)
	if err != nil || total != 1 || len(items) != 1 {
		t.Fatalf("list operations: items=%d total=%d err=%v", len(items), total, err)
	}
	if string(items[0].Progress) != string(progress) {
		t.Fatalf("listed operation progress = %s, want %s", items[0].Progress, progress)
	}

	applyInput := json.RawMessage(`{"preview":"preview-id"}`)
	apply, err := s.CreateOperation(NewOperation{
		Kind: "files.apply", GroupID: operation.ID, Input: applyInput, MaxAttempts: 1,
	})
	if err != nil {
		t.Fatalf("create file apply operation: %v", err)
	}
	loadedApply, err := s.GetFileApplyForPreview(operation.ID)
	if err != nil {
		t.Fatalf("get file apply operation: %v", err)
	}
	if loadedApply.ID != apply.ID || string(loadedApply.Input) != string(applyInput) {
		t.Fatalf("get file apply operation = %+v, want ID %q and input %s", loadedApply, apply.ID, applyInput)
	}
}

func TestStandaloneOperationListsExcludeWorkflowOwnedOperations(t *testing.T) {
	s := openTest(t)
	workflow, err := s.CreateWorkflow(sampleWorkflow())
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.CreateWorkflowRun(workflow.ID, "manual")
	if err != nil {
		t.Fatal(err)
	}
	candidate, inserted, err := s.CreateWorkflowCandidate(run.ID, workflowscan.Candidate{
		Observation: workflowscan.Observation{Path: "inbox/movie.mp4", Size: 100, ModTime: time.Now().UTC()},
		JAVNumber:   "IPX-535",
	})
	if err != nil || !inserted {
		t.Fatalf("create workflow candidate: inserted=%t candidate=%+v err=%v", inserted, candidate, err)
	}
	workflowOperation, err := s.CreateOperation(NewOperation{
		Kind: "metadata.lookup", MediaKey: "IPX-535", WorkflowCandidateID: candidate.ID,
		Input: json.RawMessage(`{"number":"IPX-535"}`), MaxAttempts: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	standaloneOperation, err := s.CreateOperation(NewOperation{
		Kind: "metadata.lookup", MediaKey: "ABP-123",
		Input: json.RawMessage(`{"number":"ABP-123"}`), MaxAttempts: 1,
	})
	if err != nil {
		t.Fatal(err)
	}

	items, total, err := s.ListOperations(10, 0)
	if err != nil || total != 1 || len(items) != 1 || items[0].ID != standaloneOperation.ID {
		t.Fatalf("standalone operation list included workflow steps: items=%+v total=%d err=%v", items, total, err)
	}
	workflowItem, found, err := s.LatestWorkflowOperationForCandidate(candidate.ID, "metadata.lookup")
	if err != nil || !found || workflowItem.ID != workflowOperation.ID || workflowItem.WorkflowCandidateID != candidate.ID {
		t.Fatalf("workflow operation was not addressable from its candidate: item=%+v found=%t err=%v", workflowItem, found, err)
	}
	activity, _, err := s.ActivityPage(10, "")
	if err != nil || len(activity) != 1 || activity[0].RecordID != standaloneOperation.ID {
		t.Fatalf("standalone activity included workflow events: items=%+v err=%v", activity, err)
	}
}

func assertOperationJSON(t *testing.T, operation domain.Operation, input, result, progress json.RawMessage) {
	t.Helper()
	if string(operation.Input) != string(input) || string(operation.Result) != string(result) || string(operation.Progress) != string(progress) {
		t.Fatalf("operation JSON fields = input:%s result:%s progress:%s; want input:%s result:%s progress:%s", operation.Input, operation.Result, operation.Progress, input, result, progress)
	}
}
