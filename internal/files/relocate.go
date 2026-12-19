package files

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"avda/internal/metadata"
)

// LibraryRelocateFile describes a regular file inside the work directory being relocated.
type LibraryRelocateFile struct {
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	Fingerprint string `json:"fingerprint"`
}

// LibraryRelocatePlan is a read-only snapshot for moving one library work directory
// to another relative path inside the same library root.
type LibraryRelocatePlan struct {
	Version         string                `json:"version"`
	SourceDirectory string                `json:"source_directory"`
	TargetDirectory string                `json:"target_directory"`
	Files           []LibraryRelocateFile `json:"files"`
	TotalBytes      int64                 `json:"total_bytes"`
	Warnings        []string              `json:"warnings"`
	Blockers        []string              `json:"blockers"`
}

// LibraryRelocateReceipt summarizes a completed library directory relocation.
type LibraryRelocateReceipt struct {
	SourceDirectory string    `json:"source_directory"`
	TargetDirectory string    `json:"target_directory"`
	FileCount       int       `json:"file_count"`
	MovedBytes      int64     `json:"moved_bytes"`
	CompletedAt     time.Time `json:"completed_at"`
}

// ComputeLibraryWorkTarget calculates the canonical relative work directory
// inside LibraryRoot from the current library settings and metadata.
func ComputeLibraryWorkTarget(cfg Config, req Request, md metadata.Metadata) (string, []string, error) {
	identity := metadata.NormalizeNumber(firstNonEmptyString(md.Number, req.Identity))
	if identity == "" {
		return "", nil, errors.New("缺少有效的作品编号，无法计算目标目录")
	}
	title := strings.TrimSpace(firstNonEmptyString(md.Title, req.Title))
	maker := strings.TrimSpace(firstNonEmptyString(md.Maker, req.Maker))
	releaseDate := strings.TrimSpace(firstNonEmptyString(md.ReleaseDate, req.ReleaseDate))
	actors := md.Actors
	if len(actors) == 0 {
		actors = req.Actors
	}
	output := normalizeOutputOptions(req.Output)
	folderName, err := renderOutputTemplate(output.FolderTemplate, identity, title, maker, releaseDate, actors, output.ActorSeparator, 1, false)
	if err != nil {
		return "", nil, err
	}
	folderName = component(folderName)
	if folderName == "_未知" || folderName == "" {
		folderName = identity
	}
	var warnings []string
	target := folderName
	if req.DirectoryLayout == "actor" {
		deduped := make([]string, 0, len(actors))
		seen := make(map[string]bool, len(actors))
		for _, actor := range actors {
			actor = strings.TrimSpace(actor)
			if actor != "" && !seen[actor] {
				deduped = append(deduped, actor)
				seen[actor] = true
			}
		}
		actor := "_未知演员"
		if len(deduped) == 1 || (len(deduped) > 1 && req.MultiActorPolicy == "first") {
			actorName, ambiguous := resolveActorFolderName(cfg, req.ActorDirectoryName, deduped[0], req.ActorDirectoryCandidates, req.ActorDirectoryAliases)
			if ambiguous {
				warnings = append(warnings, "多个来源演员名都对应媒体库现有目录；当前按首选来源名称生成目录，可手动修改目标目录")
			}
			actor = component(actorName)
			if actor != actorName {
				warnings = append(warnings, "演员目录名称已清理不安全字符")
			}
		} else if len(deduped) > 1 && req.MultiActorPolicy == "separate" {
			actor = "_多人"
		} else if len(deduped) > 1 && req.MultiActorPolicy == "group" {
			if strings.TrimSpace(req.ActorDirectoryName) != "" {
				actor = component(strings.TrimSpace(req.ActorDirectoryName))
			} else {
				directoryActors := make([]string, 0, len(deduped))
				for _, actorName := range deduped {
					directoryActors = append(directoryActors, resolveActorDirectoryName(actorName, req.ActorDirectoryAliases))
				}
				actor = component(strings.Join(directoryActors, output.ActorSeparator))
			}
		}
		target = path.Join(actor, folderName)
	}
	if !safeRelative(target) || target == "." || target == "" {
		return "", warnings, errors.New("生成的目标目录路径不安全")
	}
	return filepath.ToSlash(filepath.Clean(target)), warnings, nil
}

