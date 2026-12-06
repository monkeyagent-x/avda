// Package files builds read-only media organization previews. Roots are trusted
// operator configuration and resolved once; symlinks beneath either root are
// rejected. A plan is a stat/configuration snapshot, not authorization to move.
package files

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"avda/internal/domain"
	"avda/internal/metadata"
	"avda/internal/workflowscan"
)

type Config struct {
	ImportRoot  string
	ImportRoots []string
	LibraryRoot string
	MaxFiles    int
	MaxDepth    int
	FileMode    fs.FileMode
	DirMode     fs.FileMode
	UID         *int
	GID         *int
}
type Request struct {
	MetadataDigest           string                           `json:"metadata_digest,omitempty"`
	TransferMode             string                           `json:"transfer_mode,omitempty"`
	SourceRoot               string                           `json:"source_root,omitempty"`
	SourcePath               string                           `json:"source_path"`
	Identity                 string                           `json:"identity"`
	Title                    string                           `json:"title,omitempty"`
	Maker                    string                           `json:"maker,omitempty"`
	ReleaseDate              string                           `json:"release_date,omitempty"`
	Actors                   []string                         `json:"actors,omitempty"`
	ActorDirectoryAliases    []domain.ActorDirectoryAliasRule `json:"actor_directory_aliases,omitempty"`
	ActorDirectoryCandidates []string                         `json:"actor_directory_candidates,omitempty"`
	ActorDirectoryName       string                           `json:"actor_directory_name,omitempty"`
	DirectoryLayout          string                           `json:"directory_layout"`
	MultiActorPolicy         string                           `json:"multi_actor_policy,omitempty"`
	IncludeSidecars          bool                             `json:"include_sidecars,omitempty"`
	SidecarExtensions        []string                         `json:"sidecar_extensions,omitempty"`
	ConfirmedSidecars        []ConfirmedSidecar               `json:"confirmed_sidecars,omitempty"`
	UnknownVariantAction     string                           `json:"unknown_variant_action,omitempty"`
	ConflictPolicy           string                           `json:"conflict_policy,omitempty"`
	Output                   OutputOptions                    `json:"output,omitempty"`
}
type ConfirmedSidecar struct {
	Path      string `json:"path"`
	VideoPath string `json:"video_path"`
}
type OutputOptions struct {
	FolderTemplate         string `json:"folder_template,omitempty"`
	FileTemplate           string `json:"file_template,omitempty"`
	NFOFilename            string `json:"nfo_filename,omitempty"`
	CoverFilename          string `json:"cover_filename,omitempty"`
	PosterFilename         string `json:"poster_filename,omitempty"`
	ScreenshotFormat       string `json:"screenshot_format,omitempty"`
	MaxTitleLength         int    `json:"max_title_length,omitempty"`
	MaxPathLength          int    `json:"max_path_length,omitempty"`
	ActorSeparator         string `json:"actor_separator,omitempty"`
	WriteNFO               bool   `json:"write_nfo"`
	DownloadCover          bool   `json:"download_cover"`
	DownloadPoster         bool   `json:"download_poster"`
	DownloadScreenshots    bool   `json:"download_screenshots"`
	DownloadTimeoutSeconds int    `json:"download_timeout_seconds,omitempty"`
}
type Entry struct {
	Source          string `json:"source"`
	Target          string `json:"target"`
	AssociatedVideo string `json:"associated_video,omitempty"`
	Size            int64  `json:"size"`
	Kind            string `json:"kind"`
	Fingerprint     string `json:"fingerprint,omitempty"`
	ConflictAction  string `json:"conflict_action,omitempty"`
}
type PlannedImage struct {
	Role       string `json:"role"`
	TargetBase string `json:"target_base"`
}
type Plan struct {
	Version             string         `json:"version"`
	TransferMode        string         `json:"transfer_mode"`
	SourceDirectory     string         `json:"source_directory,omitempty"`
	SourceRootPath      string         `json:"source_root_path,omitempty"`
	SourceDirectoryPath string         `json:"source_directory_path,omitempty"`
	TargetRootPath      string         `json:"target_root_path,omitempty"`
	TargetDirectory     string         `json:"target_directory"`
	TargetDirectoryPath string         `json:"target_directory_path,omitempty"`
	Entries             []Entry        `json:"entries"`
	Images              []PlannedImage `json:"images,omitempty"`
	Warnings            []string       `json:"warnings"`
	Blockers            []string       `json:"blockers"`
}
type item struct {
	rel  string
	info fs.FileInfo
	kind string
}

