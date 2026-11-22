package workflowprocessor

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"avda/internal/domain"
	"avda/internal/files"
	"avda/internal/metadata"
	"avda/internal/store"
	"avda/internal/workflowscan"
)

func TestConfirmStepPausesAndResumesOneStepAtATime(t *testing.T) {
	st := &memoryStore{
		settings:      domain.Settings{EnabledAdapters: []string{"metatube"}, DirectoryLayout: "identity"},
		operations:    map[string]domain.Operation{},
		byIdempotency: map[string]string{},
		candidate:     store.WorkflowCandidate{ID: "cand_1", RunID: "run_1", WorkflowID: "wf_1", Identity: "IPX-535", Status: "discovered"},
	}
	executor := &fakeExecutor{}
	processor := newProcessor(st, executor)
	workflow := store.Workflow{
		ID: "wf_1", Version: 3, Name: "confirmation test",
		Steps: []store.WorkflowStep{
			{ID: "lookup-one", Kind: "metadata.lookup", Mode: "confirm", Config: json.RawMessage(`{}`)},
			{ID: "lookup-two", Kind: "metadata.lookup", Mode: "confirm", Config: json.RawMessage(`{}`)},
		},
	}
	run := store.WorkflowRun{ID: "run_1", WorkflowID: "wf_1", WorkflowVersion: 3}
	source := workflowscan.Candidate{JAVNumber: "IPX-535"}

	if err := processor.ProcessCandidate(context.Background(), workflow, run, source, st.candidate); err != nil {
		t.Fatalf("first call: %v", err)
	}
	if st.candidate.Status != "needs_confirmation" || st.candidate.CurrentStep != "lookup-one" {
		t.Fatalf("first call should pause at first confirmation, got %#v", st.candidate)
	}
	if executor.executions != 0 || len(st.operations) != 0 {
		t.Fatalf("confirmation pause must not execute or create an operation; executions=%d operations=%d", executor.executions, len(st.operations))
	}

	st.candidate.Status = "pending"
	if err := processor.ProcessCandidate(context.Background(), workflow, run, source, st.candidate); err != nil {
		t.Fatalf("resume first call: %v", err)
	}
	if st.candidate.Status != "needs_confirmation" || st.candidate.CurrentStep != "lookup-two" {
		t.Fatalf("approval should run one step then pause at the next confirmation, got %#v", st.candidate)
	}
	if executor.executions != 1 || len(st.operations) != 1 {
		t.Fatalf("first approval should execute exactly one node; executions=%d operations=%d", executor.executions, len(st.operations))
	}

	st.candidate.Status = "pending"
	if err := processor.ProcessCandidate(context.Background(), workflow, run, source, st.candidate); err != nil {
		t.Fatalf("resume second call: %v", err)
	}
	if st.candidate.Status != "succeeded" || st.candidate.CurrentStep != "lookup-two" {
		t.Fatalf("second approval should finish workflow, got %#v", st.candidate)
	}
	if executor.executions != 2 || len(st.operations) != 2 {
		t.Fatalf("each confirmation should execute once; executions=%d operations=%d", executor.executions, len(st.operations))
	}
}

