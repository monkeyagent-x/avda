package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"avda/internal/domain"
	"avda/internal/files"
	"avda/internal/metadata"
	"avda/internal/store"
)

type libraryRescrapePreviewRequest struct {
	WorkContextID    string                       `json:"work_context_id,omitempty"`
	Root             string                       `json:"root"`
	TargetPath       string                       `json:"target_path"`
	Number           string                       `json:"number"`
	Adapters         []string                     `json:"adapters,omitempty"`
	MetaTubeUpstream string                       `json:"metatube_upstream,omitempty"`
	Overrides        map[string]metadata.Override `json:"overrides,omitempty"`
	IncludeNFO       *bool                        `json:"include_nfo,omitempty"`
	IncludePoster    *bool                        `json:"include_poster,omitempty"`
	IncludeCover     *bool                        `json:"include_cover,omitempty"`
}

type libraryRescrapePreviewInput struct {
	WorkContextID    string                       `json:"work_context_id,omitempty"`
	Root             string                       `json:"root"`
	TargetPath       string                       `json:"target_path"`
	Number           string                       `json:"number"`
	Adapters         []string                     `json:"adapters"`
	MetaTubeUpstream string                       `json:"metatube_upstream,omitempty"`
	Overrides        map[string]metadata.Override `json:"overrides,omitempty"`
	Normalization    metadata.NormalizationRules  `json:"normalization"`
	Options          files.RescrapeOptions        `json:"options"`
}

type libraryRescrapePreviewResult struct {
	files.RescrapePlan
	Metadata       metadata.Metadata `json:"metadata"`
	MetadataResult json.RawMessage   `json:"metadata_result,omitempty"`
}

type libraryRescrapeApplyInput struct {
	PreviewOperationID string                `json:"preview_operation_id"`
	Options            files.RescrapeOptions `json:"options"`
	Metadata           metadata.Metadata     `json:"metadata"`
	Plan               files.RescrapePlan    `json:"plan"`
}

