package httpapi

import (
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"avda/internal/files"
	"avda/internal/metadata"
)

type libraryRelocatePreviewRequest struct {
	SourcePath string             `json:"source_path"`
	TargetPath string             `json:"target_path,omitempty"`
	Number     string             `json:"number,omitempty"`
	Metadata   *metadata.Metadata `json:"metadata,omitempty"`
}

type libraryRelocateApplyRequest struct {
	SourcePath  string `json:"source_path"`
	TargetPath  string `json:"target_path"`
	PlanVersion string `json:"plan_version"`
	Confirmed   bool   `json:"confirmed"`
}

func (s *server) libraryRelocatePreview(w http.ResponseWriter, r *http.Request) {
	var req libraryRelocatePreviewRequest
	if !decode(w, r, &req) {
		return
	}
	cfg := s.currentFileConfig()
	sourceRel, err := files.ValidateLibraryWorkDir(cfg, req.SourcePath)
	if err != nil {
		if errors.Is(err, files.ErrLibraryDirNotFound) {
			fail(w, http.StatusNotFound, "library_directory_not_found", "媒体库作品目录不存在")
			return
		}
		fail(w, http.StatusBadRequest, "non_library_path", err.Error())
		return
	}
	settings, err := s.store.Settings()
	if err != nil {
		fail(w, http.StatusInternalServerError, "settings_unavailable", "无法读取应用设置")
		return
	}

	var md metadata.Metadata
	if req.Metadata != nil {
		md = *req.Metadata
	} else {
		md = loadLibraryWorkNFOMetadata(cfg.LibraryRoot, sourceRel)
	}
	if strings.TrimSpace(md.Number) == "" {
		md.Number = metadata.NormalizeNumber(req.Number)
	}
	if strings.TrimSpace(md.Number) == "" {
		md.Number = metadata.NormalizeNumber(filepath.Base(sourceRel))
	}

	var fileReq files.Request
	files.ApplyProcessingSettings(&fileReq, settings.Processing)
	fileReq.Identity = md.Number
	if len(md.Actors) > 0 {
		fileReq.DirectoryLayout = "actor"
	} else {
		fileReq.DirectoryLayout = "identity"
	}
	suggestedTarget, targetWarnings, calcErr := files.ComputeLibraryWorkTarget(cfg, fileReq, md)
	targetRel := strings.TrimSpace(req.TargetPath)
	if targetRel == "" {
		if calcErr != nil {
			fail(w, http.StatusBadRequest, "target_calculation_failed", calcErr.Error())
			return
		}
		targetRel = suggestedTarget
	}

	plan, err := files.BuildLibraryRelocatePlan(r.Context(), cfg, sourceRel, targetRel)
	if err != nil {
		if errors.Is(err, files.ErrLibraryDirNotFound) {
			fail(w, http.StatusNotFound, "library_directory_not_found", "媒体库作品目录不存在")
			return
		}
		fail(w, http.StatusBadRequest, "invalid_relocate_path", err.Error())
		return
	}
	if len(targetWarnings) > 0 {
		plan.Warnings = append(plan.Warnings, targetWarnings...)
	}
	write(w, http.StatusOK, map[string]any{
		"plan":                       plan,
		"suggested_target_directory": suggestedTarget,
	})
}

func (s *server) libraryRelocateApply(w http.ResponseWriter, r *http.Request) {
	var req libraryRelocateApplyRequest
	if !decode(w, r, &req) {
		return
	}
	if !req.Confirmed {
		fail(w, http.StatusBadRequest, "confirmation_required", "请先确认目录归位预览")
		return
	}
	if strings.TrimSpace(req.PlanVersion) == "" || strings.TrimSpace(req.SourcePath) == "" || strings.TrimSpace(req.TargetPath) == "" {
		fail(w, http.StatusBadRequest, "invalid_request", "请提供完整的源目录、目标目录与预览版本")
		return
	}
	cfg := s.currentFileConfig()
	receipt, err := files.ApplyLibraryRelocate(r.Context(), cfg, files.LibraryRelocatePlan{
		Version:         strings.TrimSpace(req.PlanVersion),
		SourceDirectory: strings.TrimSpace(req.SourcePath),
		TargetDirectory: strings.TrimSpace(req.TargetPath),
	})
	if err != nil {
		switch {
		case errors.Is(err, files.ErrStalePlan):
			log.Printf("library relocate failed (source=%q target=%q code=stale_plan): %v", req.SourcePath, req.TargetPath, err)
			fail(w, http.StatusConflict, "stale_plan", "源目录或目标目录在预览后发生变动；请重新生成归位预览后再确认")
		case errors.Is(err, files.ErrBlockedPlan):
			log.Printf("library relocate failed (source=%q target=%q code=blocked_plan): %v", req.SourcePath, req.TargetPath, err)
			fail(w, http.StatusConflict, "blocked_plan", err.Error())
		case errors.Is(err, files.ErrLibraryDirNotFound):
			log.Printf("library relocate failed (source=%q target=%q code=not_found): %v", req.SourcePath, req.TargetPath, err)
			fail(w, http.StatusNotFound, "library_directory_not_found", "媒体库作品目录不存在")
		case errors.Is(err, files.ErrNonLibraryPath):
			log.Printf("library relocate failed (source=%q target=%q code=non_library_path): %v", req.SourcePath, req.TargetPath, err)
			fail(w, http.StatusBadRequest, "non_library_path", err.Error())
		default:
			log.Printf("library relocate failed (source=%q target=%q): %v", req.SourcePath, req.TargetPath, err)
			fail(w, http.StatusInternalServerError, "relocate_failed", err.Error())
		}
		return
	}
	log.Printf("library relocate succeeded (source=%q target=%q files=%d bytes=%d)", receipt.SourceDirectory, receipt.TargetDirectory, receipt.FileCount, receipt.MovedBytes)
	write(w, http.StatusOK, map[string]any{"receipt": receipt})
}

func loadLibraryWorkNFOMetadata(libraryRoot, sourceRel string) metadata.Metadata {
	dir := filepath.Join(libraryRoot, filepath.FromSlash(sourceRel))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return metadata.Metadata{}
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".nfo") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info, statErr := os.Lstat(path)
		if statErr != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			continue
		}
		file, openErr := os.Open(path)
		if openErr != nil {
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(file, 1<<20))
		_ = file.Close()
		if readErr != nil {
			continue
		}
		evidence := files.ParseNFOEvidence(string(data))
		if evidence.Number != "" || evidence.Title != "" || len(evidence.Actors) > 0 {
			return metadata.Metadata{
				Number:      evidence.Number,
				Title:       evidence.Title,
				ReleaseDate: evidence.ReleaseDate,
				Maker:       evidence.Maker,
				Actors:      evidence.Actors,
			}
		}
	}
	return metadata.Metadata{}
}
