package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"avda/internal/files"
	"avda/internal/integrations/aria2"
	"avda/internal/store"
)

func workflowAPI(t *testing.T) (*server, http.Handler) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "workflows.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s := &server{store: st}
	h := New(st, Options{FileConfig: files.Config{ImportRoot: "/media/import"}})
	return s, h
}

const workflowRequest = `{"name":"Import flow","enabled":true,"steps":[{"id":"lookup","kind":"metadata.lookup","mode":"automatic","config":{"provider":"metatube"}},{"id":"preview","kind":"files.preview","mode":"confirm","config":{"layout":"actor"}}],"scan":{"enabled":true,"interval_minutes":15,"stable_seconds":90,"recursive":true}}`

func TestWorkflowAPIStoresVersionedDefinitionsAndRuns(t *testing.T) {
	_, h := workflowAPI(t)
	w := workflowRequestCall(h, http.MethodPost, "/api/v1/workflows", workflowRequest)
	if w.Code != http.StatusCreated {
		t.Fatalf("create returned %d: %s", w.Code, w.Body.String())
	}
	var createdEnvelope struct {
		Workflow store.Workflow `json:"workflow"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &createdEnvelope); err != nil {
		t.Fatal(err)
	}
	created := createdEnvelope.Workflow
	if created.ID == "" || created.Version != 1 || len(created.Steps) != 2 || created.Steps[1].Mode != "confirm" {
		t.Fatalf("unexpected created workflow: %+v", created)
	}

	scan := workflowRequestCall(h, http.MethodPost, "/api/v1/workflows/"+created.ID+"/scan", "")
	if scan.Code != http.StatusAccepted {
		t.Fatalf("scan returned %d: %s", scan.Code, scan.Body.String())
	}
	var runEnvelope struct {
		Run store.WorkflowRun `json:"run"`
	}
	if err := json.Unmarshal(scan.Body.Bytes(), &runEnvelope); err != nil {
		t.Fatal(err)
	}
	if runEnvelope.Run.Status != "pending" || runEnvelope.Run.Trigger != "manual" || runEnvelope.Run.WorkflowVersion != 1 {
		t.Fatalf("unexpected scan run: %+v", runEnvelope.Run)
	}

	var changed map[string]any
	if err := json.Unmarshal([]byte(workflowRequest), &changed); err != nil {
		t.Fatal(err)
	}
	changed["name"] = "Updated flow"
	changed["enabled"] = false
	updateBody, _ := json.Marshal(changed)
	updatedResponse := workflowRequestCall(h, http.MethodPut, "/api/v1/workflows/"+created.ID, string(updateBody))
	if updatedResponse.Code != http.StatusOK {
		t.Fatalf("update returned %d: %s", updatedResponse.Code, updatedResponse.Body.String())
	}
	var updatedEnvelope struct {
		Workflow store.Workflow `json:"workflow"`
	}
	if err := json.Unmarshal(updatedResponse.Body.Bytes(), &updatedEnvelope); err != nil {
		t.Fatal(err)
	}
	if updatedEnvelope.Workflow.Version != 2 || updatedEnvelope.Workflow.Enabled || updatedEnvelope.Workflow.Name != "Updated flow" {
		t.Fatalf("unexpected updated workflow: %+v", updatedEnvelope.Workflow)
	}

	runs := workflowRequestCall(h, http.MethodGet, "/api/v1/workflows/"+created.ID+"/runs", "")
	if runs.Code != http.StatusOK || !strings.Contains(runs.Body.String(), `"workflow_version":1`) {
		t.Fatalf("run history lost its original definition version: %d %s", runs.Code, runs.Body.String())
	}
	deleted := workflowRequestCall(h, http.MethodDelete, "/api/v1/workflows/"+created.ID, "")
	if deleted.Code != http.StatusOK || !strings.Contains(deleted.Body.String(), `"enabled":false`) {
		t.Fatalf("delete did not soft-disable workflow: %d %s", deleted.Code, deleted.Body.String())
	}
	listed := workflowRequestCall(h, http.MethodGet, "/api/v1/workflows", "")
	if listed.Code != http.StatusOK || strings.Contains(listed.Body.String(), created.ID) || !strings.Contains(listed.Body.String(), `"import_root":"/media/import"`) || !strings.Contains(listed.Body.String(), `"items"`) || !strings.Contains(listed.Body.String(), `"total"`) {
		t.Fatalf("deleted workflow remained in active configuration list: %d %s", listed.Code, listed.Body.String())
	}
	history := workflowRequestCall(h, http.MethodGet, "/api/v1/workflows?include_deleted=1", "")
	if history.Code != http.StatusOK || !strings.Contains(history.Body.String(), created.ID) || !strings.Contains(history.Body.String(), `"deleted":true`) {
		t.Fatalf("deleted workflow was not available for task history: %d %s", history.Code, history.Body.String())
	}
}

func TestWorkflowAPIRejectsInvalidAndOversizedDefinitions(t *testing.T) {
	_, h := workflowAPI(t)
	invalid := `{"name":"bad","enabled":true,"steps":[{"id":"dup","kind":"metadata.lookup","mode":"automatic","config":{}},{"id":"dup","kind":"files.preview","mode":"confirm","config":{}}],"scan":{"enabled":false,"interval_minutes":0,"stable_seconds":0,"recursive":false}}`
	if w := workflowRequestCall(h, http.MethodPost, "/api/v1/workflows", invalid); w.Code != http.StatusBadRequest {
		t.Fatalf("duplicate step id returned %d: %s", w.Code, w.Body.String())
	}
	oversized := `{"name":"large","enabled":true,"steps":[{"id":"lookup","kind":"metadata.lookup","mode":"automatic","config":{"payload":"` + strings.Repeat("x", 300<<10) + `"}}],"scan":{"enabled":false,"interval_minutes":0,"stable_seconds":0,"recursive":false}}`
	if w := workflowRequestCall(h, http.MethodPost, "/api/v1/workflows", oversized); w.Code != http.StatusBadRequest {
		t.Fatalf("oversized config returned %d", w.Code)
	}
	if w := workflowRequestCall(h, http.MethodGet, "/api/v1/workflows/bad%20id", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid path id returned %d: %s", w.Code, w.Body.String())
	}
}

type fakeWorkflowScanTrigger struct {
	called bool
	failed bool
}

func (f *fakeWorkflowScanTrigger) TriggerWorkflowScan(_ context.Context, _ store.Workflow, _ store.WorkflowRun) error {
	f.called = true
	if f.failed {
		return errors.New("queue unavailable")
	}
	return nil
}

func TestWorkflowScanHandlerUsesTriggerCallbackAndRecordsFailure(t *testing.T) {
	s, _ := workflowAPI(t)
	created, err := s.store.CreateWorkflow(decodeSampleWorkflow())
	if err != nil {
		t.Fatal(err)
	}
	trigger := &fakeWorkflowScanTrigger{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/workflows/{id}/scan", s.workflowScanHandler(trigger))
	response := workflowRequestCall(mux, http.MethodPost, "/api/v1/workflows/"+created.ID+"/scan", "")
	if response.Code != http.StatusAccepted || !trigger.called {
		t.Fatalf("scan callback not called: status=%d called=%t body=%s", response.Code, trigger.called, response.Body.String())
	}
	trigger.failed = true
	response = workflowRequestCall(mux, http.MethodPost, "/api/v1/workflows/"+created.ID+"/scan", "")
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("callback failure returned %d: %s", response.Code, response.Body.String())
	}
	runs, _, err := s.store.ListWorkflowRuns(created.ID, 20, 0)
	failed := false
	for _, run := range runs {
		failed = failed || run.Status == "failed"
	}
	if err != nil || len(runs) != 2 || !failed {
		t.Fatalf("failed callback was not recorded: %+v err=%v", runs, err)
	}
}

type fakeAria2CompletionInspector struct {
	calls    int
	endpoint string
	secret   string
	gid      string
	result   aria2.CompletedDownload
}

func (f *fakeAria2CompletionInspector) InspectDownload(_ context.Context, endpoint, secret, gid string) (aria2.CompletedDownload, error) {
	f.calls++
	f.endpoint, f.secret, f.gid = endpoint, secret, gid
	return f.result, nil
}

func TestAria2CompletionCallbackVerifiesAndPersistsIdempotently(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "aria2-workflow.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	importRoot := t.TempDir()
	if err = os.WriteFile(filepath.Join(importRoot, "ABP-123.mkv"), []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	workflow, err := st.CreateWorkflow(store.Workflow{
		Name:    "aria2 import",
		Enabled: true,
		Steps:   []store.WorkflowStep{{ID: "lookup", Kind: "metadata.lookup", Mode: "automatic", Config: []byte(`{}`)}},
		Scan:    store.WorkflowScan{StableSeconds: 0, Aria2Completed: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = st.SaveAria2Instances([]store.Aria2Instance{{ID: "aria2-main", Name: "main", RPCURL: "http://localhost:6800/jsonrpc", Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	inspector := &fakeAria2CompletionInspector{endpoint: "", secret: "", gid: "", result: aria2.CompletedDownload{
		GID: "gid123", Status: "complete", TotalBytes: 5, CompletedBytes: 5,
		Files: []aria2.CompletedFile{
			{Path: filepath.Join(importRoot, "ABP-123.mkv"), Size: 5, CompletedBytes: 5},
			{Path: filepath.Join(t.TempDir(), "outside.mkv"), Size: 4, CompletedBytes: 4},
			{Path: filepath.Join(importRoot, "readme.txt"), Size: 2, CompletedBytes: 2},
		},
	}}
	s := &server{store: st, opts: Options{
		FileConfig:                       files.Config{ImportRoot: importRoot},
		WorkflowAria2CompletionInspector: inspector,
	}}
	handler := s.aria2WorkflowCompleteHandler(nil)
	for attempt := 0; attempt < 2; attempt++ {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/api/v1/workflows/aria2-complete", strings.NewReader(`{"instance_id":"aria2-main","gid":"gid123"}`))
		handler(response, request)
		if response.Code != http.StatusAccepted {
			t.Fatalf("completion callback returned %d: %s", response.Code, response.Body.String())
		}
		if !strings.Contains(response.Body.String(), `"source":"aria2"`) || !strings.Contains(response.Body.String(), workflow.ID) {
			t.Fatalf("response omitted durable aria2 run: %s", response.Body.String())
		}
	}
	if inspector.calls != 2 || inspector.endpoint != "http://localhost:6800/jsonrpc" || inspector.gid != "gid123" {
		t.Fatalf("inspector calls=%d endpoint=%q gid=%q", inspector.calls, inspector.endpoint, inspector.gid)
	}
	runs, total, err := st.ListWorkflowRuns(workflow.ID, 10, 0)
	if err != nil || total != 1 || len(runs) != 1 || runs[0].Source != "aria2" {
		t.Fatalf("runs=%+v total=%d err=%v", runs, total, err)
	}
	events, err := st.ListAria2WorkflowEvents(runs[0].ID)
	if err != nil || len(events) != 1 || events[0].Path != "ABP-123.mkv" || events[0].ExpectedSize != 5 {
		t.Fatalf("events=%+v err=%v", events, err)
	}
}

func decodeSampleWorkflow() store.Workflow {
	var item store.Workflow
	_ = json.Unmarshal([]byte(workflowRequest), &item)
	return item
}

func workflowRequestCall(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	h.ServeHTTP(w, r)
	return w
}
