package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"avda/internal/domain"
	"avda/internal/files"
	"avda/internal/metadata"
	"avda/internal/store"
)

const maxBatchRescrapeItems = 500

type libraryRescrapeBatchItemRequest struct {
	TargetPath string                       `json:"target_path"`
	Number     string                       `json:"number"`
	Overrides  map[string]metadata.Override `json:"overrides,omitempty"`
}

type libraryRescrapeBatchPreviewRequest struct {
	Root          string                            `json:"root"`
	Items         []libraryRescrapeBatchItemRequest `json:"items"`
	Adapters      []string                          `json:"adapters,omitempty"`
	IncludeNFO    *bool                             `json:"include_nfo,omitempty"`
	IncludePoster *bool                             `json:"include_poster,omitempty"`
	IncludeCover  *bool                             `json:"include_cover,omitempty"`
	Concurrency   int                               `json:"concurrency,omitempty"`
}

type libraryRescrapeBatchPreviewInput struct {
	Root          string                            `json:"root"`
	Items         []libraryRescrapeBatchItemRequest `json:"items"`
	Adapters      []string                          `json:"adapters"`
	Normalization metadata.NormalizationRules       `json:"normalization"`
	Output        files.OutputOptions               `json:"output,omitempty"`
	IncludeNFO    bool                              `json:"include_nfo"`
	IncludePoster bool                              `json:"include_poster"`
	IncludeCover  bool                              `json:"include_cover"`
	Concurrency   int                               `json:"concurrency"`
}

type libraryRescrapeBatchApplyRequest struct {
	Confirmed   bool     `json:"confirmed"`
	TargetPaths []string `json:"target_paths,omitempty"`
	Items       []struct {
		TargetPath  string `json:"target_path"`
		PlanVersion string `json:"plan_version,omitempty"`
	} `json:"items,omitempty"`
}

type libraryRescrapeBatchApplyInput struct {
	PreviewOperationID string   `json:"preview_operation_id"`
	TargetPaths        []string `json:"target_paths"`
	Concurrency        int      `json:"concurrency"`
}

func clampBatchConcurrency(value int) int {
	if value <= 0 {
		return 2
	}
	if value > 3 {
		return 3
	}
	return value
}

func normalizeTargetPathKey(targetPath string) string {
	return filepath.ToSlash(filepath.Clean(strings.TrimSpace(targetPath)))
}

func (s *server) createLibraryRescrapeBatchPreviewOperation(w http.ResponseWriter, r *http.Request) {
	if s.opts.Metadata == nil {
		fail(w, http.StatusServiceUnavailable, "metadata_unavailable", "元数据适配器不可用")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 512<<10)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_request", "请求内容或大小不正确")
		return
	}
	var request libraryRescrapeBatchPreviewRequest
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
		fail(w, http.StatusBadRequest, "invalid_request", "批量重新刮削请求参数格式不正确")
		return
	}
	if strings.TrimSpace(request.Root) != "library" {
		fail(w, http.StatusBadRequest, "non_library_path", "只允许对媒体库目录中的已整理作品执行批量重新刮削")
		return
	}
	if len(request.Items) == 0 {
		fail(w, http.StatusBadRequest, "invalid_request", "请至少选择一部作品进行批量重新刮削")
		return
	}
	if len(request.Items) > maxBatchRescrapeItems {
		fail(w, http.StatusBadRequest, "batch_limit_exceeded", fmt.Sprintf("单次批量重新刮削最多支持 %d 部作品", maxBatchRescrapeItems))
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

	includeNFO := request.IncludeNFO == nil || *request.IncludeNFO
	includePoster := request.IncludePoster == nil || *request.IncludePoster
	includeCover := request.IncludeCover == nil || *request.IncludeCover
	if !includeNFO && !includePoster && !includeCover {
		fail(w, http.StatusBadRequest, "invalid_request", "请至少选择一项要更新的元数据文件（NFO、海报或横版图）")
		return
	}

	concurrency := clampBatchConcurrency(request.Concurrency)
	var fileReq files.Request
	files.ApplyProcessingSettings(&fileReq, settings.Processing)

	normalizedItems := make([]libraryRescrapeBatchItemRequest, len(request.Items))
	batchItems := make([]store.NewRescrapeBatchItem, len(request.Items))
	for i, item := range request.Items {
		cleanPath := strings.TrimSpace(item.TargetPath)
		normalizedNum := metadata.NormalizeNumber(item.Number)
		if normalizedNum == "" {
			normalizedNum = strings.TrimSpace(item.Number)
		}
		normalizedItems[i] = libraryRescrapeBatchItemRequest{
			TargetPath: cleanPath,
			Number:     normalizedNum,
			Overrides:  item.Overrides,
		}
		batchItems[i] = store.NewRescrapeBatchItem{
			ItemIndex:  i,
			TargetPath: cleanPath,
			Number:     normalizedNum,
			Status:     "pending",
		}
	}

	input, err := json.Marshal(libraryRescrapeBatchPreviewInput{
		Root:          "library",
		Items:         normalizedItems,
		Adapters:      adapters,
		Normalization: settings.Processing.Normalization,
		Output:        fileReq.Output,
		IncludeNFO:    includeNFO,
		IncludePoster: includePoster,
		IncludeCover:  includeCover,
		Concurrency:   concurrency,
	})
	if err != nil {
		fail(w, http.StatusInternalServerError, "operation_store_failed", "无法保存批量重新刮削预览参数")
		return
	}

	operation, err := s.store.CreateRescrapeBatchOperation(store.NewOperation{
		Kind:        "library.rescrape_batch_preview",
		MediaKey:    fmt.Sprintf("batch:%d", len(batchItems)),
		Input:       input,
		MaxAttempts: 1,
	}, batchItems, "")
	if err != nil {
		fail(w, http.StatusInternalServerError, "operation_store_failed", "无法创建批量重新刮削预览操作")
		return
	}
	go s.executeOperation(operation.ID, operation.Input)
	w.Header().Set("Location", "/api/v1/operations/"+operation.ID)
	write(w, http.StatusAccepted, map[string]any{"operation": operation})
}

