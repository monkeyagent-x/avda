package files

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"avda/internal/domain"
	"golang.org/x/sys/unix"
)

const (
	maxActorDirectoryCount = 2000
	maxActorAuditEntries   = 50000
	maxActorAuditDepth     = 12
)

// ScanActorDirectories inventories first-level actor folders in the library.
// It reads names, sizes and NFO evidence only; it never changes media files.
func ScanActorDirectories(ctx context.Context, cfg Config) ([]domain.ActorDirectoryAuditEntry, error) {
	root, err := openMediaRoot(cfg, "library")
	if err != nil {
		return nil, err
	}
	defer root.Close()
	entries, err := root.ReadDir(-1)
	if err != nil {
		return nil, ErrMediaEntryNotFound
	}
	if len(entries) > maxActorDirectoryCount {
		return nil, fmt.Errorf("媒体库一级目录超过 %d 个，无法完整扫描", maxActorDirectoryCount)
	}
	result := make([]domain.ActorDirectoryAuditEntry, 0, len(entries))
	visited := 0
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !entry.IsDir() || hiddenAuditDirectory(entry.Name()) || reservedActorDirectory(entry.Name()) {
			continue
		}
		mode, _, infoErr := mediaEntryInfo(root, entry.Name())
		if infoErr != nil || mode&os.ModeSymlink != 0 || !mode.IsDir() {
			continue
		}
		pathName := entry.Name()
		if !validActorFolderName(pathName) {
			continue
		}
		summary := domain.ActorDirectoryAuditEntry{Path: pathName, Name: pathName, ActorNames: []string{}}
		if err := scanActorDirectory(ctx, cfg, root, pathName, 0, &visited, &summary, nil); err != nil {
			return nil, err
		}
		// AVDA actor layout stores work folders below each actor. A flat folder
		// containing videos is an identity layout and should not be mislabelled.
		if summary.WorkCount == 0 {
			continue
		}
		sort.Strings(summary.ActorNames)
		result = append(result, summary)
	}
	sort.Slice(result, func(i, j int) bool { return strings.ToLower(result[i].Name) < strings.ToLower(result[j].Name) })
	return result, nil
}

func scanActorDirectory(ctx context.Context, cfg Config, root *os.File, current string, depth int, visited *int, summary *domain.ActorDirectoryAuditEntry, work *domain.ActorDirectoryWorkEvidence) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if depth > maxActorAuditDepth {
		return fmt.Errorf("目录层级超过 %d，已停止扫描：%s", maxActorAuditDepth, current)
	}
	dir, err := openBeneath(root, current, true)
	if err != nil {
		return ErrMediaEntryNotFound
	}
	entries, err := dir.ReadDir(-1)
	if err != nil {
		dir.Close()
		return ErrMediaEntryNotFound
	}
	if len(entries) > 10000 {
		dir.Close()
		return fmt.Errorf("目录 %s 的项目超过 10000 个，已停止扫描", current)
	}
	if depth == 0 {
		for _, entry := range entries {
			mode, _, infoErr := mediaEntryInfo(dir, entry.Name())
			if infoErr == nil && mode&os.ModeSymlink == 0 && mode.IsDir() && !hiddenAuditDirectory(entry.Name()) {
				summary.WorkCount++
			}
		}
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			dir.Close()
			return err
		}
		*visited = *visited + 1
		if *visited > maxActorAuditEntries {
			dir.Close()
			return fmt.Errorf("本次目录扫描超过 %d 个文件和目录，请缩小媒体库范围", maxActorAuditEntries)
		}
		name := entry.Name()
		if hiddenAuditDirectory(name) {
			continue
		}
		mode, size, infoErr := mediaEntryInfo(dir, name)
		if infoErr != nil || mode&os.ModeSymlink != 0 {
			continue
		}
		child := path.Join(current, name)
		if !safeRelative(child) {
			continue
		}
		if mode.IsDir() {
			dir.Close()
			childWork := work
			if depth == 0 {
				childWork = &domain.ActorDirectoryWorkEvidence{Path: name}
				if identity := ParseMediaIdentity(name); identity.Number != "" && identity.Confidence == "recognized" {
					childWork.Number = identity.Number
				}
			}
			if err := scanActorDirectory(ctx, cfg, root, child, depth+1, visited, summary, childWork); err != nil {
				return err
			}
			if depth == 0 {
				sort.Strings(childWork.ActorNames)
				summary.Works = append(summary.Works, *childWork)
			}
			dir, err = openBeneath(root, current, true)
			if err != nil {
				return ErrMediaEntryNotFound
			}
			continue
		}
		if !mode.IsRegular() {
			continue
		}
		summary.TotalBytes += size
		switch classify(filepath.Ext(name)) {
		case "video":
			summary.VideoCount++
			if work != nil {
				work.VideoCount++
				work.TotalBytes += size
				setActorWorkNumber(work, ParseMediaIdentity(name).Number)
			}
		case "attachment":
			if strings.EqualFold(filepath.Ext(name), ".nfo") {
				summary.NFOCount++
				dir.Close()
				raw, readErr := ReadMediaNFO(cfg, "library", child)
				if readErr == nil {
					evidence := ParseNFOEvidence(raw)
					if work != nil && evidence.Number != "" {
						setActorWorkNumber(work, ParseMediaIdentity(evidence.Number).Number)
					}
					for _, actor := range evidence.Actors {
						appendUniqueActorName(summary, actor)
						if work != nil {
							appendUniqueActorNameToList(&work.ActorNames, actor, 20)
						}
					}
				}
				dir, err = openBeneath(root, current, true)
				if err != nil {
					return ErrMediaEntryNotFound
				}
			}
		}
	}
	return dir.Close()
}