func (s *server) createLibraryRescrapePreviewOperation(w http.ResponseWriter, r *http.Request) {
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
	var request libraryRescrapePreviewRequest
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	decodeErr := decoder.Decode(&request)
	if decodeErr == nil {
		decodeErr = decoder.Decode(&struct{}{})
		if decodeErr == io.EOF {
			decodeErr = nil
		}
	}
	if decodeErr != nil {
		fail(w, http.StatusBadRequest, "invalid_request", "重新刮削请求参数格式不正确")
		return
	}
	if strings.TrimSpace(request.Root) != "library" {
		fail(w, http.StatusBadRequest, "non_library_path", "只允许对媒体库目录中的已整理作品执行重新刮削")
		return
	}
	normalizedNumber := metadata.NormalizeNumber(request.Number)
	if err := metadata.ValidateQuery(metadata.MetadataQuery{MediaType: "jav", Number: normalizedNumber}); err != nil {
		fail(w, http.StatusBadRequest, "invalid_request", "请提供有效的作品编号")
		return
	}
	if err := validateWorkContextIdentity(s.store, request.WorkContextID, normalizedNumber); err != nil {
		fail(w, http.StatusConflict, "work_context_mismatch", "作品工作台编号已变化或上下文不可用，请刷新工作台后重试")
		return
	}

	settings, settingsErr := s.store.Settings()
	if settingsErr != nil {
		fail(w, http.StatusInternalServerError, "settings_unavailable", "无法读取应用设置")
		return
	}
	adapters := request.Adapters
	if len(adapters) == 0 {
		for _, adapter := range settings.EnabledAdapters {
			adapters = append(adapters, string(adapter))
		}
	}
	if len(adapters) == 0 {
		adapters = []string{"metatube", "javdb", "dmm", "r18dev"}
	}
	validSelection := len(adapters) >= 1 && len(adapters) <= 4
	seen := make(map[string]bool, len(adapters))
	for _, adapter := range adapters {
		if (adapter != "metatube" && adapter != "r18dev" && adapter != "javdb" && adapter != "dmm") || seen[adapter] {
			validSelection = false
		}
		seen[adapter] = true
	}
	if !validSelection {
		fail(w, http.StatusBadRequest, "invalid_request", "请选择一到四个已知元数据来源")
		return
	}
	upstream := strings.TrimSpace(request.MetaTubeUpstream)
	if upstream != "" && !seen["metatube"] {
		fail(w, http.StatusBadRequest, "invalid_request", "必须选择 MetaTube 才能指定其上游来源")
		return
	}

	includeNFO := request.IncludeNFO == nil || *request.IncludeNFO
	includePoster := request.IncludePoster == nil || *request.IncludePoster
	includeCover := request.IncludeCover == nil || *request.IncludeCover
	if !includeNFO && !includePoster && !includeCover {
		fail(w, http.StatusBadRequest, "invalid_request", "请至少选择一项要更新的元数据文件（NFO、海报或横版图）")
		return
	}

	validatedPath, dirErr := files.ValidateLibraryWorkDir(s.currentFileConfig(), request.TargetPath)
	if dirErr != nil {
		if errors.Is(dirErr, files.ErrLibraryDirNotFound) {
			fail(w, http.StatusNotFound, "library_directory_not_found", "媒体库作品目录不存在")
			return
		}
		fail(w, http.StatusBadRequest, "non_library_path", dirErr.Error())
		return
	}

	var fileReq files.Request
	files.ApplyProcessingSettings(&fileReq, settings.Processing)
	opts := files.RescrapeOptions{
		TargetPath:    validatedPath,
		Identity:      normalizedNumber,
		IncludeNFO:    includeNFO,
		IncludePoster: includePoster,
		IncludeCover:  includeCover,
		Output:        fileReq.Output,
	}

	input, err := json.Marshal(libraryRescrapePreviewInput{
		WorkContextID:    strings.TrimSpace(request.WorkContextID),
		Root:             "library",
		TargetPath:       validatedPath,
		Number:           normalizedNumber,
		Adapters:         adapters,
		MetaTubeUpstream: upstream,
		Overrides:        request.Overrides,
		Normalization:    settings.Processing.Normalization,
		Options:          opts,
	})
	if err != nil {
		fail(w, http.StatusInternalServerError, "operation_store_failed", "无法保存重新刮削预览参数")
		return
	}

	operation, err := s.store.CreateOperation(store.NewOperation{
		Kind:          "library.rescrape_preview",
		MediaKey:      normalizedNumber,
		WorkContextID: strings.TrimSpace(request.WorkContextID),
		Input:         input,
		MaxAttempts:   1,
	})
	if err != nil {
		fail(w, http.StatusInternalServerError, "operation_store_failed", "无法创建重新刮削预览操作")
		return
	}
	go s.executeOperation(operation.ID, input)
	w.Header().Set("Location", "/api/v1/operations/"+operation.ID)
	write(w, http.StatusAccepted, map[string]any{"operation": operation})
}

func (s *server) createLibraryRescrapeApplyOperation(w http.ResponseWriter, r *http.Request, preview domain.Operation, confirmation struct {
	PlanVersion string `json:"plan_version"`
	Confirmed   bool   `json:"confirmed"`
}) {
	if preview.Status != "succeeded" {
		fail(w, http.StatusConflict, "preview_not_ready", "只有无阻断项且成功完成的重新刮削预览可以提交")
		return
	}
	var previewInput libraryRescrapePreviewInput
	if err := json.Unmarshal(preview.Input, &previewInput); err != nil {
		fail(w, http.StatusConflict, "preview_invalid", "重新刮削预览输入无法读取，请重新生成预览")
		return
	}
	var result libraryRescrapePreviewResult
	if err := json.Unmarshal(preview.Result, &result); err != nil || result.Version == "" {
		fail(w, http.StatusConflict, "preview_invalid", "重新刮削预览结果无法读取，请重新生成预览")
		return
	}
	if len(result.Blockers) > 0 {
		fail(w, http.StatusConflict, "plan_blocked", "重新刮削预览存在阻断项，处理后重新生成预览")
		return
	}
	if confirmation.PlanVersion != result.Version {
		fail(w, http.StatusConflict, "stale_plan", "预览版本已变化，请重新检查最新差异预览")
		return
	}
	if strings.TrimSpace(result.Metadata.Title) == "" || result.MetadataDigest != files.MetadataDigest(result.Metadata) {
		fail(w, http.StatusConflict, "metadata_required", "重新刮削需要有效标题元数据；请重新查询并预览")
		return
	}

	input := libraryRescrapeApplyInput{
		PreviewOperationID: preview.ID,
		Options:            previewInput.Options,
		Metadata:           result.Metadata,
		Plan:               result.RescrapePlan,
	}
	inputJSON, err := json.Marshal(input)
	if err != nil {
		fail(w, http.StatusInternalServerError, "operation_store_failed", "无法保存重新刮削提交参数")
		return
	}
	idempotencyKey := "library.rescrape_apply:" + preview.ID + ":" + result.Version
	operation, err := s.store.CreateOperation(store.NewOperation{
		Kind:           "library.rescrape_apply",
		MediaKey:       preview.MediaKey,
		WorkContextID:  preview.WorkContextID,
		GroupID:        preview.ID,
		IdempotencyKey: idempotencyKey,
		Input:          inputJSON,
		MaxAttempts:    1,
	})
	if err != nil {
		if errors.Is(err, store.ErrIdempotencyConflict) {
			fail(w, http.StatusConflict, "apply_already_exists", "该预览已存在提交记录，请查看对应操作状态")
			return
		}
		fail(w, http.StatusInternalServerError, "operation_store_failed", "无法保存重新刮削提交操作")
		return
	}
	if operation.Status == "pending" {
		go s.executeOperation(operation.ID, operation.Input)
	}
	w.Header().Set("Location", "/api/v1/operations/"+operation.ID)
	write(w, http.StatusAccepted, map[string]any{"operation": operation})
}

