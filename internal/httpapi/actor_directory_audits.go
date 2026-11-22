package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"avda/internal/domain"
	"avda/internal/files"
	"avda/internal/metadata"
	"avda/internal/store"
)

func (s *server) listActorDirectoryAudits(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ActorDirectoryAudits(100)
	if err != nil {
		fail(w, http.StatusInternalServerError, "directory_audit_store_failed", "读取目录核对任务失败")
		return
	}
	write(w, http.StatusOK, map[string]any{"items": items})
}

func (s *server) createActorDirectoryAudit(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(s.currentFileConfig().LibraryRoot) == "" {
		fail(w, http.StatusServiceUnavailable, "library_unavailable", "请先在设置中配置媒体库目录")
		return
	}
	activeTasks, err := s.store.ActorDirectoryAudits(100)
	if err != nil {
		fail(w, http.StatusInternalServerError, "directory_audit_store_failed", "读取目录核对任务失败")
		return
	}
	activeCount := 0
	for _, item := range activeTasks {
		if item.Status == "scanning" || item.Status == "applying" {
			activeCount++
		}
	}
	if activeCount >= 2 {
		fail(w, http.StatusConflict, "directory_audit_busy", "当前已有两个目录核对任务在运行，请等待完成后再扫描")
		return
	}
	id, err := newActorAuditID("audit")
	if err != nil {
		fail(w, http.StatusInternalServerError, "directory_audit_id_failed", "无法创建目录核对任务")
		return
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	task := domain.ActorDirectoryAuditTask{ID: id, Root: "library", Status: "scanning", Directories: []domain.ActorDirectoryAuditEntry{}, Suggestions: []domain.ActorDirectoryAuditSuggestion{}, Groups: []domain.ActorDirectoryAuditGroup{}, CreatedAt: now, UpdatedAt: now}
	if err := s.store.CreateActorDirectoryAudit(task); err != nil {
		fail(w, http.StatusInternalServerError, "directory_audit_store_failed", "保存目录核对任务失败")
		return
	}
	s.startActorDirectoryScan(id)
	write(w, http.StatusAccepted, map[string]any{"task": task})
}

func (s *server) getActorDirectoryAudit(w http.ResponseWriter, r *http.Request) {
	task, err := s.store.ActorDirectoryAudit(r.PathValue("id"))
	if errors.Is(err, store.ErrActorDirectoryAuditNotFound) {
		fail(w, http.StatusNotFound, "directory_audit_not_found", "目录核对任务不存在")
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "directory_audit_store_failed", "读取目录核对任务失败")
		return
	}
	write(w, http.StatusOK, map[string]any{"task": task})
}

func (s *server) startActorDirectoryScan(id string) {
	ctx, cancel := context.WithCancel(context.Background())
	key := "directory-audit:" + id
	s.operationCancelMu.Lock()
	s.operationCancels[key] = cancel
	s.operationCancelMu.Unlock()
	go func() {
		defer func() {
			cancel()
			s.operationCancelMu.Lock()
			delete(s.operationCancels, key)
			s.operationCancelMu.Unlock()
		}()
		task, err := s.store.ActorDirectoryAudit(id)
		if err != nil {
			return
		}
		directories, scanErr := files.ScanActorDirectories(ctx, s.currentFileConfig())
		task, err = s.store.ActorDirectoryAudit(id)
		if err != nil {
			return
		}
		task.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		if errors.Is(ctx.Err(), context.Canceled) {
			task.Status = "cancelled"
			task.Error = "扫描已中止；媒体文件未修改。"
		} else if scanErr != nil {
			task.Status = "failed"
			task.Error = scanErr.Error()
		} else {
			task.Status = "ready"
			task.Directories = directories
			if settings, settingsErr := s.store.Settings(); settingsErr == nil {
				task.Suggestions = actorDirectoryAuditSuggestions(directories, settings.Processing.ActorDirectoryAliases)
			}
			task.Error = ""
		}
		_ = s.store.SaveActorDirectoryAudit(task)
	}()
}