func setActorWorkNumber(work *domain.ActorDirectoryWorkEvidence, number string) {
	if work == nil || number == "" {
		return
	}
	if work.Number == "" {
		work.Number = number
		return
	}
	if !strings.EqualFold(work.Number, number) {
		work.NumberConflict = true
	}
}

func appendUniqueActorNameToList(values *[]string, actor string, limit int) {
	actor = strings.TrimSpace(actor)
	if actor == "" || len(actor) > 128 || len(*values) >= limit {
		return
	}
	for _, existing := range *values {
		if strings.EqualFold(existing, actor) {
			return
		}
	}
	*values = append(*values, actor)
}

func appendUniqueActorName(summary *domain.ActorDirectoryAuditEntry, actor string) {
	actor = strings.TrimSpace(actor)
	if actor == "" || len(actor) > 128 || len(summary.ActorNames) >= 10 {
		return
	}
	for _, existing := range summary.ActorNames {
		if strings.EqualFold(existing, actor) {
			return
		}
	}
	summary.ActorNames = append(summary.ActorNames, actor)
}

func hiddenAuditDirectory(name string) bool {
	return name == "." || name == ".." || strings.HasPrefix(name, ".avda-stage") || strings.HasPrefix(name, ".avda-receipt") || name == ".avda-stage-owner.json"
}

func reservedActorDirectory(name string) bool {
	return name == "_多人" || name == "_未知演员"
}

func validActorFolderName(value string) bool {
	value = strings.TrimSpace(value)
	return value != "" && len(value) <= 255 && value != "." && value != ".." &&
		!strings.ContainsAny(value, "/\\\x00:")
}

type ActorDirectoryMergeItem struct {
	Preview domain.ActorDirectoryMovePreview
}

