package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"avda/internal/domain"
	"avda/internal/files"
	"avda/internal/integrations/javdb"
	"avda/internal/metadata"
	"avda/internal/store"
)

type workflowCandidateView struct {
	store.WorkflowCandidate
	CanRepair                         bool                          `json:"can_repair"`
	CanRetry                          bool                          `json:"can_retry"`
	CanRecoverOperation               bool                          `json:"can_recover_operation"`
	RequiresNotionAbsenceConfirmation bool                          `json:"requires_notion_absence_confirmation"`
	CanRegeneratePreview              bool                          `json:"can_regenerate_preview"`
	CanReconcileJavDBRemoval          bool                          `json:"can_reconcile_javdb_removal"`
	SubtitleSearch                    *workflowSubtitleSearchResult `json:"subtitle_search,omitempty"`
	OperationKind                     string                        `json:"operation_kind,omitempty"`
	OperationStatus                   string                        `json:"operation_status,omitempty"`
	OperationErrorCode                string                        `json:"operation_error_code,omitempty"`
	SuggestedTitle                    string                        `json:"suggested_title,omitempty"`
	SuggestedActors                   []string                      `json:"suggested_actors,omitempty"`
	CoverURL                          string                        `json:"cover_url,omitempty"`
	Suggestions                       []workflowMetadataSuggestion  `json:"suggestions,omitempty"`
	FilePlan                          *files.Plan                   `json:"file_plan,omitempty"`
}

type workflowMetadataSuggestion struct {
	Number   string   `json:"number"`
	Title    string   `json:"title"`
	Actors   []string `json:"actors,omitempty"`
	Adapter  string   `json:"adapter,omitempty"`
	Upstream string   `json:"upstream,omitempty"`
}

type workflowFileApplyRecoveryInput struct {
	Request  files.Request     `json:"request"`
	Metadata metadata.Metadata `json:"metadata"`
	Plan     files.Plan        `json:"plan"`
}

func canResumePublishedFileApply(ctx context.Context, cfg files.Config, operation domain.Operation) bool {
	var input workflowFileApplyRecoveryInput
	if json.Unmarshal(operation.Input, &input) != nil {
		return false
	}
	return files.HasRecoverablePublishedCommit(ctx, cfg, input.Request, input.Plan, operation.ID, input.Metadata)
}