func (s *server) createLibraryRescrapeBatchApplyOperation(w http.ResponseWriter, r *http.Request, preview domain.Operation, body []byte) {
	if preview.Status != "succeeded" && preview.Status != "needs_review" {
		fail(w, http.StatusConflict, "preview_not_ready", "批量预览尚未完成或已失败，无法提交应用")
		return
	}
	var req libraryRescrapeBatchApplyRequest
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	decodeErr := decoder.Decode(&req)
	if decodeErr == nil {
		decodeErr = decoder.Decode(&struct{}{})
		if decodeErr == io.EOF {
			decodeErr = nil
		}
	}
	if decodeErr != nil || !req.Confirmed {
		fail(w, http.StatusBadRequest, "confirmation_required", "请确认提交批量重新刮削应用")
		return
	}

	previewItems, err := s.store.ListRescrapeBatchItems(preview.ID)
	if err != nil {
		fail(w, http.StatusInternalServerError, "operation_store_failed", "读取批量预览明细失败")
		return
	}
	if len(previewItems) == 0 {
		fail(w, http.StatusConflict, "preview_invalid", "批量预览没有作品明细，请重新生成预览")
		return
	}

	var previewInput libraryRescrapeBatchPreviewInput
	if err := json.Unmarshal(preview.Input, &previewInput); err != nil {
		fail(w, http.StatusConflict, "preview_invalid", "批量预览参数无法读取，请重新生成预览")
		return
	}

	byPath := make(map[string]domain.RescrapeBatchItem, len(previewItems))
	for _, item := range previewItems {
		byPath[normalizeTargetPathKey(item.TargetPath)] = item
	}

	explicitSelection := len(req.Items) > 0 || len(req.TargetPaths) > 0
	selectedSet := make(map[string]string)
	if explicitSelection {
		for _, path := range req.TargetPaths {
			key := normalizeTargetPathKey(path)
			if key == "" {
				fail(w, http.StatusBadRequest, "invalid_request", "选择的路径不能为空")
				return
			}
			selectedSet[key] = ""
		}
		for _, sel := range req.Items {
			key := normalizeTargetPathKey(sel.TargetPath)
			if key == "" {
				fail(w, http.StatusBadRequest, "invalid_request", "选择的路径不能为空")
				return
			}
			selectedSet[key] = strings.TrimSpace(sel.PlanVersion)
		}
		for key, expectedVersion := range selectedSet {
			item, ok := byPath[key]
			if !ok {
				fail(w, http.StatusBadRequest, "invalid_request", "所选作品不在该批量预览范围内："+key)
				return
			}
			if item.Status != "succeeded" || len(item.Blockers) > 0 || item.PlanVersion == "" {
				fail(w, http.StatusConflict, "preview_not_ready", "所选作品未通过预览或存在阻断项："+item.TargetPath)
				return
			}
			if expectedVersion != "" && expectedVersion != item.PlanVersion {
				fail(w, http.StatusConflict, "stale_plan", "所选作品预览版本已变化："+item.TargetPath)
				return
			}
		}
	}

	applyItems := make([]store.NewRescrapeBatchItem, 0, len(previewItems))
	selectedPaths := make([]string, 0, len(previewItems))
	selectionPairs := make([]string, 0, len(previewItems))
	eligibleCount := 0

	for _, item := range previewItems {
		key := normalizeTargetPathKey(item.TargetPath)
		if explicitSelection {
			if _, ok := selectedSet[key]; !ok {
				continue
			}
		}
		if item.Status == "succeeded" && len(item.Blockers) == 0 && item.PlanVersion != "" {
			eligibleCount++
			selectedPaths = append(selectedPaths, item.TargetPath)
			selectionPairs = append(selectionPairs, key+":"+item.PlanVersion)
			applyItems = append(applyItems, store.NewRescrapeBatchItem{
				ItemIndex:     item.ItemIndex,
				TargetPath:    item.TargetPath,
				Number:        item.Number,
				Status:        "pending",
				PlanVersion:   item.PlanVersion,
				PreviewResult: item.PreviewResult,
				ApplyStatus:   "pending",
			})
		} else if !explicitSelection {
			applyItems = append(applyItems, store.NewRescrapeBatchItem{
				ItemIndex:         item.ItemIndex,
				TargetPath:        item.TargetPath,
				Number:            item.Number,
				Status:            "skipped",
				PlanVersion:       item.PlanVersion,
				ErrorCode:         item.ErrorCode,
				ErrorMessage:      item.ErrorMessage,
				Warnings:          item.Warnings,
				Blockers:          item.Blockers,
				PreviewResult:     item.PreviewResult,
				ApplyStatus:       "skipped",
				ApplyErrorCode:    "preview_not_ready",
				ApplyErrorMessage: "预览未成功或存在阻断项，已跳过应用",
			})
		}
	}

	if eligibleCount == 0 {
		fail(w, http.StatusConflict, "no_eligible_items", "没有可应用的成功预览作品")
		return
	}

	sort.Strings(selectionPairs)
	sum := sha256.Sum256([]byte(strings.Join(selectionPairs, "\n")))
	selectionDigest := hex.EncodeToString(sum[:])[:16]
	idempotencyKey := "library.rescrape_batch_apply:" + preview.ID + ":" + selectionDigest

	inputJSON, err := json.Marshal(libraryRescrapeBatchApplyInput{
		PreviewOperationID: preview.ID,
		TargetPaths:        selectedPaths,
		Concurrency:        clampBatchConcurrency(previewInput.Concurrency),
	})
	if err != nil {
		fail(w, http.StatusInternalServerError, "operation_store_failed", "无法保存批量应用参数")
		return
	}

	operation, err := s.store.CreateRescrapeBatchOperation(store.NewOperation{
		Kind:           "library.rescrape_batch_apply",
		MediaKey:       fmt.Sprintf("batch:%d", eligibleCount),
		GroupID:        preview.ID,
		IdempotencyKey: idempotencyKey,
		Input:          inputJSON,
		MaxAttempts:    1,
	}, applyItems, preview.ID)
	if err != nil {
		if errors.Is(err, store.ErrIdempotencyConflict) {
			fail(w, http.StatusConflict, "apply_already_exists", "该批量预览选择已存在提交记录，请查看对应操作状态")
			return
		}
		fail(w, http.StatusInternalServerError, "operation_store_failed", "无法创建批量应用操作")
		return
	}
	if operation.Status == "pending" {
		go s.executeOperation(operation.ID, operation.Input)
	}
	w.Header().Set("Location", "/api/v1/operations/"+operation.ID)
	write(w, http.StatusAccepted, map[string]any{"operation": operation})
}

