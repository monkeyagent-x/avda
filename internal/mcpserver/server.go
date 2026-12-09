// Package mcpserver exposes a narrowly scoped MCP interface over AVDA's HTTP
// API. It deliberately contains no business logic and no direct integrations.
package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type SearchInput struct {
	Query   string   `json:"query" jsonschema:"The work number or title to search for (1 to 200 characters)."`
	Sources []string `json:"sources,omitempty" jsonschema:"Optional sources: javdb, metatube, r18dev, jellyfin, local, notion."`
}

type WorkflowRunsInput struct {
	WorkflowID string `json:"workflow_id,omitempty" jsonschema:"Optional workflow ID filter."`
	Limit      int    `json:"limit,omitempty" jsonschema:"Maximum number of runs to return (1 to 50; defaults to 20)."`
}

type WorkflowRunInput struct {
	WorkflowID string `json:"workflow_id" jsonschema:"Workflow ID that owns this run."`
	RunID      string `json:"run_id" jsonschema:"Run ID to inspect."`
}

type OperationInput struct {
	OperationID string `json:"operation_id" jsonschema:"AVDA operation ID to inspect."`
}

type WorkContextInput struct {
	WorkContextID string `json:"work_context_id" jsonschema:"AVDA work context ID to inspect."`
}

type Server struct {
	api *API
}

func New(api *API) (*Server, error) {
	if api == nil {
		return nil, fmt.Errorf("AVDA API client is required")
	}
	return &Server{api: api}, nil
}

func (s *Server) MCP() *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "avda", Title: "AVDA media library", Version: "0.1.4"}, &mcp.ServerOptions{
		Instructions: "AVDA tools in this release are read-only. Search results remain separated by source; never infer identity from title similarity. AVDA file organization and third-party writes require review in the AVDA application. Do not request credentials or expose private paths.",
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "avda_search",
		Description: "Search selected AVDA sources for a work. Results stay separated by source; similar titles do not establish identity.",
	}, s.search)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "avda_list_workflows",
		Description: "List user-configured AVDA workflows with a safe summary of their steps. Does not expose private workflow configuration or paths.",
	}, s.listWorkflows)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "avda_list_workflow_runs",
		Description: "List recent AVDA workflow runs, optionally filtered by workflow ID.",
	}, s.listWorkflowRuns)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "avda_get_workflow_run",
		Description: "Read one AVDA workflow run and its candidates, including pending confirmations and errors. Candidate paths are relative to the configured scan root.",
	}, s.getWorkflowRun)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "avda_get_operation",
		Description: "Read an AVDA operation's status, progress, and safe error details without exposing its full input or result snapshots.",
	}, s.getOperation)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "avda_get_work_context",
		Description: "Read an AVDA work context and its configured root-relative media reference.",
	}, s.getWorkContext)
	return server
}

func (s *Server) search(ctx context.Context, _ *mcp.CallToolRequest, input SearchInput) (result *mcp.CallToolResult, output map[string]any, err error) {
	query := strings.TrimSpace(input.Query)
	if query == "" || len([]rune(query)) > 200 {
		return nil, nil, fmt.Errorf("query must contain 1 to 200 characters")
	}
	allowed := map[string]bool{"javdb": true, "metatube": true, "r18dev": true, "jellyfin": true, "media_server": true, "local": true, "notion": true}
	sources := make([]string, 0, len(input.Sources))
	for _, requested := range input.Sources {
		source := strings.TrimSpace(requested)
		if !allowed[source] {
			return nil, nil, fmt.Errorf("unsupported source %q", requested)
		}
		sources = append(sources, source)
	}
	var response map[string]any
	if err := s.api.Post(ctx, "/api/v1/search", map[string]any{"query": query, "sources": sources}, &response); err != nil {
		return nil, nil, err
	}
	return nil, response, nil
}

