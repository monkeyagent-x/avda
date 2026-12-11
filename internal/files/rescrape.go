package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"avda/internal/domain"
	"avda/internal/metadata"
	"golang.org/x/sys/unix"
)

var (
	ErrLibraryDirNotFound = errors.New("媒体库作品目录不存在")
	ErrNonLibraryPath     = errors.New("仅允许对媒体库目录中的已整理作品执行重新刮削")
)

// ImageDownloader downloads and validates a remote metadata image. Tests inject
// an offline implementation.
type ImageDownloader func(ctx context.Context, rawURL string, limit int64, timeout time.Duration, progress ProgressFunc, role string) ([]byte, string, string, error)

type RescrapeOptions struct {
	TargetPath    string        `json:"target_path"`
	Identity      string        `json:"identity"`
	IncludeNFO    bool          `json:"include_nfo"`
	IncludePoster bool          `json:"include_poster"`
	IncludeCover  bool          `json:"include_cover"`
	Output        OutputOptions `json:"output,omitempty"`
}

type RescrapeNFODiff struct {
	TargetPath    string `json:"target_path"`
	TargetName    string `json:"target_name"`
	ExistingPath  string `json:"existing_path,omitempty"`
	ExistingName  string `json:"existing_name,omitempty"`
	Status        string `json:"status"`
	BeforeContent string `json:"before_content,omitempty"`
	AfterContent  string `json:"after_content,omitempty"`
}

type RescrapeImagePlan struct {
	Role         string   `json:"role"`
	TargetBase   string   `json:"target_base"`
	PlannedName  string   `json:"planned_name,omitempty"`
	ExistingPath string   `json:"existing_path,omitempty"`
	ExistingName string   `json:"existing_name,omitempty"`
	ExistingSize int64    `json:"existing_size,omitempty"`
	SiblingNames []string `json:"sibling_names,omitempty"`
	SourceURL    string   `json:"source_url,omitempty"`
	Status       string   `json:"status"`
}