func (s *server) listWorkflowCandidates(w http.ResponseWriter, r *http.Request) {
	run, err := s.store.GetWorkflowRun(r.PathValue("runID"))
	if err != nil {
		writeWorkflowError(w, err, "读取工作流运行记录失败")
		return
	}
	if run.WorkflowID != r.PathValue("id") {
		fail(w, http.StatusNotFound, "not_found", "工作流运行记录不存在")
		return
	}
	items, err := s.store.ListWorkflowCandidates(run.ID)
	if err != nil {
		writeWorkflowError(w, err, "读取工作流候选记录失败")
		return
	}
	workflow, err := s.store.GetWorkflowVersion(run.WorkflowID, run.WorkflowVersion)
	if err != nil {
		writeWorkflowError(w, err, "读取运行所用工作流版本失败")
		return
	}
	views := make([]workflowCandidateView, 0, len(items))
	for _, candidate := range items {
		kind := workflowStepKind(workflow, candidate.CurrentStep)
		view := workflowCandidateView{WorkflowCandidate: candidate}
		if candidate.ReleaseItemID != "" {
			if releaseItem, releaseErr := s.store.GetReleaseItem(candidate.ReleaseItemID); releaseErr == nil {
				view.CoverURL = releaseItem.CoverURL
			}
		}
		if workflowHasStep(workflow, "subtitles.search") {
			searchOperation, found, operationErr := s.store.LatestWorkflowOperationForCandidate(candidate.ID, "subtitles.search")
			if operationErr != nil {
				writeWorkflowError(w, operationErr, "读取字幕搜索结果失败")
				return
			}
			if found && searchOperation.Status == "succeeded" {
				var result workflowSubtitleSearchResult
				if json.Unmarshal(searchOperation.Result, &result) == nil && metadata.NormalizeNumber(result.Number) == metadata.NormalizeNumber(candidate.Identity) {
					view.SubtitleSearch = &result
				}
			}
		}
		view.CanRepair = candidate.Status == "needs_review" && (kind == "metadata.lookup" || run.Source == "release_watch" && candidate.Identity == "")
		view.CanRetry = candidate.Status == "failed" && (kind == "metadata.lookup" || kind == "files.preview" || kind == "subtitles.search") ||
			candidate.Status == "needs_review" && kind == "files.preview"
		var operation storeOperationView
		if candidate.OperationID != "" {
			storedOperation, operationErr := s.store.GetOperation(candidate.OperationID)
			if operationErr == nil {
				view.OperationKind = storedOperation.Kind
				view.OperationStatus = storedOperation.Status
				view.OperationErrorCode = storedOperation.ErrorCode
				operation = storeOperationView{Kind: storedOperation.Kind, Status: storedOperation.Status, ErrorCode: storedOperation.ErrorCode, Result: storedOperation.Result}
				if kind == "files.apply" && candidate.Status == "needs_review" && storedOperation.Kind == kind &&
					storedOperation.Status == "needs_review" && storedOperation.ErrorCode == "plan_reconfirmation_required" {
					view.CanRecoverOperation = canResumePublishedFileApply(r.Context(), s.currentFileConfig(), storedOperation)
				}
				if kind == "media_server.refresh" && storedOperation.Kind == kind && candidate.Status == "failed" && storedOperation.Status == "failed" {
					view.CanRetry = true
				}
				if candidate.Status == "needs_review" && storedOperation.Kind == kind {
					view.CanRetry = view.CanRetry || kind == "media_server.refresh" && storedOperation.Status == "needs_review" && storedOperation.ErrorCode == "media_server_confirmation_required" ||
						kind == "javdb.remove_from_list" && storedOperation.Status == "needs_review" && (storedOperation.ErrorCode == "javdb_search_unavailable" || storedOperation.ErrorCode == "javdb_remove_not_attempted") ||
						kind == "javdb.add_to_list" && storedOperation.Status == "needs_review" && (storedOperation.ErrorCode == "javdb_search_unavailable" || storedOperation.ErrorCode == "javdb_add_not_attempted") ||
						kind == "subtitles.search" && storedOperation.Status == "needs_review" && storedOperation.ErrorCode == "subtitle_provider_unavailable"
				}
				if storedOperation.Kind == "files.preview" {
					var plan files.Plan
					if json.Unmarshal(storedOperation.Result, &plan) == nil && plan.Version != "" {
						view.FilePlan = &plan
					}
				} else if storedOperation.Kind == "files.apply" {
					var input struct {
						Plan files.Plan `json:"plan"`
					}
					if json.Unmarshal(storedOperation.Input, &input) == nil && input.Plan.Version != "" {
						view.FilePlan = &input.Plan
					}
				}
			}
		}
		metadataOperation, foundMetadata, metadataErr := s.store.LatestWorkflowOperationForCandidate(candidate.ID, "metadata.lookup")
		if metadataErr != nil {
			writeWorkflowError(w, metadataErr, "读取候选作品元数据失败")
			return
		}
		if foundMetadata {
			var result metadata.Result
			if json.Unmarshal(metadataOperation.Result, &result) == nil {
				view.SuggestedTitle = result.Metadata.Title
				view.SuggestedActors = result.Metadata.Actors
				if view.CoverURL == "" {
					view.CoverURL = result.Metadata.CoverURL
					if view.CoverURL == "" {
						view.CoverURL = result.Metadata.PosterURL
					}
				}
				if view.CanRepair {
					for _, outcome := range result.Outcomes {
						for _, item := range outcome.Candidates {
							if len(view.Suggestions) >= 12 {
								break
							}
							if strings.TrimSpace(item.Metadata.Title) == "" {
								continue
							}
							view.Suggestions = append(view.Suggestions, workflowMetadataSuggestion{
								Number: item.Metadata.Number, Title: item.Metadata.Title, Actors: item.Metadata.Actors,
								Adapter: item.Source.Adapter, Upstream: item.Source.Upstream,
							})
						}
					}
					if view.SuggestedTitle == "" && len(view.Suggestions) == 1 {
						view.SuggestedTitle = view.Suggestions[0].Title
						view.SuggestedActors = view.Suggestions[0].Actors
					}
				}
			}
		}
		if kind == "files.apply" && candidate.Status == "failed" && operation.Kind == "files.apply" && operation.Status == "failed" &&
			operation.ErrorCode != "stale_plan" && operation.ErrorCode != "blocked_plan" && operation.ErrorCode != "target_exists" &&
			operation.ErrorCode != "metadata_invalid" && operation.ErrorCode != "plan_reconfirmation_required" {
			view.CanRecoverOperation = true
		}
		if kind == "notion.upsert" && operation.Kind == "notion.upsert" {
			if candidate.Status == "failed" && operation.Status == "failed" {
				view.CanRecoverOperation = true
				view.RequiresNotionAbsenceConfirmation = true
			} else if candidate.Status == "needs_review" && operation.Status == "needs_review" && operation.ErrorCode == "notion_reconciliation_required" {
				view.CanRecoverOperation = true
				view.RequiresNotionAbsenceConfirmation = true
			}
		}
		if kind == "javdb.remove_from_list" && candidate.Status == "needs_review" && operation.Kind == kind && operation.Status == "needs_review" && (operation.ErrorCode == "javdb_search_unavailable" || operation.ErrorCode == "javdb_remove_not_attempted") {
			view.CanRetry = true
		}
		if kind == "javdb.add_to_list" && candidate.Status == "needs_review" && operation.Kind == kind && operation.Status == "needs_review" && (operation.ErrorCode == "javdb_search_unavailable" || operation.ErrorCode == "javdb_add_not_attempted") {
			view.CanRetry = true
		}
		if kind == "media_server.refresh" && (candidate.Status == "failed" || candidate.Status == "needs_review" && operation.Kind == kind && operation.ErrorCode == "media_server_confirmation_required") {
			view.CanRetry = true
		}
		if kind == "javdb.remove_from_list" && operation.Kind == "javdb.remove_from_list" && candidate.Status == "needs_review" && operation.Status == "needs_review" && operation.ErrorCode == "javdb_removal_uncertain" {
			view.CanReconcileJavDBRemoval = true
		}
		if kind == "files.apply" && candidate.Status == "needs_review" && operation.Kind == "files.apply" && operation.Status == "needs_review" &&
			operation.ErrorCode == "plan_reconfirmation_required" && priorWorkflowStep(workflow, candidate.CurrentStep, "files.preview") != "" {
			view.CanRegeneratePreview = true
		}
		views = append(views, view)
	}
	write(w, http.StatusOK, map[string]any{"items": views, "total": len(views)})
}