func (s *server) cancelActorDirectoryAudit(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	task, err := s.store.ActorDirectoryAudit(id)
	if errors.Is(err, store.ErrActorDirectoryAuditNotFound) {
		fail(w, http.StatusNotFound, "directory_audit_not_found", "目录核对任务不存在")
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "directory_audit_store_failed", "读取目录核对任务失败")
		return
	}
	s.operationCancelMu.Lock()
	cancel := s.operationCancels["directory-audit:"+id]
	s.operationCancelMu.Unlock()
	if task.Status == "cancelled" {
		write(w, http.StatusOK, map[string]any{"accepted": true})
		return
	}
	if (task.Status == "scanning" || task.Status == "applying") && cancel == nil {
		fail(w, http.StatusConflict, "directory_audit_not_running", "当前任务已停止或服务刚刚重启")
		return
	}
	if task.Status == "scanning" {
		cancel()
		write(w, http.StatusAccepted, map[string]any{"accepted": true})
		return
	}
	task.Status = "cancelled"
	task.Error = "用户关闭了整个演员目录核对任务；已经完成的目录变更不会回滚。"
	task.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := s.store.SaveActorDirectoryAudit(task); err != nil {
		fail(w, http.StatusInternalServerError, "directory_audit_store_failed", "无法关闭演员目录核对任务")
		return
	}
	if cancel != nil {
		cancel()
	}
	write(w, http.StatusOK, map[string]any{"accepted": true})
}

type actorDirectoryGroupInput struct {
	DirectoryPaths    []string  `json:"directory_paths"`
	CanonicalName     string    `json:"canonical_name"`
	Aliases           []string  `json:"aliases"`
	SelectedWorkPaths *[]string `json:"selected_work_paths,omitempty"`
}

func (s *server) createActorDirectoryAuditGroup(w http.ResponseWriter, r *http.Request) {
	var input actorDirectoryGroupInput
	if !decode(w, r, &input) {
		return
	}
	task, err := s.store.ActorDirectoryAudit(r.PathValue("id"))
	if !s.prepareActorDirectoryAuditGroup(w, task, err, &input) {
		return
	}
	if len(task.Groups) >= 500 {
		fail(w, http.StatusBadRequest, "too_many_groups", "单个目录核对任务最多保留 500 个合并预览")
		return
	}
	groupID, err := newActorAuditID("group")
	if err != nil {
		fail(w, http.StatusInternalServerError, "directory_audit_id_failed", "无法创建目录核对组")
		return
	}
	group, err := s.buildActorDirectoryAuditGroup(r.Context(), task, groupID, input)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_directory_audit_group", err.Error())
		return
	}
	task.Groups = append(task.Groups, group)
	task.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := s.store.SaveActorDirectoryAudit(task); err != nil {
		fail(w, http.StatusInternalServerError, "directory_audit_store_failed", "保存合并预览失败")
		return
	}
	write(w, http.StatusOK, map[string]any{"task": task, "group": group})
}

func (s *server) updateActorDirectoryAuditGroup(w http.ResponseWriter, r *http.Request) {
	var input actorDirectoryGroupInput
	if !decode(w, r, &input) {
		return
	}
	task, err := s.store.ActorDirectoryAudit(r.PathValue("id"))
	if !s.prepareActorDirectoryAuditGroup(w, task, err, &input) {
		return
	}
	groupID := r.PathValue("groupID")
	index := -1
	for i := range task.Groups {
		if task.Groups[i].ID == groupID {
			index = i
			break
		}
	}
	if index < 0 {
		fail(w, http.StatusNotFound, "directory_audit_group_not_found", "合并预览不存在")
		return
	}
	if task.Groups[index].State == "applying" || task.Groups[index].State == "completed" {
		fail(w, http.StatusConflict, "directory_audit_group_locked", "合并已经开始或完成，不能修改预览")
		return
	}
	group, err := s.buildActorDirectoryAuditGroup(r.Context(), task, groupID, input)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_directory_audit_group", err.Error())
		return
	}
	task.Groups[index] = group
	task.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := s.store.SaveActorDirectoryAudit(task); err != nil {
		fail(w, http.StatusInternalServerError, "directory_audit_store_failed", "保存合并预览失败")
		return
	}
	write(w, http.StatusOK, map[string]any{"task": task, "group": group})
}