func (s *server) executeLibraryRescrapeBatchPreviewOperation(parent context.Context, id string, inputJSON []byte) {
	if !s.acquireOperationSlot(parent) {
		return
	}
	defer func() { <-s.operationSlots }()
	if err := s.store.StartOperation(id); err != nil {
		return
	}

	var input libraryRescrapeBatchPreviewInput
	if err := json.Unmarshal(inputJSON, &input); err != nil {
		_ = s.store.FinishOperation(id, "failed", "invalid_input", "批量重新刮削参数无法读取", nil)
		return
	}
	items, err := s.store.ListRescrapeBatchItems(id)
	if err != nil {
		_ = s.store.FinishOperation(id, "failed", "operation_store_failed", "无法读取批量任务明细", nil)
		return
	}

	pending := make([]domain.RescrapeBatchItem, 0, len(items))
	for _, item := range items {
		if item.Status == "pending" {
			pending = append(pending, item)
		}
	}

	concurrency := clampBatchConcurrency(input.Concurrency)
	cfg := s.currentFileConfig()
	jobs := make(chan domain.RescrapeBatchItem)
	var wg sync.WaitGroup

	for worker := 0; worker < concurrency; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range jobs {
				if parent.Err() != nil {
					return
				}
				if err := s.store.SetRescrapeBatchItemRunning(id, item.ItemIndex, false); err != nil {
					continue
				}
				var overrides map[string]metadata.Override
				if item.ItemIndex >= 0 && item.ItemIndex < len(input.Items) {
					overrides = input.Items[item.ItemIndex].Overrides
				}
				if err := metadata.ValidateQuery(metadata.MetadataQuery{MediaType: "jav", Number: item.Number}); err != nil {
					_ = s.store.FinishRescrapeBatchItemPreview(id, item.ItemIndex, "failed", "", "invalid_number", "请提供有效的作品编号", nil, nil, nil)
					continue
				}
				validatedPath, dirErr := files.ValidateLibraryWorkDir(cfg, item.TargetPath)
				if dirErr != nil {
					code := "non_library_path"
					if errors.Is(dirErr, files.ErrLibraryDirNotFound) {
						code = "library_directory_not_found"
					}
					_ = s.store.FinishRescrapeBatchItemPreview(id, item.ItemIndex, "failed", "", code, dirErr.Error(), nil, nil, nil)
					continue
				}
				itemInput := libraryRescrapePreviewInput{
					Root:          "library",
					TargetPath:    validatedPath,
					Number:        item.Number,
					Adapters:      input.Adapters,
					Overrides:     overrides,
					Normalization: input.Normalization,
					Options: files.RescrapeOptions{
						TargetPath:    validatedPath,
						Identity:      item.Number,
						IncludeNFO:    input.IncludeNFO,
						IncludePoster: input.IncludePoster,
						IncludeCover:  input.IncludeCover,
						Output:        input.Output,
					},
				}
				status, code, message, plan, encoded := s.runLibraryRescrapePreviewItem(parent, cfg, itemInput)
				_ = s.store.FinishRescrapeBatchItemPreview(id, item.ItemIndex, status, plan.Version, code, message, plan.Warnings, plan.Blockers, encoded)
			}
		}()
	}