func (s *server) closeWorkflowCandidateInbox(w http.ResponseWriter, r *http.Request) {
	workflowID, runID, candidateID := r.PathValue("id"), r.PathValue("runID"), r.PathValue("candidateID")
	run, err := s.store.GetWorkflowRun(runID)
	if err != nil {
		writeWorkflowError(w, err, "读取工作流运行记录失败")
		return
	}
	if run.WorkflowID != workflowID {
		fail(w, http.StatusNotFound, "not_found", "工作流运行记录不存在")
		return
	}
	candidate, err := s.store.GetWorkflowCandidate(candidateID)
	if err != nil {
		writeWorkflowError(w, err, "读取工作流候选记录失败")
		return
	}
	if candidate.RunID != run.ID || candidate.WorkflowID != workflowID {
		fail(w, http.StatusNotFound, "not_found", "工作流候选记录不存在")
		return
	}
	if err = s.store.SkipWorkflowCandidate(candidate.ID); errors.Is(err, store.ErrWorkflowCandidateConflict) {
		fail(w, http.StatusConflict, "candidate_not_dismissible", "候选正在处理或已结束；请等待当前步骤完成后再关闭待办")
		return
	} else if err != nil {
		writeWorkflowError(w, err, "无法关闭工作流候选待办")
		return
	}
	updated, err := s.store.GetWorkflowCandidate(candidate.ID)
	if err != nil {
		writeWorkflowError(w, err, "候选已关闭，但无法读取最新状态")
		return
	}
	write(w, http.StatusOK, map[string]any{"candidate": updated})
}

func workflowHasStep(workflow store.Workflow, kind string) bool {
	for _, step := range workflow.Steps {
		if step.Kind == kind {
			return true
		}
	}
	return false
}

// storeOperationView keeps list candidates' derived action flags limited to
// the operation state relevant to the pinned workflow step.
type storeOperationView struct {
	Kind      string
	Status    string
	ErrorCode string
	Result    json.RawMessage
}