// Build never creates directories, reads whole media files, or changes permissions.
// Revalidate the complete plan at commit time; Version does not detect same-stat
// content replacement and does not protect against concurrent filesystem changes.
func Build(ctx context.Context, cfg Config, req Request) (Plan, error) {
	return BuildWithMetadata(ctx, cfg, req, metadata.Metadata{})
}

func BuildWithMetadata(ctx context.Context, cfg Config, req Request, md metadata.Metadata) (Plan, error) {
	p := Plan{Entries: []Entry{}, Warnings: []string{"只读预览：尚未复制或移动文件、生成 NFO 或下载图片；提交时按整理方式配置执行。"}, Blockers: []string{}}
	if err := ctx.Err(); err != nil {
		return p, err
	}
	if err := normalizeTransferMode(&req); err != nil {
		return p, err
	}
	p.TransferMode = req.TransferMode
	configuredSourceRoot, err := configuredImportRoot(cfg, req.SourceRoot)
	if err != nil {
		return p, fmt.Errorf("导入根目录不可用")
	}
	root, err := rootPath(configuredSourceRoot)
	if err != nil {
		return p, fmt.Errorf("导入根目录不可用")
	}
	library, err := rootPath(cfg.LibraryRoot)
	if err != nil {
		return p, fmt.Errorf("媒体库根目录不可用")
	}
	if !safeRelative(req.SourcePath) {
		return p, errors.New("来源必须是根目录内的相对文件或作品目录")
	}
	if rootsOverlap(root, library) {
		return p, errors.New("来源与媒体库根目录不得重叠")
	}
	if _, _, err := permissions(cfg); err != nil {
		return p, err
	}
	identity := metadata.NormalizeNumber(req.Identity)
	if err := metadata.ValidateQuery(metadata.MetadataQuery{Number: identity}); err != nil {
		return p, err
	}
	if req.DirectoryLayout == "" {
		req.DirectoryLayout = "identity"
	}
	if req.DirectoryLayout != "identity" && req.DirectoryLayout != "actor" {
		return p, errors.New("不支持的目录模式")
	}
	if req.UnknownVariantAction == "" {
		req.UnknownVariantAction = "preserve"
	}
	if req.UnknownVariantAction != "preserve" && req.UnknownVariantAction != "drop" {
		return p, errors.New("不支持的未识别后缀处理方式")
	}
	if req.ConflictPolicy == "" {
		req.ConflictPolicy = "skip"
	}
	if req.ConflictPolicy != "skip" && req.ConflictPolicy != "overwrite" {
		return p, errors.New("不支持的目标冲突处理方式")
	}
	if req.MultiActorPolicy == "" {
		req.MultiActorPolicy = "separate"
	}
	if req.MultiActorPolicy != "separate" && req.MultiActorPolicy != "first" && req.MultiActorPolicy != "group" {
		return p, errors.New("不支持的多人演员策略")
	}
	output := normalizeOutputOptions(req.Output)
	req.Output = output
	title := truncateRunes(strings.TrimSpace(req.Title), output.MaxTitleLength)
	folderName, err := renderOutputTemplate(output.FolderTemplate, identity, title, req.Maker, req.ReleaseDate, req.Actors, output.ActorSeparator, 1, false)
	if err != nil {
		return p, err
	}
	folderName = component(folderName)
	if folderName == "_未知" || folderName == "" {
		folderName = identity
	}
	p.TargetDirectory = folderName
	if req.DirectoryLayout == "actor" {
		actors := []string{}
		seen := map[string]bool{}
		for _, actor := range req.Actors {
			actor = strings.TrimSpace(actor)
			if actor != "" && !seen[actor] {
				actors = append(actors, actor)
				seen[actor] = true
			}
		}
		actor := "_未知演员"
		if len(actors) == 1 || len(actors) > 1 && req.MultiActorPolicy == "first" {
			actorName, ambiguous := resolveActorFolderName(cfg, req.ActorDirectoryName, actors[0], req.ActorDirectoryCandidates, req.ActorDirectoryAliases)
			if ambiguous {
				p.Warnings = append(p.Warnings, "多个来源演员名都对应媒体库现有目录；当前按首选来源名称生成目录，可手动指定规范目录名")
			}
			actor = component(actorName)
			if actor != actorName {
				p.Warnings = append(p.Warnings, "演员目录名称已清理不安全字符")
			}
		}
		if len(actors) > 1 && req.MultiActorPolicy == "separate" {
			actor = "_多人"
		}
		if len(actors) > 1 && req.MultiActorPolicy == "group" {
			if strings.TrimSpace(req.ActorDirectoryName) != "" {
				actor = component(strings.TrimSpace(req.ActorDirectoryName))
			} else {
				directoryActors := make([]string, 0, len(actors))
				for _, actorName := range actors {
					directoryActors = append(directoryActors, resolveActorDirectoryName(actorName, req.ActorDirectoryAliases))
				}
				actor = component(strings.Join(directoryActors, output.ActorSeparator))
			}
		}
		p.TargetDirectory = filepath.Join(actor, folderName)
	}
	p.SourceRootPath = root
	p.TargetRootPath = library
	p.TargetDirectoryPath = filepath.Join(library, p.TargetDirectory)
	nfoFilename, err := renderOutputTemplate(output.NFOFilename, identity, title, req.Maker, req.ReleaseDate, req.Actors, output.ActorSeparator, 1, false)
	if err != nil {
		return p, err
	}
	nfoFilename = component(nfoFilename)
	if !safeRelative(nfoFilename) || filepath.Base(nfoFilename) != nfoFilename || !strings.HasSuffix(strings.ToLower(nfoFilename), ".nfo") {
		return p, errors.New("生成的 NFO 文件名无效")
	}
	nfoTarget := filepath.Join(p.TargetDirectory, nfoFilename)
	if info, e := os.Lstat(filepath.Join(library, p.TargetDirectory)); e == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			p.Blockers = append(p.Blockers, "作品目标路径已存在但不是安全目录："+p.TargetDirectory)
		} else if req.TransferMode == "direct_move" {
			p.Blockers = append(p.Blockers, "直接移动要求目标作品目录尚不存在；请改用安全移动模式，或先处理已有目标目录："+p.TargetDirectory)
		} else {
			p.Warnings = append(p.Warnings, "作品目标目录已存在；只合并本次列出的文件，不会删除其中其他文件。")
		}
	} else if !os.IsNotExist(e) {
		p.Blockers = append(p.Blockers, "无法检查作品目标目录")
	}
	if cfg.MaxFiles <= 0 {
		cfg.MaxFiles = 1000
	}
	if cfg.MaxDepth <= 0 {
		cfg.MaxDepth = 8
	}
	source := filepath.Join(root, req.SourcePath)
	if err := noSymlinks(root, req.SourcePath); err != nil {
		return p, err
	}
	scanSource := source
	singleVideoSource := false
	singleFileSource := false
	if info, statErr := os.Lstat(source); statErr == nil && info.Mode().IsRegular() {
		singleFileSource = true
		if classify(filepath.Ext(source)) == "video" {
			scanSource = filepath.Dir(source)
			singleVideoSource = req.IncludeSidecars
			singleFileSource = !singleVideoSource
		}
		if singleFileSource {
			p.Warnings = append(p.Warnings, "单文件预览只包含选中文件；若需配套文件，请启用配套文件关联。")
		}
	}
	singleVideoWithoutSidecars := singleFileSource && scanSource != source
	selectedIsSTRM := strings.EqualFold(filepath.Ext(source), ".strm")
	selectedStem := strings.TrimSuffix(filepath.Base(source), filepath.Ext(source))
	scanRelative, err := filepath.Rel(root, scanSource)
	if err != nil {
		return p, errors.New("来源目录无法解析")
	}
	if err := noSymlinks(root, scanRelative); err != nil {
		return p, err
	}
	p.SourceDirectory = filepath.ToSlash(scanRelative)
	p.SourceDirectoryPath = scanSource
	if singleFileSource && !singleVideoWithoutSidecars {
		// A single-file preview is rooted at the file so the walk can validate
		// exactly that input. Directory cleanup, however, must target its parent,
		// never the video path itself.
		p.SourceDirectory = filepath.ToSlash(filepath.Dir(scanRelative))
		p.SourceDirectoryPath = filepath.Dir(scanSource)
	}
	items := []item{}
	nodes := 0
	err = filepath.WalkDir(scanSource, func(path string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return errors.New("无法读取来源文件")
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		inside, _ := filepath.Rel(scanSource, path)
		if scanSource != source && d.IsDir() && path != scanSource {
			return filepath.SkipDir
		}
		if inside != "." && len(strings.Split(inside, string(filepath.Separator))) > cfg.MaxDepth {
			return errors.New("来源目录超过扫描深度限制")
		}
		if singleVideoWithoutSidecars && path != source && path != scanSource {
			name := d.Name()
			ext := filepath.Ext(name)
			if !d.Type().IsRegular() || strings.EqualFold(ext, ".strm") == selectedIsSTRM ||
				!strings.EqualFold(strings.TrimSuffix(name, ext), selectedStem) ||
				(!isCatalogVideo(name) && !workflowscan.IsVideoPath(name)) {
				return nil
			}
		}
		if d.Type()&os.ModeSymlink != 0 {
			return errors.New("来源包含符号链接，需人工处理")
		}
		info, err := d.Info()
		if err != nil {
			return errors.New("无法读取来源文件信息")
		}
		if path != source && !(singleVideoWithoutSidecars && path == scanSource) {
			nodes++
			if nodes > cfg.MaxFiles {
				return errors.New("来源超过扫描条目数限制")
			}
		}
		if d.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() {
			if singleVideoWithoutSidecars {
				return nil
			}
			return errors.New("来源包含非常规文件")
		}
		if len(items) >= cfg.MaxFiles {
			return errors.New("来源超过扫描文件数限制")
		}
		items = append(items, item{rel: rel, info: info, kind: classify(filepath.Ext(rel))})
		return nil
	})
	if err != nil {
		return p, err
	}
	sort.Slice(items, func(i, j int) bool { return items[i].rel < items[j].rel })
	selectedVideo := filepath.ToSlash(req.SourcePath)
	strmByStem := make(map[string]string)
	for _, it := range items {
		if strings.EqualFold(filepath.Ext(it.rel), ".strm") {
			key := mediaStemKey(it.rel)
			if filepath.ToSlash(strmByStem[key]) != selectedVideo {
				strmByStem[key] = it.rel
			}
		}
	}
	videos := []item{}
	for _, it := range items {
		if len(strmByStem) > 0 && !strings.EqualFold(filepath.Ext(it.rel), ".strm") &&
			(isCatalogVideo(it.rel) || workflowscan.IsVideoPath(it.rel)) {
			strm, clash := strmByStem[mediaStemKey(it.rel)]
			if clash && (scanSource == source || filepath.ToSlash(it.rel) == selectedVideo || filepath.ToSlash(strm) == selectedVideo) {
				p.Blockers = append(p.Blockers, "同一目录中存在同名 STRM 与实体视频，请先保留一种主媒体文件："+strm+" / "+it.rel)
			}
		}
		if singleVideoWithoutSidecars && filepath.ToSlash(it.rel) != selectedVideo {
			continue
		}
		if it.kind == "video" {
			videos = append(videos, it)
		}
	}
	if singleVideoWithoutSidecars {
		if len(videos) != 1 {
			return p, errors.New("selected video disappeared during preview")
		}
		items = videos
	}
	associatedVideo := make(map[string]string)
	confirmedOwners := make(map[string]string, len(req.ConfirmedSidecars))
	for _, confirmed := range req.ConfirmedSidecars {
		sidecarPath := filepath.ToSlash(confirmed.Path)
		videoPath := filepath.ToSlash(confirmed.VideoPath)
		if !safeRelative(sidecarPath) || !safeRelative(videoPath) || sidecarPath == videoPath || filepath.ToSlash(filepath.Dir(filepath.FromSlash(sidecarPath))) != filepath.ToSlash(filepath.Dir(filepath.FromSlash(videoPath))) {
			return p, errors.New("人工确认的配套文件归属无效")
		}
		if previous, exists := confirmedOwners[sidecarPath]; exists && previous != videoPath {
			p.Blockers = append(p.Blockers, "同一配套文件被确认给多个视频，请先修正归属："+sidecarPath)
			continue
		}
		confirmedOwners[sidecarPath] = videoPath
	}
	if singleVideoSource {
		filtered := make([]item, 0, len(items))
		var selected *item
		for index := range items {
			if filepath.ToSlash(items[index].rel) == selectedVideo && items[index].kind == "video" {
				selected = &items[index]
				break
			}
		}
		if selected == nil {
			return p, errors.New("selected video disappeared during preview")
		}
		allVideos := append([]item(nil), videos...)
		confirmedSidecars := make(map[string]bool)
		for sidecarPath, videoPath := range confirmedOwners {
			if videoPath == selected.rel {
				confirmedSidecars[sidecarPath] = true
			}
		}
		matchedConfirmed := make(map[string]bool, len(confirmedSidecars))
		for _, it := range items {
			if it.rel == selected.rel {
				filtered = append(filtered, it)
				continue
			}
			if confirmedSidecars[filepath.ToSlash(it.rel)] && (it.kind == "subtitle" || it.kind == "attachment" || it.kind == "image") {
				filtered = append(filtered, it)
				associatedVideo[it.rel] = selected.rel
				matchedConfirmed[filepath.ToSlash(it.rel)] = true
			} else if owner, ok := sidecarOwner(it, allVideos); ok && owner.rel == selected.rel {
				filtered = append(filtered, it)
				associatedVideo[it.rel] = owner.rel
			} else if it.kind == "subtitle" || it.kind == "attachment" || it.kind == "image" {
				p.Warnings = append(p.Warnings, "未能可靠关联到所选视频，配套文件已留在来源目录："+it.rel)
			}
		}
		for confirmed := range confirmedSidecars {
			if !matchedConfirmed[confirmed] {
				p.Warnings = append(p.Warnings, "已确认的配套文件不在当前目录或不支持归档，仍保留在来源位置："+confirmed)
			}
		}
		items = filtered
		videos = []item{*selected}
	} else {
		videoByPath := make(map[string]item, len(videos))
		itemByPath := make(map[string]item, len(items))
		for _, video := range videos {
			videoByPath[filepath.ToSlash(video.rel)] = video
		}
		for _, scanned := range items {
			itemByPath[filepath.ToSlash(scanned.rel)] = scanned
		}
		for sidecarPath, videoPath := range confirmedOwners {
			sidecar, sidecarExists := itemByPath[sidecarPath]
			video, videoExists := videoByPath[videoPath]
			if !sidecarExists || !videoExists || !(sidecar.kind == "subtitle" || sidecar.kind == "attachment" || sidecar.kind == "image") {
				p.Warnings = append(p.Warnings, "已确认的配套文件或所属视频不在本次目录计划中，仍保留在来源位置："+sidecarPath)
				continue
			}
			if filepath.Dir(sidecar.rel) != filepath.Dir(video.rel) {
				p.Warnings = append(p.Warnings, "配套文件与所属视频不在同一目录，仍保留在来源位置："+sidecarPath)
				continue
			}
			associatedVideo[sidecar.rel] = video.rel
		}
	}
	if len(videos) == 0 {
		p.Blockers = append(p.Blockers, "未发现支持的视频文件")
	}
	sidecarStems := make(map[string]string, len(videos))
	physicalStems := make(map[string]string, len(videos))
	videoTargets := make(map[string]string, len(videos))
	numberSTRMParts := len(videos) > 1 && (strings.Contains(output.FileTemplate, "<PART>") || strings.Contains(output.FileTemplate, "<PART:"))
	for i, v := range videos {
		stem, renderErr := renderOutputTemplate(output.FileTemplate, identity, title, req.Maker, req.ReleaseDate, req.Actors, output.ActorSeparator, i+1, len(videos) > 1)
		if renderErr != nil {
			return p, renderErr
		}
		name := component(stem)
		if name == "_未知" || name == "" {
			name = identity
		}
		base := filepath.Base(v.rel)
		ext := filepath.Ext(base)
		if strings.EqualFold(ext, ".strm") {
			sidecarStems[v.rel] = name
		} else {
			physicalStems[strings.TrimSuffix(base, ext)] = name
		}
	}
	for _, v := range videos {
		base := filepath.Base(v.rel)
		ext := filepath.Ext(base)
		isSTRM := strings.EqualFold(ext, ".strm")
		name := sidecarStems[v.rel]
		if !isSTRM {
			name = physicalStems[strings.TrimSuffix(base, ext)]
			sidecarStems[v.rel] = name
		}
		parsed := parseMediaIdentity(base, !isSTRM || !numberSTRMParts)
		if parsed.Number != "" && metadata.NormalizeNumber(parsed.Number) != identity {
			p.Blockers = append(p.Blockers, "文件名番号与本次作品编号不一致："+v.rel)
		}
		suffix := parsed.KnownSuffix
		if parsed.UnknownSuffix != "" {
			if req.UnknownVariantAction == "preserve" {
				suffix = "-" + parsed.UnknownSuffix + suffix
				p.Warnings = append(p.Warnings, "文件名含待核后缀；整理计划会保留该后缀，避免误删版本信息："+v.rel)
			} else {
				p.Warnings = append(p.Warnings, "你已确认整理时移除文件名待核后缀："+v.rel)
			}
		}
		if suffix != "" {
			name += component(suffix)
		}
		if isSTRM {
			sidecarStems[v.rel] = name
		}
		videoTargets[v.rel] = name + strings.ToLower(ext)
	}
	if len(videos) > 1 {
		p.Warnings = append(p.Warnings, "多个视频按文件名排序编号；需人工确认它们属于同一作品及分段顺序")
	}
	seenTargets := map[string]bool{}
	fingerprints := []string{}
	var generatedNFOSource *item
	for _, it := range items {
		if err := ctx.Err(); err != nil {
			return p, err
		}
		fingerprints = append(fingerprints, fmt.Sprintf("%s|%d|%d|%d", it.rel, it.info.Size(), it.info.ModTime().UnixNano(), it.info.Mode()))
		base := filepath.Base(it.rel)
		ext := filepath.Ext(base)
		stem := strings.TrimSuffix(base, ext)
		targetName := ""
		switch it.kind {
		case "video":
			targetName = videoTargets[it.rel]
		case "attachment":
			if !req.IncludeSidecars {
				p.Warnings = append(p.Warnings, "已有 NFO 默认留在来源目录；启用配套文件关联后才会按文件名匹配："+it.rel)
				continue
			}
			matched, ok := associatedSidecarOwner(it, videos, associatedVideo)
			if ok {
				targetName = sidecarStems[matched.rel] + ".nfo"
				associatedVideo[it.rel] = matched.rel
				if output.WriteNFO && filepath.Join(p.TargetDirectory, targetName) == nfoTarget {
					if generatedNFOSource != nil {
						p.Blockers = append(p.Blockers, "多个来源 NFO 都映射到生成的 NFO，请先保留一个："+it.rel)
						continue
					}
					generatedNFOSource = &it
					p.Warnings = append(p.Warnings, "已关联的来源 NFO 会由本次生成的标准化 NFO 替换："+it.rel)
					continue
				}
				p.Warnings = append(p.Warnings, "已有 NFO 会按关联视频移动，内容可能与当前元数据不同："+it.rel)
			} else {
				p.Warnings = append(p.Warnings, "未关联的 NFO 留在来源目录："+it.rel)
				continue
			}
		case "subtitle":
			if !allowedSidecarExtension(filepath.Ext(it.rel), req.SidecarExtensions) {
				p.Warnings = append(p.Warnings, "此字幕扩展名未列入当前设置，文件留在来源目录："+it.rel)
				continue
			}
			if matched, ok := associatedSidecarOwner(it, videos, associatedVideo); ok {
				videoStem := strings.TrimSuffix(filepath.Base(matched.rel), filepath.Ext(matched.rel))
				suffix := suffixAfterFold(stem, videoStem)
				if suffix == "" && !strings.EqualFold(stem, videoStem) {
					suffix = "-" + component(stem)
				}
				targetName = sidecarStems[matched.rel] + strings.TrimPrefix(component("x"+suffix+strings.ToLower(ext)), "x")
				associatedVideo[it.rel] = matched.rel
			} else {
				p.Warnings = append(p.Warnings, "未能可靠关联到视频，字幕已留在来源目录："+it.rel)
				continue
			}
		case "image":
			if matched, ok := associatedSidecarOwner(it, videos, associatedVideo); ok {
				videoStem := strings.TrimSuffix(filepath.Base(matched.rel), filepath.Ext(matched.rel))
				imageStem := strings.TrimSuffix(base, ext)
				suffix := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(imageStem), strings.ToLower(videoStem)), "."), "-")
				if !strings.HasPrefix(strings.ToLower(imageStem), strings.ToLower(videoStem)) {
					suffix = imageStem
				}
				if suffix == imageStem || suffix == "" {
					targetName = sidecarStems[matched.rel] + strings.ToLower(ext)
				} else {
					targetName = sidecarStems[matched.rel] + "-" + component(suffix) + strings.ToLower(ext)
				}
				associatedVideo[it.rel] = matched.rel
			} else {
				p.Warnings = append(p.Warnings, "未能可靠关联到视频，图片已留在来源目录："+it.rel)
				continue
			}
		}
		if targetName == "" {
			p.Blockers = append(p.Blockers, "未识别或无法关联的视频附件："+it.rel)
			continue
		}
		target := filepath.Join(p.TargetDirectory, targetName)
		if len([]rune(filepath.Join(library, target))) > output.MaxPathLength {
			p.Blockers = append(p.Blockers, "目标路径超过已配置长度限制："+target)
			continue
		}
		key := strings.ToLower(target)
		if seenTargets[key] {
			p.Blockers = append(p.Blockers, "多个文件映射到同一目标："+target)
		}
		seenTargets[key] = true
		if err := noSymlinks(library, target); err != nil {
			p.Blockers = append(p.Blockers, "目标路径包含符号链接或不可访问："+target)
		}
		conflictAction := ""
		if info, err := os.Lstat(filepath.Join(library, target)); err == nil {
			if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
				p.Blockers = append(p.Blockers, "目标已存在但不是普通文件："+target)
			} else {
				conflictAction = req.ConflictPolicy
				if conflictAction == "skip" {
					p.Warnings = append(p.Warnings, "目标文件已存在，按跳过策略保留来源文件："+target)
				} else {
					p.Warnings = append(p.Warnings, "目标文件已存在，确认后将覆盖："+target)
				}
				fingerprints = append(fingerprints, fmt.Sprintf("target:%s|%s", target, fingerprint(info)))
			}
		} else if !os.IsNotExist(err) {
			p.Blockers = append(p.Blockers, "无法检查目标："+target)
		}
		p.Entries = append(p.Entries, Entry{Source: it.rel, Target: target, AssociatedVideo: associatedVideo[it.rel], Size: it.info.Size(), Kind: it.kind, Fingerprint: fingerprint(it.info), ConflictAction: conflictAction})
	}
	if output.WriteNFO && seenTargets[strings.ToLower(nfoTarget)] {
		p.Blockers = append(p.Blockers, "已有附件与生成 NFO 冲突")
	}
	if output.WriteNFO {
		if len([]rune(filepath.Join(library, nfoTarget))) > output.MaxPathLength {
			p.Blockers = append(p.Blockers, "生成的 NFO 路径超过已配置长度限制")
		}
		generatedEntry := Entry{Target: nfoTarget, Kind: "generated_nfo"}
		if generatedNFOSource != nil {
			generatedEntry.Source = generatedNFOSource.rel
			generatedEntry.Size = generatedNFOSource.info.Size()
			generatedEntry.Fingerprint = fingerprint(generatedNFOSource.info)
			generatedEntry.AssociatedVideo = associatedVideo[generatedNFOSource.rel]
		}
		if info, statErr := os.Lstat(filepath.Join(library, nfoTarget)); statErr == nil {
			if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
				p.Blockers = append(p.Blockers, "NFO 目标已存在但不是普通文件："+nfoTarget)
			} else {
				generatedEntry.ConflictAction = req.ConflictPolicy
				if req.ConflictPolicy == "skip" {
					p.Warnings = append(p.Warnings, "NFO 目标已存在，按跳过策略保留来源 NFO："+nfoTarget)
				} else {
					p.Warnings = append(p.Warnings, "NFO 目标已存在，确认后将覆盖："+nfoTarget)
				}
				fingerprints = append(fingerprints, fmt.Sprintf("target:%s|%s", nfoTarget, fingerprint(info)))
			}
		} else if !os.IsNotExist(statErr) {
			p.Blockers = append(p.Blockers, "无法检查 NFO 目标："+nfoTarget)
		}
		p.Entries = append(p.Entries, generatedEntry)
	}
	verb := "安全移动"
	if req.TransferMode == "direct_move" {
		verb = "直接移动"
	} else if req.TransferMode == "copy" {
		verb = "复制"
	}
	processableSources := 0
	willGenerateNFO := false
	for _, entry := range p.Entries {
		if entry.ConflictAction == "skip" {
			continue
		}
		if entry.Source != "" {
			processableSources++
		}
		if output.WriteNFO && entry.Kind == "generated_nfo" {
			willGenerateNFO = true
		}
	}
	if processableSources == 0 {
		p.Warnings = append(p.Warnings, "所有来源文件都已标记为“跳过”；确认后不会"+verb+"来源文件。")
	} else {
		p.Warnings = append(p.Warnings, fmt.Sprintf("确认后将按“%s”模式处理 %d 个未跳过的来源文件；跳过项会保留在来源位置。", verb, processableSources))
	}
	if req.TransferMode == "direct_move" {
		p.Warnings = append(p.Warnings, "直接移动通过文件系统重命名完成，要求来源和媒体库位于同一文件系统；跨文件系统时会报错，不会回退为复制。")
	}
	if willGenerateNFO {
		p.Warnings = append(p.Warnings, "确认后会生成 "+nfoFilename+"。")
	}
	if output.DownloadCover || output.DownloadPoster || output.DownloadScreenshots {
		p.Warnings = append(p.Warnings, "已启用的远端图片会在整理时限量下载；失败时记录警告。")
	}
	if metadata.NormalizeNumber(md.Number) == identity {
		plannedImages, _ := metadataImages(md, output)
		for _, image := range plannedImages {
			if !safeRelative(image.fileBase) || filepath.Base(image.fileBase) != image.fileBase {
				p.Blockers = append(p.Blockers, "远端图片命名模板生成了无效目标文件名："+image.role)
				continue
			}
			p.Images = append(p.Images, PlannedImage{Role: image.role, TargetBase: image.fileBase})
		}
	}
	// Include path configuration, request, entries, blockers and stat snapshot.
	blob, _ := json.Marshal(struct {
		Root, Library string
		Request       Request
		Plan          Plan
		Files         []string
		Permissions   string
		Roots         string
	}{root, library, req, p, fingerprints, permissionDigest(cfg), rootDigest(root, library)})
	sum := sha256.Sum256(blob)
	p.Version = hex.EncodeToString(sum[:])
	return p, nil
}