type RescrapeMediaFile struct {
	Path        string `json:"path"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Size        int64  `json:"size"`
	Fingerprint string `json:"fingerprint"`
}

type RescrapeSnapshotEntry struct {
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	Fingerprint string `json:"fingerprint"`
}

type RescrapePlan struct {
	Version         string                  `json:"version"`
	TargetDirectory string                  `json:"target_directory"`
	Identity        string                  `json:"identity"`
	MetadataDigest  string                  `json:"metadata_digest"`
	NFODiff         RescrapeNFODiff         `json:"nfo_diff"`
	Images          []RescrapeImagePlan     `json:"images"`
	PreservedMedia  []RescrapeMediaFile     `json:"preserved_media"`
	Snapshot        []RescrapeSnapshotEntry `json:"snapshot"`
	Warnings        []string                `json:"warnings"`
	Blockers        []string                `json:"blockers"`
}

type RescrapeFileResult struct {
	Role         string `json:"role"`
	Status       string `json:"status"`
	Path         string `json:"path,omitempty"`
	ReplacedPath string `json:"replaced_path,omitempty"`
	KeptPath     string `json:"kept_path,omitempty"`
	Size         int64  `json:"size,omitempty"`
	SHA256       string `json:"sha256,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

type RescrapeReceipt struct {
	TaskID           string               `json:"task_id"`
	PlanVersion      string               `json:"plan_version"`
	TargetDirectory  string               `json:"target_directory"`
	MetadataDigest   string               `json:"metadata_digest"`
	PermissionDigest string               `json:"permission_digest"`
	Partial          bool                 `json:"partial,omitempty"`
	Results          []RescrapeFileResult `json:"results"`
	PreservedMedia   []RescrapeMediaFile  `json:"preserved_media"`
	Warnings         []string             `json:"warnings"`
	CompletedAt      time.Time            `json:"completed_at"`
}

// ValidateLibraryWorkDir checks that targetPath is a valid relative work
// directory beneath the configured library root without symlinks.
func ValidateLibraryWorkDir(cfg Config, targetPath string) (string, error) {
	targetRel := filepath.ToSlash(filepath.Clean(strings.TrimSpace(targetPath)))
	if targetRel == "" || targetRel == "." || !safeRelative(targetRel) {
		return "", ErrNonLibraryPath
	}
	if strings.TrimSpace(cfg.LibraryRoot) == "" {
		return "", ErrLibraryDirNotFound
	}
	library, err := rootPath(cfg.LibraryRoot)
	if err != nil {
		return "", ErrLibraryDirNotFound
	}
	if err := noSymlinks(library, filepath.FromSlash(targetRel)); err != nil {
		return "", fmt.Errorf("%w: %s", ErrNonLibraryPath, err.Error())
	}
	libRoot, err := openRoot(library)
	if err != nil {
		return "", ErrLibraryDirNotFound
	}
	defer libRoot.Close()

	dir, err := openBeneath(libRoot, filepath.FromSlash(targetRel), true)
	if err != nil {
		if os.IsNotExist(err) || errors.Is(err, unix.ENOENT) {
			return "", ErrLibraryDirNotFound
		}
		if errors.Is(err, unix.ENOTDIR) {
			return "", ErrNonLibraryPath
		}
		return "", err
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil || !info.IsDir() {
		return "", ErrNonLibraryPath
	}
	return targetRel, nil
}

// BuildLibraryRescrapePlan inspects an existing organized directory inside the
// configured library root and computes an NFO/poster/landscape diff without
// modifying any file on disk.
func BuildLibraryRescrapePlan(ctx context.Context, cfg Config, opts RescrapeOptions, md metadata.Metadata) (RescrapePlan, error) {
	var plan RescrapePlan
	if err := ctx.Err(); err != nil {
		return plan, err
	}
	if _, _, err := permissions(cfg); err != nil {
		return plan, err
	}
	targetRel := filepath.ToSlash(filepath.Clean(strings.TrimSpace(opts.TargetPath)))
	if targetRel == "" || targetRel == "." || !safeRelative(targetRel) {
		return plan, ErrNonLibraryPath
	}
	identity := metadata.NormalizeNumber(opts.Identity)
	if err := metadata.ValidateQuery(metadata.MetadataQuery{MediaType: "jav", Number: identity}); err != nil {
		return plan, err
	}
	if strings.TrimSpace(cfg.LibraryRoot) == "" {
		return plan, ErrLibraryDirNotFound
	}
	library, err := rootPath(cfg.LibraryRoot)
	if err != nil {
		return plan, ErrLibraryDirNotFound
	}
	if err := noSymlinks(library, filepath.FromSlash(targetRel)); err != nil {
		return plan, fmt.Errorf("%w: %s", ErrNonLibraryPath, err.Error())
	}
	libRoot, err := openRoot(library)
	if err != nil {
		return plan, ErrLibraryDirNotFound
	}
	defer libRoot.Close()

	dir, err := openBeneath(libRoot, filepath.FromSlash(targetRel), true)
	if err != nil {
		if os.IsNotExist(err) || errors.Is(err, unix.ENOENT) {
			return plan, ErrLibraryDirNotFound
		}
		if errors.Is(err, unix.ENOTDIR) {
			return plan, ErrNonLibraryPath
		}
		return plan, err
	}
	defer dir.Close()

	dirInfo, err := dir.Stat()
	if err != nil || !dirInfo.IsDir() {
		return plan, ErrNonLibraryPath
	}

	entries, err := dir.ReadDir(-1)
	if err != nil {
		return plan, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	plan = RescrapePlan{
		TargetDirectory: targetRel,
		Identity:        identity,
		MetadataDigest:  MetadataDigest(md),
		Images:          []RescrapeImagePlan{},
		PreservedMedia:  []RescrapeMediaFile{},
		Snapshot:        []RescrapeSnapshotEntry{},
		Warnings:        []string{"只读预览：尚未修改 NFO 或下载覆盖图片；视频与 STRM 文件将保持原字节不变。"},
		Blockers:        []string{},
	}

	var nfoNames []string
	var imageEntries []RescrapeSnapshotEntry
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".avda-") {
			continue
		}
		var st unix.Stat_t
		if statErr := unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); statErr != nil {
			plan.Blockers = append(plan.Blockers, "无法读取目录项状态："+name)
			continue
		}
		mode := st.Mode & unix.S_IFMT
		if mode == unix.S_IFLNK {
			snap := RescrapeSnapshotEntry{Name: name, Size: st.Size, Fingerprint: fmt.Sprintf("lnk:%d:%d:%d", st.Dev, st.Ino, st.Mode)}
			plan.Snapshot = append(plan.Snapshot, snap)
			plan.Blockers = append(plan.Blockers, "目录包含符号链接："+name)
			continue
		}
		if mode == unix.S_IFDIR {
			sub, subErr := openBeneath(dir, name, true)
			if subErr != nil {
				plan.Blockers = append(plan.Blockers, "无法读取子目录状态："+name)
				continue
			}
			info, statInfoErr := sub.Stat()
			sub.Close()
			if statInfoErr != nil {
				plan.Blockers = append(plan.Blockers, "无法读取子目录状态："+name)
				continue
			}
			plan.Snapshot = append(plan.Snapshot, RescrapeSnapshotEntry{Name: name, Size: info.Size(), Fingerprint: fingerprint(info)})
			continue
		}
		if mode != unix.S_IFREG {
			plan.Snapshot = append(plan.Snapshot, RescrapeSnapshotEntry{Name: name, Size: st.Size, Fingerprint: fmt.Sprintf("special:%d:%d:%d", st.Dev, st.Ino, st.Mode)})
			plan.Blockers = append(plan.Blockers, "目录包含非普通文件："+name)
			continue
		}
		f, openErr := openBeneath(dir, name, false)
		if openErr != nil {
			plan.Blockers = append(plan.Blockers, "无法读取文件状态："+name)
			continue
		}
		info, infoErr := f.Stat()
		f.Close()
		if infoErr != nil || !info.Mode().IsRegular() {
			plan.Blockers = append(plan.Blockers, "无法读取文件状态："+name)
			continue
		}
		fp := fingerprint(info)
		snap := RescrapeSnapshotEntry{Name: name, Size: info.Size(), Fingerprint: fp}
		plan.Snapshot = append(plan.Snapshot, snap)
		ext := strings.ToLower(filepath.Ext(name))
		switch {
		case ext == ".strm":
			plan.PreservedMedia = append(plan.PreservedMedia, RescrapeMediaFile{
				Path:        targetRel + "/" + name,
				Name:        name,
				Kind:        "strm",
				Size:        st.Size,
				Fingerprint: fp,
			})
		case isPrimaryVideoExtension(ext):
			plan.PreservedMedia = append(plan.PreservedMedia, RescrapeMediaFile{
				Path:        targetRel + "/" + name,
				Name:        name,
				Kind:        "video",
				Size:        st.Size,
				Fingerprint: fp,
			})
		case ext == ".nfo":
			nfoNames = append(nfoNames, name)
		case isImageExtension(ext):
			imageEntries = append(imageEntries, snap)
		}
	}

	if md.Number != "" && metadata.NormalizeNumber(md.Number) != identity {
		plan.Blockers = append(plan.Blockers, "元数据番号与目标作品编号不一致")
	}
	if strings.TrimSpace(md.Title) == "" {
		plan.Blockers = append(plan.Blockers, "缺少有效的作品标题元数据，无法生成或更新元数据文件")
	}
	md.Number = identity

	output := normalizeOutputOptions(opts.Output)
	embyDirectory := domain.IsEmbyDirectoryOutput(output.NFOFilename, output.PosterFilename, output.CoverFilename)
	title := truncateRunes(strings.TrimSpace(md.Title), output.MaxTitleLength)
	renderedNFO, nfoErr := renderOutputTemplate(output.NFOFilename, identity, title, md.Maker, md.ReleaseDate, md.Actors, output.ActorSeparator, 1, false)
	if nfoErr != nil {
		plan.Blockers = append(plan.Blockers, nfoErr.Error())
		renderedNFO = identity + ".nfo"
	}
	renderedNFO = component(renderedNFO)
	if renderedNFO == "" {
		renderedNFO = identity + ".nfo"
	}
	if !strings.HasSuffix(strings.ToLower(renderedNFO), ".nfo") {
		renderedNFO += ".nfo"
	}

	existingNFO := pickExistingNFO(nfoNames, renderedNFO, identity)
	targetNFO := renderedNFO
	if existingNFO != "" && !embyDirectory {
		targetNFO = existingNFO
	}

	var beforeContent string
	var nfoEvidence NFOEvidence
	if existingNFO != "" {
		rawNFO, readErr := readRegularBeneath(dir, existingNFO, maxNFOBytes)
		if readErr != nil {
			plan.Blockers = append(plan.Blockers, "无法读取现有 NFO："+existingNFO)
		} else {
			beforeContent = rawNFO
			nfoEvidence = ParseNFOEvidence(rawNFO)
		}
	}

	posterBase := renderImageBase(output.PosterFilename, identity, title, md.Maker, md.ReleaseDate, md.Actors, output.ActorSeparator, identity+"-poster")
	coverBase := renderImageBase(output.CoverFilename, identity, title, md.Maker, md.ReleaseDate, md.Actors, output.ActorSeparator, identity+"-landscape")

	existingPoster, posterSiblings := pickArtworkFiles(imageEntries, posterBase, []string{identity + "-poster", "poster"}, []string{"folder"}, nfoImageForRole(nfoEvidence, "poster"))
	existingCover, coverSiblings := pickArtworkFiles(imageEntries, coverBase, []string{identity + "-landscape", "landscape", "cover"}, []string{"fanart"}, nfoImageForRole(nfoEvidence, "backdrop"))

	if embyDirectory {
		posterSiblings, coverSiblings = nil, nil
	}
	posterPlan := buildImagePlan("poster", targetRel, posterBase, md.PosterURL, opts.IncludePoster, existingPoster, posterSiblings, embyDirectory)
	coverPlan := buildImagePlan("landscape", targetRel, coverBase, md.CoverURL, opts.IncludeCover, existingCover, coverSiblings, embyDirectory)
	plan.Images = []RescrapeImagePlan{posterPlan, coverPlan}

	previewImages := make([]ImageResult, 0, 2)
	for _, img := range plan.Images {
		switch img.Status {
		case "create", "update":
			previewImages = append(previewImages, ImageResult{Role: img.Role, Status: "saved", Path: img.PlannedName})
		default:
			if img.ExistingName != "" {
				previewImages = append(previewImages, ImageResult{Role: img.Role, Status: "saved", Path: img.ExistingName})
			}
		}
	}

	var afterContent string
	if opts.IncludeNFO && strings.TrimSpace(md.Title) != "" {
		nfoBytes, marshalErr := makeNFOWithImages(md, previewImages)
		if marshalErr != nil {
			plan.Blockers = append(plan.Blockers, marshalErr.Error())
		} else {
			afterContent = string(nfoBytes)
		}
	}

	nfoStatus := "skip"
	if opts.IncludeNFO {
		switch {
		case existingNFO == "":
			nfoStatus = "create"
		case beforeContent == afterContent:
			nfoStatus = "unchanged"
		default:
			nfoStatus = "update"
		}
	}
	plan.NFODiff = RescrapeNFODiff{
		TargetPath:    targetRel + "/" + targetNFO,
		TargetName:    targetNFO,
		ExistingPath:  joinRelIfPresent(targetRel, existingNFO),
		ExistingName:  existingNFO,
		Status:        nfoStatus,
		BeforeContent: beforeContent,
		AfterContent:  afterContent,
	}

	versionBlob, _ := json.Marshal(struct {
		Library, Target, Identity string
		Opts                      RescrapeOptions
		Plan                      RescrapePlan
		Permissions               string
	}{library, targetRel, identity, opts, plan, permissionDigest(cfg)})
	sum := sha256.Sum256(versionBlob)
	plan.Version = hex.EncodeToString(sum[:])
	return plan, nil
}