func (s *Server) listWorkflows(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (result *mcp.CallToolResult, output map[string]any, err error) {
	var response struct {
		Items []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Trigger string `json:"trigger"`
			Enabled bool   `json:"enabled"`
			Version int    `json:"version"`
			Steps   []struct {
				Kind string `json:"kind"`
				Mode string `json:"mode"`
			} `json:"steps"`
			Scan struct {
				Enabled         bool `json:"enabled"`
				IntervalMinutes int  `json:"interval_minutes"`
				StableSeconds   int  `json:"stable_seconds"`
				Recursive       bool `json:"recursive"`
				Aria2Completed  bool `json:"aria2_completed_enabled"`
			} `json:"scan"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if err := s.api.Get(ctx, "/api/v1/workflows", &response); err != nil {
		return nil, nil, err
	}
	items := make([]map[string]any, 0, len(response.Items))
	for _, workflow := range response.Items {
		if workflow.ID == "" || workflow.Name == "" {
			continue
		}
		steps := make([]map[string]string, 0, len(workflow.Steps))
		for _, step := range workflow.Steps {
			steps = append(steps, map[string]string{"kind": step.Kind, "mode": step.Mode})
		}
		items = append(items, map[string]any{
			"id": workflow.ID, "name": workflow.Name, "trigger": workflow.Trigger,
			"enabled": workflow.Enabled, "version": workflow.Version, "steps": steps,
			"scan": map[string]any{
				"enabled": workflow.Scan.Enabled, "interval_minutes": workflow.Scan.IntervalMinutes,
				"stable_seconds": workflow.Scan.StableSeconds, "recursive": workflow.Scan.Recursive,
				"aria2_completed_enabled": workflow.Scan.Aria2Completed,
			},
		})
	}
	return nil, map[string]any{"items": items, "total": len(items)}, nil
}

func (s *Server) listWorkflowRuns(ctx context.Context, _ *mcp.CallToolRequest, input WorkflowRunsInput) (result *mcp.CallToolResult, output map[string]any, err error) {
	limit := input.Limit
	if limit == 0 {
		limit = 20
	}
	if limit < 1 || limit > 50 {
		return nil, nil, fmt.Errorf("limit must be between 1 and 50")
	}
	path := "/api/v1/workflow-runs?limit=" + strconv.Itoa(limit)
	if workflowID := strings.TrimSpace(input.WorkflowID); workflowID != "" {
		path += "&workflow_id=" + url.QueryEscape(workflowID)
	}
	var response struct {
		Items []struct {
			ID              string `json:"id"`
			WorkflowID      string `json:"workflow_id"`
			WorkflowVersion int    `json:"workflow_version"`
			Status          string `json:"status"`
			Trigger         string `json:"trigger"`
			Source          string `json:"source,omitempty"`
			CandidateCount  int    `json:"candidate_count"`
			CreatedAt       string `json:"created_at"`
			StartedAt       string `json:"started_at"`
			FinishedAt      string `json:"finished_at"`
			UpdatedAt       string `json:"updated_at"`
			SpecialStatus   string `json:"special_status,omitempty"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if err := s.api.Get(ctx, path, &response); err != nil {
		return nil, nil, err
	}
	items := make([]map[string]any, 0, len(response.Items))
	for _, item := range response.Items {
		items = append(items, map[string]any{
			"id": item.ID, "workflow_id": item.WorkflowID, "workflow_version": item.WorkflowVersion,
			"status": item.Status, "trigger": item.Trigger, "source": item.Source,
			"candidate_count": item.CandidateCount, "created_at": item.CreatedAt,
			"started_at": item.StartedAt, "finished_at": item.FinishedAt,
			"updated_at": item.UpdatedAt, "special_status": item.SpecialStatus,
		})
	}
	return nil, map[string]any{"items": items, "total": response.Total}, nil
}

func (s *Server) getWorkflowRun(ctx context.Context, _ *mcp.CallToolRequest, input WorkflowRunInput) (result *mcp.CallToolResult, output map[string]any, err error) {
	workflowID, runID := strings.TrimSpace(input.WorkflowID), strings.TrimSpace(input.RunID)
	if workflowID == "" || runID == "" || strings.ContainsAny(workflowID+runID, "/\\\x00") {
		return nil, nil, fmt.Errorf("workflow_id and run_id are required valid IDs")
	}
	var response struct {
		Run struct {
			ID              string `json:"id"`
			WorkflowID      string `json:"workflow_id"`
			WorkflowVersion int    `json:"workflow_version"`
			Status          string `json:"status"`
			Trigger         string `json:"trigger"`
			Source          string `json:"source,omitempty"`
			CandidateCount  int    `json:"candidate_count"`
			CreatedAt       string `json:"created_at"`
			StartedAt       string `json:"started_at"`
			FinishedAt      string `json:"finished_at"`
			UpdatedAt       string `json:"updated_at"`
			Error           string `json:"error"`
			ProgressMessage string `json:"progress_message,omitempty"`
			NextCheckAt     string `json:"next_check_at,omitempty"`
			SpecialStatus   string `json:"special_status,omitempty"`
		} `json:"run"`
	}
	route := "/api/v1/workflows/" + url.PathEscape(workflowID) + "/runs/" + url.PathEscape(runID)
	if err := s.api.Get(ctx, route, &response); err != nil {
		return nil, nil, err
	}
	var candidateResponse struct {
		Items []struct {
			ID        string `json:"id"`
			Identity  string `json:"identity"`
			Status    string `json:"status"`
			Step      string `json:"current_step"`
			Operation string `json:"operation_id"`
			Source    string `json:"source_path"`
			Error     string `json:"error"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if err := s.api.Get(ctx, route+"/candidates", &candidateResponse); err != nil {
		return nil, nil, err
	}
	candidates := make([]map[string]string, 0, len(candidateResponse.Items))
	for _, candidate := range candidateResponse.Items {
		candidates = append(candidates, map[string]string{
			"id": candidate.ID, "identity": candidate.Identity, "status": candidate.Status,
			"current_step": candidate.Step, "operation_id": candidate.Operation,
			"source_path": candidate.Source, "error": candidate.Error,
		})
	}
	return nil, map[string]any{"run": response.Run, "candidates": candidates, "candidate_count": candidateResponse.Total}, nil
}

func (s *Server) getOperation(ctx context.Context, _ *mcp.CallToolRequest, input OperationInput) (result *mcp.CallToolResult, output map[string]any, err error) {
	id := strings.TrimSpace(input.OperationID)
	if id == "" || strings.ContainsAny(id, "/\\\x00") {
		return nil, nil, fmt.Errorf("operation_id is required")
	}
	var response struct {
		Operation struct {
			ID          string          `json:"id"`
			Kind        string          `json:"kind"`
			Status      string          `json:"status"`
			MediaKey    string          `json:"media_key"`
			WorkflowID  string          `json:"workflow_id"`
			WorkflowRun string          `json:"workflow_run_id"`
			CandidateID string          `json:"workflow_candidate_id"`
			Progress    json.RawMessage `json:"progress"`
			ErrorCode   string          `json:"error_code"`
			Error       string          `json:"error_message"`
			Attempts    int             `json:"attempts"`
			CreatedAt   string          `json:"created_at"`
			UpdatedAt   string          `json:"updated_at"`
		} `json:"operation"`
	}
	if err := s.api.Get(ctx, "/api/v1/operations/"+url.PathEscape(id), &response); err != nil {
		return nil, nil, err
	}
	var progress any
	if len(response.Operation.Progress) > 0 {
		_ = json.Unmarshal(response.Operation.Progress, &progress)
	}
	return nil, map[string]any{"operation": map[string]any{
		"id": response.Operation.ID, "kind": response.Operation.Kind, "status": response.Operation.Status,
		"media_key": response.Operation.MediaKey, "workflow_id": response.Operation.WorkflowID,
		"workflow_run_id": response.Operation.WorkflowRun, "workflow_candidate_id": response.Operation.CandidateID,
		"progress": progress, "error_code": response.Operation.ErrorCode, "error_message": response.Operation.Error,
		"attempts": response.Operation.Attempts, "created_at": response.Operation.CreatedAt,
		"updated_at": response.Operation.UpdatedAt,
	}}, nil
}

func (s *Server) getWorkContext(ctx context.Context, _ *mcp.CallToolRequest, input WorkContextInput) (result *mcp.CallToolResult, output map[string]any, err error) {
	id := strings.TrimSpace(input.WorkContextID)
	if id == "" || strings.ContainsAny(id, "/\\\x00") {
		return nil, nil, fmt.Errorf("work_context_id is required")
	}
	var response struct {
		Work struct {
			ID             string `json:"work_id"`
			Identity       string `json:"identity,omitempty"`
			IdentityOrigin string `json:"identity_origin"`
			Title          string `json:"title,omitempty"`
			Source         string `json:"source,omitempty"`
			SourceID       string `json:"source_id,omitempty"`
			RootKey        string `json:"root,omitempty"`
			SourcePath     string `json:"path,omitempty"`
			PathKind       string `json:"path_kind,omitempty"`
			CreatedAt      string `json:"created_at"`
			UpdatedAt      string `json:"updated_at"`
		} `json:"work"`
	}
	if err := s.api.Get(ctx, "/api/v1/work-contexts/"+url.PathEscape(id), &response); err != nil {
		return nil, nil, err
	}
	return nil, map[string]any{"work": response.Work}, nil
}