func normalizeTransferMode(request *Request) error {
	mode := strings.TrimSpace(request.TransferMode)
	if mode == "" {
		mode = "move"
	}
	if mode != "move" && mode != "copy" && mode != "direct_move" {
		return errors.New("整理方式只支持 move 或 copy；另支持 direct_move")
	}
	request.TransferMode = mode
	return nil
}

func rootPath(path string) (string, error) {
	if path == "" {
		return "", errors.New("empty root")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("root is not directory")
	}
	return path, nil
}
func safeRelative(path string) bool {
	if path == "" || path == "." || filepath.IsAbs(path) || strings.Contains(path, "\\") || strings.ContainsRune(path, 0) {
		return false
	}
	for _, p := range strings.Split(path, "/") {
		if p == ".." || p == "." || p == "" {
			return false
		}
	}
	return filepath.Clean(path) == path
}
func noSymlinks(root, relative string) error {
	current := root
	for _, part := range strings.Split(relative, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return errors.New("无法检查路径")
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("路径包含符号链接")
		}
		if current != filepath.Join(root, relative) && !info.IsDir() {
			return errors.New("路径父级不是目录")
		}
	}
	return nil
}
func component(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == utf8.RuneError || unicode.IsControl(r) || strings.ContainsRune(`/\\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, s)
	for strings.Contains(s, "..") {
		s = strings.ReplaceAll(s, "..", "_")
	}
	s = strings.Trim(s, " .")
	// Enforce both rune limit (80) and POSIX NAME_MAX byte budget (<=240 bytes)
	// before final trimming so truncation never leaves a trailing dot or space.
	runes := []rune(s)
	if len(runes) > 80 {
		runes = runes[:80]
	}
	for len(runes) > 0 && len(string(runes)) > 240 {
		runes = runes[:len(runes)-1]
	}
	s = strings.Trim(string(runes), " .")
	if s == "" || s == "." || s == ".." {
		return "_未知"
	}
	return s
}
func mediaStemKey(relative string) string {
	base := filepath.Base(relative)
	return filepath.Join(filepath.Dir(relative), strings.ToLower(strings.TrimSuffix(base, filepath.Ext(base))))
}

func classify(ext string) string {
	switch strings.ToLower(ext) {
	case ".mp4", ".mkv", ".avi", ".mov", ".wmv", ".m4v", ".ts", ".strm":
		return "video"
	case ".srt", ".ass", ".ssa", ".vtt", ".sub", ".idx":
		return "subtitle"
	case ".nfo":
		return "attachment"
	case ".jpg", ".jpeg", ".png", ".gif", ".webp":
		return "image"
	}
	return "unknown"
}

var artworkRoles = map[string]bool{
	"poster": true, "cover": true, "fanart": true, "backdrop": true,
	"background": true, "folder": true, "landscape": true,
}

func sidecarOwner(sidecar item, videos []item) (item, bool) {
	base := filepath.Base(sidecar.rel)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	sameDirectory := make([]item, 0)
	for _, video := range videos {
		if filepath.Dir(video.rel) == filepath.Dir(sidecar.rel) {
			sameDirectory = append(sameDirectory, video)
		}
	}
	if len(sameDirectory) == 0 {
		return item{}, false
	}
	matched := []item{}
	for _, video := range sameDirectory {
		videoStem := strings.TrimSuffix(filepath.Base(video.rel), filepath.Ext(video.rel))
		lowerStem, lowerVideo := strings.ToLower(stem), strings.ToLower(videoStem)
		match := false
		switch sidecar.kind {
		case "subtitle":
			match = lowerStem == lowerVideo || strings.HasPrefix(lowerStem, lowerVideo+".")
		case "attachment":
			match = lowerStem == lowerVideo
		case "image":
			if lowerStem == lowerVideo {
				match = true
			} else if strings.HasPrefix(lowerStem, lowerVideo+".") {
				match = artworkRoles[strings.TrimPrefix(lowerStem, lowerVideo+".")]
			} else if strings.HasPrefix(lowerStem, lowerVideo+"-") {
				match = artworkRoles[strings.TrimPrefix(lowerStem, lowerVideo+"-")]
			} else if len(sameDirectory) == 1 {
				match = artworkRoles[lowerStem]
			}
		}
		if match {
			matched = append(matched, video)
		}
	}
	if len(matched) != 1 {
		return item{}, false
	}
	return matched[0], true
}

func associatedSidecarOwner(sidecar item, videos []item, confirmed map[string]string) (item, bool) {
	if path, ok := confirmed[sidecar.rel]; ok {
		for _, video := range videos {
			if video.rel == path {
				return video, true
			}
		}
		return item{}, false
	}
	return sidecarOwner(sidecar, videos)
}

func suffixAfterFold(value, prefix string) string {
	valueRunes, prefixRunes := []rune(value), []rune(prefix)
	if len(valueRunes) < len(prefixRunes) || !strings.EqualFold(string(valueRunes[:len(prefixRunes)]), prefix) {
		return ""
	}
	return string(valueRunes[len(prefixRunes):])
}