// BuildLibraryRelocatePlan inspects sourcePath inside LibraryRoot and validates
// moving the directory atomically to targetPath without overwriting existing data.
func BuildLibraryRelocatePlan(ctx context.Context, cfg Config, sourcePath, targetPath string) (LibraryRelocatePlan, error) {
	if ctx != nil && ctx.Err() != nil {
		return LibraryRelocatePlan{}, ctx.Err()
	}
	sourceRel, err := ValidateLibraryWorkDir(cfg, sourcePath)
	if err != nil {
		return LibraryRelocatePlan{}, err
	}
	targetRel := filepath.ToSlash(filepath.Clean(strings.TrimSpace(targetPath)))
	if targetRel == "" || targetRel == "." || !safeRelative(targetRel) {
		return LibraryRelocatePlan{}, ErrNonLibraryPath
	}
	plan := LibraryRelocatePlan{
		SourceDirectory: sourceRel,
		TargetDirectory: targetRel,
		Files:           []LibraryRelocateFile{},
		Warnings:        []string{},
		Blockers:        []string{},
	}
	if sourceRel == targetRel {
		plan.Blockers = append(plan.Blockers, "目标目录与当前目录相同，无需移动")
	} else if strings.HasPrefix(targetRel, sourceRel+"/") {
		plan.Blockers = append(plan.Blockers, "目标目录不能位于当前目录内部")
	}

	library, err := rootPath(cfg.LibraryRoot)
	if err != nil {
		return LibraryRelocatePlan{}, ErrLibraryDirNotFound
	}
	if err := noSymlinks(library, targetRel); err != nil {
		plan.Blockers = append(plan.Blockers, "目标路径包含符号链接或不安全组件")
	}
	if info, statErr := os.Lstat(filepath.Join(library, filepath.FromSlash(targetRel))); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			plan.Blockers = append(plan.Blockers, "目标路径已存在符号链接，AVDA 不会覆盖："+targetRel)
		} else {
			plan.Blockers = append(plan.Blockers, "目标目录已存在，AVDA 不会覆盖；请修改目标目录或先处理已有目录："+targetRel)
		}
	} else if !os.IsNotExist(statErr) {
		plan.Blockers = append(plan.Blockers, "无法检查目标目录状态："+targetRel)
	}

	rootFile, err := os.Open(library)
	if err != nil {
		return LibraryRelocatePlan{}, ErrLibraryDirNotFound
	}
	defer rootFile.Close()
	srcDir, err := openBeneath(rootFile, sourceRel, true)
	if err != nil {
		return LibraryRelocatePlan{}, ErrLibraryDirNotFound
	}
	defer srcDir.Close()

	entries, err := srcDir.ReadDir(-1)
	if err != nil {
		return LibraryRelocatePlan{}, fmt.Errorf("无法读取作品目录：%w", err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		name := entry.Name()
		var st unix.Stat_t
		if statErr := unix.Fstatat(int(srcDir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); statErr != nil {
			plan.Blockers = append(plan.Blockers, "无法读取目录项状态："+name)
			continue
		}
		mode := st.Mode & unix.S_IFMT
		if mode == unix.S_IFLNK {
			plan.Blockers = append(plan.Blockers, "目录包含符号链接，不能直接移动："+name)
			continue
		}
		fp := fmt.Sprintf("f:%d:%d:%d:%d:%d", st.Dev, st.Ino, st.Size, st.Mtim.Sec, st.Mtim.Nsec)
		plan.Files = append(plan.Files, LibraryRelocateFile{
			Name:        name,
			Size:        st.Size,
			Fingerprint: fp,
		})
		if mode == unix.S_IFREG {
			plan.TotalBytes += st.Size
		}
	}

	digestPayload, err := json.Marshal(struct {
		Source string                `json:"source"`
		Target string                `json:"target"`
		Files  []LibraryRelocateFile `json:"files"`
	}{plan.SourceDirectory, plan.TargetDirectory, plan.Files})
	if err != nil {
		return LibraryRelocatePlan{}, err
	}
	sum := sha256.Sum256(digestPayload)
	plan.Version = hex.EncodeToString(sum[:])
	return plan, nil
}

// ApplyLibraryRelocate verifies the snapshot is unchanged and atomically moves
// the work directory inside LibraryRoot without overwriting any existing target.
func ApplyLibraryRelocate(ctx context.Context, cfg Config, plan LibraryRelocatePlan) (LibraryRelocateReceipt, error) {
	if ctx != nil && ctx.Err() != nil {
		return LibraryRelocateReceipt{}, ctx.Err()
	}
	if plan.Version == "" {
		return LibraryRelocateReceipt{}, ErrStalePlan
	}
	fresh, err := BuildLibraryRelocatePlan(ctx, cfg, plan.SourceDirectory, plan.TargetDirectory)
	if err != nil {
		return LibraryRelocateReceipt{}, err
	}
	if len(fresh.Blockers) > 0 {
		return LibraryRelocateReceipt{}, fmt.Errorf("%w: %s", ErrBlockedPlan, strings.Join(fresh.Blockers, "；"))
	}
	if fresh.Version != plan.Version {
		return LibraryRelocateReceipt{}, ErrStalePlan
	}

	library, err := rootPath(cfg.LibraryRoot)
	if err != nil {
		return LibraryRelocateReceipt{}, ErrLibraryDirNotFound
	}
	rootFile, err := os.Open(library)
	if err != nil {
		return LibraryRelocateReceipt{}, ErrLibraryDirNotFound
	}
	defer rootFile.Close()

	targetParentRel := path.Dir(fresh.TargetDirectory)
	if targetParentRel != "." && targetParentRel != "" {
		if err := ensureActorDestinationParent(rootFile, targetParentRel, cfg); err != nil {
			return LibraryRelocateReceipt{}, err
		}
	}
	sourceParentRel := path.Dir(fresh.SourceDirectory)
	sourceParent, err := openBeneath(rootFile, sourceParentRel, true)
	if err != nil {
		return LibraryRelocateReceipt{}, err
	}
	defer sourceParent.Close()

	targetParent, err := openBeneath(rootFile, targetParentRel, true)
	if err != nil {
		return LibraryRelocateReceipt{}, err
	}
	defer targetParent.Close()

	if err := publishFile(int(sourceParent.Fd()), path.Base(fresh.SourceDirectory), int(targetParent.Fd()), path.Base(fresh.TargetDirectory)); err != nil {
		if errors.Is(err, unix.EEXIST) || errors.Is(err, unix.ENOTEMPTY) {
			return LibraryRelocateReceipt{}, fmt.Errorf("%w: 目标目录已存在", ErrBlockedPlan)
		}
		return LibraryRelocateReceipt{}, fmt.Errorf("目录移动失败：%w", err)
	}
	if sourceParentRel != "." && sourceParentRel != "" {
		removeEmptyAncestorDirs(rootFile, sourceParentRel)
	}
	return LibraryRelocateReceipt{
		SourceDirectory: fresh.SourceDirectory,
		TargetDirectory: fresh.TargetDirectory,
		FileCount:       len(fresh.Files),
		MovedBytes:      fresh.TotalBytes,
		CompletedAt:     time.Now().UTC(),
	}, nil
}

func removeEmptyAncestorDirs(root *os.File, rel string) {
	current := filepath.ToSlash(filepath.Clean(rel))
	for current != "" && current != "." && current != "/" {
		parentRel := path.Dir(current)
		parent, err := openBeneath(root, parentRel, true)
		if err != nil {
			return
		}
		err = unix.Unlinkat(int(parent.Fd()), path.Base(current), unix.AT_REMOVEDIR)
		parent.Close()
		if err != nil {
			return
		}
		current = parentRel
	}
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