func TestExternalWorkflowStepPreparationUsesTrustedIdentityAndReceipt(t *testing.T) {
	root := filepath.Join(t.TempDir(), "library")
	executor := serviceExecutor{fileConfig: files.Config{LibraryRoot: root}}
	state := nodeContext{
		Identity: "ABP-123",
		Receipt: &files.Receipt{
			TargetDirectory: "ABP-123",
			Files: []files.ArchivedFile{
				{Path: "ABP-123.mkv", Kind: "video"},
				{Path: "ABP-123.zh.srt", Kind: "subtitle"},
			},
		},
	}

	input, review, err := executor.Prepare(context.Background(), store.WorkflowStep{ID: "jellyfin", Kind: "media_server.refresh"}, state)
	if err != nil || review != "" {
		t.Fatalf("media server prepare input=%s review=%q err=%v", input, review, err)
	}
	var mediaServerInput mediaServerRefreshOperationInput
	if err = json.Unmarshal(input, &mediaServerInput); err != nil {
		t.Fatal(err)
	}
	if len(mediaServerInput.Paths) != 1 || mediaServerInput.Paths[0] != filepath.Join(root, "ABP-123", "ABP-123.mkv") {
		t.Fatalf("media server paths=%v", mediaServerInput.Paths)
	}

	state.Receipt.Files[0].Path = "../outside.mkv"
	if _, review, err = executor.Prepare(context.Background(), store.WorkflowStep{ID: "jellyfin", Kind: "media_server.refresh"}, state); err != nil || review == "" {
		t.Fatalf("media server accepted an escaping receipt path: review=%q err=%v", review, err)
	}

	state.Receipt = nil
	input, review, err = executor.Prepare(context.Background(), store.WorkflowStep{ID: "javdb", Kind: "javdb.remove_from_list", Config: json.RawMessage(`{"list_id":"my-list_7"}`)}, state)
	if err != nil || review != "" {
		t.Fatalf("JavDB prepare input=%s review=%q err=%v", input, review, err)
	}
	var javdbInput javdbRemovalOperationInput
	if err = json.Unmarshal(input, &javdbInput); err != nil || javdbInput.Number != "ABP-123" || javdbInput.ListID != "my-list_7" {
		t.Fatalf("JavDB input=%+v err=%v", javdbInput, err)
	}
	_, review, err = executor.Prepare(context.Background(), store.WorkflowStep{ID: "javdb", Kind: "javdb.remove_from_list", Config: json.RawMessage(`{"list_id":"../unsafe"}`)}, state)
	if err != nil || review == "" {
		t.Fatalf("JavDB accepted an unsafe list id: review=%q err=%v", review, err)
	}
	input, review, err = executor.Prepare(context.Background(), store.WorkflowStep{ID: "javlibrary", Kind: "javlibrary.mark_owned"}, state)
	var javlibraryInput struct {
		Number string `json:"number"`
	}
	if err != nil || review != "" || json.Unmarshal(input, &javlibraryInput) != nil || javlibraryInput.Number != "ABP-123" {
		t.Fatalf("JavLibrary input=%s review=%q err=%v", input, review, err)
	}
}

func TestActiveFileConfigPrefersPersistedDirectoriesOverStaleCache(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close test store: %v", err)
		}
	})
	oldImport := filepath.Join(t.TempDir(), "old-import")
	newImport := filepath.Join(t.TempDir(), "new-import")
	newLibrary := filepath.Join(t.TempDir(), "new-library")
	st.SetActiveDirectoryConfig(domain.DirectoryConfig{
		ImportRoot: oldImport, ImportRoots: []string{oldImport}, Configured: true,
	})
	if err := st.SaveDirectoryConfig(domain.DirectoryConfig{
		ImportRoot: newImport, ImportRoots: []string{newImport}, LibraryRoot: newLibrary, Configured: true,
	}); err != nil {
		t.Fatal(err)
	}

	got := (serviceExecutor{store: st, fileConfig: files.Config{ImportRoot: oldImport, LibraryRoot: oldImport}}).activeFileConfig()
	if got.ImportRoot != newImport || len(got.ImportRoots) != 1 || got.ImportRoots[0] != newImport || got.LibraryRoot != newLibrary {
		t.Fatalf("activeFileConfig() = %+v, want persisted directories", got)
	}
}

func TestFilePreviewWorkflowConfigSelectsCopyOrDefaultMove(t *testing.T) {
	media := metadata.Metadata{Number: "ABP-123", Title: "A title"}
	state := nodeContext{
		Identity:  "ABP-123",
		Candidate: store.WorkflowCandidate{SourceRootID: "import", SourcePath: "ABP-123.mp4"},
		Metadata:  &metadata.Result{Metadata: media},
		Settings:  domain.Settings{DirectoryLayout: "identity", Processing: store.DefaultProcessingSettings()},
	}
	executor := serviceExecutor{}

	for _, test := range []struct {
		name   string
		config string
		want   string
	}{
		{name: "default", config: `{}`, want: "move"},
		{name: "copy", config: `{"transfer_mode":"copy"}`, want: "copy"},
	} {
		t.Run(test.name, func(t *testing.T) {
			input, review, err := executor.Prepare(context.Background(), store.WorkflowStep{ID: "preview", Kind: "files.preview", Config: json.RawMessage(test.config)}, state)
			if err != nil || review != "" {
				t.Fatalf("prepare input=%s review=%q err=%v", input, review, err)
			}
			var prepared folderPreviewOperationInput
			if err = json.Unmarshal(input, &prepared); err != nil {
				t.Fatal(err)
			}
			if prepared.Request.TransferMode != test.want {
				t.Fatalf("transfer_mode = %q, want %q", prepared.Request.TransferMode, test.want)
			}
		})
	}

	if _, _, err := executor.Prepare(context.Background(), store.WorkflowStep{ID: "preview", Kind: "files.preview", Config: json.RawMessage(`{"transfer_mode":"symlink"}`)}, state); err == nil {
		t.Fatal("invalid transfer mode was accepted")
	}
}