// BuildActorDirectoryMergePreview compares every regular file in the selected
// actor folders with its future location. Differing-content collisions block
// the merge; identical collisions are left in place and reported as skips.
func BuildActorDirectoryMergePreview(ctx context.Context, cfg Config, sources []string, target string) ([]domain.ActorDirectoryMovePreview, []string, error) {
	if !validActorFolderName(target) || len(sources) < 1 {
		return nil, nil, errors.New("请选择一个或多个有效演员目录和一个规范目录名称")
	}
	seen := map[string]bool{}
	for _, source := range sources {
		if !validActorFolderName(source) || seen[strings.ToLower(source)] {
			return nil, nil, errors.New("演员目录选择无效或重复")
		}
		seen[strings.ToLower(source)] = true
	}
	root, err := openMediaRoot(cfg, "library")
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	if err := ensureAuditSourceDirectories(root, sources); err != nil {
		return nil, nil, err
	}
	targetIsSource := false
	for _, source := range sources {
		if source == target {
			targetIsSource = true
			break
		}
	}
	if !targetIsSource {
		if _, err := openBeneath(root, target, true); err == nil {
			return nil, nil, errors.New("目标演员目录已存在；请将它也加入本次核对组")
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, nil, errors.New("目标演员目录无法安全检查")
		}
	}
	items := make([]domain.ActorDirectoryMovePreview, 0)
	blockers := []string{}
	plannedTargets := map[string]actorFile{}
	for _, source := range sources {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		files, err := actorFilesUnder(root, source)
		if err != nil {
			return nil, nil, err
		}
		for _, file := range files {
			relativeUnderActor := strings.TrimPrefix(file.Path, source+"/")
			if relativeUnderActor == "" {
				return nil, nil, errors.New("演员目录内出现无效文件路径")
			}
			targetPath := path.Join(target, relativeUnderActor)
			workPath := path.Join(source, "_根目录")
			if strings.Contains(relativeUnderActor, "/") {
				workName := strings.SplitN(relativeUnderActor, "/", 2)[0]
				workPath = path.Join(source, workName)
			}
			item := domain.ActorDirectoryMovePreview{Source: file.Path, Target: targetPath, WorkPath: workPath, Size: file.Size, Action: "move", Fingerprint: file.Fingerprint}
			if file.Path == targetPath {
				item.Action = "keep"
				item.Reason = "已在规范目录"
				items = append(items, item)
				continue
			}
			destInfo, destErr := statBeneath(root, targetPath)
			if destErr == nil {
				if !destInfo.Mode().IsRegular() {
					item.Action = "conflict"
					item.Reason = "目标位置存在同名目录或特殊文件"
				} else if destInfo.Size() != file.Size {
					item.Action = "conflict"
					item.Reason = "目标存在不同大小的同名文件"
				} else {
					sourceHash, sourceErr := hashFileBeneath(ctx, root, file.Path)
					destHash, targetErr := hashFileBeneath(ctx, root, targetPath)
					if sourceErr != nil || targetErr != nil {
						return nil, nil, errors.New("无法安全读取同名文件，已停止预览")
					}
					item.SHA256 = sourceHash
					if sourceHash == destHash {
						item.Action = "skip_identical"
						item.Reason = "目标已有内容完全相同的文件"
					} else {
						item.Action = "conflict"
						item.Reason = "目标已有内容不同的同名文件"
					}
				}
			} else if errors.Is(destErr, os.ErrNotExist) {
				if planned, exists := plannedTargets[targetPath]; exists {
					if planned.Size != file.Size {
						item.Action = "conflict"
						item.Reason = "多个所选目录含有不同大小的同名文件"
					} else {
						plannedHash, plannedErr := hashFileBeneath(ctx, root, planned.Path)
						sourceHash, sourceErr := hashFileBeneath(ctx, root, file.Path)
						if plannedErr != nil || sourceErr != nil {
							return nil, nil, errors.New("无法安全读取所选目录中的同名文件")
						}
						item.SHA256 = sourceHash
						if plannedHash == sourceHash {
							item.Action = "skip_identical"
							item.Reason = "所选目录中还有内容完全相同的文件"
						} else {
							item.Action = "conflict"
							item.Reason = "多个所选目录含有内容不同的同名文件"
						}
					}
				} else {
					plannedTargets[targetPath] = file
				}
			} else {
				return nil, nil, errors.New("无法安全检查目标文件")
			}
			if item.Action == "conflict" {
				blockers = append(blockers, item.Source+" → "+item.Target+"："+item.Reason)
			}
			items = append(items, item)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Source < items[j].Source })
	return items, blockers, nil
}

// GroupActorDirectoryMovePreview turns file-level checks into work-folder
// units. Actor-root files are grouped separately and start unselected so a
// merge never treats loose artwork as a movie folder by default.
func GroupActorDirectoryMovePreview(items []domain.ActorDirectoryMovePreview) []domain.ActorDirectoryWorkPreview {
	groups := make(map[string]*domain.ActorDirectoryWorkPreview, len(items))
	order := make([]string, 0, len(items))
	for _, item := range items {
		workPath := strings.TrimSpace(item.WorkPath)
		if workPath == "" {
			actorRoot := strings.SplitN(item.Source, "/", 2)[0]
			workPath = path.Join(actorRoot, "_根目录")
		}
		group := groups[workPath]
		if group == nil {
			group = &domain.ActorDirectoryWorkPreview{SourcePath: workPath, Files: []domain.ActorDirectoryMovePreview{}}
			groups[workPath] = group
			order = append(order, workPath)
		}
		group.Files = append(group.Files, item)
		group.TotalBytes += item.Size
		if item.Action == "move" {
			group.MoveCount++
		}
		if item.Action == "conflict" {
			group.Action = "conflict"
		}
		if group.TargetPath == "" && item.Target != "" {
			parts := strings.Split(item.Target, "/")
			if strings.HasSuffix(workPath, "/_根目录") {
				group.TargetPath = parts[0]
			} else if len(parts) > 1 {
				group.TargetPath = path.Join(parts[0], parts[1])
			} else {
				group.TargetPath = parts[0]
			}
		}
	}
	result := make([]domain.ActorDirectoryWorkPreview, 0, len(order))
	for _, workPath := range order {
		group := groups[workPath]
		if group.Action == "" {
			if group.MoveCount > 0 {
				group.Action = "move"
			} else {
				group.Action = "keep"
			}
		}
		group.Selected = group.MoveCount > 0 && group.Action != "conflict" && !strings.HasSuffix(workPath, "/_根目录")
		result = append(result, *group)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].SourcePath < result[j].SourcePath })
	return result
}