func (s *server) prepareActorDirectoryAuditGroup(w http.ResponseWriter, task domain.ActorDirectoryAuditTask, err error, input *actorDirectoryGroupInput) bool {
	if errors.Is(err, store.ErrActorDirectoryAuditNotFound) {
		fail(w, http.StatusNotFound, "directory_audit_not_found", "目录核对任务不存在")
		return false
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "directory_audit_store_failed", "读取目录核对任务失败")
		return false
	}
	if task.Status != "ready" {
		fail(w, http.StatusConflict, "directory_audit_not_ready", "请等待目录扫描完成后再创建合并预览")
		return false
	}
	if len(input.DirectoryPaths) < 1 || len(input.DirectoryPaths) > 100 {
		fail(w, http.StatusBadRequest, "invalid_directory_selection", "请选择 1 到 100 个演员目录")
		return false
	}
	known := map[string]bool{}
	for _, directory := range task.Directories {
		known[directory.Path] = true
	}
	seen := map[string]bool{}
	for _, directory := range input.DirectoryPaths {
		directory = strings.TrimSpace(directory)
		if !known[directory] || seen[strings.ToLower(directory)] {
			fail(w, http.StatusBadRequest, "invalid_directory_selection", "所选目录不在本次扫描结果中或重复")
			return false
		}
		seen[strings.ToLower(directory)] = true
	}
	input.CanonicalName = strings.TrimSpace(input.CanonicalName)
	if input.CanonicalName != "" && !validActorAuditName(input.CanonicalName) || len(input.Aliases) > 200 {
		fail(w, http.StatusBadRequest, "invalid_canonical_name", "规范目录名或别名无效")
		return false
	}
	return true
}

