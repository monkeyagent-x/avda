package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"avda/internal/domain"
	"avda/internal/integrations/aria2"
	"avda/internal/store"
	"avda/internal/workflowscan"
)

const maxWorkflowRequestBytes = 1 << 20

// WorkflowScanTrigger is the seam for handing a persisted scan request to the
// scheduler/worker. The run is already durable when TriggerWorkflowScan is
// called. Returning an error marks that run failed and rejects the request.
type WorkflowScanTrigger interface {
	TriggerWorkflowScan(context.Context, store.Workflow, store.WorkflowRun) error
}

// WorkflowRunCanceller interrupts an active in-memory scheduler after the
// durable run and child records have been cancelled in the store.
type WorkflowRunCanceller interface {
	CancelWorkflowRun(string)
}

type WorkflowScanTriggerFunc func(context.Context, store.Workflow, store.WorkflowRun) error

func (fn WorkflowScanTriggerFunc) TriggerWorkflowScan(ctx context.Context, workflow store.Workflow, run store.WorkflowRun) error {
	return fn(ctx, workflow, run)
}

// WorkflowCandidateResumer starts processing again after the user confirms a
// candidate that was paused at a workflow step.
type WorkflowCandidateResumer interface {
	ResumeCandidate(context.Context, string, string) error
}

// Aria2CompletionInspector resolves one GID through a configured aria2 RPC
// endpoint. It is injectable so callback handling can be exercised without an
// external aria2 instance.
type Aria2CompletionInspector interface {
	InspectDownload(context.Context, string, string, string) (aria2.CompletedDownload, error)
}

type aria2CompletionInspector struct{}

func (aria2CompletionInspector) InspectDownload(ctx context.Context, endpoint, secret, gid string) (aria2.CompletedDownload, error) {
	adapter, err := aria2.New(endpoint, secret)
	if err != nil {
		return aria2.CompletedDownload{}, err
	}
	return adapter.InspectDownload(ctx, gid)
}

func (s *server) listWorkflows(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListWorkflows(r.URL.Query().Get("include_deleted") == "1")
	if err != nil {
		fail(w, http.StatusInternalServerError, "workflow_store_failed", "读取工作流失败")
		return
	}
	write(w, http.StatusOK, map[string]any{
		"items":       items,
		"total":       len(items),
		"import_root": s.currentFileConfig().ImportRoot,
	})
}

func (s *server) getWorkflow(w http.ResponseWriter, r *http.Request) {
	item, err := s.store.GetWorkflow(r.PathValue("id"))
	if err != nil {
		writeWorkflowError(w, err, "读取工作流失败")
		return
	}
	write(w, http.StatusOK, map[string]any{"workflow": item})
}

// saveWorkflow handles both collection POST (create) and item PUT (update).
func (s *server) saveWorkflow(w http.ResponseWriter, r *http.Request) {
	var item store.Workflow
	if !decodeWorkflowBody(w, r, &item) {
		return
	}
	if r.Method == http.MethodPost {
		created, err := s.store.CreateWorkflow(item)
		if err != nil {
			writeWorkflowError(w, err, "无法创建工作流")
			return
		}
		w.Header().Set("Location", "/api/v1/workflows/"+created.ID)
		write(w, http.StatusCreated, map[string]any{"workflow": created})
		return
	}
	pathID := r.PathValue("id")
	if item.ID != "" && item.ID != pathID {
		fail(w, http.StatusBadRequest, "invalid_workflow", "请求中的工作流编号必须与路径一致")
		return
	}
	item.ID = pathID
	updated, err := s.store.SaveWorkflow(item)
	if err != nil {
		writeWorkflowError(w, err, "无法更新工作流")
		return
	}
	write(w, http.StatusOK, map[string]any{"workflow": updated})
}

func (s *server) deleteWorkflow(w http.ResponseWriter, r *http.Request) {
	item, err := s.store.DeleteWorkflow(r.PathValue("id"))
	if err != nil {
		writeWorkflowError(w, err, "无法删除工作流")
		return
	}
	write(w, http.StatusOK, map[string]any{"workflow": item})
}