func workflowStepKind(workflow store.Workflow, stepID string) string {
	for _, step := range workflow.Steps {
		if step.ID == stepID {
			return step.Kind
		}
	}
	return ""
}

func priorWorkflowStep(workflow store.Workflow, currentStepID, kind string) string {
	currentIndex := -1
	for index, step := range workflow.Steps {
		if step.ID == currentStepID {
			currentIndex = index
			break
		}
	}
	if currentIndex < 0 {
		return ""
	}
	for index := currentIndex - 1; index >= 0; index-- {
		if workflow.Steps[index].Kind == kind {
			return workflow.Steps[index].ID
		}
	}
	return ""
}

func (s *server) repairWorkflowCandidate(resumer WorkflowCandidateResumer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Identity             string   `json:"identity"`
			Title                string   `json:"title"`
			Actors               []string `json:"actors"`
			AcceptManualMetadata bool     `json:"accept_manual_metadata"`
		}
		if !decodeWorkflowBody(w, r, &request) {
			return
		}
		if resumer == nil {
			fail(w, http.StatusServiceUnavailable, "workflow_resume_unavailable", "工作流执行器暂时不可用")
			return
		}
		workflowID, runID, candidateID := r.PathValue("id"), r.PathValue("runID"), r.PathValue("candidateID")
		run, candidate, stepKind, ok := s.loadCandidateForAction(w, workflowID, runID, candidateID)
		if !ok {
			return
		}
		if candidate.Status != "needs_review" || stepKind != "metadata.lookup" && !(run.Source == "release_watch" && candidate.Identity == "") {
			fail(w, http.StatusConflict, "candidate_not_repairable", "此候选当前不在等待元数据修订")
			return
		}
		if len(request.Title) > 1000 || len(request.Actors) > 100 {
			fail(w, http.StatusBadRequest, "invalid_candidate_metadata", "标题或演员数量超出限制")
			return
		}
		title := strings.TrimSpace(request.Title)
		if request.AcceptManualMetadata && title == "" {
			fail(w, http.StatusBadRequest, "manual_title_required", "接受人工元数据时必须填写标题")
			return
		}
		overrides := make(map[string]metadata.Override, 2)
		if title != "" {
			overrides["title"] = metadata.Override{Value: title, Locked: true}
		}
		actors := make([]string, 0, len(request.Actors))
		for _, actor := range request.Actors {
			actor = strings.TrimSpace(actor)
			if actor == "" {
				continue
			}
			if len(actor) > 256 {
				fail(w, http.StatusBadRequest, "invalid_candidate_metadata", "演员名称过长")
				return
			}
			actors = append(actors, actor)
		}
		if len(actors) > 0 {
			overrides["actors"] = metadata.Override{Value: actors, Locked: true}
		}
		if err := s.store.RepairWorkflowCandidate(candidate.ID, candidate.CurrentStep, request.Identity, overrides, request.AcceptManualMetadata); err != nil {
			writeWorkflowError(w, err, "无法保存候选元数据修订")
			return
		}
		respondCandidateResumed(w, r, s, resumer, run, candidate.ID)
	}
}