func (s *server) buildActorDirectoryAuditGroup(ctx context.Context, task domain.ActorDirectoryAuditTask, groupID string, input actorDirectoryGroupInput) (domain.ActorDirectoryAuditGroup, error) {
	sources := make([]string, 0, len(input.DirectoryPaths))
	for _, directory := range input.DirectoryPaths {
		sources = append(sources, strings.TrimSpace(directory))
	}
	canonicalName := input.CanonicalName
	identityStatus, identityEvidence, metadataAliases := s.resolveActorDirectoryIdentity(ctx, task, groupID, sources)
	if canonicalName == "" && identityStatus == "confirmed" {
		for _, evidence := range identityEvidence {
			if evidence.Matched && evidence.CanonicalName != "" {
				canonicalName = evidence.CanonicalName
				break
			}
		}
	}
	if canonicalName == "" {
		canonicalName = sources[0]
	}
	for _, source := range sources {
		if strings.EqualFold(source, canonicalName) {
			canonicalName = source
			break
		}
	}
	aliases := make([]string, 0, len(sources)+len(input.Aliases)+len(metadataAliases))
	for _, source := range sources {
		if !strings.EqualFold(source, canonicalName) {
			aliases = appendUniqueName(aliases, source)
		}
	}
	for _, alias := range input.Aliases {
		alias = strings.TrimSpace(alias)
		if !validActorAuditName(alias) {
			return domain.ActorDirectoryAuditGroup{}, errors.New("别名必须是单个目录名，不得包含斜线")
		}
		if !strings.EqualFold(alias, canonicalName) {
			aliases = appendUniqueName(aliases, alias)
		}
	}
	if identityStatus == "confirmed" {
		for _, alias := range metadataAliases {
			if !strings.EqualFold(alias, canonicalName) {
				aliases = appendUniqueName(aliases, alias)
			}
		}
	}
	if len(aliases) > 200 {
		return domain.ActorDirectoryAuditGroup{}, errors.New("别名数量超过上限")
	}
	preview, _, err := files.BuildActorDirectoryMergePreview(ctx, s.currentFileConfig(), sources, canonicalName)
	if err != nil {
		return domain.ActorDirectoryAuditGroup{}, err
	}
	workPreview := files.GroupActorDirectoryMovePreview(preview)
	selected := make(map[string]bool)
	for _, item := range workPreview {
		if item.Selected {
			selected[item.SourcePath] = true
		}
	}
	if input.SelectedWorkPaths != nil {
		selected = make(map[string]bool, len(*input.SelectedWorkPaths))
		allowed := make(map[string]bool, len(workPreview))
		for _, item := range workPreview {
			allowed[item.SourcePath] = true
		}
		for _, workPath := range *input.SelectedWorkPaths {
			workPath = strings.TrimSpace(workPath)
			if !allowed[workPath] || strings.HasSuffix(workPath, "/_根目录") || selected[workPath] {
				return domain.ActorDirectoryAuditGroup{}, errors.New("所选作品目录不属于本次预览或重复")
			}
			selected[workPath] = true
		}
	}
	group := domain.ActorDirectoryAuditGroup{ID: groupID, DirectoryPaths: sources, CanonicalName: canonicalName, Aliases: aliases, IdentityStatus: identityStatus, IdentityEvidence: identityEvidence, Preview: preview, WorkPreview: workPreview, State: "ready"}
	for _, item := range preview {
		switch item.Action {
		case "move":
			if selected[item.WorkPath] {
				group.MoveCount++
				group.TotalBytes += item.Size
			}
		case "skip_identical":
			if selected[item.WorkPath] {
				group.IdenticalCount++
			}
		case "conflict":
			group.ConflictCount++
			if selected[item.WorkPath] {
				group.State = "blocked"
			}
		}
	}
	for index := range group.WorkPreview {
		group.WorkPreview[index].Selected = selected[group.WorkPreview[index].SourcePath]
		if group.WorkPreview[index].Action == "conflict" && group.WorkPreview[index].Selected {
			group.State = "blocked"
			for _, item := range group.WorkPreview[index].Files {
				if item.Action == "conflict" {
					group.Blockers = append(group.Blockers, item.Source+" → "+item.Target+"："+item.Reason)
				}
			}
		}
		if group.WorkPreview[index].Selected {
			group.SelectedWorkPaths = append(group.SelectedWorkPaths, group.WorkPreview[index].SourcePath)
		}
	}
	if group.MoveCount == 0 && group.State != "blocked" {
		group.State = "ready"
	}
	return group, nil
}

