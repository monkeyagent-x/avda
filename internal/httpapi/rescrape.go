package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"avda/internal/domain"
	"avda/internal/files"
	"avda/internal/metadata"
	"avda/internal/store"
)

type selectedCandidateRef struct {
	Adapter    string `json:"adapter"`
	Upstream   string `json:"upstream,omitempty"`
	UpstreamID string `json:"upstream_id,omitempty"`
	Number     string `json:"number,omitempty"`
}

type libraryRescrapePreviewRequest struct {
	WorkContextID     string                       `json:"work_context_id,omitempty"`
	Root              string                       `json:"root"`
	TargetPath        string                       `json:"target_path"`
	Number            string                       `json:"number"`
	Adapters          []string                     `json:"adapters,omitempty"`
	MetaTubeUpstream  string                       `json:"metatube_upstream,omitempty"`
	SelectedCandidate *selectedCandidateRef        `json:"selected_candidate,omitempty"`
	Overrides         map[string]metadata.Override `json:"overrides,omitempty"`
	IncludeNFO        *bool                        `json:"include_nfo,omitempty"`
	IncludePoster     *bool                        `json:"include_poster,omitempty"`
	IncludeCover      *bool                        `json:"include_cover,omitempty"`
}

type libraryRescrapePreviewInput struct {
	WorkContextID     string                       `json:"work_context_id,omitempty"`
	Root              string                       `json:"root"`
	TargetPath        string                       `json:"target_path"`
	Number            string                       `json:"number"`
	Adapters          []string                     `json:"adapters"`
	MetaTubeUpstream  string                       `json:"metatube_upstream,omitempty"`
	SelectedCandidate *selectedCandidateRef        `json:"selected_candidate,omitempty"`
	Overrides         map[string]metadata.Override `json:"overrides,omitempty"`
	Normalization     metadata.NormalizationRules  `json:"normalization"`
	Options           files.RescrapeOptions        `json:"options"`
	RequestDigest     string                       `json:"request_digest,omitempty"`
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
	key, validKey := libraryRescrapeIdempotencyKey(w, r)
	if !validKey {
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
	includeNFO := request.IncludeNFO == nil || *request.IncludeNFO
	includePoster := request.IncludePoster == nil || *request.IncludePoster
	includeCover := request.IncludeCover == nil || *request.IncludeCover
	var requestDigest string
	if key != "" {
		request.Root = "library"
		request.Number = normalizedNumber
		request.WorkContextID = strings.TrimSpace(request.WorkContextID)
		request.TargetPath = normalizeTargetPathKey(request.TargetPath)
		request.MetaTubeUpstream = strings.TrimSpace(request.MetaTubeUpstream)
		request.IncludeNFO, request.IncludePoster, request.IncludeCover = &includeNFO, &includePoster, &includeCover
		canonical, err := json.Marshal(request)
		if err != nil {
			fail(w, http.StatusBadRequest, "invalid_request", "重新刮削请求参数格式不正确")
			return
		}
		digest := sha256.Sum256(canonical)
		requestDigest = hex.EncodeToString(digest[:])
		if s.replayLibraryRescrapePreview(w, key, "", requestDigest) {
			return
		}
	}
	if s.opts.Metadata == nil {
		fail(w, http.StatusServiceUnavailable, "metadata_unavailable", "元数据适配器不可用")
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
	var selectedCandidate *selectedCandidateRef
	if request.SelectedCandidate != nil {
		ref := selectedCandidateRef{
			Adapter:    strings.TrimSpace(request.SelectedCandidate.Adapter),
			Upstream:   strings.TrimSpace(request.SelectedCandidate.Upstream),
			UpstreamID: strings.TrimSpace(request.SelectedCandidate.UpstreamID),
			Number:     metadata.NormalizeNumber(request.SelectedCandidate.Number),
		}
		if ref.Adapter == "" || !seen[ref.Adapter] {
			fail(w, http.StatusBadRequest, "invalid_request", "所选候选来源不在当前选择的元数据来源中")
			return
		}
		selectedCandidate = &ref
	}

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

	input := libraryRescrapePreviewInput{
		WorkContextID:     strings.TrimSpace(request.WorkContextID),
		Root:              "library",
		TargetPath:        validatedPath,
		Number:            normalizedNumber,
		Adapters:          adapters,
		MetaTubeUpstream:  upstream,
		SelectedCandidate: selectedCandidate,
		Overrides:         request.Overrides,
		Normalization:     settings.Processing.Normalization,
		Options:           opts,
		RequestDigest:     requestDigest,
	}
	s.enqueueLibraryRescrapePreview(w, key, "", input)
}

func libraryRescrapeIdempotencyKey(w http.ResponseWriter, r *http.Request) (string, bool) {
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if len(key) > 256 {
		fail(w, http.StatusBadRequest, "invalid_idempotency_key", "Idempotency-Key 太长")
		return "", false
	}
	return key, true
}

func (s *server) replayLibraryRescrapePreview(w http.ResponseWriter, key, retryOf, requestDigest string) bool {
	operation, err := s.store.GetOperationByIdempotencyKey(key)
	if errorsIsNotFound(err) {
		return false
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "operation_store_failed", "无法读取重新刮削预览操作")
		return true
	}
	var existing libraryRescrapePreviewInput
	if operation.Kind != "library.rescrape_preview" || operation.RetryOf != retryOf ||
		(retryOf == "" && (json.Unmarshal(operation.Input, &existing) != nil || existing.RequestDigest != requestDigest)) {
		fail(w, http.StatusConflict, "idempotency_conflict", "Idempotency-Key 已用于不同请求")
		return true
	}
	s.acceptLibraryRescrapePreview(w, operation)
	return true
}

func (s *server) enqueueLibraryRescrapePreview(w http.ResponseWriter, key, retryOf string, input libraryRescrapePreviewInput) {
	encoded, err := json.Marshal(input)
	if err != nil {
		fail(w, http.StatusInternalServerError, "operation_store_failed", "无法保存重新刮削预览参数")
		return
	}
	operation, err := s.store.CreateOperation(store.NewOperation{
		Kind:           "library.rescrape_preview",
		MediaKey:       input.Number,
		WorkContextID:  input.WorkContextID,
		RetryOf:        retryOf,
		IdempotencyKey: key,
		Input:          encoded,
		MaxAttempts:    1,
	})
	if err != nil {
		if errors.Is(err, store.ErrIdempotencyConflict) && s.replayLibraryRescrapePreview(w, key, retryOf, input.RequestDigest) {
			return
		}
		fail(w, http.StatusInternalServerError, "operation_store_failed", "无法创建重新刮削预览操作")
		return
	}
	s.acceptLibraryRescrapePreview(w, operation)
}

func (s *server) acceptLibraryRescrapePreview(w http.ResponseWriter, operation domain.Operation) {
	if operation.Status == "pending" {
		go s.executeOperation(operation.ID, operation.Input)
	}
	w.Header().Set("Location", "/api/v1/operations/"+operation.ID)
	write(w, http.StatusAccepted, map[string]any{"operation": operation})
}

func (s *server) retryLibraryRescrapeApply(w http.ResponseWriter, r *http.Request, previous domain.Operation) {
	key, validKey := libraryRescrapeIdempotencyKey(w, r)
	if !validKey || (key != "" && s.replayLibraryRescrapePreview(w, key, previous.ID, "")) {
		return
	}
	var applied libraryRescrapeApplyInput
	if json.Unmarshal(previous.Input, &applied) != nil || applied.PreviewOperationID == "" || applied.Plan.Version == "" {
		fail(w, http.StatusConflict, "operation_not_retryable", "无法读取原重新刮削计划，请检查当前文件后手动重新预览")
		return
	}

	opts := applied.Options
	if previous.Status != "failed" || previous.ErrorCode != "stale_plan" {
		var receipt files.RescrapeReceipt
		if !((previous.Status == "needs_review" && previous.ErrorCode == "partial_success") ||
			(previous.Status == "failed" && previous.ErrorCode == "rescrape_apply_failed")) ||
			json.Unmarshal(previous.Result, &receipt) != nil || receipt.PlanVersion != applied.Plan.Version {
			fail(w, http.StatusConflict, "operation_not_retryable", "此操作缺少可恢复的失败结果，请检查当前文件后手动重新预览")
			return
		}
		failedRoles := make(map[string]bool, 3)
		for _, result := range receipt.Results {
			if result.Status == "failed" {
				failedRoles[result.Role] = true
			}
		}
		opts.IncludeNFO = opts.IncludeNFO && failedRoles["nfo"]
		opts.IncludePoster = opts.IncludePoster && failedRoles["poster"]
		opts.IncludeCover = opts.IncludeCover && failedRoles["landscape"]
		if !opts.IncludeNFO && !opts.IncludePoster && !opts.IncludeCover {
			fail(w, http.StatusConflict, "operation_not_retryable", "没有可重新预览的失败文件项")
			return
		}
	}

	preview, err := s.store.GetOperation(applied.PreviewOperationID)
	if err != nil {
		if errorsIsNotFound(err) {
			fail(w, http.StatusConflict, "preview_invalid", "找不到原重新刮削预览")
		} else {
			fail(w, http.StatusInternalServerError, "operation_store_failed", "无法读取原重新刮削预览")
		}
		return
	}
	var input libraryRescrapePreviewInput
	if preview.Kind != "library.rescrape_preview" || json.Unmarshal(preview.Input, &input) != nil {
		fail(w, http.StatusConflict, "preview_invalid", "无法读取原重新刮削预览参数")
		return
	}
	if err := validateWorkContextIdentity(s.store, previous.WorkContextID, input.Number); err != nil {
		fail(w, http.StatusConflict, "work_context_mismatch", "作品工作台编号已变化或上下文不可用，请刷新工作台后重试")
		return
	}
	if s.opts.Metadata == nil {
		fail(w, http.StatusServiceUnavailable, "metadata_unavailable", "元数据适配器不可用")
		return
	}
	input.Options = opts
	input.WorkContextID = previous.WorkContextID
	input.RequestDigest = ""
	s.enqueueLibraryRescrapePreview(w, key, previous.ID, input)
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
		log.Printf("library rescrape lookup failed (number=%q target=%q adapters=%v http=%d code=%s): %s", input.Number, input.TargetPath, input.Adapters, recorder.Code, code, message)
		return "failed", code, message, files.RescrapePlan{}, rawMetadata
	}

	var parsed metadata.Result
	if err := json.Unmarshal(rawMetadata, &parsed); err != nil {
		log.Printf("library rescrape metadata decode failed (number=%q target=%q): %v", input.Number, input.TargetPath, err)
		return "failed", "lookup_failed", "元数据响应无法解析", files.RescrapePlan{}, rawMetadata
	}
	if input.SelectedCandidate != nil {
		chosen, found := selectRescrapeCandidate(parsed.Outcomes, *input.SelectedCandidate)
		if !found {
			log.Printf("library rescrape selected candidate missing (number=%q target=%q adapter=%s upstream=%q upstream_id=%q)", input.Number, input.TargetPath, input.SelectedCandidate.Adapter, input.SelectedCandidate.Upstream, input.SelectedCandidate.UpstreamID)
			return "failed", "selected_candidate_not_found", "未找到所选候选结果，请重新查询后选择", files.RescrapePlan{}, rawMetadata
		}
		normalized, _ := metadata.Normalize(chosen.Metadata, input.Normalization)
		parsed.Metadata = normalized
		if parsed.Provenance == nil {
			parsed.Provenance = map[string]metadata.Source{}
		}
		parsed.Provenance["title"] = chosen.Source
		parsed.Provenance["number"] = chosen.Source
		if updatedRaw, mErr := json.Marshal(parsed); mErr == nil {
			rawMetadata = updatedRaw
		}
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
		log.Printf("library rescrape preview failed (number=%q target=%q code=%s): %v", input.Number, input.TargetPath, code, planErr)
		return "failed", code, planErr.Error(), files.RescrapePlan{}, nil
	}
	if len(parsed.Differences) > 0 {
		plan.Warnings = append(plan.Warnings, "元数据来源提供了不同的字段值，请核对差异后再确认。")
	} else if parsed.NeedsReview {
		plan.Warnings = append(plan.Warnings, "元数据查询需要核对，请检查来源与预览内容。")
	}

	encoded, err := json.Marshal(libraryRescrapePreviewResult{
		RescrapePlan:   plan,
		Metadata:       parsed.Metadata,
		MetadataResult: rawMetadata,
	})
	if err != nil {
		log.Printf("library rescrape preview encode failed (number=%q target=%q): %v", input.Number, input.TargetPath, err)
		return "failed", "result_encode_failed", "无法保存重新刮削预览结果", files.RescrapePlan{}, nil
	}
	status, code, message := "succeeded", "", ""
	if len(plan.Blockers) > 0 {
		status, code, message = "needs_review", "plan_blocked", "重新刮削预览存在阻断项，请检查目标目录"
	}
	log.Printf("library rescrape preview completed (number=%q target=%q adapters=%v status=%s blockers=%d)", input.Number, input.TargetPath, input.Adapters, status, len(plan.Blockers))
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
		log.Printf("library rescrape apply failed (op=%s number=%q target=%q code=%s): %v", id, input.Options.Identity, input.Options.TargetPath, code, err)
		_ = s.store.FinishOperation(id, "failed", code, message, encoded)
		return
	}
	if receipt.Partial {
		log.Printf("library rescrape apply partial (op=%s number=%q target=%q results=%d)", id, input.Options.Identity, receipt.TargetDirectory, len(receipt.Results))
		_ = s.store.FinishOperation(id, "needs_review", "partial_success", "部分元数据文件已更新，部分图片下载或写入失败（原有图片已保留）", encoded)
		return
	}
	log.Printf("library rescrape apply succeeded (op=%s number=%q target=%q results=%d)", id, input.Options.Identity, receipt.TargetDirectory, len(receipt.Results))
	_ = s.store.FinishOperation(id, "succeeded", "", "", encoded)
}

func selectRescrapeCandidate(outcomes []metadata.Outcome, ref selectedCandidateRef) (metadata.Candidate, bool) {
	for _, out := range outcomes {
		if out.Adapter != ref.Adapter {
			continue
		}
		for _, candidate := range out.Candidates {
			if ref.Upstream != "" && !strings.EqualFold(strings.TrimSpace(candidate.Source.Upstream), ref.Upstream) {
				continue
			}
			if ref.UpstreamID != "" && strings.TrimSpace(candidate.Source.UpstreamID) != ref.UpstreamID {
				continue
			}
			if ref.Number != "" && metadata.NormalizeNumber(candidate.Metadata.Number) != ref.Number {
				continue
			}
			return candidate, true
		}
	}
	return metadata.Candidate{}, false
}
