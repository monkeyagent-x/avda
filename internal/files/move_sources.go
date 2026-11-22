package files

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

type stagedSource struct {
	Source      string `json:"source"`
	Target      string `json:"target"`
	Fingerprint string `json:"fingerprint"`
	Size        int64  `json:"size"`
	Mode        uint32 `json:"mode"`
	UID         uint32 `json:"uid"`
	GID         uint32 `json:"gid"`
	RestoreUID  bool   `json:"restore_uid,omitempty"`
	RestoreGID  bool   `json:"restore_gid,omitempty"`
	Kind        string `json:"kind"`
}

// sameFileObjectFingerprint ignores permission bits, which may have been
// changed to the configured output mode after the direct rename. Device,
// inode, size and modification time must still identify the planned source.
func sameFileObjectFingerprint(current, planned string) bool {
	currentParts := strings.Split(current, ":")
	plannedParts := strings.Split(planned, ":")
	if len(currentParts) != len(plannedParts) || len(currentParts) < 2 {
		return current == planned
	}
	for i := 0; i < len(currentParts)-1; i++ {
		if currentParts[i] != plannedParts[i] {
			return false
		}
	}
	return true
}

func directSourceEntries(plan Plan) []Entry {
	entries := make([]Entry, 0, len(plan.Entries))
	for _, entry := range plan.Entries {
		if entry.Source != "" && entry.ConflictAction != "skip" {
			entries = append(entries, entry)
		}
	}
	return entries
}

func generatedNFOSourcePlan(plan Plan) Plan {
	entries := plan.Entries
	plan.Entries = nil
	for _, entry := range entries {
		if entry.Kind == "generated_nfo" && entry.Source != "" && entry.ConflictAction != "skip" {
			plan.Entries = append(plan.Entries, entry)
		}
	}
	return plan
}

// describeDirectSources captures the source locations and original file
// attributes in the durable stage owner before any source is renamed.
func describeDirectSources(sourceRoot *os.File, plan Plan, cfg Config) ([]stagedSource, error) {
	var sources []stagedSource
	for _, entry := range plan.Entries {
		if entry.Source == "" || entry.ConflictAction == "skip" || entry.Kind == "generated_nfo" {
			continue
		}
		if !safeRelative(entry.Source) || !safeRelative(entry.Target) || filepath.Dir(entry.Target) != plan.TargetDirectory {
			return nil, fmt.Errorf("%w: 来源或目标路径无效，来源=%q 目标=%q", ErrStalePlan, entry.Source, entry.Target)
		}
		f, err := openBeneath(sourceRoot, entry.Source, false)
		if err != nil {
			return nil, fmt.Errorf("%w: 无法打开来源文件 %q: %v", ErrStalePlan, entry.Source, err)
		}
		info, err := f.Stat()
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("%w: 无法读取来源文件 %q 属性: %v", ErrStalePlan, entry.Source, err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%w: 来源文件 %q 已不再是普通文件", ErrStalePlan, entry.Source)
		}
		if current := fingerprint(info); current != entry.Fingerprint {
			return nil, fmt.Errorf("%w: 来源文件 %q 状态与预览不一致（预览 %s，当前 %s）", ErrStalePlan, entry.Source, entry.Fingerprint, current)
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return nil, errors.New("当前系统无法读取直接移动所需的文件属性")
		}
		sources = append(sources, stagedSource{
			Source: entry.Source, Target: filepath.Base(entry.Target), Fingerprint: entry.Fingerprint,
			Size: info.Size(), Mode: uint32(info.Mode().Perm()), UID: st.Uid, GID: st.Gid,
			RestoreUID: cfg.UID != nil && *cfg.UID != -1, RestoreGID: cfg.GID != nil && *cfg.GID != -1, Kind: entry.Kind,
		})
	}
	return sources, nil
}