type actorFile struct {
	Path        string
	Size        int64
	Fingerprint string
}

func ensureAuditSourceDirectories(root *os.File, sources []string) error {
	for _, source := range sources {
		dir, err := openBeneath(root, source, true)
		if err != nil {
			return errors.New("所选演员目录不存在或不可安全读取")
		}
		dir.Close()
	}
	return nil
}

func actorFilesUnder(root *os.File, source string) ([]actorFile, error) {
	result := []actorFile{}
	visited := 0
	var walk func(string, int) error
	walk = func(current string, depth int) error {
		if depth > maxActorAuditDepth {
			return errors.New("演员目录层级过深，无法安全合并")
		}
		dir, err := openBeneath(root, current, true)
		if err != nil {
			return errors.New("演员目录发生变化，请重新扫描")
		}
		entries, err := dir.ReadDir(-1)
		if err != nil {
			dir.Close()
			return errors.New("演员目录无法读取")
		}
		if len(entries) > 10000 {
			dir.Close()
			return errors.New("单个目录项目过多，无法安全预览")
		}
		for _, entry := range entries {
			visited++
			if visited > maxActorAuditEntries {
				dir.Close()
				return errors.New("演员目录文件过多，无法安全预览")
			}
			name := entry.Name()
			if hiddenAuditDirectory(name) {
				continue
			}
			mode, _, infoErr := mediaEntryInfo(dir, name)
			if infoErr != nil || mode&os.ModeSymlink != 0 {
				continue
			}
			child := path.Join(current, name)
			if mode.IsDir() {
				dir.Close()
				if err := walk(child, depth+1); err != nil {
					return err
				}
				dir, err = openBeneath(root, current, true)
				if err != nil {
					return errors.New("演员目录发生变化，请重新预览")
				}
				continue
			}
			if !mode.IsRegular() {
				continue
			}
			file, err := openBeneath(root, child, false)
			if err != nil {
				dir.Close()
				return errors.New("演员目录文件发生变化，请重新预览")
			}
			info, statErr := file.Stat()
			file.Close()
			if statErr != nil || !info.Mode().IsRegular() {
				dir.Close()
				return errors.New("演员目录文件状态无效")
			}
			result = append(result, actorFile{Path: child, Size: info.Size(), Fingerprint: fingerprint(info)})
		}
		return dir.Close()
	}
	if err := walk(source, 0); err != nil {
		return nil, err
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Path < result[j].Path })
	return result, nil
}

func statBeneath(root *os.File, relative string) (os.FileInfo, error) {
	file, err := openBeneath(root, relative, false)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return file.Stat()
}