func (s *server) getWorkflowRun(w http.ResponseWriter, r *http.Request) {
	workflowID, runID := r.PathValue("id"), r.PathValue("runID")
	run, err := s.store.GetWorkflowRun(runID)
	if err != nil || run.WorkflowID != workflowID {
		fail(w, http.StatusNotFound, "not_found", "工作流运行记录不存在")
		return
	}
	write(w, http.StatusOK, map[string]any{"run": run})
}

func (s *server) listAllWorkflowRuns(w http.ResponseWriter, r *http.Request) {
	limit, offset := 50, 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 200 {
			fail(w, http.StatusBadRequest, "invalid_pagination", "limit 必须在 1 到 200 之间")
			return
		}
		limit = value
	}
	if raw := r.URL.Query().Get("offset"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 0 {
			fail(w, http.StatusBadRequest, "invalid_pagination", "offset 必须是非负整数")
			return
		}
		offset = value
	}
	items, total, err := s.store.ListAllWorkflowRuns(r.URL.Query().Get("workflow_id"), limit, offset)
	if err != nil {
		writeWorkflowError(w, err, "读取流程任务失败")
		return
	}
	for index := range items {
		if items[index].Source != store.ActorDirectoryAuditRunSource {
			continue
		}
		task, taskErr := s.store.ActorDirectoryAudit(items[index].ID)
		if taskErr != nil {
			continue
		}
		items[index].SpecialStatus = store.ActorDirectoryAuditDisplayStatus(task)
		items[index].RecordCount = len(task.Directories)
		items[index].PreviewCount = len(task.Groups)
	}
	write(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

func (s *server) listWorkflowRuns(w http.ResponseWriter, r *http.Request) {
	limit, offset := 50, 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 200 {
			fail(w, http.StatusBadRequest, "invalid_pagination", "limit 必须在 1 到 200 之间")
			return
		}
		limit = value
	}
	if raw := r.URL.Query().Get("offset"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 0 {
			fail(w, http.StatusBadRequest, "invalid_pagination", "offset 必须是非负整数")
			return
		}
		offset = value
	}
	items, total, err := s.store.ListWorkflowRuns(r.PathValue("id"), limit, offset)
	if err != nil {
		writeWorkflowError(w, err, "读取工作流运行记录失败")
		return
	}
	write(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

func (s *server) cancelWorkflowRun(w http.ResponseWriter, r *http.Request) {
	workflowID, runID := r.PathValue("id"), r.PathValue("runID")
	run, err := s.store.GetWorkflowRun(runID)
	if err != nil {
		writeWorkflowError(w, err, "读取工作流运行记录失败")
		return
	}
	if run.WorkflowID != workflowID {
		fail(w, http.StatusNotFound, "not_found", "工作流运行记录不存在")
		return
	}
	if run.Source == store.ActorDirectoryAuditRunSource {
		r.SetPathValue("id", runID)
		s.cancelActorDirectoryAudit(w, r)
		return
	}
	result, err := s.store.CancelWorkflowRun(runID)
	if errors.Is(err, store.ErrWorkflowConflict) {
		fail(w, http.StatusConflict, "workflow_run_not_cancellable", "这次流程运行已经结束，无法再次关闭")
		return
	}
	if errorsIsNotFound(err) {
		fail(w, http.StatusNotFound, "not_found", "工作流运行记录不存在")
		return
	}
	if err != nil {
		writeWorkflowError(w, err, "无法关闭整次流程任务")
		return
	}
	if canceller, ok := s.opts.WorkflowScanTrigger.(WorkflowRunCanceller); ok {
		canceller.CancelWorkflowRun(runID)
	}
	write(w, http.StatusOK, result)
}

// scanWorkflow records a durable pending manual run. The scheduler can consume
// it later; server setup may instead register workflowScanHandler with a
// trigger that immediately hands the run to a worker.
func (s *server) scanWorkflow(w http.ResponseWriter, r *http.Request) {
	s.workflowScanHandler(nil)(w, r)
}

func (s *server) workflowScanHandler(trigger WorkflowScanTrigger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		workflow, err := s.store.GetWorkflow(r.PathValue("id"))
		if err != nil {
			writeWorkflowError(w, err, "读取工作流失败")
			return
		}
		run, err := s.store.CreateWorkflowRun(workflow.ID, "manual")
		if err != nil {
			writeWorkflowError(w, err, "无法创建工作流运行记录")
			return
		}
		if trigger != nil {
			if err = trigger.TriggerWorkflowScan(r.Context(), workflow, run); err != nil {
				_ = s.store.FinishWorkflowRun(run.ID, "failed", 0, "工作流扫描未能加入执行队列")
				fail(w, http.StatusServiceUnavailable, "workflow_scan_unavailable", "工作流扫描暂时无法启动")
				return
			}
		}
		w.Header().Set("Location", "/api/v1/workflows/"+workflow.ID+"/runs")
		write(w, http.StatusAccepted, map[string]any{"run": run})
	}
}

func (s *server) aria2WorkflowCompleteHandler(trigger WorkflowScanTrigger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			InstanceID string `json:"instance_id"`
			GID        string `json:"gid"`
		}
		if !decodeWorkflowBody(w, r, &request) {
			return
		}
		if strings.TrimSpace(request.InstanceID) != request.InstanceID || strings.TrimSpace(request.GID) != request.GID {
			fail(w, http.StatusBadRequest, "invalid_aria2_event", "aria2 实例编号或 GID 无效")
			return
		}
		instances, err := s.store.ListAria2Instances()
		if err != nil {
			fail(w, http.StatusInternalServerError, "aria2_settings_failed", "无法读取 aria2 实例设置")
			return
		}
		var instance *store.Aria2Instance
		for index := range instances {
			if instances[index].ID == request.InstanceID && instances[index].Enabled {
				instance = &instances[index]
				break
			}
		}
		if instance == nil {
			fail(w, http.StatusNotFound, "aria2_instance_unavailable", "未找到已启用的 aria2 实例")
			return
		}
		secret := ""
		if len(instance.SecretCiphertext) > 0 {
			if len(s.opts.Aria2EncryptionKey) != 32 {
				fail(w, http.StatusServiceUnavailable, "aria2_credential_unavailable", "无法解密 aria2 RPC Token")
				return
			}
			secret, err = aria2.DecryptSecret(instance.ID, instance.SecretCiphertext, s.opts.Aria2EncryptionKey)
			if err != nil {
				fail(w, http.StatusServiceUnavailable, "aria2_credential_unavailable", "无法解密 aria2 RPC Token")
				return
			}
		}
		inspector := s.opts.WorkflowAria2CompletionInspector
		if inspector == nil {
			inspector = aria2CompletionInspector{}
		}
		inspectCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		completed, err := inspector.InspectDownload(inspectCtx, instance.RPCURL, secret, request.GID)
		cancel()
		if err != nil {
			fail(w, http.StatusBadGateway, "aria2_completion_check_failed", "无法从 aria2 核对该下载已完成状态")
			return
		}
		fileConfig := s.currentFileConfig()
		if len(fileConfig.ImportRoots) == 0 && strings.TrimSpace(fileConfig.ImportRoot) != "" {
			fileConfig.ImportRoots = []string{fileConfig.ImportRoot}
		}
		if len(fileConfig.ImportRoots) == 0 {
			fail(w, http.StatusServiceUnavailable, "workflow_import_root_unavailable", "工作流导入目录尚未配置")
			return
		}
		roots := make([]struct{ id, path string }, 0, len(fileConfig.ImportRoots))
		for _, configured := range fileConfig.ImportRoots {
			root, rootErr := filepath.Abs(filepath.Clean(configured))
			rootInfo, statErr := os.Lstat(root)
			if rootErr != nil || statErr != nil || !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
				fail(w, http.StatusServiceUnavailable, "workflow_import_root_unavailable", "工作流导入目录必须是已存在的普通目录")
				return
			}
			roots = append(roots, struct{ id, path string }{domain.ImportRootID(configured), root})
		}
		files := make([]store.Aria2WorkflowFile, 0, len(completed.Files))
		seen := map[string]bool{}
		for _, remoteFile := range completed.Files {
			if !workflowscan.IsVideoPath(remoteFile.Path) || !filepath.IsAbs(remoteFile.Path) || remoteFile.Size < 0 {
				continue
			}
			absolute := filepath.Clean(remoteFile.Path)
			var matchedRootID, relative string
			for _, root := range roots {
				candidateRelative, relErr := filepath.Rel(root.path, absolute)
				if relErr == nil && candidateRelative != "." && candidateRelative != ".." && !strings.HasPrefix(candidateRelative, ".."+string(filepath.Separator)) && !filepath.IsAbs(candidateRelative) {
					matchedRootID, relative = root.id, candidateRelative
					break
				}
			}
			if matchedRootID == "" {
				continue
			}
			relative = filepath.ToSlash(relative)
			cleaned, normalizeErr := store.NormalizeWorkflowScanPath(relative)
			key := matchedRootID + "\x00" + cleaned
			if normalizeErr != nil || seen[key] {
				continue
			}
			seen[key] = true
			files = append(files, store.Aria2WorkflowFile{RootID: matchedRootID, Path: cleaned, ExpectedSize: remoteFile.Size})
		}
		if len(files) == 0 {
			fail(w, http.StatusConflict, "aria2_video_files_missing", "此 aria2 下载没有位于 AVDA 配置导入目录中的已选视频文件")
			return
		}
		workflows, err := s.store.ListWorkflows()
		if err != nil {
			fail(w, http.StatusInternalServerError, "workflow_store_failed", "读取工作流失败")
			return
		}
		type queuedRun struct {
			WorkflowID string            `json:"workflow_id"`
			Run        store.WorkflowRun `json:"run"`
		}
		runs := make([]queuedRun, 0)
		duplicateEvent := false
		for _, workflow := range workflows {
			if !workflow.Enabled || !workflow.Scan.Aria2Completed {
				continue
			}
			run, _, createErr := s.store.CreateAria2WorkflowRun(workflow.ID, instance.ID, completed.GID, files)
			if errors.Is(createErr, store.ErrAria2WorkflowEventAlreadyProcessed) {
				duplicateEvent = true
				continue
			}
			if errors.Is(createErr, store.ErrWorkflowUnavailable) {
				continue
			}
			if createErr != nil {
				writeWorkflowError(w, createErr, "无法记录 aria2 完成事件")
				return
			}
			if trigger != nil {
				// The durable run is recovered on the next scheduler poll if the
				// bounded in-memory queue is temporarily full.
				_ = trigger.TriggerWorkflowScan(r.Context(), workflow, run)
			}
			runs = append(runs, queuedRun{WorkflowID: workflow.ID, Run: run})
		}
		if len(runs) == 0 && duplicateEvent {
			write(w, http.StatusAccepted, map[string]any{"accepted": true, "duplicate": true, "gid": completed.GID, "runs": runs})
			return
		}
		if len(runs) == 0 {
			fail(w, http.StatusConflict, "aria2_trigger_not_configured", "没有启用 aria2 完成触发的工作流")
			return
		}
		write(w, http.StatusAccepted, map[string]any{"accepted": true, "gid": completed.GID, "runs": runs})
	}
}