// moveDirectSourcesIntoStage renames planned files into a private
// destination-side stage. Rename fails on cross-filesystem inputs; there is no
// copy fallback for direct_move.
func moveDirectSourcesIntoStage(ctx context.Context, sourceRoot, stage *os.File, sources []stagedSource, cfg Config, fileMode fs.FileMode, progress ProgressFunc, hook func(string) error) ([]ArchivedFile, error) {
	var archived []ArchivedFile
	var total int64
	for _, source := range sources {
		total += source.Size
	}
	if progress != nil {
		if err := progress(Progress{Phase: "move", BytesTotal: total}); err != nil {
			return nil, err
		}
	}
	var done int64
	for _, source := range sources {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		in, err := openBeneath(sourceRoot, source.Source, false)
		if err != nil {
			return nil, ErrStalePlan
		}
		before, err := in.Stat()
		if err != nil || !before.Mode().IsRegular() || fingerprint(before) != source.Fingerprint {
			in.Close()
			return nil, ErrStalePlan
		}
		parentPath, name := filepath.Dir(filepath.FromSlash(source.Source)), filepath.Base(filepath.FromSlash(source.Source))
		parent, err := openBeneath(sourceRoot, parentPath, true)
		if err != nil {
			in.Close()
			return nil, ErrStalePlan
		}
		err = publishFile(int(parent.Fd()), name, int(stage.Fd()), source.Target)
		parent.Close()
		if errors.Is(err, unix.EXDEV) {
			in.Close()
			return nil, errors.New("直接移动需要来源和媒体库位于同一文件系统；当前跨文件系统，未改用复制。请选择安全移动模式")
		}
		if err != nil {
			in.Close()
			return nil, err
		}
		out, err := openBeneath(stage, source.Target, false)
		if err != nil {
			in.Close()
			return nil, err
		}
		moved, statErr := out.Stat()
		if statErr != nil || !os.SameFile(before, moved) || !moved.Mode().IsRegular() || fingerprint(before) != fingerprint(moved) {
			out.Close()
			in.Close()
			return nil, ErrStalePlan
		}
		if err = owned(out, cfg, fileMode); err == nil {
			err = out.Sync()
		}
		finalInfo, finalStatErr := out.Stat()
		closeErr := out.Close()
		in.Close()
		if err == nil && finalStatErr != nil {
			err = finalStatErr
		}
		if err == nil {
			err = closeErr
		}
		if err != nil {
			return nil, err
		}
		archived = append(archived, ArchivedFile{Path: source.Target, Size: source.Size, Fingerprint: fingerprint(finalInfo), Kind: source.Kind})
		done += source.Size
		if progress != nil {
			if err := progress(Progress{Phase: "move", CurrentFile: filepath.Base(source.Source), BytesDone: done, BytesTotal: total}); err != nil {
				return nil, err
			}
		}
		if hook != nil {
			if err := hook("source_direct_moved"); err != nil {
				return nil, err
			}
		}
	}
	return archived, nil
}