// ApplyLibraryRescrape verifies that the library directory matches the confirmed
// plan snapshot, downloads enabled remote images into memory, re-verifies under
// an exclusive directory lock, and atomically updates only NFO/poster/landscape
// files while leaving video and STRM files untouched.
func ApplyLibraryRescrape(ctx context.Context, cfg Config, opts RescrapeOptions, confirmed RescrapePlan, taskID string, md metadata.Metadata, downloader ImageDownloader) (RescrapeReceipt, error) {
	var zero RescrapeReceipt
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if taskID == "" || confirmed.Version == "" {
		return zero, fmt.Errorf("%w: 任务编号或预览版本无效", ErrStalePlan)
	}
	if len(confirmed.Blockers) > 0 {
		return zero, fmt.Errorf("%w: %s", ErrBlockedPlan, strings.Join(confirmed.Blockers, "；"))
	}
	if metadata.NormalizeNumber(md.Number) != metadata.NormalizeNumber(opts.Identity) || strings.TrimSpace(md.Title) == "" {
		return zero, errors.New("元数据编号不匹配或标题为空")
	}
	fm, _, err := permissions(cfg)
	if err != nil {
		return zero, err
	}
	freshBefore, err := BuildLibraryRescrapePlan(ctx, cfg, opts, md)
	if err != nil {
		return zero, err
	}
	if freshBefore.Version != confirmed.Version {
		return zero, fmt.Errorf("%w: 预览后目录内容或配置已发生变化，请重新生成预览并确认", ErrStalePlan)
	}
	if len(freshBefore.Blockers) > 0 {
		return zero, fmt.Errorf("%w: %s", ErrBlockedPlan, strings.Join(freshBefore.Blockers, "；"))
	}

	if downloader == nil {
		downloader = downloadMetadataImage
	}
	output := normalizeOutputOptions(opts.Output)
	embyDirectory := domain.IsEmbyDirectoryOutput(output.NFOFilename, output.PosterFilename, output.CoverFilename)
	timeout := time.Duration(output.DownloadTimeoutSeconds) * time.Second

	type downloadedAsset struct {
		body   []byte
		ext    string
		sha256 string
	}
	downloaded := map[string]downloadedAsset{}
	downloadFailures := map[string]string{}

	for _, img := range freshBefore.Images {
		if img.Status != "create" && img.Status != "update" {
			continue
		}
		body, ext, reason, dlErr := downloader(ctx, img.SourceURL, maxImageBytes, timeout, nil, img.Role)
		if dlErr != nil {
			return zero, dlErr
		}
		if reason == "" && len(body) > 0 && ext != "" {
			body, ext, reason = prepareDownloadedArtwork(img.Role, img.SourceURL, body, ext, false)
		}
		if embyDirectory && reason == "" && len(body) > 0 {
			body, ext, reason = encodeEmbyArtwork(img.Role, body, ext, maxImageBytes)
		}
		if reason != "" || len(body) == 0 || ext == "" {
			if reason == "" {
				reason = "download_failed"
			}
			downloadFailures[img.Role] = reason
			continue
		}
		sum := sha256.Sum256(body)
		downloaded[img.Role] = downloadedAsset{
			body:   body,
			ext:    ext,
			sha256: hex.EncodeToString(sum[:]),
		}
	}

	library, err := rootPath(cfg.LibraryRoot)
	if err != nil {
		return zero, ErrLibraryDirNotFound
	}
	libRoot, err := openRoot(library)
	if err != nil {
		return zero, ErrLibraryDirNotFound
	}
	defer libRoot.Close()

	if e := unix.Mkdirat(int(libRoot.Fd()), ".avda-staging", 0700); e != nil && !errors.Is(e, unix.EEXIST) {
		return zero, e
	}
	stages, err := openBeneath(libRoot, ".avda-staging", true)
	if err != nil {
		return zero, err
	}
	defer stages.Close()
	if si, statErr := stages.Stat(); statErr != nil || si.Mode().Perm()&0077 != 0 {
		return zero, errors.New("暂存目录权限必须为 0700")
	}

	lockKey := "rescrape-" + digest(freshBefore.TargetDirectory)
	lockfd, err := unix.Openat(int(stages.Fd()), lockKey+".lock", unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return zero, err
	}
	defer unix.Close(lockfd)
	if err = unix.Flock(lockfd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return zero, fmt.Errorf("%w: 目标目录正在执行其他重新刮削任务", ErrStalePlan)
	}
	defer unix.Flock(lockfd, unix.LOCK_UN)

	// Re-verify the target directory snapshot after image downloads and under
	// the lock so concurrent edits abort before touching disk.
	freshUnderLock, err := BuildLibraryRescrapePlan(ctx, cfg, opts, md)
	if err != nil {
		return zero, err
	}
	if freshUnderLock.Version != confirmed.Version {
		return zero, fmt.Errorf("%w: 下载期间目标目录发生变化，已中止更新，请重新预览", ErrStalePlan)
	}

	dir, err := openBeneath(libRoot, filepath.FromSlash(freshUnderLock.TargetDirectory), true)
	if err != nil {
		if os.IsNotExist(err) || errors.Is(err, unix.ENOENT) {
			return zero, ErrLibraryDirNotFound
		}
		return zero, err
	}
	defer dir.Close()

	receipt := RescrapeReceipt{
		TaskID:           taskID,
		PlanVersion:      confirmed.Version,
		TargetDirectory:  freshUnderLock.TargetDirectory,
		MetadataDigest:   freshUnderLock.MetadataDigest,
		PermissionDigest: permissionDigest(cfg),
		Results:          make([]RescrapeFileResult, 0, 3),
		PreservedMedia:   append([]RescrapeMediaFile(nil), freshUnderLock.PreservedMedia...),
		Warnings:         []string{},
		CompletedAt:      time.Now().UTC(),
	}

	effectiveNFOImages := make([]ImageResult, 0, len(freshUnderLock.Images))
	savedCount := 0
	unchangedCount := 0
	failedCount := 0

	for _, img := range freshUnderLock.Images {
		if img.Status == "skip" || img.Status == "unavailable" {
			if img.ExistingName != "" {
				effectiveNFOImages = append(effectiveNFOImages, ImageResult{Role: img.Role, Status: "saved", Path: img.ExistingName})
			}
			receipt.Results = append(receipt.Results, RescrapeFileResult{
				Role:     img.Role,
				Status:   "skipped",
				KeptPath: img.ExistingPath,
				Reason:   img.Status,
			})
			if img.Status == "unavailable" {
				receipt.Warnings = append(receipt.Warnings, imageWarning(img.Role, "no_source_url"))
			}
			continue
		}
		if reason, failed := downloadFailures[img.Role]; failed {
			failedCount++
			if img.ExistingName != "" {
				effectiveNFOImages = append(effectiveNFOImages, ImageResult{Role: img.Role, Status: "saved", Path: img.ExistingName})
			}
			receipt.Results = append(receipt.Results, RescrapeFileResult{
				Role:     img.Role,
				Status:   "failed",
				KeptPath: img.ExistingPath,
				Reason:   reason,
			})
			receipt.Warnings = append(receipt.Warnings, imageWarning(img.Role, reason))
			continue
		}
		asset := downloaded[img.Role]
		targetName := img.TargetBase + asset.ext
		targetPath := freshUnderLock.TargetDirectory + "/" + targetName
		if !safeRelative(targetName) || filepath.Base(targetName) != targetName {
			failedCount++
			if img.ExistingName != "" {
				effectiveNFOImages = append(effectiveNFOImages, ImageResult{Role: img.Role, Status: "saved", Path: img.ExistingName})
			}
			receipt.Results = append(receipt.Results, RescrapeFileResult{
				Role:     img.Role,
				Status:   "failed",
				KeptPath: img.ExistingPath,
				Reason:   "invalid_target_name",
			})
			continue
		}
		if writeErr := writeRescrapeFileAtomically(ctx, dir, targetName, asset.body, cfg, fm, taskID); writeErr != nil {
			failedCount++
			if img.ExistingName != "" {
				effectiveNFOImages = append(effectiveNFOImages, ImageResult{Role: img.Role, Status: "saved", Path: img.ExistingName})
			}
			receipt.Results = append(receipt.Results, RescrapeFileResult{
				Role:     img.Role,
				Status:   "failed",
				KeptPath: img.ExistingPath,
				Reason:   "write_failed",
			})
			receipt.Warnings = append(receipt.Warnings, imageWarning(img.Role, "write_failed"))
			continue
		}
		var replacedPath string
		if img.ExistingName != "" && img.ExistingName != targetName &&
			(!embyDirectory || strings.EqualFold(strings.TrimSuffix(img.ExistingName, filepath.Ext(img.ExistingName)), img.TargetBase)) {
			if unlinkErr := unix.Unlinkat(int(dir.Fd()), img.ExistingName, 0); unlinkErr != nil && !errors.Is(unlinkErr, unix.ENOENT) {
				receipt.Warnings = append(receipt.Warnings, "已保存新图片 "+targetName+"，但移除旧图片 "+img.ExistingName+" 失败。")
			} else {
				replacedPath = img.ExistingPath
			}
		}
		savedCount++
		effectiveNFOImages = append(effectiveNFOImages, ImageResult{Role: img.Role, Status: "saved", Path: targetName})
		receipt.Results = append(receipt.Results, RescrapeFileResult{
			Role:         img.Role,
			Status:       "saved",
			Path:         targetPath,
			ReplacedPath: replacedPath,
			Size:         int64(len(asset.body)),
			SHA256:       asset.sha256,
		})
		writtenNames := map[string]bool{targetName: true}
		for _, sibName := range img.SiblingNames {
			sibBase := strings.TrimSuffix(sibName, filepath.Ext(sibName))
			sibTarget := sibBase + asset.ext
			if !safeRelative(sibTarget) || filepath.Base(sibTarget) != sibTarget {
				failedCount++
				receipt.Results = append(receipt.Results, RescrapeFileResult{
					Role:     img.Role,
					Status:   "failed",
					KeptPath: joinRelIfPresent(freshUnderLock.TargetDirectory, sibName),
					Reason:   "invalid_target_name",
				})
				continue
			}
			if !writtenNames[sibTarget] {
				if writeErr := writeRescrapeFileAtomically(ctx, dir, sibTarget, asset.body, cfg, fm, taskID); writeErr != nil {
					failedCount++
					receipt.Results = append(receipt.Results, RescrapeFileResult{
						Role:     img.Role,
						Status:   "failed",
						KeptPath: joinRelIfPresent(freshUnderLock.TargetDirectory, sibName),
						Reason:   "write_failed",
					})
					receipt.Warnings = append(receipt.Warnings, imageWarning(img.Role, "write_failed"))
					continue
				}
				writtenNames[sibTarget] = true
			}
			var sibReplaced string
			if sibName != sibTarget {
				if unlinkErr := unix.Unlinkat(int(dir.Fd()), sibName, 0); unlinkErr != nil && !errors.Is(unlinkErr, unix.ENOENT) {
					receipt.Warnings = append(receipt.Warnings, "已保存新图片 "+sibTarget+"，但移除旧图片 "+sibName+" 失败。")
				} else {
					sibReplaced = joinRelIfPresent(freshUnderLock.TargetDirectory, sibName)
				}
			}
			savedCount++
			receipt.Results = append(receipt.Results, RescrapeFileResult{
				Role:         img.Role,
				Status:       "saved",
				Path:         freshUnderLock.TargetDirectory + "/" + sibTarget,
				ReplacedPath: sibReplaced,
				Size:         int64(len(asset.body)),
				SHA256:       asset.sha256,
			})
		}
	}

	if opts.IncludeNFO {
		nfoMD := md
		nfoMD.Number = freshUnderLock.Identity
		nfoBytes, nfoErr := makeNFOWithImages(nfoMD, effectiveNFOImages)
		if nfoErr != nil {
			failedCount++
			receipt.Results = append(receipt.Results, RescrapeFileResult{
				Role:     "nfo",
				Status:   "failed",
				KeptPath: freshUnderLock.NFODiff.ExistingPath,
				Reason:   nfoErr.Error(),
			})
			receipt.Warnings = append(receipt.Warnings, "生成 NFO 失败："+nfoErr.Error())
		} else if freshUnderLock.NFODiff.ExistingName == freshUnderLock.NFODiff.TargetName && string(nfoBytes) == freshUnderLock.NFODiff.BeforeContent {
			unchangedCount++
			receipt.Results = append(receipt.Results, RescrapeFileResult{
				Role:   "nfo",
				Status: "unchanged",
				Path:   freshUnderLock.NFODiff.TargetPath,
				Size:   int64(len(nfoBytes)),
				SHA256: bytesSHA256(nfoBytes),
			})
		} else if writeErr := writeRescrapeFileAtomically(ctx, dir, freshUnderLock.NFODiff.TargetName, nfoBytes, cfg, fm, taskID); writeErr != nil {
			failedCount++
			receipt.Results = append(receipt.Results, RescrapeFileResult{
				Role:     "nfo",
				Status:   "failed",
				KeptPath: freshUnderLock.NFODiff.ExistingPath,
				Reason:   "write_failed",
			})
			receipt.Warnings = append(receipt.Warnings, "写入 NFO 失败。")
		} else {
			savedCount++
			receipt.Results = append(receipt.Results, RescrapeFileResult{
				Role:   "nfo",
				Status: "saved",
				Path:   freshUnderLock.NFODiff.TargetPath,
				Size:   int64(len(nfoBytes)),
				SHA256: bytesSHA256(nfoBytes),
			})
		}
	} else {
		receipt.Results = append(receipt.Results, RescrapeFileResult{
			Role:     "nfo",
			Status:   "skipped",
			KeptPath: freshUnderLock.NFODiff.ExistingPath,
			Reason:   "skip",
		})
	}

	if err = dir.Sync(); err != nil {
		return receipt, err
	}

	if failedCount > 0 {
		receipt.Partial = savedCount > 0 || unchangedCount > 0
		if !receipt.Partial {
			return receipt, errors.New("重新刮削更新全部失败，已保留原有元数据文件")
		}
	}
	return receipt, nil
}