func hashFileBeneath(ctx context.Context, root *os.File, relative string) (string, error) {
	file, err := openBeneath(root, relative, false)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("not a regular file")
	}
	h := sha256.New()
	buffer := make([]byte, 1024*1024)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, readErr := file.Read(buffer)
		if n > 0 {
			_, _ = h.Write(buffer[:n])
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return "", readErr
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ApplyActorDirectoryMerge rechecks the stored preview before moving files.
// Every rename is no-replace and source directories are removed only if empty.
func ApplyActorDirectoryMerge(ctx context.Context, cfg Config, sources []string, target string, confirmed []domain.ActorDirectoryMovePreview) (int, int64, error) {
	current, blockers, err := BuildActorDirectoryMergePreview(ctx, cfg, sources, target)
	if err != nil {
		return 0, 0, err
	}
	if len(blockers) > 0 {
		return 0, 0, errors.New("目标存在内容不同的同名文件；未执行合并")
	}
	if !sameActorDirectoryPreview(confirmed, current) {
		return 0, 0, ErrStalePlan
	}
	root, err := openMediaRoot(cfg, "library")
	if err != nil {
		return 0, 0, err
	}
	defer root.Close()
	if err := ensureActorDestination(root, target, cfg); err != nil {
		return 0, 0, err
	}
	moved := 0
	var movedBytes int64
	for _, item := range current {
		if err := ctx.Err(); err != nil {
			return moved, movedBytes, err
		}
		if item.Action != "move" {
			continue
		}
		if err := verifyActorSource(root, item); err != nil {
			return moved, movedBytes, ErrStalePlan
		}
		if err := ensureActorDestinationParent(root, path.Dir(item.Target), cfg); err != nil {
			return moved, movedBytes, err
		}
		sourceParent, err := openBeneath(root, path.Dir(item.Source), true)
		if err != nil {
			return moved, movedBytes, ErrStalePlan
		}
		targetParent, err := openBeneath(root, path.Dir(item.Target), true)
		if err != nil {
			sourceParent.Close()
			return moved, movedBytes, err
		}
		err = publishFile(int(sourceParent.Fd()), path.Base(item.Source), int(targetParent.Fd()), path.Base(item.Target))
		sourceParent.Close()
		targetParent.Close()
		if err != nil {
			return moved, movedBytes, fmt.Errorf("文件移动失败 %s：%w", item.Source, err)
		}
		moved++
		movedBytes += item.Size
	}
	for _, source := range sources {
		if source == target {
			continue
		}
		removeEmptyDirectories(root, source)
	}
	return moved, movedBytes, nil
}

func sameActorDirectoryPreview(left, right []domain.ActorDirectoryMovePreview) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		a, b := left[index], right[index]
		if a.Source != b.Source || a.Target != b.Target || a.WorkPath != b.WorkPath || a.Size != b.Size || a.Action != b.Action || a.Fingerprint != b.Fingerprint || a.SHA256 != b.SHA256 {
			return false
		}
	}
	return true
}

// ApplyActorDirectoryMergeSelected rechecks and moves only the selected work
// folders. Unselected folders remain untouched, including those with name
// collisions.
func ApplyActorDirectoryMergeSelected(ctx context.Context, cfg Config, sources []string, target string, selectedWorkPaths []string, confirmed []domain.ActorDirectoryMovePreview) (int, int64, error) {
	selected := make(map[string]bool, len(selectedWorkPaths))
	for _, workPath := range selectedWorkPaths {
		workPath = strings.TrimSpace(workPath)
		if !safeRelative(workPath) || selected[workPath] {
			return 0, 0, errors.New("作品目录选择无效或重复")
		}
		belongsToSource := false
		for _, source := range sources {
			if path.Dir(workPath) == source && path.Base(workPath) != "_根目录" {
				belongsToSource = true
				break
			}
		}
		if !belongsToSource {
			return 0, 0, errors.New("所选作品目录不属于本次演员目录")
		}
		selected[workPath] = true
	}
	if len(selected) == 0 {
		return 0, 0, errors.New("请至少选择一个作品目录")
	}
	current, _, err := BuildActorDirectoryMergePreview(ctx, cfg, sources, target)
	if err != nil {
		return 0, 0, err
	}
	current = filterActorWorkPreview(current, selected)
	confirmed = filterActorWorkPreview(confirmed, selected)
	for _, item := range current {
		if item.Action == "conflict" {
			return 0, 0, errors.New("所选作品目录存在文件冲突；未移动任何文件")
		}
	}
	if !sameActorDirectoryPreview(confirmed, current) {
		return 0, 0, ErrStalePlan
	}
	root, err := openMediaRoot(cfg, "library")
	if err != nil {
		return 0, 0, err
	}
	defer root.Close()
	if err := ensureActorDestination(root, target, cfg); err != nil {
		return 0, 0, err
	}
	moved := 0
	var movedBytes int64
	for _, item := range current {
		if err := ctx.Err(); err != nil {
			return moved, movedBytes, err
		}
		if item.Action != "move" {
			continue
		}
		if err := verifyActorSource(root, item); err != nil {
			return moved, movedBytes, ErrStalePlan
		}
		if err := ensureActorDestinationParent(root, path.Dir(item.Target), cfg); err != nil {
			return moved, movedBytes, err
		}
		sourceParent, err := openBeneath(root, path.Dir(item.Source), true)
		if err != nil {
			return moved, movedBytes, ErrStalePlan
		}
		targetParent, err := openBeneath(root, path.Dir(item.Target), true)
		if err != nil {
			sourceParent.Close()
			return moved, movedBytes, err
		}
		err = publishFile(int(sourceParent.Fd()), path.Base(item.Source), int(targetParent.Fd()), path.Base(item.Target))
		sourceParent.Close()
		targetParent.Close()
		if err != nil {
			return moved, movedBytes, fmt.Errorf("文件移动失败 %s：%w", item.Source, err)
		}
		moved++
		movedBytes += item.Size
	}
	for _, source := range sources {
		if source != target {
			removeEmptyDirectories(root, source)
		}
	}
	return moved, movedBytes, nil
}

