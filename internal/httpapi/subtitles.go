package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"avda/internal/files"
	"avda/internal/integrations/subtitlecat"
	"avda/internal/metadata"
	"avda/internal/store"
)

type subtitleDownloadInput struct {
	WorkContextID string `json:"work_context_id,omitempty"`
	Number        string `json:"number"`
	Root          string `json:"root"`
	VideoPath     string `json:"video_path"`
	CandidateID   string `json:"candidate_id"`
	Language      string `json:"language"`
}

type subtitleDownloadResult struct {
	Provider       string `json:"provider"`
	Number         string `json:"number"`
	Root           string `json:"root"`
	VideoPath      string `json:"video_path"`
	SubtitlePath   string `json:"subtitle_path"`
	Language       string `json:"language"`
	Size           int64  `json:"size"`
	SHA256         string `json:"sha256"`
	SourceURL      string `json:"source_url"`
	AlreadyPresent bool   `json:"already_present,omitempty"`
}

type workflowSubtitleSearchInput struct {
	Number    string `json:"number"`
	Root      string `json:"root"`
	VideoPath string `json:"video_path"`
}

type workflowSubtitleSearchResult struct {
	Number     string `json:"number"`
	Root       string `json:"root"`
	VideoPath  string `json:"video_path"`
	Skipped    bool   `json:"skipped,omitempty"`
	SkipReason string `json:"skip_reason,omitempty"`
	subtitlecat.SearchResult
}

func (s *server) createWorkflowSubtitleDownload(w http.ResponseWriter, r *http.Request) {
	if s.opts.Subtitles == nil {
		fail(w, http.StatusServiceUnavailable, "subtitle_provider_unavailable", "字幕来源当前不可用")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var request struct {
		SubtitleID string `json:"subtitle_id"`
		Language   string `json:"language"`
	}
	if !decodeSubtitleRequest(w, r, &request) {
		return
	}
	if request.SubtitleID == "" || len(request.SubtitleID) > 2048 || !subtitlecat.ValidLanguage(request.Language) {
		fail(w, http.StatusBadRequest, "invalid_subtitle_download", "请检查字幕候选和语言")
		return
	}
	workflowID, runID, candidateID := r.PathValue("id"), r.PathValue("runID"), r.PathValue("candidateID")
	run, err := s.store.GetWorkflowRun(runID)
	if err != nil || run.WorkflowID != workflowID {
		fail(w, http.StatusNotFound, "not_found", "工作流运行记录不存在")
		return
	}
	candidate, err := s.store.GetWorkflowCandidate(candidateID)
	if err != nil || candidate.RunID != run.ID || candidate.WorkflowID != workflowID {
		fail(w, http.StatusNotFound, "not_found", "工作流候选不存在")
		return
	}
	workflow, err := s.store.GetWorkflowVersion(run.WorkflowID, run.WorkflowVersion)
	if err != nil {
		writeWorkflowError(w, err, "读取运行所用工作流版本失败")
		return
	}
	hasSubtitleStep := false
	for _, step := range workflow.Steps {
		if step.Kind == "subtitles.search" {
			hasSubtitleStep = true
			break
		}
	}
	if !hasSubtitleStep {
		fail(w, http.StatusConflict, "subtitle_step_missing", "此工作流版本没有字幕搜索步骤")
		return
	}
	searchOperation, found, err := s.store.LatestWorkflowOperationForCandidate(candidate.ID, "subtitles.search")
	if err != nil || !found || searchOperation.Status != "succeeded" {
		fail(w, http.StatusConflict, "subtitle_search_missing", "此候选还没有成功完成字幕搜索")
		return
	}
	var input workflowSubtitleSearchInput
	var result workflowSubtitleSearchResult
	if json.Unmarshal(searchOperation.Input, &input) != nil || json.Unmarshal(searchOperation.Result, &result) != nil || result.Skipped || result.Number != input.Number || result.Root != input.Root || result.VideoPath != input.VideoPath || metadata.NormalizeNumber(input.Number) != metadata.NormalizeNumber(candidate.Identity) {
		fail(w, http.StatusConflict, "subtitle_search_unavailable", "字幕搜索结果已跳过或无法与候选文件核对")
		return
	}
	selected := false
	for _, item := range result.Items {
		if item.ID != request.SubtitleID {
			continue
		}
		for _, language := range item.Languages {
			if language.Code == request.Language && subtitlecat.ValidLanguage(language.Code) {
				selected = true
				break
			}
		}
	}
	if !selected {
		fail(w, http.StatusBadRequest, "subtitle_candidate_mismatch", "所选字幕候选不属于本次搜索结果或不支持此语言")
		return
	}
	if err := files.ValidateVideoPath(s.currentFileConfig(), input.Root, input.VideoPath); err != nil {
		fail(w, http.StatusConflict, "subtitle_video_unavailable", "字幕对应的视频路径当前不可用，请检查媒体目录")
		return
	}
	downloadInput := subtitleDownloadInput{
		Number: input.Number, Root: input.Root, VideoPath: input.VideoPath,
		CandidateID: request.SubtitleID, Language: request.Language,
	}
	encoded, err := json.Marshal(downloadInput)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_subtitle_download", "字幕下载参数无效")
		return
	}
	sum := sha256.Sum256([]byte(request.SubtitleID + "\x00" + request.Language))
	idempotencyKey := fmt.Sprintf("workflow-subtitle:%s:%s", searchOperation.ID, hex.EncodeToString(sum[:]))
	operation, err := s.store.CreateOperation(store.NewOperation{
		Kind: "subtitles.download", MediaKey: input.Number, WorkflowCandidateID: candidate.ID, GroupID: candidate.ID,
		IdempotencyKey: idempotencyKey, Input: encoded, MaxAttempts: 1,
	})
	if err != nil {
		if errors.Is(err, store.ErrIdempotencyConflict) {
			fail(w, http.StatusConflict, "idempotency_conflict", "此字幕下载操作编号已用于不同请求")
			return
		}
		fail(w, http.StatusInternalServerError, "operation_store_failed", "无法保存字幕下载操作")
		return
	}
	go s.executeOperation(operation.ID, operation.Input)
	w.Header().Set("Location", "/api/v1/operations/"+operation.ID)
	write(w, http.StatusAccepted, map[string]any{"operation": operation})
}

