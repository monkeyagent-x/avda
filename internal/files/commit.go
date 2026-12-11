package files

import (
	"avda/internal/domain"
	"avda/internal/metadata"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

var ErrStalePlan = errors.New("整理预览已过期，请重新生成并确认")
var ErrBlockedPlan = errors.New("整理预览存在阻断项")
var ErrTargetExists = errors.New("整理目标发生变化，请重新生成预览并确认")

type ArchivedFile struct {
	Path        string `json:"path"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Kind        string `json:"kind,omitempty"`
}
type ImageResult struct {
	Role   string `json:"role"`
	Status string `json:"status"`
	Path   string `json:"path,omitempty"`
	Reason string `json:"reason,omitempty"`
}
type Receipt struct {
	TaskID           string         `json:"task_id"`
	PlanVersion      string         `json:"plan_version"`
	TransferMode     string         `json:"transfer_mode"`
	TargetDirectory  string         `json:"target_directory"`
	MetadataDigest   string         `json:"metadata_digest"`
	RootDigest       string         `json:"root_digest"`
	FileMode         string         `json:"file_mode"`
	DirMode          string         `json:"dir_mode"`
	PermissionDigest string         `json:"permission_digest"`
	Files            []ArchivedFile `json:"files"`
	Images           []ImageResult  `json:"images,omitempty"`
	CompletedAt      time.Time      `json:"completed_at"`
	Warnings         []string       `json:"warnings"`
}

// Progress is a durable snapshot callback. BytesDone/BytesTotal describe the
// current phase; a zero total means that phase's length is not yet known.
type Progress struct {
	Phase       string
	CurrentFile string
	BytesDone   int64
	BytesTotal  int64
}
type ProgressFunc func(Progress) error

const manifestName = ".avda-receipt.json"

func receiptName(taskID string) string {
	return ".avda-receipt-" + digest(taskID)[:32] + ".json"
}

func digest(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func MetadataDigest(md metadata.Metadata) string { return digest(md) }
func permissionDigest(cfg Config) string {
	f, d, _ := permissions(cfg)
	return digest([]any{f, d, cfg.UID, cfg.GID})
}
func permissions(cfg Config) (fs.FileMode, fs.FileMode, error) {
	f, d := cfg.FileMode, cfg.DirMode
	if f == 0 {
		f = 0644
	}
	if d == 0 {
		d = 0755
	}
	if f&^0777 != 0 || d&^0777 != 0 || f&0400 == 0 || d&0700 != 0700 {
		return 0, 0, errors.New("无效文件权限配置")
	}
	for _, id := range []*int{cfg.UID, cfg.GID} {
		if id != nil && (*id < -1 || int64(*id) > 4294967294) {
			return 0, 0, errors.New("无效 UID/GID")
		}
	}
	return f, d, nil
}
func rootsOverlap(a, b string) bool {
	r, e := filepath.Rel(a, b)
	if e == nil && (r == "." || !strings.HasPrefix(r, ".."+string(filepath.Separator)) && r != "..") {
		return true
	}
	r, e = filepath.Rel(b, a)
	return e == nil && (r == "." || !strings.HasPrefix(r, ".."+string(filepath.Separator)) && r != "..")
}
func fingerprint(i fs.FileInfo) string {
	s, ok := i.Sys().(*syscall.Stat_t)
	if ok {
		return fmt.Sprintf("%d:%d:%d:%d:%d", s.Dev, s.Ino, i.Size(), i.ModTime().UnixNano(), i.Mode())
	}
	return fmt.Sprintf("%d:%d:%d", i.Size(), i.ModTime().UnixNano(), i.Mode())
}

// openBeneath walks every component with O_NOFOLLOW. All subsequent access uses
// pinned directory descriptors, including publication, preventing symlink races.
func openBeneath(root *os.File, rel string, dir bool) (*os.File, error) {
	if rel != "." && !safeRelative(rel) {
		return nil, errors.New("不安全路径")
	}
	fd, e := unix.Dup(int(root.Fd()))
	if e != nil {
		return nil, e
	}
	parts := strings.Split(rel, string(filepath.Separator))
	for i, p := range parts {
		flags := unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK
		if i < len(parts)-1 || dir {
			flags |= unix.O_DIRECTORY
		}
		n, e := unix.Openat(fd, p, flags, 0)
		unix.Close(fd)
		if e != nil {
			return nil, e
		}
		fd = n
	}
	return os.NewFile(uintptr(fd), rel), nil
}
func openRoot(path string) (*os.File, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("根目录必须为绝对路径")
	}
	fd, e := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if e != nil {
		return nil, e
	}
	base := os.NewFile(uintptr(fd), "/")
	defer base.Close()
	if path == "/" {
		return openBeneath(base, ".", true)
	}
	return openBeneath(base, strings.TrimPrefix(path, "/"), true)
}
func rootIdentity(path string) string {
	i, e := os.Stat(path)
	if e != nil {
		return "unavailable"
	}
	s, ok := i.Sys().(*syscall.Stat_t)
	if !ok {
		return "unsupported"
	}
	return fmt.Sprintf("%s:%d:%d", path, s.Dev, s.Ino)
}
func rootDigest(a, b string) string { return digest([]string{rootIdentity(a), rootIdentity(b)}) }
func matchesPermissions(i fs.FileInfo, cfg Config, mode fs.FileMode) bool {
	if i.Mode().Perm() != mode {
		return false
	}
	s, ok := i.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	if cfg.UID != nil && *cfg.UID != -1 && uint32(*cfg.UID) != s.Uid {
		return false
	}
	return cfg.GID == nil || *cfg.GID == -1 || uint32(*cfg.GID) == s.Gid
}
func owned(f *os.File, cfg Config, mode fs.FileMode) error {
	uid, gid := -1, -1
	if cfg.UID != nil {
		uid = *cfg.UID
	}
	if cfg.GID != nil {
		gid = *cfg.GID
	}
	if uid != -1 || gid != -1 {
		info, e := f.Stat()
		if e != nil {
			return e
		}
		if stat, ok := info.Sys().(*syscall.Stat_t); ok {
			if uid != -1 && uint32(uid) == stat.Uid {
				uid = -1
			}
			if gid != -1 && uint32(gid) == stat.Gid {
				gid = -1
			}
		}
		if uid != -1 || gid != -1 {
			if e := f.Chown(uid, gid); e != nil {
				return e
			}
		}
	}
	return f.Chmod(mode)
}

// Commit prepares a private destination and publishes it atomically without
// replacement. The selected transfer mode determines whether source files are
// retained, copied and then removed, or renamed directly into the stage.
func Commit(ctx context.Context, cfg Config, req Request, confirmed Plan, taskID string, md metadata.Metadata) (Receipt, error) {
	return commit(ctx, cfg, req, confirmed, taskID, md, nil)
}

// CommitWithProgress performs the same receipt-safe transfer as Commit and
// reports throttled progress for destination preparation and source handling.
func CommitWithProgress(ctx context.Context, cfg Config, req Request, confirmed Plan, taskID string, md metadata.Metadata, progress ProgressFunc) (Receipt, error) {
	return commitWithProgress(ctx, cfg, req, confirmed, taskID, md, nil, progress)
}

func recoverableReceiptHeader(ctx context.Context, root *os.File, target, task, version, md, perm, roots, transferMode string, cfg Config) bool {
	if err := ctx.Err(); err != nil {
		return false
	}
	dir, err := openBeneath(root, target, true)
	if err != nil {
		return false
	}
	defer dir.Close()
	f, err := openBeneath(dir, receiptName(task), false)
	if err != nil {
		return false
	}
	defer f.Close()
	blob, err := io.ReadAll(io.LimitReader(f, 2<<20))
	var receipt Receipt
	if err != nil || json.Unmarshal(blob, &receipt) != nil {
		return false
	}
	if receipt.TransferMode == "" {
		receipt.TransferMode = "move"
	}
	if receipt.TaskID != task || receipt.PlanVersion != version || receipt.TransferMode != transferMode ||
		receipt.MetadataDigest != md || receipt.PermissionDigest != perm || receipt.RootDigest != roots || receipt.TargetDirectory != target {
		return false
	}
	fm, dm, err := permissions(cfg)
	if err != nil {
		return false
	}
	dirInfo, err := dir.Stat()
	if err != nil || !dirInfo.IsDir() || !matchesPermissions(dirInfo, cfg, dm) {
		return false
	}
	manifestInfo, err := f.Stat()
	if err != nil || !matchesPermissions(manifestInfo, cfg, fm) {
		return false
	}
	seen := map[string]bool{}
	for _, file := range receipt.Files {
		if !safeRelative(file.Path) || filepath.Base(file.Path) != file.Path || seen[file.Path] {
			return false
		}
		seen[file.Path] = true
		published, openErr := openBeneath(dir, file.Path, false)
		if openErr != nil {
			return false
		}
		info, statErr := published.Stat()
		published.Close()
		if statErr != nil || !info.Mode().IsRegular() || info.Size() != file.Size || !matchesPermissions(info, cfg, fm) {
			return false
		}
	}
	return true
}

// HasRecoverablePublishedCommit verifies that a previous commit for this exact
// operation and plan was fully published and that every remaining source is
// either already gone or still matches the confirmed fingerprint. It is used
// only to resume the final source cleanup after a published move was interrupted.
func HasRecoverablePublishedCommit(ctx context.Context, cfg Config, req Request, confirmed Plan, taskID string, md metadata.Metadata) bool {
	if taskID == "" || confirmed.Version == "" || len(confirmed.Blockers) > 0 {
		return false
	}
	if metadata.NormalizeNumber(md.Number) != metadata.NormalizeNumber(req.Identity) || strings.TrimSpace(md.Title) == "" || req.MetadataDigest != MetadataDigest(md) {
		return false
	}
	if err := normalizeTransferMode(&req); err != nil || confirmed.TransferMode != req.TransferMode || req.TransferMode == "copy" {
		return false
	}
	configuredRoot, err := configuredImportRoot(cfg, req.SourceRoot)
	if err != nil {
		return false
	}
	sourcePath, err := rootPath(configuredRoot)
	if err != nil {
		return false
	}
	libraryPath, err := rootPath(cfg.LibraryRoot)
	if err != nil || rootsOverlap(sourcePath, libraryPath) {
		return false
	}
	sourceRoot, err := openRoot(sourcePath)
	if err != nil {
		return false
	}
	defer sourceRoot.Close()
	libraryRoot, err := openRoot(libraryPath)
	if err != nil {
		return false
	}
	defer libraryRoot.Close()
	if !recoverableReceiptHeader(ctx, libraryRoot, confirmed.TargetDirectory, taskID, confirmed.Version,
		MetadataDigest(md), permissionDigest(cfg), rootDigest(sourcePath, libraryPath), req.TransferMode, cfg) {
		return false
	}
	for _, entry := range confirmed.Entries {
		if entry.Source == "" || entry.ConflictAction == "skip" {
			continue
		}
		source := filepath.FromSlash(entry.Source)
		if !safeRelative(source) {
			return false
		}
		parent, openErr := openBeneath(sourceRoot, filepath.Dir(source), true)
		if errors.Is(openErr, fs.ErrNotExist) {
			continue
		}
		if openErr != nil {
			return false
		}
		info, statErr := statRegularBeneath(parent, filepath.Base(source), entry.Fingerprint)
		if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
			parent.Close()
			return false
		}
		if info != nil {
			if accessErr := unix.Faccessat(int(parent.Fd()), ".", unix.W_OK|unix.X_OK, unix.AT_EACCESS); accessErr != nil {
				parent.Close()
				return false
			}
		}
		parent.Close()
	}
	return true
}

// hook is package-private and used only by fault-injection tests.
func commit(ctx context.Context, cfg Config, req Request, p Plan, taskID string, md metadata.Metadata, hook func(string) error) (Receipt, error) {
	return commitWithProgress(ctx, cfg, req, p, taskID, md, hook, nil)
}

func commitWithProgress(ctx context.Context, cfg Config, req Request, p Plan, taskID string, md metadata.Metadata, hook func(string) error, progress ProgressFunc) (result Receipt, retErr error) {
	var zero Receipt
	if taskID == "" || p.Version == "" || !safeRelative(p.TargetDirectory) {
		return zero, fmt.Errorf("%w: task ID、预览版本或目标目录无效", ErrStalePlan)
	}
	if e := normalizeTransferMode(&req); e != nil {
		return zero, fmt.Errorf("%w: 整理方式无效: %v", ErrStalePlan, e)
	}
	planTransferMode := p.TransferMode
	if planTransferMode == "" {
		planTransferMode = "move"
	}
	if planTransferMode != req.TransferMode {
		return zero, fmt.Errorf("%w: 预览整理方式 %q 与提交整理方式 %q 不一致", ErrStalePlan, planTransferMode, req.TransferMode)
	}
	req.Output = normalizeOutputOptions(req.Output)
	if req.ConflictPolicy == "" {
		req.ConflictPolicy = "skip"
	}
	if metadata.NormalizeNumber(md.Number) != metadata.NormalizeNumber(req.Identity) || strings.TrimSpace(md.Title) == "" {
		return zero, errors.New("元数据编号不匹配或标题为空")
	}
	if req.MetadataDigest != MetadataDigest(md) {
		return zero, fmt.Errorf("%w: 元数据摘要与预览不一致", ErrStalePlan)
	}
	fm, dm, e := permissions(cfg)
	if e != nil {
		return zero, e
	}
	var nfo []byte
	if req.Output.WriteNFO {
		nfo, e = makeNFO(md)
		if e != nil {
			return zero, e
		}
	}
	configuredSourceRoot, e := configuredImportRoot(cfg, req.SourceRoot)
	if e != nil {
		return zero, e
	}
	srcPath, e := rootPath(configuredSourceRoot)
	if e != nil {
		return zero, e
	}
	dstPath, e := rootPath(cfg.LibraryRoot)
	if e != nil {
		return zero, e
	}
	if rootsOverlap(srcPath, dstPath) {
		return zero, errors.New("来源与媒体库根目录不得重叠")
	}
	src, e := openRoot(srcPath)
	if e != nil {
		return zero, e
	}
	defer src.Close()
	dst, e := openRoot(dstPath)
	if e != nil {
		return zero, e
	}
	defer dst.Close()
	// First recognize a completed publish, even if its SQLite save was interrupted.
	totalBytes := planBytes(p, nfo)
	if r, e := readReceipt(ctx, dst, p.TargetDirectory, taskID, p.Version, MetadataDigest(md), permissionDigest(cfg), rootDigest(srcPath, dstPath), req.TransferMode, cfg); e == nil {
		publishedDir, se := openBeneath(dst, p.TargetDirectory, true)
		if se != nil {
			return zero, se
		}
		se = publishedDir.Sync()
		publishedDir.Close()
		if se != nil {
			return zero, se
		}
		parent, se := openBeneath(dst, filepath.Dir(p.TargetDirectory), true)
		if se != nil {
			return zero, se
		}
		se = parent.Sync()
		parent.Close()
		if se != nil {
			return zero, se
		}
		stageParent, se := openBeneath(dst, ".avda-staging", true)
		if se != nil {
			return zero, se
		}
		se = stageParent.Sync()
		stageParent.Close()
		if se != nil {
			return zero, se
		}
		if se = dst.Sync(); se != nil {
			return zero, se
		}
		if hook != nil {
			if se = hook("receipt_sync"); se != nil {
				return zero, se
			}
		}
		if req.TransferMode == "move" {
			if se = movePlannedSources(ctx, src, p, progress, hook); se != nil {
				return zero, se
			}
		} else if req.TransferMode == "direct_move" {
			if se = movePlannedSources(ctx, src, generatedNFOSourcePlan(p), progress, hook); se != nil {
				return zero, se
			}
			if se = removeEmptyPlannedDirectories(src, p.SourceDirectory, directSourceEntries(p)); se != nil {
				return zero, se
			}
			if se = removePublishedStageOwner(dst, p.TargetDirectory); se != nil {
				return zero, se
			}
		}
		if progress != nil {
			if e = progress(Progress{Phase: "complete", BytesDone: totalBytes, BytesTotal: totalBytes}); e != nil {
				return zero, e
			}
		}
		return r, nil
	} else if !errors.Is(e, fs.ErrNotExist) {
		return zero, e
	}
	if e = unix.Mkdirat(int(dst.Fd()), ".avda-staging", 0700); e != nil && !errors.Is(e, unix.EEXIST) {
		return zero, e
	}
	stages, e := openBeneath(dst, ".avda-staging", true)
	if e != nil {
		return zero, e
	}
	defer stages.Close()
	// Refuse externally writable staging directories.
	si, e := stages.Stat()
	if e != nil || si.Mode().Perm()&0077 != 0 {
		return zero, errors.New("暂存目录权限必须为 0700")
	}
	key := digest(taskID)
	lockfd, e := unix.Openat(int(stages.Fd()), key+".lock", unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if e != nil {
		return zero, e
	}
	defer unix.Close(lockfd)
	if e = unix.Flock(lockfd, unix.LOCK_EX|unix.LOCK_NB); e != nil {
		return zero, errors.New("该任务文件整理正在运行")
	}
	defer unix.Flock(lockfd, unix.LOCK_UN)
	if e = cleanAbandoned(stages, key, taskID, rootDigest(srcPath, dstPath), src); e != nil {
		return zero, e
	}
	fresh, e := BuildWithMetadata(ctx, cfg, req, md)
	if e != nil {
		return zero, e
	}
	if fresh.Version != p.Version {
		return zero, fmt.Errorf("%w: 预览版本 %s，当前文件状态生成的版本 %s", ErrStalePlan, p.Version, fresh.Version)
	}
	if len(fresh.Blockers) > 0 {
		return zero, fmt.Errorf("%w: %s", ErrBlockedPlan, strings.Join(fresh.Blockers, "；"))
	}
	p = fresh
	stageName := key + "-" + fmt.Sprint(time.Now().UnixNano())
	if e = unix.Mkdirat(int(stages.Fd()), stageName, 0700); e != nil {
		return zero, e
	}
	stage, e := openBeneath(stages, stageName, true)
	if e != nil {
		return zero, e
	}
	defer stage.Close()
	var directSources []stagedSource
	ownerWritten := false
	// Cleanup is restricted to this attempt's fresh, private directory. A direct
	// move stage must first return any renamed sources to their original paths.
	published := false
	defer func() {
		if published {
			return
		}
		if req.TransferMode == "direct_move" && ownerWritten {
			if rollbackErr := restoreDirectSourcesFromStage(src, stage, directSources); rollbackErr != nil {
				retErr = fmt.Errorf("直接移动未发布，来源回滚未完成；暂存内容已保留供重试恢复: %w", rollbackErr)
				return
			}
		}
		children, _ := stage.ReadDir(-1)
		for _, child := range children {
			_ = unix.Unlinkat(int(stage.Fd()), child.Name(), 0)
		}
		_ = unix.Unlinkat(int(stages.Fd()), stageName, unix.AT_REMOVEDIR)
	}()
	if req.TransferMode == "direct_move" {
		directSources, e = describeDirectSources(src, p, cfg)
		if e != nil {
			return zero, e
		}
	}
	owner := stageOwner{TaskID: taskID, Version: p.Version, Roots: rootDigest(srcPath, dstPath), TransferMode: req.TransferMode, Sources: directSources}
	ownerBlob, _ := json.Marshal(owner)
	ofd, err := unix.Openat(int(stage.Fd()), stageOwnerName, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return zero, err
	}
	ownerFile := os.NewFile(uintptr(ofd), stageOwnerName)
	_, err = ownerFile.Write(ownerBlob)
	if err == nil {
		err = ownerFile.Sync()
	}
	ownerFile.Close()
	if err != nil {
		return zero, err
	}
	if err = stage.Sync(); err != nil {
		return zero, err
	}
	ownerWritten = true
	r := Receipt{TaskID: taskID, PlanVersion: p.Version, TransferMode: req.TransferMode, TargetDirectory: p.TargetDirectory, MetadataDigest: MetadataDigest(md), PermissionDigest: permissionDigest(cfg), RootDigest: rootDigest(srcPath, dstPath), FileMode: fmt.Sprintf("%04o", fm), DirMode: fmt.Sprintf("%04o", dm), CompletedAt: time.Now().UTC(), Warnings: []string{}, Files: []ArchivedFile{}, Images: []ImageResult{}}
	if progress != nil {
		if e = progress(Progress{Phase: "prepare", BytesTotal: totalBytes}); e != nil {
			return zero, e
		}
	}
	bytesDone := int64(0)
	manifest := receiptName(taskID)
	reserved := map[string]bool{manifest: true, stageOwnerName: true}
	for _, entry := range p.Entries {
		if e = ctx.Err(); e != nil {
			return zero, e
		}
		name := filepath.Base(entry.Target)
		if entry.Target != filepath.Join(p.TargetDirectory, name) || !safeRelative(name) || name == manifestName || name == stageOwnerName || strings.HasPrefix(name, ".avda-receipt-") {
			return zero, ErrStalePlan
		}
		reserved[name] = true
		if entry.ConflictAction == "skip" {
			continue
		}
		if entry.Kind == "generated_nfo" {
			// NFO image references are written after image downloads complete so
			// the file never points at an image that failed to save.
			continue
		}
		if req.TransferMode == "direct_move" && entry.Source != "" {
			// Source files are renamed into the destination-side stage immediately
			// before publication; all generated artifacts are prepared first.
			continue
		}
		in, e := openBeneath(src, entry.Source, false)
		if e != nil {
			return zero, e
		}
		before, e := in.Stat()
		if e != nil || !before.Mode().IsRegular() || fingerprint(before) != entry.Fingerprint {
			in.Close()
			return zero, ErrStalePlan
		}
		outfd, err := unix.Openat(int(stage.Fd()), name, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
		if err != nil {
			in.Close()
			return zero, err
		}
		out := os.NewFile(uintptr(outfd), name)
		h := sha256.New()
		if progress != nil {
			if err = progress(Progress{Phase: "prepare", CurrentFile: name, BytesDone: bytesDone, BytesTotal: totalBytes}); err != nil {
				out.Close()
				in.Close()
				return zero, err
			}
		}
		pw := &copyProgressWriter{ctx: ctx, progress: progress, file: name, doneBefore: bytesDone, total: totalBytes, lastReport: time.Now()}
		copyBuf := make([]byte, 1<<20)
		n, err := io.CopyBuffer(io.MultiWriter(out, h, pw), &contextReader{ctx, in}, copyBuf)
		if err == nil {
			err = owned(out, cfg, fm)
		}
		if err == nil {
			err = out.Sync()
		}
		closeErr := out.Close()
		if err == nil {
			err = closeErr
		}
		if in != nil {
			after, se := in.Stat()
			in.Close()
			if err == nil && (se != nil || fingerprint(before) != fingerprint(after)) {
				err = ErrStalePlan
			}
			current, ce := openBeneath(src, entry.Source, false)
			if ce != nil {
				err = ErrStalePlan
			} else {
				ci, se := current.Stat()
				current.Close()
				if se != nil || !os.SameFile(before, ci) || fingerprint(ci) != fingerprint(before) {
					err = ErrStalePlan
				}
			}
		}
		if err != nil {
			return zero, err
		}
		bytesDone += n
		r.Files = append(r.Files, ArchivedFile{Path: name, Size: n, SHA256: hex.EncodeToString(h.Sum(nil)), Kind: entry.Kind})
		if progress != nil {
			if e = progress(Progress{Phase: "prepare", CurrentFile: name, BytesDone: bytesDone, BytesTotal: totalBytes}); e != nil {
				return zero, e
			}
		}
		if hook != nil {
			if e = hook("copied"); e != nil {
				return zero, e
			}
		}
	}
	images, imageWarnings := metadataImages(md, req.Output)
	output := normalizeOutputOptions(req.Output)
	embyDirectory := domain.IsEmbyDirectoryOutput(output.NFOFilename, output.PosterFilename, output.CoverFilename)
	for _, image := range images {
		if err = ctx.Err(); err != nil {
			return zero, err
		}
		if progress != nil {
			if e = progress(Progress{Phase: "images", CurrentFile: image.role}); e != nil {
				return zero, e
			}
		}
		left := maxTotalImageBytes - totalImageBytes(r.Files)
		if left <= 0 {
			r.Images = append(r.Images, ImageResult{Role: image.role, Status: "failed", Reason: "total_size_limit"})
			r.Warnings = append(r.Warnings, imageWarning(image.role, "total_size_limit"))
			continue
		}
		body, ext, reason, downloadErr := downloadMetadataImage(ctx, image.url, min64(maxImageBytes, left), time.Duration(req.Output.DownloadTimeoutSeconds)*time.Second, progress, image.role)
		if downloadErr != nil {
			return zero, downloadErr
		}
		if embyDirectory && reason == "" && (image.role == "poster" || image.role == "landscape") {
			body, ext, reason = encodeEmbyArtwork(image.role, body, ext, min64(maxImageBytes, left))
		}
		if reason != "" {
			r.Images = append(r.Images, ImageResult{Role: image.role, Status: "failed", Reason: reason})
			r.Warnings = append(r.Warnings, imageWarning(image.role, reason))
			continue
		}
		name := image.fileBase + ext
		if reserved[name] {
			r.Images = append(r.Images, ImageResult{Role: image.role, Status: "failed", Reason: "target_conflict"})
			r.Warnings = append(r.Warnings, imageWarning(image.role, "target_conflict"))
			continue
		}
		if existingDir, dirErr := openBeneath(dst, p.TargetDirectory, true); dirErr == nil {
			var st unix.Stat_t
			statErr := unix.Fstatat(int(existingDir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW)
			existingDir.Close()
			if statErr == nil {
				if st.Mode&unix.S_IFMT != unix.S_IFREG {
					r.Images = append(r.Images, ImageResult{Role: image.role, Status: "failed", Reason: "target_conflict"})
					r.Warnings = append(r.Warnings, imageWarning(image.role, "target_conflict"))
					continue
				}
				if req.ConflictPolicy != "overwrite" {
					r.Images = append(r.Images, ImageResult{Role: image.role, Status: "skipped", Reason: "target_exists"})
					r.Warnings = append(r.Warnings, imageWarning(image.role, "target_exists_skipped"))
					continue
				}
			} else if !errors.Is(statErr, unix.ENOENT) {
				r.Images = append(r.Images, ImageResult{Role: image.role, Status: "failed", Reason: "target_conflict"})
				r.Warnings = append(r.Warnings, imageWarning(image.role, "target_conflict"))
				continue
			}
		} else if !errors.Is(dirErr, fs.ErrNotExist) {
			r.Images = append(r.Images, ImageResult{Role: image.role, Status: "failed", Reason: "target_conflict"})
			r.Warnings = append(r.Warnings, imageWarning(image.role, "target_conflict"))
			continue
		}
		if err = ctx.Err(); err != nil {
			return zero, err
		}
		outfd, openErr := unix.Openat(int(stage.Fd()), name, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
		if openErr != nil {
			r.Images = append(r.Images, ImageResult{Role: image.role, Status: "failed", Reason: "write_failed"})
			r.Warnings = append(r.Warnings, imageWarning(image.role, "write_failed"))
			continue
		}
		out := os.NewFile(uintptr(outfd), name)
		h := sha256.New()
		_, writeErr := io.Copy(io.MultiWriter(out, h), &contextReader{ctx, bytes.NewReader(body)})
		if writeErr == nil {
			writeErr = owned(out, cfg, fm)
		}
		if writeErr == nil {
			writeErr = out.Sync()
		}
		closeErr := out.Close()
		if writeErr == nil {
			writeErr = closeErr
		}
		if ctx.Err() != nil {
			_ = unix.Unlinkat(int(stage.Fd()), name, 0)
			return zero, ctx.Err()
		}
		if writeErr != nil {
			_ = unix.Unlinkat(int(stage.Fd()), name, 0)
			r.Images = append(r.Images, ImageResult{Role: image.role, Status: "failed", Reason: "write_failed"})
			r.Warnings = append(r.Warnings, imageWarning(image.role, "write_failed"))
			continue
		}
		reserved[name] = true
		r.Files = append(r.Files, ArchivedFile{Path: name, Size: int64(len(body)), SHA256: hex.EncodeToString(h.Sum(nil)), Kind: "metadata_image"})
		r.Images = append(r.Images, ImageResult{Role: image.role, Status: "saved", Path: name})
	}
	if req.Output.WriteNFO {
		for _, entry := range p.Entries {
			if entry.Kind != "generated_nfo" || entry.ConflictAction == "skip" {
				continue
			}
			name := filepath.Base(entry.Target)
			if name == "" || entry.Target != filepath.Join(p.TargetDirectory, name) || !safeRelative(name) {
				return zero, ErrStalePlan
			}
			nfo, e = makeNFOWithImages(md, r.Images)
			if e != nil {
				return zero, e
			}
			if err = ctx.Err(); err != nil {
				return zero, err
			}
			outfd, openErr := unix.Openat(int(stage.Fd()), name, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
			if openErr != nil {
				return zero, openErr
			}
			out := os.NewFile(uintptr(outfd), name)
			h := sha256.New()
			_, err = io.Copy(io.MultiWriter(out, h), &contextReader{ctx, bytes.NewReader(nfo)})
			if err == nil {
				err = owned(out, cfg, fm)
			}
			if err == nil {
				err = out.Sync()
			}
			closeErr := out.Close()
			if err == nil {
				err = closeErr
			}
			if err != nil {
				return zero, err
			}
			r.Files = append(r.Files, ArchivedFile{Path: name, Size: int64(len(nfo)), SHA256: hex.EncodeToString(h.Sum(nil)), Kind: entry.Kind})
			bytesDone += int64(len(nfo))
			if progress != nil {
				if e = progress(Progress{Phase: "prepare", CurrentFile: name, BytesDone: bytesDone, BytesTotal: totalBytes}); e != nil {
					return zero, e
				}
			}
		}
	}
	if req.TransferMode == "direct_move" {
		if existing, openErr := openBeneath(dst, p.TargetDirectory, true); openErr == nil {
			existing.Close()
			return zero, fmt.Errorf("%w: %s", ErrTargetExists, p.TargetDirectoryPath)
		} else if !errors.Is(openErr, fs.ErrNotExist) {
			return zero, openErr
		}
		archived, moveErr := moveDirectSourcesIntoStage(ctx, src, stage, directSources, cfg, fm, progress, hook)
		if moveErr != nil {
			return zero, moveErr
		}
		r.Files = append(r.Files, archived...)
		if e = stage.Sync(); e != nil {
			return zero, e
		}
	}
	r.Warnings = append(r.Warnings, imageWarnings...)
	if progress != nil {
		if e = progress(Progress{Phase: "finalizing", BytesDone: totalBytes, BytesTotal: totalBytes}); e != nil {
			return zero, e
		}
	}
	blob, e := json.MarshalIndent(r, "", "  ")
	if e != nil {
		return zero, e
	}
	fd, e := unix.Openat(int(stage.Fd()), manifest, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_NOFOLLOW, 0600)
	if e != nil {
		return zero, e
	}
	mf := os.NewFile(uintptr(fd), manifest)
	_, e = mf.Write(blob)
	if e == nil {
		e = owned(mf, cfg, fm)
	}
	if e == nil {
		e = mf.Sync()
	}
	mf.Close()
	if e != nil {
		return zero, e
	}
	if req.TransferMode != "direct_move" {
		if e = unix.Unlinkat(int(stage.Fd()), stageOwnerName, 0); e != nil {
			return zero, e
		}
	}
	if e = owned(stage, cfg, dm); e != nil {
		return zero, e
	}
	if e = stage.Sync(); e != nil {
		return zero, e
	}
	parent := filepath.Dir(p.TargetDirectory)
	targetParent := dst
	if parent != "." {
		if !safeRelative(parent) || strings.Contains(parent, string(filepath.Separator)) {
			return zero, ErrStalePlan
		}
		created := false
		if e = unix.Mkdirat(int(dst.Fd()), parent, uint32(dm)); e == nil {
			created = true
		} else if !errors.Is(e, unix.EEXIST) {
			return zero, e
		}
		targetParent, e = openBeneath(dst, parent, true)
		if e != nil {
			return zero, e
		}
		defer targetParent.Close()
		if created {
			if e = owned(targetParent, cfg, dm); e != nil {
				return zero, e
			}
			if e = dst.Sync(); e != nil {
				return zero, e
			}
		}
	}
	for _, entry := range p.Entries {
		if entry.Source == "" || entry.ConflictAction == "skip" {
			continue
		}
		if req.TransferMode == "direct_move" {
			continue
		}
		f, err := openBeneath(src, entry.Source, false)
		if err != nil {
			return zero, ErrStalePlan
		}
		info, err := f.Stat()
		f.Close()
		if err != nil || fingerprint(info) != entry.Fingerprint {
			return zero, ErrStalePlan
		}
	}
	if e = ctx.Err(); e != nil {
		return zero, e
	}
	if hook != nil {
		if e = hook("before_publish"); e != nil {
			return zero, e
		}
	}
	targetName := filepath.Base(p.TargetDirectory)
	if targetDir, openErr := openBeneath(targetParent, targetName, true); openErr == nil {
		if req.TransferMode == "direct_move" {
			targetDir.Close()
			return zero, ErrTargetExists
		}
		if e = publishMergedStage(stage, stages, stageName, targetDir, p, req.ConflictPolicy, manifest); e != nil {
			targetDir.Close()
			return zero, e
		}
		targetDir.Close()
	} else if errors.Is(openErr, fs.ErrNotExist) {
		if e = publish(int(stages.Fd()), stageName, int(targetParent.Fd()), targetName); e != nil {
			if errors.Is(e, unix.EEXIST) || errors.Is(e, unix.ENOTEMPTY) {
				return zero, ErrTargetExists
			}
			return zero, e
		}
	} else {
		return zero, openErr
	}
	published = true
	if e = targetParent.Sync(); e != nil {
		return zero, e
	}
	if e = stages.Sync(); e != nil {
		return zero, e
	}
	if hook != nil {
		if e = hook("published"); e != nil {
			return zero, e
		}
	}
	if req.TransferMode == "move" {
		if e = movePlannedSources(ctx, src, p, progress, hook); e != nil {
			return zero, e
		}
	} else if req.TransferMode == "direct_move" {
		if e = removePublishedStageOwner(dst, p.TargetDirectory); e != nil {
			return zero, e
		}
		if e = movePlannedSources(ctx, src, generatedNFOSourcePlan(p), progress, hook); e != nil {
			return zero, e
		}
		if e = removeEmptyPlannedDirectories(src, p.SourceDirectory, directSourceEntries(p)); e != nil {
			return zero, e
		}
	}
	if progress != nil {
		if e = progress(Progress{Phase: "complete", BytesDone: totalBytes, BytesTotal: totalBytes}); e != nil {
			return zero, e
		}
	}
	return r, nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func planBytes(p Plan, nfo []byte) int64 {
	var total int64
	for _, entry := range p.Entries {
		if entry.ConflictAction == "skip" {
			continue
		}
		if entry.Kind == "generated_nfo" {
			total += int64(len(nfo))
		} else if entry.Size > 0 {
			total += entry.Size
		}
	}
	return total
}

func publishMergedStage(stage, stages *os.File, stageName string, target *os.File, plan Plan, policy, manifest string) error {
	entries, err := stage.ReadDir(-1)
	if err != nil {
		return err
	}
	actions := make(map[string]string, len(plan.Entries))
	for _, entry := range plan.Entries {
		actions[filepath.Base(entry.Target)] = entry.ConflictAction
	}
	// The receipt is the commit marker. Publish it after every content file.
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Name() == manifest {
			return false
		}
		if entries[j].Name() == manifest {
			return true
		}
		return entries[i].Name() < entries[j].Name()
	})
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !safeRelative(name) || filepath.Base(name) != name {
			return ErrStalePlan
		}
		var stat unix.Stat_t
		statErr := unix.Fstatat(int(target.Fd()), name, &stat, unix.AT_SYMLINK_NOFOLLOW)
		if statErr == nil {
			if stat.Mode&unix.S_IFMT != unix.S_IFREG {
				return ErrTargetExists
			}
			action := actions[name]
			if name == manifest {
				action = "overwrite"
			} else if action == "" {
				action = policy
			}
			if action != "overwrite" {
				return ErrStalePlan
			}
			if err = unix.Renameat(int(stage.Fd()), name, int(target.Fd()), name); err != nil {
				return err
			}
		} else if errors.Is(statErr, unix.ENOENT) {
			if err = publishFile(int(stage.Fd()), name, int(target.Fd()), name); err != nil {
				if errors.Is(err, unix.EEXIST) {
					return ErrStalePlan
				}
				return err
			}
		} else {
			return statErr
		}
	}
	if err = target.Sync(); err != nil {
		return err
	}
	if err = unix.Unlinkat(int(stages.Fd()), stageName, unix.AT_REMOVEDIR); err != nil {
		return err
	}
	return stages.Sync()
}

type copyProgressWriter struct {
	ctx        context.Context
	progress   ProgressFunc
	file       string
	doneBefore int64
	total      int64
	done       int64
	lastDone   int64
	lastReport time.Time
}

func (w *copyProgressWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	w.done += int64(len(p))
	if w.progress != nil && (w.done-w.lastDone >= 4<<20 || time.Since(w.lastReport) >= time.Second) {
		if err := w.progress(Progress{Phase: "prepare", CurrentFile: w.file, BytesDone: w.doneBefore + w.done, BytesTotal: w.total}); err != nil {
			return 0, err
		}
		w.lastDone = w.done
		w.lastReport = time.Now()
	}
	return len(p), nil
}

func (r *contextReader) Read(b []byte) (int, error) {
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	return r.r.Read(b)
}
func readReceipt(ctx context.Context, root *os.File, target, task, version, md, perm, roots, transferMode string, cfg Config) (Receipt, error) {
	var r Receipt
	dir, e := openBeneath(root, target, true)
	if e != nil {
		return r, e
	}
	defer dir.Close()
	f, e := openBeneath(dir, receiptName(task), false)
	if e != nil {
		if errors.Is(e, fs.ErrNotExist) {
			return r, fs.ErrNotExist
		}
		return r, ErrTargetExists
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 2<<20))
	if e != nil || json.Unmarshal(b, &r) != nil {
		return Receipt{}, ErrTargetExists
	}
	if r.TransferMode == "" {
		r.TransferMode = "move"
	}
	if r.TaskID != task || r.PlanVersion != version || r.TransferMode != transferMode || r.MetadataDigest != md || r.PermissionDigest != perm || r.RootDigest != roots || r.TargetDirectory != target {
		return Receipt{}, ErrTargetExists
	}
	fm, dm, _ := permissions(cfg)
	di, e := dir.Stat()
	if e != nil || !di.IsDir() || !matchesPermissions(di, cfg, dm) {
		return Receipt{}, ErrTargetExists
	}
	mi, e := f.Stat()
	if e != nil || !matchesPermissions(mi, cfg, fm) {
		return Receipt{}, ErrTargetExists
	}
	seen := map[string]bool{}
	metadataImagePaths := map[string]bool{}
	for _, file := range r.Files {
		if !safeRelative(file.Path) || filepath.Base(file.Path) != file.Path || seen[file.Path] {
			return Receipt{}, ErrTargetExists
		}
		seen[file.Path] = true
		if file.Kind == "metadata_image" {
			metadataImagePaths[file.Path] = true
		}
		f, e := openBeneath(dir, file.Path, false)
		if e != nil {
			return Receipt{}, ErrTargetExists
		}
		i, e := f.Stat()
		if e != nil || !i.Mode().IsRegular() || !matchesPermissions(i, cfg, fm) {
			f.Close()
			return Receipt{}, ErrTargetExists
		}
		if file.Fingerprint != "" {
			f.Close()
			if file.SHA256 != "" || i.Size() != file.Size || fingerprint(i) != file.Fingerprint {
				return Receipt{}, ErrTargetExists
			}
			continue
		}
		h := sha256.New()
		n, e := io.Copy(h, &contextReader{ctx, f})
		f.Close()
		if e != nil {
			return Receipt{}, e
		}
		if n != file.Size || hex.EncodeToString(h.Sum(nil)) != file.SHA256 {
			return Receipt{}, ErrTargetExists
		}
	}
	imageResults := map[string]bool{}
	savedImagePaths := map[string]bool{}
	for _, image := range r.Images {
		if image.Role == "" || imageResults[image.Role] {
			return Receipt{}, ErrTargetExists
		}
		imageResults[image.Role] = true
		switch image.Status {
		case "saved":
			if !safeRelative(image.Path) || filepath.Base(image.Path) != image.Path || !metadataImagePaths[image.Path] {
				return Receipt{}, ErrTargetExists
			}
			savedImagePaths[image.Path] = true
		case "failed":
			if image.Path != "" || image.Reason == "" {
				return Receipt{}, ErrTargetExists
			}
		case "skipped":
			if image.Path != "" || image.Reason != "target_exists" {
				return Receipt{}, ErrTargetExists
			}
		default:
			return Receipt{}, ErrTargetExists
		}
	}
	for path := range metadataImagePaths {
		if !savedImagePaths[path] {
			return Receipt{}, ErrTargetExists
		}
	}
	return r, nil
}

type nfoActor struct {
	Name string `xml:"name"`
	Type string `xml:"type,omitempty"`
}
type nfoID struct {
	Type    string `xml:"type,attr"`
	Default string `xml:"default,attr"`
	Value   string `xml:",chardata"`
}
type nfoImageRef struct {
	Aspect string `xml:"aspect,attr,omitempty"`
	Path   string `xml:",chardata"`
}
type nfoFanart struct {
	Thumbs []nfoImageRef `xml:"thumb"`
}
type movieNFO struct {
	XMLName       xml.Name     `xml:"movie"`
	Title         string       `xml:"title"`
	OriginalTitle string       `xml:"originaltitle"`
	SortTitle     string       `xml:"sorttitle"`
	Plot          string       `xml:"plot,omitempty"`
	Premiered     string       `xml:"premiered,omitempty"`
	Runtime       int          `xml:"runtime,omitempty"`
	Thumb         *nfoImageRef `xml:"thumb,omitempty"`
	Fanart        *nfoFanart   `xml:"fanart,omitempty"`
	Director      string       `xml:"director,omitempty"`
	Studio        string       `xml:"studio,omitempty"`
	Genres        []string     `xml:"genre"`
	Tags          []string     `xml:"tag,omitempty"`
	Actors        []nfoActor   `xml:"actor"`
	IDs           []nfoID      `xml:"uniqueid"`
}

func nfoDisplayTitle(number, title string) string {
	number = metadata.NormalizeNumber(number)
	title = strings.TrimSpace(title)
	if number == "" || title == "" {
		return title
	}
	if len(title) >= len(number) && strings.EqualFold(title[:len(number)], number) {
		return number + title[len(number):]
	}
	return number + " " + title
}

func makeNFO(md metadata.Metadata) ([]byte, error) {
	return makeNFOWithImages(md, nil)
}

func makeNFOWithImages(md metadata.Metadata, imageResults []ImageResult) ([]byte, error) {
	// encoding/xml silently replaces forbidden XML controls. Reject them so the
	// confirmed metadata and persisted NFO cannot disagree.
	fields := []string{md.Number, md.Title, md.Description, md.ReleaseDate, md.Director, md.Maker, md.Label}
	fields = append(fields, md.Actors...)
	fields = append(fields, md.Genres...)
	for _, s := range fields {
		if !utf8.ValidString(s) {
			return nil, errors.New("元数据包含无效 UTF-8")
		}
		for _, r := range s {
			if !(r == 9 || r == 10 || r == 13 || r >= 0x20 && r <= 0xD7FF || r >= 0xE000 && r <= 0xFFFD || r >= 0x10000 && r <= 0x10FFFF) {
				return nil, errors.New("元数据包含 XML 不支持字符")
			}
		}
	}
	studio := strings.TrimSpace(md.Maker)
	if studio == "" {
		studio = strings.TrimSpace(md.Label)
	}
	var tags []string
	if label := strings.TrimSpace(md.Label); label != "" && !strings.EqualFold(label, studio) {
		tags = append(tags, label)
	}
	n := movieNFO{Title: nfoDisplayTitle(md.Number, md.Title), OriginalTitle: md.Title, SortTitle: md.Number, Plot: md.Description, Premiered: md.ReleaseDate, Runtime: md.Runtime, Director: md.Director, Studio: studio, Genres: md.Genres, Tags: tags, IDs: []nfoID{{"jav", "true", md.Number}}}
	for _, a := range md.Actors {
		n.Actors = append(n.Actors, nfoActor{Name: a, Type: "Actor"})
	}
	fanart := nfoFanart{}
	for _, image := range imageResults {
		if image.Status != "saved" || image.Path == "" {
			continue
		}
		if !safeRelative(image.Path) || filepath.Base(image.Path) != image.Path {
			return nil, errors.New("NFO 图片引用必须是作品目录内的文件名")
		}
		switch image.Role {
		case "poster":
			n.Thumb = &nfoImageRef{Aspect: "poster", Path: image.Path}
		case "landscape", "backdrop":
			fanart.Thumbs = append(fanart.Thumbs, nfoImageRef{Path: image.Path})
		default:
			if strings.HasPrefix(image.Role, "screenshot_") {
				fanart.Thumbs = append(fanart.Thumbs, nfoImageRef{Path: image.Path})
			}
		}
	}
	if len(fanart.Thumbs) > 0 {
		n.Fanart = &fanart
	}
	out, e := xml.MarshalIndent(n, "", "  ")
	return append([]byte(xml.Header), out...), e
}

const stageOwnerName = ".avda-stage-owner.json"

type stageOwner struct {
	Version      string         `json:"plan_version"`
	TaskID       string         `json:"task_id"`
	Roots        string         `json:"roots"`
	TransferMode string         `json:"transfer_mode,omitempty"`
	Sources      []stagedSource `json:"sources,omitempty"`
}

// A task lock is held. Only flat stages carrying this task's durable ownership
// marker (or completed receipt) may be removed; unrelated directories are kept.
func cleanAbandoned(stages *os.File, key, task, roots string, sourceRoot *os.File) error {
	entries, e := stages.ReadDir(-1)
	if e != nil {
		return e
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), key+"-") {
			continue
		}
		dir, e := openBeneath(stages, entry.Name(), true)
		if e != nil {
			return e
		}
		owned := false
		var owner stageOwner
		names := []string{stageOwnerName, receiptName(task)}
		for _, name := range names {
			f, err := openBeneath(dir, name, false)
			if err != nil {
				continue
			}
			b, err := io.ReadAll(io.LimitReader(f, 16<<20))
			f.Close()
			if err != nil {
				continue
			}
			if name == stageOwnerName {
				if json.Unmarshal(b, &owner) == nil && owner.TaskID == task && owner.Version != "" && owner.Roots == roots {
					owned = true
				}
			} else {
				var r Receipt
				if json.Unmarshal(b, &r) == nil && r.TaskID == task && r.RootDigest == roots {
					owned = true
				}
			}
		}
		if !owned {
			dir.Close()
			continue
		}
		if owner.TransferMode == "direct_move" {
			if e = restoreDirectSourcesFromStage(sourceRoot, dir, owner.Sources); e != nil {
				dir.Close()
				return fmt.Errorf("恢复上次未完成的直接移动失败: %w", e)
			}
		}
		children, e := dir.ReadDir(-1)
		if e != nil {
			dir.Close()
			return e
		}
		for _, child := range children {
			if child.IsDir() {
				dir.Close()
				return errors.New("本任务旧暂存目录含未知子目录，需人工检查")
			}
		}
		for _, child := range children {
			if e = unix.Unlinkat(int(dir.Fd()), child.Name(), 0); e != nil {
				dir.Close()
				return e
			}
		}
		dir.Close()
		if e = unix.Unlinkat(int(stages.Fd()), entry.Name(), unix.AT_REMOVEDIR); e != nil {
			return e
		}
	}
	return stages.Sync()
}

func removePublishedStageOwner(root *os.File, target string) error {
	dir, err := openBeneath(root, target, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	err = unix.Unlinkat(int(dir.Fd()), stageOwnerName, 0)
	if err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	return dir.Sync()
}