func decodeWorkflowBody(w http.ResponseWriter, r *http.Request, target any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxWorkflowRequestBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_request", "请求内容或大小不正确")
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(target); err != nil {
		fail(w, http.StatusBadRequest, "invalid_json", "请求内容不是有效 JSON 或含未知字段")
		return false
	}
	if err = decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		fail(w, http.StatusBadRequest, "invalid_json", "请求只允许一个 JSON 对象")
		return false
	}
	return true
}

func writeWorkflowError(w http.ResponseWriter, err error, internalMessage string) {
	switch {
	case errors.Is(err, store.ErrInvalidWorkflow):
		fail(w, http.StatusBadRequest, "invalid_workflow", err.Error())
	case errors.Is(err, store.ErrWorkflowExists):
		fail(w, http.StatusConflict, "workflow_exists", "此工作流编号已存在")
	case errors.Is(err, sql.ErrNoRows):
		fail(w, http.StatusNotFound, "not_found", "工作流或运行记录不存在")
	case errors.Is(err, store.ErrWorkflowConflict), errors.Is(err, store.ErrWorkflowUnavailable), errors.Is(err, store.ErrConflict):
		fail(w, http.StatusConflict, "workflow_conflict", "工作流状态已变化，请刷新后重试")
	default:
		fail(w, http.StatusInternalServerError, "workflow_store_failed", strings.TrimSpace(internalMessage))
	}
}