func (s *server) searchSubtitles(w http.ResponseWriter, r *http.Request) {
	if s.opts.Subtitles == nil {
		fail(w, http.StatusServiceUnavailable, "subtitle_provider_unavailable", "字幕来源当前不可用")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var request struct {
		Number string `json:"number"`
	}
	if !decodeSubtitleRequest(w, r, &request) {
		return
	}
	number := metadata.NormalizeNumber(request.Number)
	if err := metadata.ValidateQuery(metadata.MetadataQuery{MediaType: "jav", Number: number}); err != nil {
		fail(w, http.StatusBadRequest, "invalid_number", "请提供格式正确的作品番号")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	result, err := s.opts.Subtitles.Search(ctx, number)
	if err != nil {
		status := http.StatusBadGateway
		if r.Context().Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			status = http.StatusGatewayTimeout
		}
		fail(w, status, "subtitle_search_failed", err.Error())
		return
	}
	write(w, http.StatusOK, result)
}

func (s *server) createSubtitleDownloadOperation(w http.ResponseWriter, r *http.Request) {
	if s.opts.Subtitles == nil {
		fail(w, http.StatusServiceUnavailable, "subtitle_provider_unavailable", "字幕来源当前不可用")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var input subtitleDownloadInput
	if !decodeSubtitleRequest(w, r, &input) {
		return
	}
	input.Number = metadata.NormalizeNumber(input.Number)
	input.VideoPath = strings.TrimSpace(input.VideoPath)
	if err := metadata.ValidateQuery(metadata.MetadataQuery{MediaType: "jav", Number: input.Number}); err != nil || len(input.VideoPath) == 0 || len(input.VideoPath) > 4096 || len(input.CandidateID) == 0 || len(input.CandidateID) > 2048 || !subtitlecat.ValidLanguage(input.Language) {
		fail(w, http.StatusBadRequest, "invalid_subtitle_download", "请检查番号、视频路径和字幕候选")
		return
	}
	if err := validateWorkContextIdentity(s.store, input.WorkContextID, input.Number); err != nil {
		fail(w, http.StatusConflict, "work_context_mismatch", "作品工作台编号已变化或上下文不可用，请刷新工作台后重试")
		return
	}
	if err := files.ValidateVideoPath(s.currentFileConfig(), input.Root, input.VideoPath); err != nil {
		fail(w, http.StatusBadRequest, "invalid_video_path", err.Error())
		return
	}
	encoded, err := json.Marshal(input)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_subtitle_download", "字幕下载参数无效")
		return
	}
	idempotencyKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if len(idempotencyKey) > 256 {
		fail(w, http.StatusBadRequest, "invalid_idempotency_key", "Idempotency-Key 太长")
		return
	}
	operation, err := s.store.CreateOperation(store.NewOperation{
		Kind: "subtitles.download", MediaKey: input.Number, WorkContextID: input.WorkContextID, IdempotencyKey: idempotencyKey,
		Input: encoded, MaxAttempts: 1,
	})
	if err != nil {
		if errors.Is(err, store.ErrIdempotencyConflict) {
			fail(w, http.StatusConflict, "idempotency_conflict", "Idempotency-Key 已用于不同请求")
			return
		}
		fail(w, http.StatusInternalServerError, "operation_store_failed", "无法保存字幕下载操作")
		return
	}
	go s.executeOperation(operation.ID, operation.Input)
	w.Header().Set("Location", "/api/v1/operations/"+operation.ID)
	write(w, http.StatusAccepted, map[string]any{"operation": operation})
}

func (s *server) executeSubtitleDownloadOperation(parent context.Context, id string, inputJSON []byte) {
	if !s.acquireOperationSlot(parent) {
		return
	}
	defer func() { <-s.operationSlots }()
	if err := s.store.StartOperation(id); err != nil {
		return
	}
	var input subtitleDownloadInput
	if err := json.Unmarshal(inputJSON, &input); err != nil {
		_ = s.store.FinishOperation(id, "failed", "invalid_input", "字幕下载操作参数无法读取", nil)
		return
	}
	if s.opts.Subtitles == nil {
		_ = s.store.FinishOperation(id, "failed", "subtitle_provider_unavailable", "字幕来源当前不可用", nil)
		return
	}
	ctx, cancel := context.WithTimeout(parent, 70*time.Second)
	defer cancel()
	download, err := s.opts.Subtitles.Download(ctx, input.Number, input.CandidateID, input.Language)
	if err != nil {
		code, message := "subtitle_source_failed", err.Error()
		if ctx.Err() != nil {
			message = "字幕来源请求超时或已取消；可重新搜索后重试"
		}
		_ = s.store.FinishOperation(id, "failed", code, message, nil)
		return
	}
	if err := ctx.Err(); err != nil {
		_ = s.store.FinishOperation(id, "failed", "subtitle_download_cancelled", "字幕下载已取消；请检查目标目录后重试", nil)
		return
	}
	receipt, err := files.WriteSubtitleSidecar(ctx, s.currentFileConfig(), input.Root, input.VideoPath, download.Language, id, download.Data)
	if err != nil {
		code, message := "subtitle_write_failed", err.Error()
		if errors.Is(err, files.ErrSidecarExists) {
			code, message = "subtitle_target_exists", "同语言字幕文件已存在且内容不同；AVDA 没有覆盖它，请先检查目录中的字幕"
		} else if ctx.Err() != nil {
			message = "字幕写入已取消；请检查目标目录后再决定是否重试"
		}
		_ = s.store.FinishOperation(id, "failed", code, message, nil)
		return
	}
	result := subtitleDownloadResult{
		Provider: "SubtitleCat", Number: input.Number, Root: receipt.Root, VideoPath: receipt.VideoPath,
		SubtitlePath: receipt.SubtitlePath, Language: receipt.Language, Size: receipt.Size,
		SHA256: receipt.SHA256, SourceURL: download.SourceURL, AlreadyPresent: receipt.AlreadyPresent,
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		_ = s.store.FinishOperation(id, "failed", "subtitle_result_failed", "字幕已写入，但无法保存结果；请检查目标文件", nil)
		return
	}
	_ = s.store.FinishOperation(id, "succeeded", "", "", encoded)
}

func decodeSubtitleRequest(w http.ResponseWriter, r *http.Request, target any) bool {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		fail(w, http.StatusBadRequest, "invalid_request", "请求内容或大小不正确")
		return false
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		fail(w, http.StatusBadRequest, "invalid_request", "请求内容必须是单个 JSON 对象")
		return false
	}
	return true
}
