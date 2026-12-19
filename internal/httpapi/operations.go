package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path"
	"strconv"
	"strings"
	"time"

	"avda/internal/domain"
	"avda/internal/files"
	"avda/internal/metadata"
	"avda/internal/releasewatch"
	"avda/internal/store"
)

func (s *server) listOperations(w http.ResponseWriter, r *http.Request) {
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
	mediaKey := strings.TrimSpace(r.URL.Query().Get("media_key"))
	if len(mediaKey) > 256 {
		fail(w, http.StatusBadRequest, "invalid_media_key", "作品标识过长")
		return
	}
	items, total, err := s.store.ListOperationsForMedia(limit, offset, mediaKey)
	if err != nil {
		fail(w, http.StatusInternalServerError, "operation_store_failed", "读取操作记录失败")
		return
	}
	write(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

func (s *server) operationDetail(w http.ResponseWriter, r *http.Request) {
	item, err := s.store.GetOperation(r.PathValue("id"))
	if errorsIsNotFound(err) {
		fail(w, http.StatusNotFound, "not_found", "操作记录不存在")
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "operation_store_failed", "读取操作记录失败")
		return
	}
	events, err := s.store.OperationEvents(item.ID)
	if err != nil {
		fail(w, http.StatusInternalServerError, "operation_store_failed", "读取操作事件失败")
		return
	}
	payload := map[string]any{"operation": item, "events": events}
	if item.Kind == "library.rescrape_batch_preview" || item.Kind == "library.rescrape_batch_apply" {
		batchItems, batchErr := s.store.ListRescrapeBatchItems(item.ID)
		if batchErr != nil {
			fail(w, http.StatusInternalServerError, "operation_store_failed", "读取批量操作明细失败")
			return
		}
		payload["batch_items"] = batchItems
	}
	write(w, http.StatusOK, payload)
}

func (s *server) cancelOperation(w http.ResponseWriter, r *http.Request) {
	item, err := s.store.CancelOperation(r.PathValue("id"))
	if errors.Is(err, store.ErrOperationConflict) {
		fail(w, http.StatusConflict, "operation_not_cancellable", "此操作已经结束，无法中止")
		return
	}
	if errorsIsNotFound(err) {
		fail(w, http.StatusNotFound, "not_found", "操作记录不存在")
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "operation_store_failed", "无法中止操作")
		return
	}
	s.operationCancelMu.Lock()
	cancel := s.operationCancels[item.ID]
	s.operationCancelMu.Unlock()
	if cancel != nil {
		cancel()
	}
	write(w, http.StatusOK, map[string]any{"operation": item})
}

func (s *server) closeOperationInbox(w http.ResponseWriter, r *http.Request) {
	s.setOperationInbox(w, r, true)
}

func (s *server) reopenOperationInbox(w http.ResponseWriter, r *http.Request) {
	s.setOperationInbox(w, r, false)
}

func (s *server) setOperationInbox(w http.ResponseWriter, r *http.Request, closed bool) {
	item, err := s.store.SetOperationInboxClosed(r.PathValue("id"), closed)
	if errors.Is(err, store.ErrOperationConflict) {
		fail(w, http.StatusConflict, "operation_not_dismissible", "只有失败或待核对的独立操作可以关闭或重新加入待办")
		return
	}
	if errorsIsNotFound(err) {
		fail(w, http.StatusNotFound, "not_found", "操作记录不存在")
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "operation_store_failed", "无法更新操作待办状态")
		return
	}
	write(w, http.StatusOK, map[string]any{"operation": item})
}