// restoreDirectSourcesFromStage rolls back a not-yet-published direct move.
// It never overwrites a file recreated at the original source path.
func restoreDirectSourcesFromStage(sourceRoot, stage *os.File, sources []stagedSource) error {
	for i := len(sources) - 1; i >= 0; i-- {
		source := sources[i]
		parentPath, name := filepath.Dir(filepath.FromSlash(source.Source)), filepath.Base(filepath.FromSlash(source.Source))
		parent, err := openBeneath(sourceRoot, parentPath, true)
		if err != nil {
			return fmt.Errorf("恢复直接移动来源目录 %q 失败: %w", parentPath, err)
		}
		sourceInfo, sourceErr := statRegularBeneath(parent, name, "")
		stageInfo, stageErr := statRegularBeneath(stage, source.Target, "")
		if sourceErr != nil && !os.IsNotExist(sourceErr) {
			parent.Close()
			return ErrStalePlan
		}
		if stageErr != nil && !os.IsNotExist(stageErr) {
			parent.Close()
			return ErrStalePlan
		}
		switch {
		case sourceInfo != nil && stageInfo != nil:
			parent.Close()
			return fmt.Errorf("直接移动回滚遇到来源与暂存文件同时存在：%s", source.Source)
		case sourceInfo != nil:
			parent.Close()
			continue
		case stageInfo == nil:
			parent.Close()
			return fmt.Errorf("直接移动回滚找不到来源文件：%s", source.Source)
		}
		f, err := openBeneath(stage, source.Target, false)
		if err != nil {
			parent.Close()
			return err
		}
		currentInfo, statErr := f.Stat()
		if statErr != nil {
			f.Close()
			parent.Close()
			return statErr
		}
		if !sameFileObjectFingerprint(fingerprint(currentInfo), source.Fingerprint) {
			// A source path may have been swapped between preflight and rename.
			// Return that exact file without applying the planned file's attributes.
			f.Close()
			if err = publishFile(int(stage.Fd()), source.Target, int(parent.Fd()), name); err != nil {
				parent.Close()
				return err
			}
			if err = parent.Sync(); err != nil {
				parent.Close()
				return err
			}
			parent.Close()
			return ErrStalePlan
		}
		if source.RestoreUID || source.RestoreGID {
			uid, gid := -1, -1
			if source.RestoreUID {
				uid = int(source.UID)
			}
			if source.RestoreGID {
				gid = int(source.GID)
			}
			if err = f.Chown(uid, gid); err != nil {
				f.Close()
				parent.Close()
				return err
			}
		}
		if err = f.Chmod(os.FileMode(source.Mode)); err == nil {
			var info fs.FileInfo
			info, err = f.Stat()
			if err == nil && fingerprint(info) != source.Fingerprint {
				err = ErrStalePlan
			}
		}
		f.Close()
		if err != nil {
			parent.Close()
			return err
		}
		if err = publishFile(int(stage.Fd()), source.Target, int(parent.Fd()), name); err != nil {
			parent.Close()
			return err
		}
		if err = parent.Sync(); err != nil {
			parent.Close()
			return err
		}
		parent.Close()
	}
	return stage.Sync()
}