func (s *server) retryWorkflowCandidate(resumer WorkflowCandidateResumer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var request struct{}
		if !decodeWorkflowBody(w, r, &request) {
			return
		}
		if resumer == nil {
			fail(w, http.StatusServiceUnavailable, "workflow_resume_unavailable", "工作流执行器暂时不可用")
			return
		}
		workflowID, runID, candidateID := r.PathValue("id"), r.PathValue("runID"), r.PathValue("candidateID")
		run, candidate, stepKind, ok := s.loadCandidateForAction(w, workflowID, runID, candidateID)
		if !ok {
			return
		}
		safeStep := stepKind == "metadata.lookup" || stepKind == "files.preview" || stepKind == "subtitles.search"
		safeStatus := candidate.Status == "failed" || candidate.Status == "needs_review" && stepKind == "files.preview"
		if stepKind == "subtitles.search" && candidate.Status == "needs_review" && candidate.OperationID != "" {
			operation, operationErr := s.store.GetOperation(candidate.OperationID)
			safeStep = operationErr == nil && operation.Kind == stepKind && operation.Status == "needs_review" && operation.ErrorCode == "subtitle_provider_unavailable"
			safeStatus = safeStep
		}
		if stepKind == "javdb.remove_from_list" && candidate.Status == "needs_review" && candidate.OperationID != "" {
			operation, operationErr := s.store.GetOperation(candidate.OperationID)
			safeStep = operationErr == nil && operation.Kind == stepKind && operation.Status == "needs_review" && (operation.ErrorCode == "javdb_search_unavailable" || operation.ErrorCode == "javdb_remove_not_attempted")
			safeStatus = safeStep
		}
		if stepKind == "javdb.add_to_list" && candidate.Status == "needs_review" && candidate.OperationID != "" {
			operation, operationErr := s.store.GetOperation(candidate.OperationID)
			safeStep = operationErr == nil && operation.Kind == stepKind && operation.Status == "needs_review" && (operation.ErrorCode == "javdb_search_unavailable" || operation.ErrorCode == "javdb_add_not_attempted")
			safeStatus = safeStep
		}
		if stepKind == "media_server.refresh" && candidate.Status == "needs_review" && candidate.OperationID != "" {
			operation, operationErr := s.store.GetOperation(candidate.OperationID)
			safeStep = operationErr == nil && operation.Kind == stepKind && operation.Status == "needs_review" && operation.ErrorCode == "media_server_confirmation_required"
			safeStatus = safeStep
		} else if stepKind == "media_server.refresh" && candidate.Status == "failed" {
			safeStep, safeStatus = true, true
		}
		if !safeStep || !safeStatus {
			fail(w, http.StatusConflict, "candidate_not_retryable", "此步骤不能通过通用重试安全恢复")
			return
		}
		if err := s.store.RetryWorkflowCandidate(candidate.ID, candidate.CurrentStep, candidate.Status); err != nil {
			writeWorkflowError(w, err, "无法重新排入候选")
			return
		}
		respondCandidateResumed(w, r, s, resumer, run, candidate.ID)
	}
}

func (s *server) reconcileWorkflowJavDBRemoval(resumer WorkflowCandidateResumer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ConfirmRetry bool `json:"confirm_retry"`
		}
		if !decodeWorkflowBody(w, r, &request) {
			return
		}
		if resumer == nil {
			fail(w, http.StatusServiceUnavailable, "workflow_resume_unavailable", "工作流执行器暂时不可用")
			return
		}
		run, candidate, stepKind, ok := s.loadCandidateForAction(w, r.PathValue("id"), r.PathValue("runID"), r.PathValue("candidateID"))
		if !ok {
			return
		}
		if candidate.Status != "needs_review" || stepKind != "javdb.remove_from_list" || candidate.OperationID == "" {
			fail(w, http.StatusConflict, "javdb_reconciliation_not_available", "当前候选没有等待核对的 JavDB 移除结果")
			return
		}
		operation, err := s.store.GetOperation(candidate.OperationID)
		if err != nil {
			writeWorkflowError(w, err, "读取 JavDB 移除操作失败")
			return
		}
		if operation.Kind != stepKind || operation.Status != "needs_review" || operation.ErrorCode != "javdb_removal_uncertain" {
			fail(w, http.StatusConflict, "javdb_reconciliation_not_available", "当前 JavDB 操作状态不能通过重核对恢复")
			return
		}
		var result struct {
			Number    string `json:"number"`
			VideoID   string `json:"video_id"`
			ListID    string `json:"list_id"`
			Outcome   string `json:"outcome"`
			Attempted bool   `json:"attempted"`
		}
		if json.Unmarshal(operation.Result, &result) != nil || metadata.NormalizeNumber(result.Number) != metadata.NormalizeNumber(candidate.Identity) || result.VideoID == "" || result.ListID == "" || result.Outcome != string(javdb.RemoveUncertain) || !result.Attempted {
			fail(w, http.StatusConflict, "javdb_reconciliation_reference_invalid", "原操作没有可核对的精确 JavDB 作品和清单引用")
			return
		}
		videoID, parseErr := javdb.ParseVideoID(result.VideoID)
		if parseErr != nil || len(result.ListID) > 128 || strings.ContainsAny(result.ListID, "/\\\x00\r\n") {
			fail(w, http.StatusConflict, "javdb_reconciliation_reference_invalid", "原操作的 JavDB 作品或清单引用无效")
			return
		}
		if s.opts.JavDB == nil {
			fail(w, http.StatusServiceUnavailable, "javdb_not_configured", "JavDB 会话管理器不可用，无法核对清单状态")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		readback := s.opts.JavDB.SimpleLists(ctx, videoID)
		cancel()
		if readback.Status != javdb.StatusAuthenticated {
			fail(w, http.StatusBadGateway, "javdb_reconciliation_unavailable", "JavDB 未能提供已认证、完整的清单状态；没有重放移除请求")
			return
		}
		absent := true
		for _, list := range readback.Lists {
			if list.ID == result.ListID {
				absent = !list.Checked
				break
			}
		}
		if !absent && !request.ConfirmRetry {
			fail(w, http.StatusConflict, "javdb_retry_confirmation_required", "JavDB 仍显示此作品在指定清单中；明确确认后才会重试移除")
			return
		}
		if err = s.store.ReconcileWorkflowJavDBRemoval(candidate.ID, candidate.CurrentStep, operation.ID, result.Number, result.VideoID, result.ListID, absent, request.ConfirmRetry); err != nil {
			writeWorkflowError(w, err, "无法保存 JavDB 移除结果核对")
			return
		}
		respondCandidateResumed(w, r, s, resumer, run, candidate.ID)
	}
}