func (s *server) resolveActorDirectoryIdentity(ctx context.Context, task domain.ActorDirectoryAuditTask, groupID string, sources []string) (string, []domain.ActorDirectoryIdentityEvidence, []string) {
	for _, group := range task.Groups {
		if group.ID != groupID || len(group.IdentityEvidence) == 0 {
			continue
		}
		aliases := []string{}
		for _, evidence := range group.IdentityEvidence {
			if !evidence.Matched {
				continue
			}
			aliases = appendUniqueName(aliases, evidence.CanonicalName)
			for _, alias := range evidence.Aliases {
				aliases = appendUniqueName(aliases, alias)
			}
		}
		return group.IdentityStatus, append([]domain.ActorDirectoryIdentityEvidence(nil), group.IdentityEvidence...), aliases
	}

	evidence := make([]domain.ActorDirectoryIdentityEvidence, 0, len(sources))
	adapter := s.metadataAdapterRegistry()["metatube"]
	if adapter == nil || !s.configuredMetadataAdapter("metatube") {
		for _, source := range sources {
			evidence = append(evidence, domain.ActorDirectoryIdentityEvidence{DirectoryPath: source, QueryName: source, Source: "MetaTube", LookupStatus: "not_configured"})
		}
		return "not_configured", evidence, nil
	}
	lookup, ok := adapter.(metadata.ActorIdentityLookup)
	if !ok {
		for _, source := range sources {
			evidence = append(evidence, domain.ActorDirectoryIdentityEvidence{DirectoryPath: source, QueryName: source, Source: "MetaTube", LookupStatus: "unsupported"})
		}
		return "unsupported", evidence, nil
	}

	lookups := make([][]metadata.ActorIdentity, len(sources))
	lookupStatus := "confirmed"
	identityContext, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	for index, source := range sources {
		if err := identityContext.Err(); err != nil {
			lookupStatus = "unavailable"
			evidence = append(evidence, domain.ActorDirectoryIdentityEvidence{DirectoryPath: source, QueryName: source, Source: "MetaTube", LookupStatus: "timeout", Error: "演员身份查询超时"})
			continue
		}
		lookupContext, lookupCancel := context.WithTimeout(identityContext, 12*time.Second)
		identities, err := lookup.LookupActorIdentities(lookupContext, source)
		lookupCancel()
		if err != nil {
			lookupStatus = "unavailable"
			evidence = append(evidence, domain.ActorDirectoryIdentityEvidence{DirectoryPath: source, QueryName: source, Source: "MetaTube", LookupStatus: "error", Error: err.Error()})
			continue
		}
		lookups[index] = identities
		if len(identities) == 0 {
			evidence = append(evidence, domain.ActorDirectoryIdentityEvidence{DirectoryPath: source, QueryName: source, Source: "MetaTube", LookupStatus: "not_found"})
			if lookupStatus == "confirmed" {
				lookupStatus = "unverified"
			}
			continue
		}
		for _, identity := range identities {
			evidence = append(evidence, domain.ActorDirectoryIdentityEvidence{
				DirectoryPath: source, QueryName: source, CanonicalName: identity.Name,
				Aliases: append([]string(nil), identity.Aliases...), Source: "MetaTube", Provider: identity.Provider,
				ProviderID: identity.ID, Homepage: identity.Homepage, LookupStatus: "found",
			})
		}
	}
	if lookupStatus == "unavailable" {
		return lookupStatus, evidence, nil
	}

	common := make(map[string]metadata.ActorIdentity)
	if len(lookups) > 0 {
		for _, identity := range lookups[0] {
			common[actorIdentityKey(identity)] = identity
		}
	}
	for _, identities := range lookups[1:] {
		present := make(map[string]bool, len(identities))
		for _, identity := range identities {
			present[actorIdentityKey(identity)] = true
		}
		for key := range common {
			if !present[key] {
				delete(common, key)
			}
		}
	}
	if len(sources) == 0 || len(common) == 0 {
		if lookupStatus == "confirmed" {
			lookupStatus = "needs_review"
		}
		return lookupStatus, evidence, nil
	}
	if len(common) > 1 {
		return "ambiguous", evidence, nil
	}
	var matched metadata.ActorIdentity
	for _, identity := range common {
		matched = identity
	}
	for index := range evidence {
		if evidence[index].Provider == matched.Provider && evidence[index].ProviderID == matched.ID {
			evidence[index].Matched = true
		}
	}
	aliases := []string{matched.Name}
	for _, alias := range matched.Aliases {
		aliases = appendUniqueName(aliases, alias)
	}
	return "confirmed", evidence, aliases
}

func actorIdentityKey(identity metadata.ActorIdentity) string {
	return strings.ToLower(strings.TrimSpace(identity.Provider)) + ":" + strings.TrimSpace(identity.ID)
}