// movePlannedSources removes only files explicitly included in a published,
// receipt-verified plan. A deterministic same-directory quarantine name lets a
// retry finish cleanup if the process stopped between rename and unlink.
func movePlannedSources(ctx context.Context, sourceRoot *os.File, plan Plan, progress ProgressFunc, hook func(string) error) error {
	entries := make([]Entry, 0, len(plan.Entries))
	var total int64
	for _, entry := range plan.Entries {
		if entry.Source == "" || entry.ConflictAction == "skip" {
			continue
		}
		entries = append(entries, entry)
		if entry.Size > 0 {
			total += entry.Size
		}
	}
	// When every planned file is skipped or generated, there is nothing to
	// remove from the source. In particular, do not try to prune an input path
	// that was intentionally left in place by the conflict policy.
	if len(entries) == 0 {
		return nil
	}
	if progress != nil {
		if err := progress(Progress{Phase: "move", BytesTotal: total}); err != nil {
			return err
		}
	}
	var done int64
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		source := filepath.FromSlash(entry.Source)
		if !safeRelative(source) {
			return ErrStalePlan
		}
		parentPath, name := filepath.Dir(source), filepath.Base(source)
		parent, err := openBeneath(sourceRoot, parentPath, true)
		if err != nil {
			if os.IsNotExist(err) {
				done += entry.Size
				if progress != nil {
					if err := progress(Progress{Phase: "move", CurrentFile: filepath.Base(source), BytesDone: done, BytesTotal: total}); err != nil {
						return err
					}
				}
				continue
			}
			return fmt.Errorf("无法打开来源目录 %q 完成移动: %w", parentPath, err)
		}
		temporary := ".avda-moving-" + digest([]string{plan.Version, entry.Source})[:24]
		sourceInfo, sourceErr := statRegularBeneath(parent, name, entry.Fingerprint)
		temporaryInfo, temporaryErr := statRegularBeneath(parent, temporary, entry.Fingerprint)
		if sourceErr != nil && !os.IsNotExist(sourceErr) {
			parent.Close()
			return fmt.Errorf("无法核对来源文件 %q: %w", source, sourceErr)
		}
		if temporaryErr != nil && !os.IsNotExist(temporaryErr) {
			parent.Close()
			return fmt.Errorf("无法核对移动暂存文件 %q: %w", temporary, temporaryErr)
		}
		switch {
		case sourceInfo != nil && temporaryInfo != nil:
			parent.Close()
			return ErrStalePlan
		case sourceInfo != nil:
			if err := publish(int(parent.Fd()), name, int(parent.Fd()), temporary); err != nil {
				parent.Close()
				if errors.Is(err, unix.EEXIST) || errors.Is(err, unix.ENOTEMPTY) {
					return ErrStalePlan
				}
				return fmt.Errorf("无法从来源目录移除文件 %q: %w", source, err)
			}
			movedInfo, err := statRegularBeneath(parent, temporary, entry.Fingerprint)
			if err != nil || movedInfo == nil {
				_ = publish(int(parent.Fd()), temporary, int(parent.Fd()), name)
				parent.Close()
				return ErrStalePlan
			}
			if err := unix.Unlinkat(int(parent.Fd()), temporary, 0); err != nil {
				parent.Close()
				return err
			}
		case temporaryInfo != nil:
			if err := unix.Unlinkat(int(parent.Fd()), temporary, 0); err != nil {
				parent.Close()
				return err
			}
		}
		if err := parent.Sync(); err != nil {
			parent.Close()
			return err
		}
		parent.Close()
		done += entry.Size
		if progress != nil {
			if err := progress(Progress{Phase: "move", CurrentFile: filepath.Base(source), BytesDone: done, BytesTotal: total}); err != nil {
				return err
			}
		}
		if hook != nil {
			if err := hook("source_moved"); err != nil {
				return err
			}
		}
	}
	if err := removeEmptyPlannedDirectories(sourceRoot, plan.SourceDirectory, entries); err != nil {
		return err
	}
	return nil
}

func statRegularBeneath(parent *os.File, name, wantFingerprint string) (fs.FileInfo, error) {
	file, err := openBeneath(parent, name, false)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || wantFingerprint != "" && fingerprint(info) != wantFingerprint {
		return nil, ErrStalePlan
	}
	return info, nil
}

func removeEmptyPlannedDirectories(root *os.File, sourceDirectory string, entries []Entry) error {
	rootPath := filepath.FromSlash(sourceDirectory)
	if rootPath == "" || rootPath == "." || !safeRelative(rootPath) {
		return nil
	}
	directories := map[string]bool{rootPath: true}
	for _, entry := range entries {
		current := filepath.Dir(filepath.FromSlash(entry.Source))
		for current != "." && current != string(filepath.Separator) {
			if !pathWithin(rootPath, current) {
				break
			}
			directories[current] = true
			if current == rootPath {
				break
			}
			current = filepath.Dir(current)
		}
	}
	ordered := make([]string, 0, len(directories))
	for directory := range directories {
		ordered = append(ordered, directory)
	}
	sort.Slice(ordered, func(i, j int) bool {
		return strings.Count(ordered[i], string(filepath.Separator)) > strings.Count(ordered[j], string(filepath.Separator))
	})
	for _, directory := range ordered {
		if !safeRelative(directory) {
			return ErrStalePlan
		}
		parentPath, name := filepath.Dir(directory), filepath.Base(directory)
		parent, err := openBeneath(root, parentPath, true)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return ErrStalePlan
		}
		err = unix.Unlinkat(int(parent.Fd()), name, unix.AT_REMOVEDIR)
		parent.Close()
		if err != nil && !errors.Is(err, unix.ENOTEMPTY) && !errors.Is(err, unix.EEXIST) && !errors.Is(err, unix.ENOENT) {
			return err
		}
	}
	return nil
}

func pathWithin(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