func (s *server) recoverWorkflowCandidateOperation(resumer WorkflowCandidateResumer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ConfirmNotionCreateAbsent bool `json:"confirm_notion_create_absent"`
		}
		if !decodeWorkflowBody(w, r, &request) {
			return
		}
		if resumer == nil {
			fail(w, http.StatusServiceUnavailable, "workflow_resume_unavailable", "工作流执行器暂时不可用")
			return
		}
		run, candidate, stepKind, ok := s.loadCandidateForAction(w, r.PathValue("id"), r.PathValue("runID"), r.PathValue("candidateID"))
		if !ok {
			return
		}
		if candidate.OperationID == "" || (stepKind != "files.apply" && stepKind != "notion.upsert") {
			fail(w, http.StatusConflict, "candidate_operation_not_recoverable", "当前候选没有可恢复的文件提交或 Notion 操作")
			return
		}
		operation, err := s.store.GetOperation(candidate.OperationID)
		if err != nil {
			writeWorkflowError(w, err, "读取候选操作失败")
			return
		}
		if operation.Kind != stepKind {
			fail(w, http.StatusConflict, "candidate_operation_mismatch", "候选步骤与操作类型不匹配，请刷新后重试")
			return
		}
		if stepKind == "files.apply" && candidate.Status == "needs_review" &&
			(operation.Status != "needs_review" || operation.ErrorCode != "plan_reconfirmation_required" ||
				!canResumePublishedFileApply(r.Context(), s.currentFileConfig(), operation)) {
			fail(w, http.StatusConflict, "candidate_operation_not_recoverable", "归档回执未完整通过校验，不能安全续做源文件清理")
			return
		}
		requiresNotionCheck := stepKind == "notion.upsert" &&
			((candidate.Status == "failed" && operation.Status == "failed") ||
				(candidate.Status == "needs_review" && operation.Status == "needs_review" && operation.ErrorCode == "notion_reconciliation_required"))
		if stepKind == "notion.upsert" && !requiresNotionCheck {
			fail(w, http.StatusConflict, "candidate_operation_not_recoverable", "此 Notion 操作状态不能恢复，请刷新后检查")
			return
		}
		if requiresNotionCheck {
			if !request.ConfirmNotionCreateAbsent {
				fail(w, http.StatusBadRequest, "notion_reconciliation_required", "需要明确确认：服务端按作品编号核对后，只有未找到记录才会恢复写入")
				return
			}
			if s.opts.Notion == nil || !s.opts.Notion.Configured() {
				fail(w, http.StatusServiceUnavailable, "notion_not_configured", "Notion 尚未配置 data source，无法核对写入结果")
				return
			}
			var input struct {
				Number string `json:"number"`
			}
			if json.Unmarshal(operation.Input, &input) != nil || strings.TrimSpace(input.Number) == "" ||
				metadata.NormalizeNumber(input.Number) != metadata.NormalizeNumber(candidate.Identity) {
				fail(w, http.StatusConflict, "notion_reconciliation_required", "无法确认原操作的作品编号，请不要重放此次写入")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
			_, found, queryErr := s.opts.Notion.FindByNumber(ctx, input.Number)
			cancel()
			if queryErr != nil {
				fail(w, http.StatusBadGateway, "notion_reconciliation_failed", safeIntegrationError(queryErr))
				return
			}
			if found {
				fail(w, http.StatusConflict, "notion_record_found", "Notion 已有此编号的记录，未恢复写入；请检查该记录")
				return
			}
			if err = s.opts.Notion.ConfirmCreateOutcomeAbsent(input.Number, true); err != nil {
				fail(w, http.StatusConflict, "notion_reconciliation_failed", "无法接受 Notion 结果核对确认")
				return
			}
		}
		if err = s.store.RecoverWorkflowCandidateOperation(candidate.ID, candidate.CurrentStep, candidate.Status,
			operation.ID, stepKind, operation.Status, operation.ErrorCode); err != nil {
			writeWorkflowError(w, err, "无法恢复工作流候选操作")
			return
		}
		respondCandidateResumed(w, r, s, resumer, run, candidate.ID)
	}
}

