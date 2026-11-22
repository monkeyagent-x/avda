package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"avda/internal/domain"
	"avda/internal/files"
	"avda/internal/metadata"
	"avda/internal/store"
	"avda/internal/workflowscan"
)

type resolveWorkContextRequest struct {
	Identity    string `json:"identity"`
	Title       string `json:"title"`
	Source      string `json:"source"`
	SourceID    string `json:"source_id"`
	Root        string `json:"root"`
	Path        string `json:"path"`
	PathKind    string `json:"path_kind"`
	CandidateID string `json:"candidate_id"`
}

func (s *server) resolveWorkContext(w http.ResponseWriter, r *http.Request) {
	var input resolveWorkContextRequest
	if !decode(w, r, &input) {
		return
	}
	input.Identity = strings.TrimSpace(input.Identity)
	input.Title = strings.TrimSpace(input.Title)
	input.Source = strings.TrimSpace(input.Source)
	input.SourceID = strings.TrimSpace(input.SourceID)
	input.Root = strings.TrimSpace(input.Root)
	input.Path = strings.TrimSpace(input.Path)
	input.PathKind = strings.TrimSpace(input.PathKind)
	input.CandidateID = strings.TrimSpace(input.CandidateID)
	if !validWorkContextInput(input) {
		fail(w, http.StatusBadRequest, "invalid_work_context", "作品上下文信息无效；请检查编号、来源和根目录内相对路径")
		return
	}
	s.enrichJellyfinInput(r.Context(), &input)
	work, err := s.store.ResolveWorkContext(store.WorkContextInput{Identity: input.Identity, Title: input.Title, Source: input.Source, SourceID: input.SourceID, RootKey: input.Root, SourcePath: input.Path, PathKind: input.PathKind, Candidate: input.CandidateID})
	if err != nil {
		fail(w, http.StatusInternalServerError, "work_context_failed", "无法保存作品上下文，请稍后重试")
		return
	}
	write(w, http.StatusOK, map[string]any{"work": work})
}

func (s *server) getWorkContext(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if !validWorkID(id) {
		fail(w, http.StatusBadRequest, "invalid_work_id", "作品上下文编号无效")
		return
	}
	work, err := s.store.GetWorkContext(id)
	if err == sql.ErrNoRows {
		fail(w, http.StatusNotFound, "work_not_found", "没有找到此作品上下文")
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "work_context_failed", "无法读取作品上下文，请稍后重试")
		return
	}
	work = s.enrichJellyfinWorkContext(r.Context(), work)
	write(w, http.StatusOK, map[string]any{"work": work})
}

