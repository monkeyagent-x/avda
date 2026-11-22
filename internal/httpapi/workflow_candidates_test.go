package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"avda/internal/store"
	"avda/internal/workflowscan"
)

type candidateResumeStub struct {
	runID       string
	candidateID string
	err         error
}

func (s *candidateResumeStub) ResumeCandidate(_ context.Context, runID, candidateID string) error {
	s.runID, s.candidateID = runID, candidateID
	return s.err
}

func TestWorkflowCandidateListAndConfirmRoutes(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "candidate-api.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	workflow, err := st.CreateWorkflow(decodeSampleWorkflow())
	if err != nil {
		t.Fatal(err)
	}
	otherWorkflow, err := st.CreateWorkflow(store.Workflow{
		Name: "Other flow", Enabled: true,
		Steps: []store.WorkflowStep{{ID: "lookup", Kind: "metadata.lookup", Mode: "automatic"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	run, err := st.CreateWorkflowRun(workflow.ID, "manual")
	if err != nil {
		t.Fatal(err)
	}
	if err = st.StartWorkflowRun(run.ID); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Nanosecond)
	candidate, inserted, err := st.CreateWorkflowCandidate(run.ID, workflowscan.Candidate{
		Observation: workflowscan.Observation{Path: "inbox/movie.mp4", Size: 12, ModTime: now},
		JAVNumber:   "ABC-123",
	})
	if err != nil || !inserted {
		t.Fatalf("create candidate: inserted=%t candidate=%+v err=%v", inserted, candidate, err)
	}
	if err = st.UpdateWorkflowCandidate(candidate.ID, "needs_confirmation", "preview", "operation-preview", ""); err != nil {
		t.Fatal(err)
	}
	resumer := &candidateResumeStub{}
	h := New(st, Options{WorkflowCandidateResumer: resumer})

	list := workflowRequestCall(h, http.MethodGet, "/api/v1/workflows/"+workflow.ID+"/runs/"+run.ID+"/candidates", "")
	if list.Code != http.StatusOK {
		t.Fatalf("list returned %d: %s", list.Code, list.Body.String())
	}
	var listed struct {
		Items []store.WorkflowCandidate `json:"items"`
		Total int                       `json:"total"`
	}
	if err = json.Unmarshal(list.Body.Bytes(), &listed); err != nil || listed.Total != 1 || len(listed.Items) != 1 || listed.Items[0].ID != candidate.ID {
		t.Fatalf("unexpected candidate list: %+v err=%v", listed, err)
	}

	crossWorkflow := workflowRequestCall(h, http.MethodGet, "/api/v1/workflows/"+otherWorkflow.ID+"/runs/"+run.ID+"/candidates", "")
	if crossWorkflow.Code != http.StatusNotFound {
		t.Fatalf("cross-workflow run lookup returned %d: %s", crossWorkflow.Code, crossWorkflow.Body.String())
	}

	confirm := workflowRequestCall(h, http.MethodPost, "/api/v1/workflows/"+workflow.ID+"/runs/"+run.ID+"/candidates/"+candidate.ID+"/confirm", `{"confirmed":true}`)
	if confirm.Code != http.StatusAccepted || resumer.runID != run.ID || resumer.candidateID != candidate.ID {
		t.Fatalf("confirm did not resume candidate: status=%d run=%q candidate=%q body=%s", confirm.Code, resumer.runID, resumer.candidateID, confirm.Body.String())
	}
	updated, err := st.GetWorkflowCandidate(candidate.ID)
	if err != nil || updated.Status != "pending" || updated.CurrentStep != "preview" || updated.OperationID != "operation-preview" {
		t.Fatalf("confirmation did not preserve resumable progress: %+v err=%v", updated, err)
	}
	secondConfirm := workflowRequestCall(h, http.MethodPost, "/api/v1/workflows/"+workflow.ID+"/runs/"+run.ID+"/candidates/"+candidate.ID+"/confirm", `{"confirmed":true}`)
	if secondConfirm.Code != http.StatusConflict {
		t.Fatalf("duplicate confirmation returned %d: %s", secondConfirm.Code, secondConfirm.Body.String())
	}
}

func TestWorkflowCandidateRepairLocksCorrectionsAndResumesPinnedStep(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "candidate-repair.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	workflow, err := st.CreateWorkflow(decodeSampleWorkflow())
	if err != nil {
		t.Fatal(err)
	}
	run, err := st.CreateWorkflowRun(workflow.ID, "manual")
	if err != nil {
		t.Fatal(err)
	}
	if err = st.StartWorkflowRun(run.ID); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	candidate, inserted, err := st.CreateWorkflowCandidate(run.ID, workflowscan.Candidate{
		Observation: workflowscan.Observation{Path: "inbox/repair-me.mp4", Size: 12, ModTime: now},
		JAVNumber:   "OLD-001",
	})
	if err != nil || !inserted {
		t.Fatalf("create candidate: inserted=%t candidate=%+v err=%v", inserted, candidate, err)
	}
	if err = st.UpdateWorkflowCandidate(candidate.ID, "needs_review", "lookup", "metadata-operation", "metadata needs correction"); err != nil {
		t.Fatal(err)
	}
	resumer := &candidateResumeStub{}
	h := New(st, Options{WorkflowCandidateResumer: resumer})
	path := "/api/v1/workflows/" + workflow.ID + "/runs/" + run.ID + "/candidates/" + candidate.ID + "/repair"
	response := workflowRequestCall(h, http.MethodPost, path, `{"identity":"abp-123","title":"Corrected title","actors":["Actor One","Actor Two"],"accept_manual_metadata":true}`)
	if response.Code != http.StatusAccepted || resumer.runID != run.ID || resumer.candidateID != candidate.ID {
		t.Fatalf("repair did not resume candidate: status=%d run=%q candidate=%q body=%s", response.Code, resumer.runID, resumer.candidateID, response.Body.String())
	}
	updated, err := st.GetWorkflowCandidate(candidate.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status != "pending" || updated.CurrentStep != "lookup" || updated.OperationID != "" || updated.Identity != "ABP-123" || updated.ReviewAcceptedStep != "lookup" || updated.RetryCount != 1 {
		t.Fatalf("repair did not preserve and resume the reviewed step: %+v", updated)
	}
	title, ok := updated.Overrides["title"]
	if !ok || !title.Locked || title.Value != "Corrected title" {
		t.Fatalf("title correction is not locked: %+v", title)
	}
	actors, ok := updated.Overrides["actors"]
	if !ok || !actors.Locked {
		t.Fatalf("actor correction is not locked: %+v", actors)
	}
	actorJSON, err := json.Marshal(actors.Value)
	if err != nil || string(actorJSON) != `["Actor One","Actor Two"]` {
		t.Fatalf("actor correction was not preserved: %s err=%v", actorJSON, err)
	}

	missingTitle, inserted, err := st.CreateWorkflowCandidate(run.ID, workflowscan.Candidate{
		Observation: workflowscan.Observation{Path: "inbox/missing-title.mp4", Size: 13, ModTime: now.Add(time.Second)},
		JAVNumber:   "OLD-002",
	})
	if err != nil || !inserted {
		t.Fatalf("create second candidate: inserted=%t candidate=%+v err=%v", inserted, missingTitle, err)
	}
	if err = st.UpdateWorkflowCandidate(missingTitle.ID, "needs_review", "lookup", "metadata-operation-2", "metadata needs correction"); err != nil {
		t.Fatal(err)
	}
	invalid := workflowRequestCall(h, http.MethodPost, "/api/v1/workflows/"+workflow.ID+"/runs/"+run.ID+"/candidates/"+missingTitle.ID+"/repair", `{"identity":"ABP-124","accept_manual_metadata":true}`)
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("manual metadata without title returned %d: %s", invalid.Code, invalid.Body.String())
	}
	unchanged, err := st.GetWorkflowCandidate(missingTitle.ID)
	if err != nil || unchanged.Status != "needs_review" || unchanged.Identity != "OLD-002" {
		t.Fatalf("invalid repair changed candidate state: %+v err=%v", unchanged, err)
	}
}