func (s *server) executeLibraryRescrapePreviewOperation(parent context.Context, id string, inputJSON []byte) {
	if !s.acquireOperationSlot(parent) {
		return
	}
	defer func() { <-s.operationSlots }()
	if err := s.store.StartOperation(id); err != nil {
		return
	}
	var input libraryRescrapePreviewInput
	if err := json.Unmarshal(inputJSON, &input); err != nil {
		_ = s.store.FinishOperation(id, "failed", "invalid_input", "重新刮削参数无法读取", nil)
		return
	}
	status, code, message, _, encoded := s.runLibraryRescrapePreviewItem(parent, s.currentFileConfig(), input)
	_ = s.store.FinishOperation(id, status, code, message, encoded)
}

func (s *server) runLibraryRescrapePreviewItem(parent context.Context, cfg files.Config, input libraryRescrapePreviewInput) (string, string, string, files.RescrapePlan, json.RawMessage) {
	if input.Root != "library" {
		return "failed", "non_library_path", "只允许对媒体库目录中的已整理作品执行重新刮削", files.RescrapePlan{}, nil
	}
	if s.opts.Metadata == nil {
		return "failed", "metadata_unavailable", "元数据适配器不可用", files.RescrapePlan{}, nil
	}
	if _, dirErr := files.ValidateLibraryWorkDir(cfg, input.TargetPath); dirErr != nil {
		code := "non_library_path"
		if errors.Is(dirErr, files.ErrLibraryDirNotFound) {
			code = "library_directory_not_found"
		}
		return "failed", code, dirErr.Error(), files.RescrapePlan{}, nil
	}

	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	var selection []metadata.AdapterSelection
	if input.MetaTubeUpstream != "" {
		for _, adapter := range input.Adapters {
			entry := metadata.AdapterSelection{Adapter: adapter}
			if adapter == "metatube" {
				entry.Upstreams = []string{input.MetaTubeUpstream}
			}
			selection = append(selection, entry)
		}
	}
	lookupPayload, _ := json.Marshal(struct {
		Number        string                       `json:"number"`
		Adapters      []string                     `json:"adapters"`
		Selection     []metadata.AdapterSelection  `json:"selection,omitempty"`
		Overrides     map[string]metadata.Override `json:"overrides,omitempty"`
		Normalization metadata.NormalizationRules  `json:"normalization"`
	}{input.Number, input.Adapters, selection, input.Overrides, input.Normalization})

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/metadata/lookup", bytes.NewReader(lookupPayload)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	s.opts.Metadata.ServeHTTP(recorder, req)
	rawMetadata := json.RawMessage(recorder.Body.Bytes())
	if recorder.Code < 200 || recorder.Code >= 300 || !json.Valid(rawMetadata) {
		code, message := "lookup_failed", "元数据查询未完成"
		var failure struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(rawMetadata, &failure) == nil {
			if failure.Error.Code != "" {
				code = failure.Error.Code
			}
			if failure.Error.Message != "" {
				message = failure.Error.Message
			}
		}
		return "failed", code, message, files.RescrapePlan{}, rawMetadata
	}

	var parsed struct {
		Metadata    metadata.Metadata `json:"metadata"`
		NeedsReview bool              `json:"needs_review"`
	}
	if err := json.Unmarshal(rawMetadata, &parsed); err != nil {
		return "failed", "lookup_failed", "元数据响应无法解析", files.RescrapePlan{}, rawMetadata
	}

	plan, planErr := files.BuildLibraryRescrapePlan(ctx, cfg, input.Options, parsed.Metadata)
	if planErr != nil {
		code := "rescrape_preview_failed"
		switch {
		case errors.Is(planErr, files.ErrLibraryDirNotFound):
			code = "library_directory_not_found"
		case errors.Is(planErr, files.ErrNonLibraryPath):
			code = "non_library_path"
		case ctx.Err() != nil:
			code = "cancelled"
		}
		return "failed", code, planErr.Error(), files.RescrapePlan{}, nil
	}
	if parsed.NeedsReview {
		plan.Warnings = append(plan.Warnings, "不同元数据来源之间存在字段差异；请核对下方的 NFO 与图片预览后再决定是否提交。")
	}

	encoded, err := json.Marshal(libraryRescrapePreviewResult{
		RescrapePlan:   plan,
		Metadata:       parsed.Metadata,
		MetadataResult: rawMetadata,
	})
	if err != nil {
		return "failed", "result_encode_failed", "无法保存重新刮削预览结果", files.RescrapePlan{}, nil
	}
	status, code, message := "succeeded", "", ""
	if len(plan.Blockers) > 0 {
		status, code, message = "needs_review", "plan_blocked", "重新刮削预览存在阻断项，请检查目标目录"
	}
	return status, code, message, plan, encoded
}