func (s *server) regenerateWorkflowCandidatePreview(resumer WorkflowCandidateResumer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var request struct{}
		if !decodeWorkflowBody(w, r, &request) {
			return
		}
		if resumer == nil {
			fail(w, http.StatusServiceUnavailable, "workflow_resume_unavailable", "工作流执行器暂时不可用")
			return
		}
		run, candidate, stepKind, ok := s.loadCandidateForAction(w, r.PathValue("id"), r.PathValue("runID"), r.PathValue("candidateID"))
		if !ok {
			return
		}
		if stepKind != "files.apply" || candidate.Status != "needs_review" || candidate.OperationID == "" {
			fail(w, http.StatusConflict, "candidate_preview_not_stale", "当前候选不在等待重新预览")
			return
		}
		operation, err := s.store.GetOperation(candidate.OperationID)
		if err != nil {
			writeWorkflowError(w, err, "读取候选操作失败")
			return
		}
		if operation.Kind != "files.apply" || operation.Status != "needs_review" || operation.ErrorCode != "plan_reconfirmation_required" {
			fail(w, http.StatusConflict, "candidate_preview_not_stale", "当前文件提交没有等待重新预览，请刷新后重试")
			return
		}
		workflow, err := s.store.GetWorkflowVersion(run.WorkflowID, run.WorkflowVersion)
		if err != nil {
			writeWorkflowError(w, err, "读取运行所用工作流版本失败")
			return
		}
		previewStepID := priorWorkflowStep(workflow, candidate.CurrentStep, "files.preview")
		if previewStepID == "" {
			fail(w, http.StatusConflict, "workflow_preview_missing", "此工作流版本没有可重新生成的前置预览步骤")
			return
		}
		if err = s.store.RestartWorkflowCandidateAtStep(candidate.ID, candidate.CurrentStep, candidate.OperationID, previewStepID); err != nil {
			writeWorkflowError(w, err, "无法重新生成文件预览")
			return
		}
		respondCandidateResumed(w, r, s, resumer, run, candidate.ID)
	}
}

func (s *server) loadCandidateForAction(w http.ResponseWriter, workflowID, runID, candidateID string) (store.WorkflowRun, store.WorkflowCandidate, string, bool) {
	run, err := s.store.GetWorkflowRun(runID)
	if err != nil {
		writeWorkflowError(w, err, "读取工作流运行记录失败")
		return store.WorkflowRun{}, store.WorkflowCandidate{}, "", false
	}
	if run.WorkflowID != workflowID {
		fail(w, http.StatusNotFound, "not_found", "工作流运行记录不存在")
		return store.WorkflowRun{}, store.WorkflowCandidate{}, "", false
	}
	if run.Status != "pending" && run.Status != "running" && run.Status != "succeeded" && run.Status != "failed" {
		fail(w, http.StatusConflict, "workflow_not_resumable", "此工作流运行状态不能恢复候选")
		return store.WorkflowRun{}, store.WorkflowCandidate{}, "", false
	}
	candidate, err := s.store.GetWorkflowCandidate(candidateID)
	if err != nil {
		writeWorkflowError(w, err, "读取工作流候选记录失败")
		return store.WorkflowRun{}, store.WorkflowCandidate{}, "", false
	}
	if candidate.RunID != run.ID || candidate.WorkflowID != workflowID {
		fail(w, http.StatusNotFound, "not_found", "工作流候选记录不存在")
		return store.WorkflowRun{}, store.WorkflowCandidate{}, "", false
	}
	workflow, err := s.store.GetWorkflowVersion(run.WorkflowID, run.WorkflowVersion)
	if err != nil {
		writeWorkflowError(w, err, "读取运行所用工作流版本失败")
		return store.WorkflowRun{}, store.WorkflowCandidate{}, "", false
	}
	for _, step := range workflow.Steps {
		if step.ID == candidate.CurrentStep {
			return run, candidate, step.Kind, true
		}
	}
	return run, candidate, "", true
}