func TestJavLibraryWorkflowRequiresConfiguredClient(t *testing.T) {
	input := json.RawMessage(`{"number":"ABP-123"}`)
	executor := serviceExecutor{}
	result, err := executor.Execute(context.Background(), store.WorkflowStep{Kind: "javlibrary.mark_owned"}, "op", input, nodeContext{Identity: "ABP-123"})
	if err != nil || !result.NeedsReview || result.ReviewErrorCode != "javlibrary_not_configured" {
		t.Fatalf("missing client was not paused: %+v err=%v", result, err)
	}
}

type fakeExecutor struct{ executions int }

func (f *fakeExecutor) Prepare(_ context.Context, step store.WorkflowStep, in nodeContext) (json.RawMessage, string, error) {
	encoded, err := json.Marshal(map[string]string{"kind": step.Kind, "number": in.Identity})
	return encoded, "", err
}

func (f *fakeExecutor) Execute(_ context.Context, _ store.WorkflowStep, _ string, _ json.RawMessage, in nodeContext) (executionResult, error) {
	f.executions++
	result, err := json.Marshal(metadata.Result{Metadata: metadata.Metadata{Number: in.Identity, Title: fmt.Sprintf("title-%d", f.executions)}})
	return executionResult{JSON: result}, err
}

type memoryStore struct {
	settings      domain.Settings
	operations    map[string]domain.Operation
	byIdempotency map[string]string
	candidate     store.WorkflowCandidate
	nextID        int
}

func (m *memoryStore) Settings() (domain.Settings, error) { return m.settings, nil }

func (m *memoryStore) CreateOperation(input store.NewOperation) (domain.Operation, error) {
	if id := m.byIdempotency[input.IdempotencyKey]; id != "" {
		return m.operations[id], nil
	}
	m.nextID++
	operation := domain.Operation{
		ID: fmt.Sprintf("op_%d", m.nextID), Kind: input.Kind, Status: "pending",
		IdempotencyKey: input.IdempotencyKey, Input: append(json.RawMessage(nil), input.Input...),
	}
	m.operations[operation.ID] = operation
	m.byIdempotency[input.IdempotencyKey] = operation.ID
	return operation, nil
}

func (m *memoryStore) StartOperation(id string) error {
	operation, ok := m.operations[id]
	if !ok || operation.Status != "pending" {
		return fmt.Errorf("operation cannot start")
	}
	operation.Status = "running"
	m.operations[id] = operation
	return nil
}

func (m *memoryStore) FinishOperation(id, status, code, message string, result json.RawMessage) error {
	operation, ok := m.operations[id]
	if !ok || operation.Status != "running" {
		return fmt.Errorf("operation is not running")
	}
	operation.Status, operation.ErrorCode, operation.ErrorMessage = status, code, message
	operation.Result = append(json.RawMessage(nil), result...)
	m.operations[id] = operation
	return nil
}

func (m *memoryStore) GetOperation(id string) (domain.Operation, error) {
	operation, ok := m.operations[id]
	if !ok {
		return domain.Operation{}, fmt.Errorf("operation not found")
	}
	return operation, nil
}

func (m *memoryStore) UpdateWorkflowCandidate(id, status, currentStep, operationID, message string) error {
	if id != m.candidate.ID {
		return fmt.Errorf("candidate not found")
	}
	m.candidate.Status, m.candidate.CurrentStep = status, currentStep
	m.candidate.OperationID, m.candidate.Error = operationID, message
	return nil
}

func (m *memoryStore) SetWorkflowCandidateIdentity(id, identity string) error {
	if id != m.candidate.ID {
		return fmt.Errorf("candidate not found")
	}
	m.candidate.Identity = identity
	return nil
}

func (*memoryStore) UpdateOperationProgress(string, json.RawMessage) error { return nil }