dispatchLoop:
	for _, item := range pending {
		select {
		case <-parent.Done():
			break dispatchLoop
		case jobs <- item:
		}
	}
	close(jobs)
	wg.Wait()

	summary, sumErr := s.store.ComputeRescrapeBatchSummary(id, "")
	if sumErr != nil {
		_ = s.store.FinishOperation(id, "failed", "operation_store_failed", "无法汇总批量预览结果", nil)
		return
	}
	encodedSummary, _ := json.Marshal(summary)
	if parent.Err() != nil {
		_ = s.store.FinishOperation(id, "cancelled", "cancelled", "批量重新刮削预览已中止", encodedSummary)
		return
	}
	if summary.Failed > 0 || summary.NeedsReview > 0 {
		_ = s.store.FinishOperation(id, "needs_review", "batch_partial_review", "批量预览已完成，部分作品失败或存在阻断项", encodedSummary)
		return
	}
	_ = s.store.FinishOperation(id, "succeeded", "", "", encodedSummary)
}

func (s *server) executeLibraryRescrapeBatchApplyOperation(parent context.Context, id string, inputJSON []byte) {
	if !s.acquireOperationSlot(parent) {
		return
	}
	defer func() { <-s.operationSlots }()
	if err := s.store.StartOperation(id); err != nil {
		return
	}

	var input libraryRescrapeBatchApplyInput
	if err := json.Unmarshal(inputJSON, &input); err != nil || input.PreviewOperationID == "" {
		_ = s.store.FinishOperation(id, "failed", "invalid_input", "批量应用参数无法读取", nil)
		return
	}
	items, err := s.store.ListRescrapeBatchItems(id)
	if err != nil {
		_ = s.store.FinishOperation(id, "failed", "operation_store_failed", "无法读取批量应用明细", nil)
		return
	}
	previewOp, err := s.store.GetOperation(input.PreviewOperationID)
	if err != nil {
		_ = s.store.FinishOperation(id, "failed", "preview_invalid", "无法读取关联的批量预览记录", nil)
		return
	}
	var previewInput libraryRescrapeBatchPreviewInput
	if err := json.Unmarshal(previewOp.Input, &previewInput); err != nil {
		_ = s.store.FinishOperation(id, "failed", "preview_invalid", "无法读取关联的批量预览设置", nil)
		return
	}

	pending := make([]domain.RescrapeBatchItem, 0, len(items))
	for _, item := range items {
		if item.Status == "pending" {
			pending = append(pending, item)
		}
	}

	concurrency := clampBatchConcurrency(input.Concurrency)
	cfg := s.currentFileConfig()
	jobs := make(chan domain.RescrapeBatchItem)
	var wg sync.WaitGroup

	for worker := 0; worker < concurrency; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range jobs {
				if parent.Err() != nil {
					return
				}
				if err := s.store.SetRescrapeBatchItemRunning(id, item.ItemIndex, true); err != nil {
					continue
				}
				var previewResult libraryRescrapePreviewResult
				if err := json.Unmarshal(item.PreviewResult, &previewResult); err != nil || previewResult.Version == "" {
					_ = s.store.FinishRescrapeBatchItemApply(id, item.ItemIndex, "failed", "failed", "preview_invalid", "作品预览快照无法读取", nil)
					continue
				}
				opts := files.RescrapeOptions{
					TargetPath:    item.TargetPath,
					Identity:      item.Number,
					IncludeNFO:    previewInput.IncludeNFO,
					IncludePoster: previewInput.IncludePoster,
					IncludeCover:  previewInput.IncludeCover,
					Output:        previewInput.Output,
				}
				ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
				receipt, applyErr := files.ApplyLibraryRescrape(ctx, cfg, opts, previewResult.RescrapePlan, fmt.Sprintf("%s-%d", id, item.ItemIndex), previewResult.Metadata, s.opts.RescrapeImageDownloader)
				cancel()
				var encodedReceipt json.RawMessage
				if len(receipt.Results) > 0 || receipt.TargetDirectory != "" {
					if raw, mErr := json.Marshal(receipt); mErr == nil {
						encodedReceipt = raw
					}
				}
				if applyErr != nil {
					code, message := "rescrape_apply_failed", applyErr.Error()
					switch {
					case errors.Is(applyErr, files.ErrStalePlan):
						code, message = "stale_plan", "目标目录或文件在预览后发生并发修改；未覆盖任何文件，请重新预览"
					case errors.Is(applyErr, files.ErrBlockedPlan):
						code, message = "blocked_plan", "重新刮削预览存在阻断项；未修改任何文件"
					case errors.Is(applyErr, files.ErrLibraryDirNotFound):
						code, message = "library_directory_not_found", "媒体库作品目录不存在"
					case errors.Is(applyErr, files.ErrNonLibraryPath):
						code, message = "non_library_path", "只允许更新媒体库目录中的作品"
					case ctx.Err() != nil:
						message = "重新刮削更新超时或已取消"
					}
					_ = s.store.FinishRescrapeBatchItemApply(id, item.ItemIndex, "failed", "failed", code, message, encodedReceipt)
					continue
				}
				if receipt.Partial {
					_ = s.store.FinishRescrapeBatchItemApply(id, item.ItemIndex, "needs_review", "saved", "partial_success", "部分元数据文件已更新，部分图片下载或写入失败（原有图片已保留）", encodedReceipt)
					continue
				}
				applyStatus := "unchanged"
				for _, res := range receipt.Results {
					if res.Status == "saved" {
						applyStatus = "saved"
						break
					}
				}
				_ = s.store.FinishRescrapeBatchItemApply(id, item.ItemIndex, "succeeded", applyStatus, "", "", encodedReceipt)
			}
		}()
	}

applyDispatchLoop:
	for _, item := range pending {
		select {
		case <-parent.Done():
			break applyDispatchLoop
		case jobs <- item:
		}
	}
	close(jobs)
	wg.Wait()

	summary, sumErr := s.store.ComputeRescrapeBatchSummary(id, input.PreviewOperationID)
	if sumErr != nil {
		_ = s.store.FinishOperation(id, "failed", "operation_store_failed", "无法汇总批量应用结果", nil)
		return
	}
	encodedSummary, _ := json.Marshal(summary)
	if parent.Err() != nil {
		_ = s.store.FinishOperation(id, "cancelled", "cancelled", "批量重新刮削应用已中止", encodedSummary)
		return
	}
	if summary.Failed > 0 || summary.NeedsReview > 0 {
		_ = s.store.FinishOperation(id, "needs_review", "batch_partial_apply", "批量应用已完成，部分作品失败或需要核对", encodedSummary)
		return
	}
	_ = s.store.FinishOperation(id, "succeeded", "", "", encodedSummary)
}