func (s *server) applyActorDirectoryAuditGroup(w http.ResponseWriter, r *http.Request) {
	task, err := s.store.ActorDirectoryAudit(r.PathValue("id"))
	if errors.Is(err, store.ErrActorDirectoryAuditNotFound) {
		fail(w, http.StatusNotFound, "directory_audit_not_found", "目录核对任务不存在")
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "directory_audit_store_failed", "读取目录核对任务失败")
		return
	}
	if task.Status != "ready" {
		fail(w, http.StatusConflict, "directory_audit_not_ready", "当前任务状态不能执行目录合并")
		return
	}
	groupID := r.PathValue("groupID")
	groupIndex := -1
	for index := range task.Groups {
		if task.Groups[index].ID == groupID {
			groupIndex = index
			break
		}
	}
	if groupIndex < 0 {
		fail(w, http.StatusNotFound, "directory_audit_group_not_found", "合并预览不存在")
		return
	}
	group := task.Groups[groupIndex]
	if group.State != "ready" || len(group.Blockers) > 0 || group.MoveCount == 0 || len(group.SelectedWorkPaths) == 0 {
		fail(w, http.StatusConflict, "directory_audit_group_blocked", "请先处理预览中的冲突；没有可移动文件的预览无需执行")
		return
	}
	task.Groups[groupIndex].State = "applying"
	task.Groups[groupIndex].Message = "正在按已确认的预览移动文件。"
	task.Status = "applying"
	task.Error = ""
	task.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := s.store.SaveActorDirectoryAudit(task); err != nil {
		fail(w, http.StatusInternalServerError, "directory_audit_store_failed", "无法保存合并状态")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	key := "directory-audit:" + task.ID
	s.operationCancelMu.Lock()
	s.operationCancels[key] = cancel
	s.operationCancelMu.Unlock()
	go s.runActorDirectoryMerge(ctx, cancel, key, task.ID, groupID)
	write(w, http.StatusAccepted, map[string]any{"accepted": true})
}

func (s *server) runActorDirectoryMerge(ctx context.Context, cancel context.CancelFunc, key, taskID, groupID string) {
	defer func() {
		cancel()
		s.operationCancelMu.Lock()
		delete(s.operationCancels, key)
		s.operationCancelMu.Unlock()
	}()
	task, err := s.store.ActorDirectoryAudit(taskID)
	if err != nil {
		return
	}
	index := -1
	for i := range task.Groups {
		if task.Groups[i].ID == groupID {
			index = i
			break
		}
	}
	if index < 0 {
		return
	}
	group := task.Groups[index]
	moved, bytesMoved, applyErr := files.ApplyActorDirectoryMergeSelected(ctx, s.currentFileConfig(), group.DirectoryPaths, group.CanonicalName, group.SelectedWorkPaths, group.Preview)
	if applyErr == nil {
		if aliasErr := s.saveActorDirectoryAliases(group.CanonicalName, group.Aliases); aliasErr != nil {
			group.Message = "文件已整理；未来入库别名保存失败：" + aliasErr.Error()
		} else {
			group.AliasesSaved = true
			group.Message = "已移动 " + strconv.Itoa(moved) + " 个文件（" + formatAuditBytes(bytesMoved) + "）；已保存未来入库别名。"
		}
		group.State = "completed"
		group.AppliedAt = time.Now().UTC().Format(time.RFC3339Nano)
	} else if moved > 0 {
		group.State = "partial"
		group.Message = "已移动 " + strconv.Itoa(moved) + " 个文件（" + formatAuditBytes(bytesMoved) + "），随后遇到问题：" + applyErr.Error() + "。请重新预览剩余目录。"
	} else if errors.Is(applyErr, files.ErrStalePlan) {
		group.State = "stale"
		group.Message = "目录或文件在预览后发生变化，请重新生成预览。"
	} else if errors.Is(ctx.Err(), context.Canceled) {
		group.State = "cancelled"
		group.Message = "合并已中止；已移动文件保留在目标位置。"
	} else {
		group.State = "failed"
		group.Message = applyErr.Error()
	}
	latest, latestErr := s.store.ActorDirectoryAudit(taskID)
	if latestErr != nil {
		return
	}
	if index >= len(latest.Groups) || latest.Groups[index].ID != groupID {
		return
	}
	latest.Groups[index] = group
	if latest.Status != "cancelled" {
		latest.Status = "ready"
		latest.Error = ""
	}
	latest.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	_ = s.store.SaveActorDirectoryAudit(latest)
}