func (s *server) enrichJellyfinInput(ctx context.Context, input *resolveWorkContextRequest) {
	if input == nil || input.Source != "jellyfin" {
		return
	}
	if input.Identity == "" {
		input.Identity = workflowscan.ExtractJAVNumberFromPath(input.Path)
		if input.Identity == "" {
			input.Identity = workflowscan.ExtractJAVNumberFromPath(input.Title)
		}
	}
	if input.SourceID == "" || input.Root != "" && input.Path != "" {
		return
	}
	reader := s.mediaServer()
	if reader == nil {
		return
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	mediaPath, err := reader.ItemPath(lookupCtx, input.SourceID)
	if err != nil {
		return
	}
	root, relative, kind, ok := files.ConfiguredMediaReference(s.currentFileConfig(), mediaPath)
	if !ok {
		return
	}
	input.Root, input.Path, input.PathKind = root, relative, kind
	if input.Identity == "" {
		input.Identity = workflowscan.ExtractJAVNumberFromPath(relative)
	}
}

func (s *server) enrichJellyfinWorkContext(ctx context.Context, work domain.WorkContext) domain.WorkContext {
	if work.Source != "jellyfin" || work.SourceID == "" {
		return work
	}
	input := resolveWorkContextRequest{Identity: work.Identity, Title: work.Title, Source: work.Source, SourceID: work.SourceID, Root: work.RootKey, Path: work.SourcePath, PathKind: work.PathKind}
	s.enrichJellyfinInput(ctx, &input)
	if input.Identity == work.Identity && (input.Root == "" || input.Path == "") {
		return work
	}
	updated, err := s.store.EnrichWorkContextFromSource(work.ID, input.Identity, input.Root, input.Path, input.PathKind)
	if err != nil {
		return work
	}
	return updated
}

func (s *server) listWorkContextOperations(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if !validWorkID(id) {
		fail(w, http.StatusBadRequest, "invalid_work_id", "作品上下文编号无效")
		return
	}
	if _, err := s.store.GetWorkContext(id); err == sql.ErrNoRows {
		fail(w, http.StatusNotFound, "work_not_found", "没有找到此作品上下文")
		return
	} else if err != nil {
		fail(w, http.StatusInternalServerError, "work_context_failed", "无法读取作品上下文，请稍后重试")
		return
	}
	items, err := s.store.ListWorkContextOperations(id, 200)
	if err != nil {
		fail(w, http.StatusInternalServerError, "operation_store_failed", "读取作品操作记录失败")
		return
	}
	write(w, http.StatusOK, map[string]any{"items": items})
}

func (s *server) listWorkContextCandidates(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if !validWorkID(id) {
		fail(w, http.StatusBadRequest, "invalid_work_id", "作品上下文编号无效")
		return
	}
	if _, err := s.store.GetWorkContext(id); err == sql.ErrNoRows {
		fail(w, http.StatusNotFound, "work_not_found", "没有找到此作品上下文")
		return
	} else if err != nil {
		fail(w, http.StatusInternalServerError, "work_context_failed", "无法读取作品上下文，请稍后重试")
		return
	}
	items, err := s.store.ListWorkContextCandidates(id)
	if err != nil {
		fail(w, http.StatusInternalServerError, "work_context_failed", "无法读取关联的流程候选")
		return
	}
	write(w, http.StatusOK, map[string]any{"candidate_ids": items})
}

func (s *server) listWorkContextReferences(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if !validWorkID(id) {
		fail(w, http.StatusBadRequest, "invalid_work_id", "作品上下文编号无效")
		return
	}
	if _, err := s.store.GetWorkContext(id); err == sql.ErrNoRows {
		fail(w, http.StatusNotFound, "work_not_found", "没有找到此作品上下文")
		return
	} else if err != nil {
		fail(w, http.StatusInternalServerError, "work_context_failed", "无法读取作品上下文，请稍后重试")
		return
	}
	files, err := s.store.ListWorkContextFiles(id)
	if err != nil {
		fail(w, http.StatusInternalServerError, "work_context_failed", "无法读取关联文件位置")
		return
	}
	sources, err := s.store.ListWorkContextSources(id)
	if err != nil {
		fail(w, http.StatusInternalServerError, "work_context_failed", "无法读取关联来源")
		return
	}
	candidates, err := s.store.ListWorkContextCandidates(id)
	if err != nil {
		fail(w, http.StatusInternalServerError, "work_context_failed", "无法读取关联流程候选")
		return
	}
	sidecars, err := s.store.ListWorkContextSidecars(id)
	if err != nil {
		fail(w, http.StatusInternalServerError, "work_context_failed", "无法读取已确认的侧车归属")
		return
	}
	write(w, http.StatusOK, map[string]any{"files": files, "sources": sources, "candidate_ids": candidates, "sidecars": sidecars})
}

func (s *server) unlinkWorkContextFile(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	root := strings.TrimSpace(r.URL.Query().Get("root"))
	filePath := strings.TrimSpace(r.URL.Query().Get("path"))
	videoPath := strings.TrimSpace(r.URL.Query().Get("video_path"))
	if !validWorkID(id) || !validSidecarReference(root, filePath, videoPath) {
		fail(w, http.StatusBadRequest, "invalid_file_reference", "关联文件位置无效")
		return
	}
	if _, err := s.store.GetWorkContext(id); err == sql.ErrNoRows {
		fail(w, http.StatusNotFound, "work_not_found", "没有找到此作品上下文")
		return
	} else if err != nil {
		fail(w, http.StatusInternalServerError, "work_context_failed", "无法读取作品上下文，请稍后重试")
		return
	}
	if err := s.store.UnlinkWorkContextSidecar(id, root, filePath, videoPath); err != nil {
		fail(w, http.StatusInternalServerError, "file_reference_failed", "无法取消文件关联，请稍后重试")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) linkWorkContextFile(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if !validWorkID(id) {
		fail(w, http.StatusBadRequest, "invalid_work_id", "作品上下文编号无效")
		return
	}
	var input struct {
		Root      string `json:"root"`
		Path      string `json:"path"`
		PathKind  string `json:"path_kind"`
		VideoPath string `json:"video_path"`
	}
	if !decode(w, r, &input) {
		return
	}
	input.Root = strings.TrimSpace(input.Root)
	input.Path = strings.TrimSpace(input.Path)
	input.PathKind = strings.TrimSpace(input.PathKind)
	input.VideoPath = strings.TrimSpace(input.VideoPath)
	if !validSidecarReference(input.Root, input.Path, input.VideoPath) || !validSidecarKind(input.Path, input.PathKind) {
		fail(w, http.StatusBadRequest, "invalid_file_reference", "关联文件位置无效")
		return
	}
	if _, err := s.store.GetWorkContext(id); err == sql.ErrNoRows {
		fail(w, http.StatusNotFound, "work_not_found", "没有找到此作品上下文")
		return
	} else if err != nil {
		fail(w, http.StatusInternalServerError, "work_context_failed", "无法读取作品上下文，请稍后重试")
		return
	}
	if err := s.store.LinkWorkContextSidecar(id, input.Root, input.Path, input.VideoPath, input.PathKind); err != nil {
		fail(w, http.StatusInternalServerError, "file_reference_failed", "无法关联文件，请稍后重试")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func validSidecarReference(root, sidecarPath, videoPath string) bool {
	if !validWorkContextInput(resolveWorkContextRequest{Identity: "association", Root: root, Path: sidecarPath}) ||
		!validWorkContextInput(resolveWorkContextRequest{Identity: "association", Root: root, Path: videoPath}) ||
		sidecarPath == videoPath || path.Dir(sidecarPath) != path.Dir(videoPath) {
		return false
	}
	switch strings.ToLower(path.Ext(videoPath)) {
	case ".mp4", ".mkv", ".avi", ".mov", ".wmv", ".m4v", ".ts", ".strm":
		return true
	default:
		return false
	}
}

func validSidecarKind(sidecarPath, kind string) bool {
	ext := strings.ToLower(path.Ext(sidecarPath))
	switch kind {
	case "nfo":
		return ext == ".nfo"
	case "image":
		return ext == ".jpg" || ext == ".jpeg" || ext == ".png" || ext == ".gif" || ext == ".webp"
	case "subtitle":
		return ext == ".srt" || ext == ".ass" || ext == ".ssa" || ext == ".vtt" || ext == ".sub" || ext == ".idx"
	default:
		return false
	}
}

func (s *server) associateWorkContextOperations(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if !validWorkID(id) {
		fail(w, http.StatusBadRequest, "invalid_work_id", "作品上下文编号无效")
		return
	}
	var input struct {
		OperationIDs []string `json:"operation_ids"`
	}
	if !decode(w, r, &input) {
		return
	}
	if len(input.OperationIDs) > 200 {
		fail(w, http.StatusBadRequest, "too_many_operations", "一次最多关联 200 条操作记录")
		return
	}
	for _, operationID := range input.OperationIDs {
		if !validOperationReference(strings.TrimSpace(operationID)) {
			fail(w, http.StatusBadRequest, "invalid_operation_id", "操作记录编号无效")
			return
		}
	}
	if _, err := s.store.GetWorkContext(id); err == sql.ErrNoRows {
		fail(w, http.StatusNotFound, "work_not_found", "没有找到此作品上下文")
		return
	} else if err != nil {
		fail(w, http.StatusInternalServerError, "work_context_failed", "无法读取作品上下文，请稍后重试")
		return
	}
	if err := s.store.LinkWorkContextOperations(id, input.OperationIDs); err != nil {
		fail(w, http.StatusInternalServerError, "operation_link_failed", "无法关联操作记录，请稍后重试")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) updateWorkContextIdentity(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if !validWorkID(id) {
		fail(w, http.StatusBadRequest, "invalid_work_id", "作品上下文编号无效")
		return
	}
	var input struct {
		Identity string `json:"identity"`
	}
	if !decode(w, r, &input) {
		return
	}
	input.Identity = strings.TrimSpace(input.Identity)
	if input.Identity == "" || utf8.RuneCountInString(input.Identity) > 128 || hasSearchControl(input.Identity) {
		fail(w, http.StatusBadRequest, "invalid_identity", "作品编号需为 1 到 128 个字符，且不能包含控制字符")
		return
	}
	work, err := s.store.SetWorkContextIdentity(id, input.Identity)
	if err == sql.ErrNoRows {
		fail(w, http.StatusNotFound, "work_not_found", "没有找到此作品上下文")
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "work_identity_failed", "无法保存作品编号，请稍后重试")
		return
	}
	write(w, http.StatusOK, map[string]any{"work": work})
}

func validWorkContextInput(input resolveWorkContextRequest) bool {
	if utf8.RuneCountInString(input.Identity) > 128 || utf8.RuneCountInString(input.Title) > 500 || len(input.SourceID) > 256 || len(input.Root) > 128 || len(input.Path) > 2048 || len(input.CandidateID) > 128 {
		return false
	}
	if hasSearchControl(input.Identity) || hasSearchControl(input.Title) || hasSearchControl(input.SourceID) || hasSearchControl(input.Path) || hasSearchControl(input.CandidateID) {
		return false
	}
	switch input.Source {
	case "", "local", "javdb", "r18dev", "jellyfin", "notion", "aria2", "workflow", "operation":
	default:
		return false
	}
	if input.Root != "" && input.Root != "library" && input.Root != "import" {
		const rootPrefix = "import:imp_"
		if !strings.HasPrefix(input.Root, rootPrefix) || len(input.Root) != len(rootPrefix)+16 {
			return false
		}
		for _, char := range input.Root[len(rootPrefix):] {
			if !(char >= '0' && char <= '9') && !(char >= 'a' && char <= 'f') {
				return false
			}
		}
	}
	if input.SourceID != "" && input.Source == "" {
		return false
	}
	if input.Path != "" {
		clean := path.Clean(strings.ReplaceAll(input.Path, "\\", "/"))
		if strings.Contains(input.Path, "\\") || path.IsAbs(input.Path) || clean == ".." || strings.HasPrefix(clean, "../") || clean != input.Path {
			return false
		}
		if input.Root == "" {
			return false
		}
	}
	if input.PathKind != "" {
		switch input.PathKind {
		case "directory", "image", "nfo", "video", "subtitle", "strm", "file":
		default:
			return false
		}
	}
	return input.Identity != "" || input.SourceID != "" || input.Path != "" || input.CandidateID != ""
}

func validWorkID(id string) bool {
	if !strings.HasPrefix(id, "work_") || len(id) != len("work_")+32 {
		return false
	}
	for _, char := range id[len("work_"):] {
		if !(char >= '0' && char <= '9') && !(char >= 'a' && char <= 'f') {
			return false
		}
	}
	return true
}

func validateWorkContextIdentity(database *store.Store, workID, identity string) error {
	workID = strings.TrimSpace(workID)
	if workID == "" {
		return nil
	}
	if !validWorkID(workID) {
		return sql.ErrNoRows
	}
	work, err := database.GetWorkContext(workID)
	if err != nil {
		return err
	}
	if metadata.NormalizeNumber(work.Identity) == "" || metadata.NormalizeNumber(work.Identity) != metadata.NormalizeNumber(identity) {
		return errors.New("work context identity does not match")
	}
	return nil
}

func validOperationReference(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, char := range id {
		if !(char >= '0' && char <= '9') && !(char >= 'a' && char <= 'f') {
			return false
		}
	}
	return true
}