func filterActorWorkPreview(items []domain.ActorDirectoryMovePreview, selected map[string]bool) []domain.ActorDirectoryMovePreview {
	result := make([]domain.ActorDirectoryMovePreview, 0, len(items))
	for _, item := range items {
		if selected[item.WorkPath] {
			result = append(result, item)
		}
	}
	return result
}

func verifyActorSource(root *os.File, item domain.ActorDirectoryMovePreview) error {
	file, err := openBeneath(root, item.Source, false)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != item.Size || fingerprint(info) != item.Fingerprint {
		return errors.New("source changed")
	}
	return nil
}

func ensureActorDestination(root *os.File, target string, cfg Config) error {
	_, dirMode, err := permissions(cfg)
	if err != nil {
		return err
	}
	created := true
	if err := unix.Mkdirat(int(root.Fd()), target, uint32(dirMode.Perm())); err != nil {
		if !errors.Is(err, unix.EEXIST) {
			return err
		}
		created = false
	}
	dir, err := openBeneath(root, target, true)
	if err != nil {
		return errors.New("规范演员目录无法安全创建或读取")
	}
	defer dir.Close()
	if created {
		return owned(dir, cfg, dirMode)
	}
	return nil
}

func ensureActorDestinationParent(root *os.File, relative string, cfg Config) error {
	_, dirMode, err := permissions(cfg)
	if err != nil {
		return err
	}
	parts := strings.Split(relative, "/")
	fd, err := unix.Dup(int(root.Fd()))
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		created := true
		if err := unix.Mkdirat(fd, part, uint32(dirMode.Perm())); err != nil {
			if !errors.Is(err, unix.EEXIST) {
				return err
			}
			created = false
		}
		next, err := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if err != nil {
			return errors.New("目标子目录无法安全创建或读取")
		}
		_ = unix.Close(fd)
		fd = next
		if created {
			if err := ownedFD(fd, cfg, dirMode); err != nil {
				_ = unix.Close(fd)
				return err
			}
		}
	}
	return nil
}

func ownedFD(fd int, cfg Config, mode os.FileMode) error {
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return err
	}
	uid, gid := -1, -1
	if cfg.UID != nil {
		uid = *cfg.UID
	}
	if cfg.GID != nil {
		gid = *cfg.GID
	}
	if uid != -1 && uint32(uid) == stat.Uid {
		uid = -1
	}
	if gid != -1 && uint32(gid) == stat.Gid {
		gid = -1
	}
	if uid != -1 || gid != -1 {
		if err := unix.Fchown(fd, uid, gid); err != nil {
			return err
		}
	}
	return unix.Fchmod(fd, uint32(mode.Perm()))
}

func removeEmptyDirectories(root *os.File, relative string) {
	dir, err := openBeneath(root, relative, true)
	if err != nil {
		return
	}
	entries, err := dir.ReadDir(-1)
	if err != nil {
		dir.Close()
		return
	}
	for _, entry := range entries {
		mode, _, statErr := mediaEntryInfo(dir, entry.Name())
		if statErr == nil && mode&os.ModeSymlink == 0 && mode.IsDir() && !hiddenAuditDirectory(entry.Name()) {
			dir.Close()
			removeEmptyDirectories(root, path.Join(relative, entry.Name()))
			dir, err = openBeneath(root, relative, true)
			if err != nil {
				return
			}
		}
	}
	dir.Close()
	parent, err := openBeneath(root, path.Dir(relative), true)
	if err == nil {
		_ = unix.Unlinkat(int(parent.Fd()), path.Base(relative), unix.AT_REMOVEDIR)
		parent.Close()
	}
}