func (s *server) createMetadataOperation(w http.ResponseWriter, r *http.Request) {
	if s.opts.Metadata == nil {
		fail(w, http.StatusServiceUnavailable, "metadata_unavailable", "元数据适配器不可用")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_request", "请求内容或大小不正确")
		return
	}
	var request struct {
		WorkContextID             string                       `json:"work_context_id,omitempty"`
		Number                    string                       `json:"number"`
		Adapters                  []string                     `json:"adapters"`
		Overrides                 map[string]metadata.Override `json:"overrides,omitempty"`
		RequireReviewOnDifference bool                         `json:"require_review_on_difference,omitempty"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	decodeErr := decoder.Decode(&request)
	if decodeErr == nil {
		decodeErr = decoder.Decode(&struct{}{})
		if decodeErr == io.EOF {
			decodeErr = nil
		}
	}
	validSelection := len(request.Adapters) >= 1 && len(request.Adapters) <= 4
	seen := make(map[string]bool, len(request.Adapters))
	for _, adapter := range request.Adapters {
		if (adapter != "metatube" && adapter != "r18dev" && adapter != "javdb" && adapter != "dmm") || seen[adapter] {
			validSelection = false
		}
		seen[adapter] = true
	}
	if decodeErr != nil || strings.TrimSpace(request.Number) == "" || len(request.Number) > 100 || !validSelection {
		fail(w, http.StatusBadRequest, "invalid_request", "请提供作品编号并选择一到四个已知元数据来源")
		return
	}
	if err := validateWorkContextIdentity(s.store, request.WorkContextID, request.Number); err != nil {
		fail(w, http.StatusConflict, "work_context_mismatch", "作品工作台编号已变化或上下文不可用，请刷新工作台后重试")
		return
	}
	settings, settingsErr := s.store.Settings()
	if settingsErr != nil {
		fail(w, http.StatusInternalServerError, "settings_unavailable", "无法读取元数据规范化设置")
		return
	}
	input, err := json.Marshal(struct {
		Number                    string                       `json:"number"`
		Adapters                  []string                     `json:"adapters"`
		Overrides                 map[string]metadata.Override `json:"overrides,omitempty"`
		Normalization             metadata.NormalizationRules  `json:"normalization"`
		RequireReviewOnDifference bool                         `json:"require_review_on_difference,omitempty"`
	}{request.Number, request.Adapters, request.Overrides, settings.Processing.Normalization, request.RequireReviewOnDifference})
	if err != nil {
		fail(w, http.StatusInternalServerError, "settings_unavailable", "无法保存元数据规范化设置")
		return
	}
	idempotencyKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if len(idempotencyKey) > 256 {
		fail(w, http.StatusBadRequest, "invalid_idempotency_key", "Idempotency-Key 太长")
		return
	}
	operation, err := s.store.CreateOperation(store.NewOperation{
		Kind:           "metadata.lookup",
		MediaKey:       strings.TrimSpace(request.Number),
		WorkContextID:  strings.TrimSpace(request.WorkContextID),
		IdempotencyKey: idempotencyKey,
		Input:          input,
		MaxAttempts:    1,
	})
	if err != nil {
		if err == store.ErrIdempotencyConflict {
			fail(w, http.StatusConflict, "idempotency_conflict", "Idempotency-Key 已用于不同请求")
			return
		}
		fail(w, http.StatusInternalServerError, "operation_store_failed", "无法保存元数据操作")
		return
	}
	go s.executeOperation(operation.ID, input)
	w.Header().Set("Location", "/api/v1/operations/"+operation.ID)
	write(w, http.StatusAccepted, map[string]any{"operation": operation})
}

func (s *server) createFolderPreviewOperation(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_request", "请求内容或大小不正确")
		return
	}
	var request folderPreviewInput
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	decodeErr := decoder.Decode(&request)
	if decodeErr == nil {
		decodeErr = decoder.Decode(&struct{}{})
		if decodeErr == io.EOF {
			decodeErr = nil
		}
	}
	if decodeErr != nil || strings.TrimSpace(request.SourcePath) == "" || strings.TrimSpace(request.Identity) == "" {
		fail(w, http.StatusBadRequest, "invalid_request", "请提供作品编号和导入根目录内的相对来源路径")
		return
	}
	request.ConfirmedSidecars = nil
	if request.WorkContextID != "" {
		if !validWorkID(request.WorkContextID) {
			fail(w, http.StatusBadRequest, "invalid_work_id", "作品上下文编号无效")
			return
		}
		work, workErr := s.store.GetWorkContext(request.WorkContextID)
		if workErr != nil {
			fail(w, http.StatusBadRequest, "work_context_unavailable", "无法读取当前作品上下文；请从作品工作台重新打开整理计划")
			return
		}
		if metadata.NormalizeNumber(work.Identity) != request.Identity {
			fail(w, http.StatusConflict, "work_identity_changed", "作品编号已变化，请刷新工作台后重新生成整理计划")
			return
		}
		references, refErr := s.store.ListWorkContextSidecars(request.WorkContextID)
		if refErr != nil {
			fail(w, http.StatusInternalServerError, "work_context_failed", "读取人工确认的配套文件失败")
			return
		}
		request.ConfirmedSidecars = nil
		for _, reference := range references {
			if reference.Root == request.SourceRoot && sidecarReferenceInSource(request.SourcePath, reference.Path, reference.VideoPath) {
				request.ConfirmedSidecars = append(request.ConfirmedSidecars, files.ConfirmedSidecar{Path: reference.Path, VideoPath: reference.VideoPath})
			}
		}
	}
	if err = normalizeFolderPreviewInput(&request); err != nil {
		fail(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	settings, settingsErr := s.store.Settings()
	if settingsErr != nil {
		fail(w, http.StatusInternalServerError, "settings_unavailable", "无法读取文件整理设置")
		return
	}
	if request.DirectoryLayout == "" {
		request.DirectoryLayout = settings.DirectoryLayout
	}
	files.ApplyProcessingSettings(&request.Request, settings.Processing)
	request.Title = request.Metadata.Title
	request.Maker = request.Metadata.Maker
	request.ReleaseDate = request.Metadata.ReleaseDate
	input, err := json.Marshal(request)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_request", "整理预览参数无效")
		return
	}
	operation, err := s.store.CreateOperation(store.NewOperation{
		Kind:          "files.preview",
		MediaKey:      strings.TrimSpace(request.Identity),
		WorkContextID: request.WorkContextID,
		Input:         input,
		MaxAttempts:   1,
	})
	if err != nil {
		fail(w, http.StatusInternalServerError, "operation_store_failed", "无法保存文件整理预览")
		return
	}
	go s.executeOperation(operation.ID, input)
	w.Header().Set("Location", "/api/v1/operations/"+operation.ID)
	write(w, http.StatusAccepted, map[string]any{"operation": operation})
}

type folderPreviewInput struct {
	files.Request
	WorkContextID string            `json:"work_context_id,omitempty"`
	Metadata      metadata.Metadata `json:"metadata"`
}

func sidecarReferenceInSource(sourcePath, sidecarPath, videoPath string) bool {
	sourcePath = path.Clean(strings.TrimSpace(sourcePath))
	sidecarPath = path.Clean(strings.TrimSpace(sidecarPath))
	videoPath = path.Clean(strings.TrimSpace(videoPath))
	if sourcePath == "." || strings.HasPrefix(sourcePath, "../") || path.IsAbs(sourcePath) {
		return false
	}
	switch strings.ToLower(path.Ext(sourcePath)) {
	case ".mp4", ".mkv", ".avi", ".mov", ".wmv", ".m4v", ".ts", ".strm":
		return videoPath == sourcePath && path.Dir(sidecarPath) == path.Dir(videoPath)
	default:
		within := func(candidate string) bool {
			return candidate != sourcePath && strings.HasPrefix(candidate, sourcePath+"/")
		}
		return within(sidecarPath) && within(videoPath)
	}
}

type fileApplyInput struct {
	PreviewOperationID string            `json:"preview_operation_id"`
	Request            files.Request     `json:"request"`
	Metadata           metadata.Metadata `json:"metadata"`
	Plan               files.Plan        `json:"plan"`
}

func normalizeFolderPreviewInput(input *folderPreviewInput) error {
	input.Identity = metadata.NormalizeNumber(input.Identity)
	if input.Metadata.Number == "" {
		input.Metadata.Number = input.Identity
	}
	if metadata.NormalizeNumber(input.Metadata.Number) != input.Identity {
		return errors.New("元数据编号必须与作品编号一致")
	}
	input.Metadata.Number = input.Identity
	if len(input.Actors) == 0 {
		input.Actors = append([]string(nil), input.Metadata.Actors...)
	}
	if len(input.Metadata.Actors) == 0 {
		input.Metadata.Actors = append([]string(nil), input.Actors...)
	} else if !sameNames(input.Metadata.Actors, input.Actors) {
		return errors.New("整理演员与元数据演员必须一致")
	}
	input.MetadataDigest = files.MetadataDigest(input.Metadata)
	return nil
}

func sameNames(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if strings.TrimSpace(a[i]) != strings.TrimSpace(b[i]) {
			return false

		}
	}
	return true
}

func (s *server) createFileApplyOperation(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 512<<10)
	body, readErr := io.ReadAll(r.Body)
	if readErr != nil {
		fail(w, http.StatusBadRequest, "confirmation_required", "请确认提交并提供预览版本号")
		return
	}
	if preview, err := s.store.GetOperation(r.PathValue("id")); err == nil && preview.Kind == "library.rescrape_batch_preview" {
		s.createLibraryRescrapeBatchApplyOperation(w, r, preview, body)
		return
	}
	if len(body) > 8<<10 {
		fail(w, http.StatusBadRequest, "confirmation_required", "请确认提交并提供预览版本号")
		return
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	var confirmation struct {
		PlanVersion string `json:"plan_version"`
		Confirmed   bool   `json:"confirmed"`
	}
	decodeErr := decoder.Decode(&confirmation)
	if decodeErr == nil {
		decodeErr = decoder.Decode(&struct{}{})
		if decodeErr == io.EOF {
			decodeErr = nil
		}
	}
	if decodeErr != nil || !confirmation.Confirmed || len(confirmation.PlanVersion) != 64 {
		fail(w, http.StatusBadRequest, "confirmation_required", "请确认提交并提供预览版本号")
		return
	}
	preview, err := s.store.GetOperation(r.PathValue("id"))
	if errorsIsNotFound(err) {
		fail(w, http.StatusNotFound, "not_found", "文件整理预览不存在")
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "operation_store_failed", "无法读取文件整理预览")
		return
	}
	if preview.Kind == "library.rescrape_preview" {
		s.createLibraryRescrapeApplyOperation(w, r, preview, confirmation)
		return
	}
	if preview.Kind != "files.preview" || preview.Status != "succeeded" {
		fail(w, http.StatusConflict, "preview_not_ready", "只有无阻断项且成功完成的预览可以提交")
		return
	}
	if preview.WorkflowCandidateID != "" {
		fail(w, http.StatusConflict, "workflow_candidate_action_required", "此预览属于工作流候选；请从候选详情继续流程")
		return
	}
	var previewInput folderPreviewInput
	if err = json.Unmarshal(preview.Input, &previewInput); err != nil || normalizeFolderPreviewInput(&previewInput) != nil {
		fail(w, http.StatusConflict, "preview_invalid", "预览输入无法核对，请重新生成预览")
		return
	}
	var plan files.Plan
	if err = json.Unmarshal(preview.Result, &plan); err != nil || plan.Version == "" {
		fail(w, http.StatusConflict, "preview_invalid", "预览结果无法读取，请重新生成预览")
		return
	}
	if len(plan.Blockers) > 0 {
		fail(w, http.StatusConflict, "plan_blocked", "预览存在阻断项，处理后重新生成预览")
		return
	}
	if confirmation.PlanVersion != plan.Version {
		fail(w, http.StatusConflict, "stale_plan", "预览版本已变化，请重新检查最新预览")
		return
	}
	if strings.TrimSpace(previewInput.Metadata.Title) == "" || previewInput.MetadataDigest != files.MetadataDigest(previewInput.Metadata) {
		fail(w, http.StatusConflict, "metadata_required", "提交整理需要有效标题元数据；请补全元数据并重新生成预览")
		return
	}
	input := fileApplyInput{
		PreviewOperationID: preview.ID,
		Request:            previewInput.Request,
		Metadata:           previewInput.Metadata,
		Plan:               plan,
	}
	inputJSON, err := json.Marshal(input)
	if err != nil {
		fail(w, http.StatusInternalServerError, "operation_store_failed", "无法保存文件提交操作")
		return
	}
	idempotencyKey := "files.apply:" + preview.ID + ":" + plan.Version
	operation, err := s.store.CreateOperation(store.NewOperation{
		Kind:                "files.apply",
		MediaKey:            preview.MediaKey,
		WorkContextID:       preview.WorkContextID,
		WorkflowCandidateID: preview.WorkflowCandidateID,
		GroupID:             preview.ID,
		IdempotencyKey:      idempotencyKey,
		Input:               inputJSON,
		MaxAttempts:         1,
	})
	if err != nil {
		if errors.Is(err, store.ErrIdempotencyConflict) {
			fail(w, http.StatusConflict, "apply_already_exists", "该预览已存在文件提交记录，请查看对应操作状态")
			return
		}
		fail(w, http.StatusInternalServerError, "operation_store_failed", "无法保存文件提交操作")
		return
	}
	if operation.Status == "pending" {
		go s.executeOperation(operation.ID, operation.Input)
	}
	w.Header().Set("Location", "/api/v1/operations/"+operation.ID)
	write(w, http.StatusAccepted, map[string]any{"operation": operation})
}

func (s *server) retryOperation(w http.ResponseWriter, r *http.Request) {
	previous, err := s.store.GetOperation(r.PathValue("id"))
	if errorsIsNotFound(err) {
		fail(w, http.StatusNotFound, "not_found", "操作记录不存在")
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "operation_store_failed", "读取操作记录失败")
		return
	}
	if previous.WorkflowCandidateID != "" {
		fail(w, http.StatusConflict, "workflow_candidate_action_required", "此操作属于工作流候选；请从候选详情恢复或重试")
		return
	}
	if previous.Kind == "javdb.add_to_list" {
		if !retryableJavDBAdd(previous) {
			fail(w, http.StatusConflict, "operation_not_retryable", "此 JavDB 操作可能已经修改清单；请先在 JavDB 核对状态后再从追更中心重新发起")
			return
		}
		if s.opts.JavDB == nil {
			fail(w, http.StatusServiceUnavailable, "javdb_not_configured", "JavDB 会话管理器不可用")
			return
		}
		operation, retryErr := s.store.RetryOperation(previous.ID)
		if retryErr != nil {
			if errors.Is(retryErr, store.ErrOperationConflict) {
				fail(w, http.StatusConflict, "operation_not_retryable", "只有未发送修改请求的 JavDB 操作可以重试")
			} else {
				fail(w, http.StatusInternalServerError, "operation_store_failed", "无法保存 JavDB 重试操作")
			}
			return
		}
		go s.executeOperation(operation.ID, operation.Input)
		w.Header().Set("Location", "/api/v1/operations/"+operation.ID)
		write(w, http.StatusAccepted, map[string]any{"operation": operation})
		return
	}
	if previous.Kind == "files.apply" {
		if previous.Status != "failed" || previous.ErrorCode == "stale_plan" || previous.ErrorCode == "blocked_plan" || previous.ErrorCode == "target_exists" || previous.ErrorCode == "metadata_invalid" {
			fail(w, http.StatusConflict, "operation_not_retryable", "此提交必须重新生成预览；只有可恢复的失败支持沿用原提交编号手动重试")
			return
		}
		operation, retryErr := s.store.RequeueFileApply(previous.ID)
		if retryErr != nil {
			if errors.Is(retryErr, store.ErrOperationConflict) {
				fail(w, http.StatusConflict, "operation_not_retryable", "只有失败的文件提交可以手动恢复")
			} else {
				fail(w, http.StatusInternalServerError, "operation_store_failed", "无法保存文件提交恢复操作")
			}
			return
		}
		go s.executeOperation(operation.ID, operation.Input)
		w.Header().Set("Location", "/api/v1/operations/"+operation.ID)
		write(w, http.StatusAccepted, map[string]any{"operation": operation})
		return
	}
	if previous.Kind == "notion.upsert" {
		if previous.Status != "failed" && !(previous.Status == "needs_review" && previous.ErrorCode == "notion_create_unknown") {
			fail(w, http.StatusConflict, "operation_not_retryable", "只有失败的 Notion 录入可以手动重试")
			return
		}
		if s.opts.Notion == nil || !s.opts.Notion.Configured() {
			fail(w, http.StatusServiceUnavailable, "notion_not_configured", "Notion 尚未配置 data source")
			return
		}
		if previous.ErrorCode == "notion_create_unknown" {
			r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
			decoder := json.NewDecoder(r.Body)
			decoder.DisallowUnknownFields()
			var confirmation struct {
				ConfirmAbsent bool `json:"confirm_notion_create_absent"`
			}
			decodeErr := decoder.Decode(&confirmation)
			if decodeErr == nil {
				decodeErr = decoder.Decode(&struct{}{})
				if decodeErr == io.EOF {
					decodeErr = nil
				}
			}
			if decodeErr != nil || !confirmation.ConfirmAbsent {
				fail(w, http.StatusConflict, "notion_reconciliation_required", "请先在 Notion 按作品编号查询；确认没有记录后再提交恢复确认")
				return
			}
			var input notionUpsertOperationInput
			if json.Unmarshal(previous.Input, &input) != nil {
				fail(w, http.StatusConflict, "notion_reconciliation_required", "无法读取原作品编号，请不要重放此次创建")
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
				fail(w, http.StatusConflict, "notion_record_found", "Notion 已有此编号的记录；未重试创建。请使用 Notion 查询确认该记录")
				return
			}
			if err = s.opts.Notion.ConfirmCreateOutcomeAbsent(input.Number, true); err != nil {
				fail(w, http.StatusConflict, "notion_reconciliation_failed", "无法接受 Notion 结果核对确认")
				return
			}
		}
		operation, retryErr := s.store.RetryOperation(previous.ID)
		if retryErr != nil {
			if errors.Is(retryErr, store.ErrOperationConflict) {
				fail(w, http.StatusConflict, "operation_not_retryable", "只有失败的 Notion 录入可以手动重试")
			} else {
				fail(w, http.StatusInternalServerError, "operation_store_failed", "无法保存 Notion 重试操作")
			}
			return
		}
		go s.executeOperation(operation.ID, operation.Input)
		w.Header().Set("Location", "/api/v1/operations/"+operation.ID)
		write(w, http.StatusAccepted, map[string]any{"operation": operation})
		return
	}
	if previous.Kind == "subtitles.download" {
		if s.opts.Subtitles == nil {
			fail(w, http.StatusServiceUnavailable, "subtitle_provider_unavailable", "字幕来源当前不可用")
			return
		}
		operation, retryErr := s.store.RetryOperation(previous.ID)
		if retryErr != nil {
			if errors.Is(retryErr, store.ErrOperationConflict) {
				fail(w, http.StatusConflict, "operation_not_retryable", "只有失败的字幕下载可以手动重试")
			} else {
				fail(w, http.StatusInternalServerError, "operation_store_failed", "无法保存字幕下载重试操作")
			}
			return
		}
		go s.executeOperation(operation.ID, operation.Input)
		w.Header().Set("Location", "/api/v1/operations/"+operation.ID)
		write(w, http.StatusAccepted, map[string]any{"operation": operation})
		return
	}
	if previous.Kind == "library.rescrape_apply" {
		s.retryLibraryRescrapeApply(w, r, previous)
		return
	}
	if previous.Kind == "library.rescrape_batch_preview" || previous.Kind == "library.rescrape_batch_apply" {
		if previous.Kind == "library.rescrape_batch_preview" && s.opts.Metadata == nil {
			fail(w, http.StatusServiceUnavailable, "metadata_unavailable", "元数据适配器不可用")
			return
		}
		operation, retryErr := s.store.RetryRescrapeBatchOperation(previous.ID)
		if retryErr != nil {
			if errors.Is(retryErr, store.ErrOperationConflict) {
				fail(w, http.StatusConflict, "operation_not_retryable", "没有可重试的未完成作品")
			} else {
				fail(w, http.StatusInternalServerError, "operation_store_failed", "无法保存批量重试操作")
			}
			return
		}
		go s.executeOperation(operation.ID, operation.Input)
		w.Header().Set("Location", "/api/v1/operations/"+operation.ID)
		write(w, http.StatusAccepted, map[string]any{"operation": operation})
		return
	}
	if previous.Kind != "metadata.lookup" && previous.Kind != "files.preview" && previous.Kind != "library.rescrape_preview" || (previous.Kind == "metadata.lookup" || previous.Kind == "library.rescrape_preview") && s.opts.Metadata == nil {
		fail(w, http.StatusConflict, "operation_not_retryable", "该操作类型暂不支持独立重试")
		return
	}
	operation, err := s.store.RetryOperation(previous.ID)
	if err != nil {
		if err == store.ErrOperationConflict {
			fail(w, http.StatusConflict, "operation_not_retryable", "只有失败或待处理的操作可以重试")
		} else {
			fail(w, http.StatusInternalServerError, "operation_store_failed", "无法保存重试操作")
		}
		return
	}
	go s.executeOperation(operation.ID, operation.Input)
	w.Header().Set("Location", "/api/v1/operations/"+operation.ID)
	write(w, http.StatusAccepted, map[string]any{"operation": operation})
}

func (s *server) executeOperation(id string, input []byte) {
	s.operationCancelMu.Lock()
	if s.operationCancels[id] != nil {
		s.operationCancelMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.operationCancels[id] = cancel
	s.operationCancelMu.Unlock()
	defer func() {
		s.operationCancelMu.Lock()
		delete(s.operationCancels, id)
		s.operationCancelMu.Unlock()
		cancel()
	}()
	operation, err := s.store.GetOperation(id)
	if err != nil {
		return
	}
	switch operation.Kind {
	case "metadata.lookup":
		s.executeMetadataOperation(ctx, id, input)
	case "files.preview":
		s.executeFolderPreviewOperation(ctx, id, input)
	case "files.apply":
		s.executeFileApplyOperation(ctx, id, input)
	case "library.rescrape_preview":
		s.executeLibraryRescrapePreviewOperation(ctx, id, input)
	case "library.rescrape_apply":
		s.executeLibraryRescrapeApplyOperation(ctx, id, input)
	case "library.rescrape_batch_preview":
		s.executeLibraryRescrapeBatchPreviewOperation(ctx, id, input)
	case "library.rescrape_batch_apply":
		s.executeLibraryRescrapeBatchApplyOperation(ctx, id, input)
	case "notion.upsert":
		s.executeNotionUpsertOperation(ctx, id, input)
	case "subtitles.download":
		s.executeSubtitleDownloadOperation(ctx, id, input)
	case "javdb.add_to_list":
		releasewatch.ExecuteJavDBAddOperation(ctx, s.store, s.opts.JavDB, id, input)
	case "javlibrary.add_to_wanted":
		releasewatch.ExecuteJavLibraryWantOperation(ctx, s.store, s.opts.JavLibrary, id, input)
	}
}

func retryableJavDBAdd(operation domain.Operation) bool {
	if operation.Status != "failed" && operation.Status != "needs_review" {
		return false
	}
	switch operation.ErrorCode {
	case "javdb_not_configured", "javdb_search_unavailable", "javdb_exact_match_missing", "javdb_exact_match_ambiguous", "javdb_exact_match_invalid", "javdb_list_not_found", "javdb_add_not_attempted":
		return true
	default:
		return false
	}
}

func (s *server) executeMetadataOperation(parent context.Context, id string, input []byte) {
	if !s.acquireOperationSlot(parent) {
		return
	}
	defer func() { <-s.operationSlots }()
	if err := s.store.StartOperation(id); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 40*time.Second)
	defer cancel()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/metadata/lookup", strings.NewReader(string(input))).WithContext(ctx)
	request.Header.Set("Content-Type", "application/json")
	s.opts.Metadata.ServeHTTP(recorder, request)
	result := json.RawMessage(recorder.Body.Bytes())
	var lookupMeta struct {
		Number   string   `json:"number"`
		Adapters []string `json:"adapters"`
	}
	_ = json.Unmarshal(input, &lookupMeta)
	if recorder.Code >= 200 && recorder.Code < 300 && json.Valid(result) {
		var parsed metadata.Result
		_ = json.Unmarshal(result, &parsed)
		log.Printf("metadata lookup completed (op=%s number=%q adapters=%v needs_review=%t title_present=%t)", id, lookupMeta.Number, lookupMeta.Adapters, parsed.NeedsReview, strings.TrimSpace(parsed.Metadata.Title) != "")
		_ = s.store.FinishOperation(id, "succeeded", "", "", result)
		return
	}
	code, message := "lookup_failed", "元数据查询未完成"
	var failure struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(result, &failure) == nil {
		if failure.Error.Code != "" {
			code = failure.Error.Code
		}
		if failure.Error.Message != "" {
			message = failure.Error.Message
		}
	}
	log.Printf("metadata lookup failed (op=%s number=%q adapters=%v http=%d code=%s): %s", id, lookupMeta.Number, lookupMeta.Adapters, recorder.Code, code, message)
	_ = s.store.FinishOperation(id, "failed", code, message, result)
}

func (s *server) executeFolderPreviewOperation(parent context.Context, id string, input []byte) {
	if !s.acquireOperationSlot(parent) {
		return
	}
	defer func() { <-s.operationSlots }()
	if err := s.store.StartOperation(id); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	var request folderPreviewInput
	if err := json.Unmarshal(input, &request); err != nil {
		_ = s.store.FinishOperation(id, "failed", "invalid_input", "整理预览参数无法读取", nil)
		return
	}
	if err := normalizeFolderPreviewInput(&request); err != nil {
		_ = s.store.FinishOperation(id, "failed", "invalid_input", "整理预览元数据无法读取", nil)
		return
	}
	plan, err := files.BuildWithMetadata(ctx, s.currentFileConfig(), request.Request, request.Metadata)
	if err != nil {
		message := err.Error()
		if ctx.Err() != nil {
			message = "整理预览超时或已取消"
		}
		log.Printf("files preview failed (op=%s identity=%q source=%q): %v", id, request.Request.Identity, request.Request.SourcePath, err)
		_ = s.store.FinishOperation(id, "failed", "file_preview_failed", message, nil)
		return
	}
	result, marshalErr := json.Marshal(plan)
	if marshalErr != nil {
		log.Printf("files preview encode failed (op=%s identity=%q): %v", id, request.Request.Identity, marshalErr)
		_ = s.store.FinishOperation(id, "failed", "result_encode_failed", "无法保存整理预览结果", nil)
		return
	}
	status, code, message := "succeeded", "", ""
	if len(plan.Blockers) > 0 {
		status, code, message = "needs_review", "plan_blocked", "整理预览包含阻断项，请检查来源文件和目标目录"
	}
	log.Printf("files preview completed (op=%s identity=%q target=%q status=%s blockers=%d)", id, request.Request.Identity, plan.TargetDirectory, status, len(plan.Blockers))
	_ = s.store.FinishOperation(id, status, code, message, result)
}

func (s *server) executeFileApplyOperation(parent context.Context, id string, input []byte) {
	if !s.acquireOperationSlot(parent) {
		return
	}
	defer func() { <-s.operationSlots }()
	if err := s.store.StartOperation(id); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 12*time.Hour)
	defer cancel()
	var request fileApplyInput
	if err := json.Unmarshal(input, &request); err != nil || request.Plan.Version == "" || request.PreviewOperationID == "" {
		_ = s.store.FinishOperation(id, "failed", "invalid_input", "文件提交参数无法读取", nil)
		return
	}
	progress := func(value files.Progress) error {
		snapshot, err := json.Marshal(domain.OperationProgress{
			Phase:       value.Phase,
			CurrentFile: value.CurrentFile,
			BytesDone:   value.BytesDone,
			BytesTotal:  value.BytesTotal,
			UpdatedAt:   time.Now().UTC().Format(time.RFC3339Nano),
		})
		if err != nil {
			return err
		}
		return s.store.UpdateOperationProgress(id, snapshot)
	}
	receipt, err := files.CommitWithProgress(ctx, s.currentFileConfig(), request.Request, request.Plan, id, request.Metadata, progress)
	if err != nil {
		code, message := "file_apply_failed", err.Error()
		switch {
		case errors.Is(err, files.ErrStalePlan):
			code, message = "stale_plan", "文件、配置或权限已变化；没有提交此预览，请重新生成并检查预览"
		case errors.Is(err, files.ErrBlockedPlan):
			code, message = "blocked_plan", "当前整理预览存在阻断项；请处理后重新预览"
		case errors.Is(err, files.ErrTargetExists):
			code, message = "target_exists", "目标目录已存在，AVDA 不会覆盖；请检查后重新生成预览"
		case metadata.NormalizeNumber(request.Metadata.Number) != metadata.NormalizeNumber(request.Request.Identity) || strings.TrimSpace(request.Metadata.Title) == "":
			code, message = "metadata_invalid", "元数据编号不匹配或标题为空"
		case ctx.Err() != nil:
			message = "文件移动超时或已取消；请检查来源和目标目录后再恢复操作"
		}
		log.Printf("files apply failed (op=%s identity=%q target=%q code=%s): %v", id, request.Request.Identity, request.Plan.TargetDirectory, code, err)
		_ = s.store.FinishOperation(id, "failed", code, message, nil)
		return
	}
	result, marshalErr := json.Marshal(receipt)
	if marshalErr != nil {
		log.Printf("files apply receipt encode failed (op=%s identity=%q target=%q): %v", id, request.Request.Identity, request.Plan.TargetDirectory, marshalErr)
		_ = s.store.FinishOperation(id, "failed", "result_encode_failed", "目标目录已发布，但操作回执无法保存；请检查来源和目标后再恢复此操作", nil)
		return
	}
	log.Printf("files apply succeeded (op=%s identity=%q target=%q files=%d images=%d)", id, request.Request.Identity, receipt.TargetDirectory, len(receipt.Files), len(receipt.Images))
	_ = s.store.FinishOperation(id, "succeeded", "", "", result)
}

func (s *server) acquireOperationSlot(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case s.operationSlots <- struct{}{}:
		return true
	}
}

func errorsIsNotFound(err error) bool { return err == sql.ErrNoRows }