func respondCandidateResumed(w http.ResponseWriter, r *http.Request, s *server, resumer WorkflowCandidateResumer, run store.WorkflowRun, candidateID string) {
	if err := resumer.ResumeCandidate(r.Context(), run.ID, candidateID); err != nil {
		updated, getErr := s.store.GetWorkflowCandidate(candidateID)
		if getErr == nil && updated.Status != "pending" {
			write(w, http.StatusAccepted, map[string]any{"candidate": updated})
			return
		}
		fail(w, http.StatusServiceUnavailable, "workflow_resume_failed", "修订已保存，但工作流暂时无法排入执行队列")
		return
	}
	updated, err := s.store.GetWorkflowCandidate(candidateID)
	if err != nil {
		fail(w, http.StatusInternalServerError, "workflow_store_failed", "工作流已继续，但无法读取最新候选状态")
		return
	}
	write(w, http.StatusAccepted, map[string]any{"candidate": updated})
}

func (s *server) confirmWorkflowCandidate(resumer WorkflowCandidateResumer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Confirmed bool `json:"confirmed"`
		}
		if !decodeWorkflowBody(w, r, &request) {
			return
		}
		if !request.Confirmed {
			fail(w, http.StatusBadRequest, "confirmation_required", "请明确确认继续此工作流步骤")
			return
		}
		if resumer == nil {
			fail(w, http.StatusServiceUnavailable, "workflow_resume_unavailable", "工作流执行器暂时不可用")
			return
		}
		workflowID := r.PathValue("id")
		run, err := s.store.GetWorkflowRun(r.PathValue("runID"))
		if err != nil {
			writeWorkflowError(w, err, "读取工作流运行记录失败")
			return
		}
		if run.WorkflowID != workflowID {
			fail(w, http.StatusNotFound, "not_found", "工作流运行记录不存在")
			return
		}
		candidate, err := s.store.GetWorkflowCandidate(r.PathValue("candidateID"))
		if err != nil {
			writeWorkflowError(w, err, "读取工作流候选记录失败")
			return
		}
		if candidate.RunID != run.ID || candidate.WorkflowID != workflowID {
			fail(w, http.StatusNotFound, "not_found", "工作流候选记录不存在")
			return
		}
		if candidate.Status != "needs_confirmation" {
			fail(w, http.StatusConflict, "candidate_not_waiting_confirmation", "此候选当前不在等待确认状态")
			return
		}
		if err = s.store.ConfirmWorkflowCandidate(candidate.ID); err != nil {
			writeWorkflowError(w, err, "无法保存工作流确认状态")
			return
		}
		if err = resumer.ResumeCandidate(r.Context(), run.ID, candidate.ID); err != nil {
			updated, getErr := s.store.GetWorkflowCandidate(candidate.ID)
			if getErr == nil && updated.Status != "pending" {
				// The executor started and persisted a review/failure outcome. Return
				// the durable candidate state instead of masking its useful error.
				write(w, http.StatusAccepted, map[string]any{"candidate": updated})
				return
			}
			_ = s.store.UpdateWorkflowCandidate(candidate.ID, "failed", candidate.CurrentStep, candidate.OperationID, "工作流步骤未能恢复执行")
			fail(w, http.StatusServiceUnavailable, "workflow_resume_failed", "工作流步骤暂时无法恢复；失败状态已保存")
			return
		}
		updated, err := s.store.GetWorkflowCandidate(candidate.ID)
		if err != nil {
			fail(w, http.StatusInternalServerError, "workflow_store_failed", "工作流已继续，但无法读取最新候选状态")
			return
		}
		write(w, http.StatusAccepted, map[string]any{"candidate": updated})
	}
}