func writeRescrapeFileAtomically(ctx context.Context, dir *os.File, name string, data []byte, cfg Config, fm fs.FileMode, taskID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !safeRelative(name) || filepath.Base(name) != name {
		return errors.New("目标文件名无效")
	}
	tmpName := fmt.Sprintf(".avda-rescrape-%s-%d", digest(taskID)[:12], time.Now().UnixNano())
	fd, err := unix.Openat(int(dir.Fd()), tmpName, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	tmp := os.NewFile(uintptr(fd), tmpName)
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = unix.Unlinkat(int(dir.Fd()), tmpName, 0)
		}
	}()
	_, err = io.Copy(tmp, &contextReader{ctx, bytes.NewReader(data)})
	if err == nil {
		err = owned(tmp, cfg, fm)
	}
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	var st unix.Stat_t
	if statErr := unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); statErr == nil {
		if st.Mode&unix.S_IFMT != unix.S_IFREG {
			return errors.New("目标文件不是普通文件")
		}
	} else if !errors.Is(statErr, unix.ENOENT) {
		return statErr
	}
	if err = unix.Renameat(int(dir.Fd()), tmpName, int(dir.Fd()), name); err != nil {
		return err
	}
	cleanupTmp = false
	return nil
}

func bytesSHA256(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func readRegularBeneath(dir *os.File, name string, limit int64) (string, error) {
	f, err := openBeneath(dir, name, false)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return "", errors.New("invalid NFO file")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit || !utf8.Valid(data) {
		return "", errors.New("invalid NFO content")
	}
	return string(data), nil
}

func pickExistingNFO(names []string, expectedName, identity string) string {
	if len(names) == 0 {
		return ""
	}
	for _, name := range names {
		if strings.EqualFold(name, expectedName) {
			return name
		}
	}
	normalizedID := strings.ToUpper(strings.ReplaceAll(identity, "-", ""))
	var matches []string
	for _, name := range names {
		parsed := ParseMediaIdentity(name)
		if parsed.Number != "" && strings.ToUpper(strings.ReplaceAll(parsed.Number, "-", "")) == normalizedID {
			matches = append(matches, name)
		}
	}
	if len(matches) == 1 {
		return matches[0]
	}
	if len(names) == 1 {
		return names[0]
	}
	return ""
}

func renderImageBase(template, identity, title, maker, releaseDate string, actors []string, separator, fallback string) string {
	rendered, err := renderOutputTemplate(template, identity, title, maker, releaseDate, actors, separator, 1, false)
	if err == nil {
		if cleaned := component(rendered); cleaned != "" {
			return cleaned
		}
	}
	return component(fallback)
}

func nfoImageForRole(ev NFOEvidence, role string) string {
	if !ev.Valid {
		return ""
	}
	for _, img := range ev.Images {
		if strings.EqualFold(img.Role, role) && filepath.Base(img.Path) == img.Path {
			return img.Path
		}
	}
	return ""
}

func pickArtworkFiles(images []RescrapeSnapshotEntry, targetBase string, aliases []string, fallbackAliases []string, nfoHint string) (*RescrapeSnapshotEntry, []string) {
	seen := make(map[string]bool)
	var matches []RescrapeSnapshotEntry
	addMatch := func(entry RescrapeSnapshotEntry) {
		if seen[entry.Name] {
			return
		}
		seen[entry.Name] = true
		matches = append(matches, entry)
	}

	candidates := append([]string{targetBase}, aliases...)
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		for i := range images {
			stem := strings.TrimSuffix(images[i].Name, filepath.Ext(images[i].Name))
			if strings.EqualFold(stem, candidate) {
				addMatch(images[i])
			}
		}
	}
	if nfoHint != "" {
		for i := range images {
			if images[i].Name == nfoHint {
				addMatch(images[i])
			}
		}
	}
	if len(matches) == 0 {
		for _, candidate := range fallbackAliases {
			if candidate == "" {
				continue
			}
			for i := range images {
				stem := strings.TrimSuffix(images[i].Name, filepath.Ext(images[i].Name))
				if strings.EqualFold(stem, candidate) {
					addMatch(images[i])
				}
			}
		}
	}
	if len(matches) == 0 {
		return nil, nil
	}

	primaryIdx := 0
	foundPreferred := false
	if targetBase != "" {
		for i, m := range matches {
			stem := strings.TrimSuffix(m.Name, filepath.Ext(m.Name))
			if strings.EqualFold(stem, targetBase) {
				primaryIdx = i
				foundPreferred = true
				break
			}
		}
	}
	if !foundPreferred && nfoHint != "" {
		for i, m := range matches {
			if m.Name == nfoHint {
				primaryIdx = i
				break
			}
		}
	}
	primary := matches[primaryIdx]
	var siblings []string
	for i, m := range matches {
		if i != primaryIdx {
			siblings = append(siblings, m.Name)
		}
	}
	return &primary, siblings
}