func (s *server) saveActorDirectoryAliases(canonical string, aliases []string) error {
	s.integrationWriteMu.Lock()
	defer s.integrationWriteMu.Unlock()
	settings, err := s.store.Settings()
	if err != nil {
		return err
	}
	rules := make([]domain.ActorDirectoryAliasRule, 0, len(settings.Processing.ActorDirectoryAliases)+1)
	merged := map[string]string{}
	selectedNames := map[string]bool{strings.ToLower(strings.TrimSpace(canonical)): true}
	for _, alias := range aliases {
		selectedNames[strings.ToLower(strings.TrimSpace(alias))] = true
	}
	for _, rule := range settings.Processing.ActorDirectoryAliases {
		absorb := selectedNames[strings.ToLower(strings.TrimSpace(rule.Canonical))]
		for _, alias := range rule.Aliases {
			if selectedNames[strings.ToLower(strings.TrimSpace(alias))] {
				absorb = true
			}
		}
		if absorb {
			if !strings.EqualFold(rule.Canonical, canonical) {
				merged[strings.ToLower(rule.Canonical)] = rule.Canonical
			}
			for _, alias := range rule.Aliases {
				if !strings.EqualFold(alias, canonical) {
					merged[strings.ToLower(alias)] = alias
				}
			}
			continue
		}
		rules = append(rules, rule)
	}
	for _, alias := range aliases {
		alias = strings.TrimSpace(alias)
		if alias != "" && !strings.EqualFold(alias, canonical) {
			merged[strings.ToLower(alias)] = alias
		}
	}
	mergedAliases := make([]string, 0, len(merged))
	for _, alias := range merged {
		mergedAliases = append(mergedAliases, alias)
	}
	sort.Strings(mergedAliases)
	if len(mergedAliases) > 0 {
		rules = append(rules, domain.ActorDirectoryAliasRule{Canonical: canonical, Aliases: mergedAliases})
	}
	settings.Processing.ActorDirectoryAliases = rules
	return s.store.SaveSettings(settings)
}

func appendUniqueName(values []string, value string) []string {
	for _, existing := range values {
		if strings.EqualFold(existing, value) {
			return values
		}
	}
	return append(values, value)
}

func actorDirectoryAuditSuggestions(directories []domain.ActorDirectoryAuditEntry, rules []domain.ActorDirectoryAliasRule) []domain.ActorDirectoryAuditSuggestion {
	byName := make(map[string]domain.ActorDirectoryAuditEntry, len(directories))
	for _, directory := range directories {
		byName[strings.ToLower(directory.Name)] = directory
	}
	result := make([]domain.ActorDirectoryAuditSuggestion, 0)
	for _, rule := range rules {
		paths := make([]string, 0)
		for _, name := range append([]string{rule.Canonical}, rule.Aliases...) {
			if directory, exists := byName[strings.ToLower(strings.TrimSpace(name))]; exists {
				paths = appendUniqueName(paths, directory.Path)
			}
		}
		if len(paths) > 1 {
			result = append(result, domain.ActorDirectoryAuditSuggestion{
				CanonicalName: rule.Canonical, DirectoryPaths: paths, Aliases: append([]string(nil), rule.Aliases...),
				Reason: "这些目录匹配之前确认过的演员目录别名。",
			})
		}
	}
	sort.Slice(result, func(i, j int) bool {
		return strings.ToLower(result[i].CanonicalName) < strings.ToLower(result[j].CanonicalName)
	})
	return result
}

func validActorAuditName(value string) bool {
	value = strings.TrimSpace(value)
	return value != "" && len(value) <= 255 && value != "." && value != ".." && !strings.ContainsAny(value, "/\\\x00:")
}

func newActorAuditID(prefix string) (string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return prefix + "_" + hex.EncodeToString(random[:]), nil
}

func formatAuditBytes(value int64) string {
	const unit = 1024
	if value < unit {
		return strconv.FormatInt(value, 10) + " B"
	}
	amount := float64(value)
	labels := []string{"KB", "MB", "GB", "TB"}
	for _, label := range labels {
		amount /= unit
		if amount < unit || label == "TB" {
			formatted := strconv.FormatFloat(amount, 'f', 1, 64)
			formatted = strings.TrimSuffix(formatted, ".0")
			return formatted + " " + label
		}
	}
	return ""
}