func (s *server) executeLibraryRescrapeApplyOperation(parent context.Context, id string, inputJSON []byte) {
	if !s.acquireOperationSlot(parent) {
		return
	}
	defer func() { <-s.operationSlots }()
	if err := s.store.StartOperation(id); err != nil {
		return
	}
	var input libraryRescrapeApplyInput
	if err := json.Unmarshal(inputJSON, &input); err != nil || input.Plan.Version == "" || input.PreviewOperationID == "" {
		_ = s.store.FinishOperation(id, "failed", "invalid_input", "重新刮削提交参数无法读取", nil)
		return
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()

	receipt, err := files.ApplyLibraryRescrape(ctx, s.currentFileConfig(), input.Options, input.Plan, id, input.Metadata, s.opts.RescrapeImageDownloader)
	var encoded json.RawMessage
	if len(receipt.Results) > 0 || receipt.TargetDirectory != "" {
		if raw, mErr := json.Marshal(receipt); mErr == nil {
			encoded = raw
		}
	}
	if err != nil {
		code, message := "rescrape_apply_failed", err.Error()
		switch {
		case errors.Is(err, files.ErrStalePlan):
			code, message = "stale_plan", "目标目录或文件在预览后发生并发修改；未覆盖任何文件，请重新预览并确认"
		case errors.Is(err, files.ErrBlockedPlan):
			code, message = "blocked_plan", "重新刮削预览存在阻断项；未修改任何文件"
		case errors.Is(err, files.ErrLibraryDirNotFound):
			code, message = "library_directory_not_found", "媒体库作品目录不存在"
		case errors.Is(err, files.ErrNonLibraryPath):
			code, message = "non_library_path", "只允许更新媒体库目录中的作品"
		case metadata.NormalizeNumber(input.Metadata.Number) != metadata.NormalizeNumber(input.Options.Identity) || strings.TrimSpace(input.Metadata.Title) == "":
			code, message = "metadata_invalid", "元数据编号不匹配或标题为空"
		case ctx.Err() != nil:
			message = "重新刮削更新超时或已取消"
		}
		_ = s.store.FinishOperation(id, "failed", code, message, encoded)
		return
	}
	if receipt.Partial {
		_ = s.store.FinishOperation(id, "needs_review", "partial_success", "部分元数据文件已更新，部分图片下载或写入失败（原有图片已保留）", encoded)
		return
	}
	_ = s.store.FinishOperation(id, "succeeded", "", "", encoded)
}