func buildImagePlan(role, targetDir, targetBase, sourceURL string, enabled bool, existing *RescrapeSnapshotEntry, siblings []string, embyDirectory bool) RescrapeImagePlan {
	if existing != nil && !embyDirectory {
		if existingStem := component(strings.TrimSuffix(existing.Name, filepath.Ext(existing.Name))); existingStem != "" {
			targetBase = existingStem
		}
	}
	p := RescrapeImagePlan{
		Role:         role,
		TargetBase:   targetBase,
		SiblingNames: append([]string(nil), siblings...),
		SourceURL:    strings.TrimSpace(sourceURL),
	}
	if existing != nil {
		p.ExistingName = existing.Name
		p.ExistingPath = targetDir + "/" + existing.Name
		p.ExistingSize = existing.Size
	}
	if !enabled {
		p.Status = "skip"
		return p
	}
	if p.SourceURL == "" {
		p.Status = "unavailable"
		return p
	}
	p.PlannedName = targetBase + estimatedImageExt(p.SourceURL)
	if embyDirectory {
		p.PlannedName = targetBase + ".jpg"
	}
	if existing != nil {
		p.Status = "update"
	} else {
		p.Status = "create"
	}
	return p
}

func estimatedImageExt(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ".jpg"
	}
	switch strings.ToLower(path.Ext(u.Path)) {
	case ".webp":
		return ".webp"
	case ".png":
		return ".png"
	case ".gif":
		return ".gif"
	default:
		return ".jpg"
	}
}

func joinRelIfPresent(dir, name string) string {
	if name == "" {
		return ""
	}
	return dir + "/" + name
}

func isPrimaryVideoExtension(ext string) bool {
	switch strings.ToLower(ext) {
	case ".mp4", ".mkv", ".avi", ".mov", ".wmv", ".m4v", ".ts", ".flv", ".webm", ".iso":
		return true
	default:
		return false
	}
}
