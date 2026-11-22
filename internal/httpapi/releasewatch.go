package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"avda/internal/domain"
	"avda/internal/integrations/collection"
	"avda/internal/integrations/javdb"
	"avda/internal/releasewatch"
	"avda/internal/store"
)

type externalCollectionEntry struct {
	collection.Entry
	Imported     bool `json:"imported"`
	TargetExists bool `json:"target_exists"`
}

type releasePreviewURLRequest struct {
	Provider string `json:"provider"`
	Number   string `json:"number"`
}

func (s *server) resolveReleasePreviewURL(w http.ResponseWriter, r *http.Request) {
	var req releasePreviewURLRequest
	if !decode(w, r, &req) {
		return
	}
	resolver, ok := s.opts.ReleaseWatch.(interface {
		ResolveMediaPreviewURL(context.Context, string, string) (string, error)
	})
	if !ok {
		fail(w, http.StatusServiceUnavailable, "release_preview_unavailable", "追更预告地址解析服务不可用。")
		return
	}
	playbackURL, err := resolver.ResolveMediaPreviewURL(r.Context(), req.Provider, req.Number)
	if err != nil {
		fail(w, http.StatusBadGateway, "release_preview_unavailable", "暂时无法从来源获取预告播放地址，请稍后重试。")
		return
	}
	u, err := url.Parse(playbackURL)
	if err != nil || u == nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || len(playbackURL) > 4096 {
		fail(w, http.StatusBadGateway, "release_preview_unavailable", "来源返回了无效的预告地址。")
		return
	}
	provider := strings.ToLower(strings.TrimSpace(req.Provider))
	if provider != "javbus" && provider != "r18dev" && provider != "metatube" && provider != "dmm" {
		fail(w, http.StatusBadRequest, "unsupported_preview_provider", "暂不支持这个预告来源。")
		return
	}
	detailURL := ""
	if provider == "javbus" {
		detailURL = "https://www.javbus.com/"
	}
	streamBase := strings.TrimSuffix(r.URL.Path, "/preview-url") + "/preview-stream/"
	token, err := s.createPreviewStreamGrant(provider, req.Number, "", u.String(), detailURL, streamBase)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "release_preview_unavailable", "当前预告播放数过多，请稍后再试。")
		return
	}
	write(w, http.StatusOK, map[string]string{"url": streamBase + token})
}

func (s *server) listCollectionProviders(w http.ResponseWriter, _ *http.Request) {
	type providerInfo struct {
		ID    string            `json:"id"`
		Name  string            `json:"name"`
		Kinds []collection.Kind `json:"kinds"`
	}
	providers := s.collectionProviders.List()
	result := make([]providerInfo, 0, len(providers))
	for _, provider := range providers {
		result = append(result, providerInfo{ID: provider.ID(), Name: provider.Name(), Kinds: provider.Kinds()})
	}
	write(w, http.StatusOK, map[string]any{"providers": result})
}

func (s *server) listExternalCollections(w http.ResponseWriter, r *http.Request) {
	provider, ok := s.collectionProviders.Get(r.PathValue("provider"))
	if !ok {
		fail(w, http.StatusNotFound, "collection_provider_not_found", "暂不支持这个收藏来源")
		return
	}
	kind := collection.Kind(strings.TrimSpace(r.URL.Query().Get("kind")))
	if collection.ValidateKind(provider, kind) != nil {
		fail(w, http.StatusBadRequest, "invalid_collection_kind", "收藏类型无效")
		return
	}
	entries, err := provider.List(r.Context(), kind)
	if err != nil {
		writeCollectionError(w, err)
		return
	}
	subscriptions, err := s.store.ListReleaseSubscriptions()
	if err != nil {
		fail(w, http.StatusInternalServerError, "release_store_failed", "无法核对 AVDA 追更目标")
		return
	}
	byExternalID := make(map[string]bool)
	byTarget := make(map[string]bool)
	bySourcePath := make(map[string]bool)
	for _, item := range subscriptions {
		if item.ExternalProvider == provider.ID() && item.ExternalType == string(kind) {
			byExternalID[item.ExternalID] = true
		}
		byTarget[item.TargetType+"\x00"+strings.ToLower(strings.TrimSpace(item.TargetValue))] = true
		for _, source := range item.Sources {
			if strings.EqualFold(source.Provider, provider.ID()) {
				if path := collectionSourcePath(source.PageURL); path != "" {
					bySourcePath[path] = true
				}
			}
		}
	}
	result := make([]externalCollectionEntry, 0, len(entries))
	for _, entry := range entries {
		result = append(result, externalCollectionEntry{
			Entry:        entry,
			Imported:     byExternalID[entry.ID],
			TargetExists: byTarget[entry.TargetType+"\x00"+strings.ToLower(strings.TrimSpace(entry.Target))] || bySourcePath[collectionSourcePath(entry.URL)],
		})
	}
	write(w, http.StatusOK, map[string]any{
		"provider": provider.ID(), "kind": kind, "entries": result,
	})
}

func (s *server) importExternalCollections(w http.ResponseWriter, r *http.Request) {
	provider, ok := s.collectionProviders.Get(r.PathValue("provider"))
	if !ok {
		fail(w, http.StatusNotFound, "collection_provider_not_found", "暂不支持这个收藏来源")
		return
	}
	var input struct {
		Kind collection.Kind `json:"kind"`
		IDs  []string        `json:"ids"`
	}
	if !decode(w, r, &input) {
		return
	}
	input.Kind = collection.Kind(strings.TrimSpace(string(input.Kind)))
	if collection.ValidateKind(provider, input.Kind) != nil || len(input.IDs) == 0 || len(input.IDs) > 500 {
		fail(w, http.StatusBadRequest, "invalid_collection_import", "请选择 1 到 500 个可导入的收藏项")
		return
	}
	selected := make(map[string]bool, len(input.IDs))
	selectedIDs := make([]string, 0, len(input.IDs))
	for _, id := range input.IDs {
		id = strings.TrimSpace(id)
		if id == "" || len(id) > 128 {
			fail(w, http.StatusBadRequest, "invalid_collection_import", "收藏项标识无效")
			return
		}
		if !selected[id] {
			selected[id] = true
			selectedIDs = append(selectedIDs, id)
		}
	}
	entries, err := provider.List(r.Context(), input.Kind)
	if err != nil {
		writeCollectionError(w, err)
		return
	}
	byID := make(map[string]collection.Entry, len(entries))
	for _, entry := range entries {
		byID[entry.ID] = entry
	}
	subscriptions, err := s.store.ListReleaseSubscriptions()
	if err != nil {
		fail(w, http.StatusInternalServerError, "release_store_failed", "无法核对 AVDA 追更目标")
		return
	}
	externalExists := make(map[string]bool)
	targetExists := make(map[string]bool)
	sourcePathExists := make(map[string]bool)
	for _, item := range subscriptions {
		if item.ExternalProvider == provider.ID() && item.ExternalType == string(input.Kind) {
			externalExists[item.ExternalID] = true
		}
		targetExists[item.TargetType+"\x00"+strings.ToLower(strings.TrimSpace(item.TargetValue))] = true
		for _, source := range item.Sources {
			if strings.EqualFold(source.Provider, provider.ID()) {
				if path := collectionSourcePath(source.PageURL); path != "" {
					sourcePathExists[path] = true
				}
			}
		}
	}
	type pendingCollectionImport struct {
		id   string
		key  string
		item domain.ReleaseSubscription
	}
	pending := make([]pendingCollectionImport, 0, len(selectedIDs))
	created, skipped := 0, 0
	for _, id := range selectedIDs {
		entry, found := byID[id]
		if !found {
			fail(w, http.StatusConflict, "collection_changed", "收藏内容已变化，请刷新预览后再导入")
			return
		}
		key := entry.TargetType + "\x00" + strings.ToLower(strings.TrimSpace(entry.Target))
		if externalExists[id] || targetExists[key] || sourcePathExists[collectionSourcePath(entry.URL)] {
			skipped++
			continue
		}
		pageURL := entry.URL
		if entry.TargetType == "number_prefix" && provider.ID() == "javdb" {
			pageURL = javDBCodePrefixURL(entry.Target)
		}
		if !safeCollectionPageURL(provider.ID(), pageURL) {
			fail(w, http.StatusBadRequest, "invalid_collection_entry", "收藏来源返回的目标页面不安全")
			return
		}
		name := trimReleaseName(fmt.Sprintf("%s · %s", provider.Name(), entry.Name), 80)
		subscription := domain.ReleaseSubscription{
			ExternalProvider: provider.ID(),
			ExternalType:     string(input.Kind),
			ExternalID:       id,
			Name:             name,
			TargetType:       entry.TargetType,
			TargetValue:      entry.Target,
			Enabled:          true,
			IntervalMinutes:  360,
			IncludeExisting:  false,
			Sources: []domain.ReleaseSource{{
				ID: "external-collection", Kind: "direct", Provider: provider.ID(), PageURL: pageURL, Enabled: true,
			}},
			JavDBAddMode: "off",
		}
		if err := releasewatch.ValidateSubscription(subscription); err != nil {
			fail(w, http.StatusBadRequest, "invalid_collection_entry", "收藏内容无法转换成有效的 AVDA 追更目标")
			return
		}
		pending = append(pending, pendingCollectionImport{id: id, key: key, item: subscription})
	}
	for _, candidate := range pending {
		if _, err := s.store.SaveReleaseSubscription(candidate.item); err != nil {
			if strings.Contains(err.Error(), "release_subscriptions.external_provider") {
				skipped++
				continue
			}
			fail(w, http.StatusBadRequest, "collection_import_failed", "部分收藏无法导入，请检查来源数据后重试")
			return
		}
		created++
		externalExists[candidate.id] = true
		targetExists[candidate.key] = true
	}
	write(w, http.StatusOK, map[string]any{"created": created, "skipped": skipped})
}

func writeCollectionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, javdb.ErrPageRequiresLogin), errors.Is(err, javdb.ErrPageSessionUnavailable):
		fail(w, http.StatusConflict, "collection_auth_required", "请先在 AVDA 集成设置中登录 JavDB，再重试读取收藏")
	case errors.Is(err, javdb.ErrPageRequiresAgeCheck), errors.Is(err, javdb.ErrPageChallenged):
		fail(w, http.StatusBadGateway, "collection_provider_blocked", "JavDB 暂时要求额外验证，请在 AVDA 中重新检查登录状态")
	default:
		fail(w, http.StatusBadGateway, "collection_read_failed", "读取外部收藏失败，请稍后重试")
	}
}

func javDBCodePrefixURL(prefix string) string {
	return (&url.URL{Scheme: "https", Host: "javdb.com", Path: "/video_codes/" + strings.ToUpper(strings.TrimSpace(prefix))}).String()
}

func safeCollectionPageURL(provider, raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return false
	}
	switch provider {
	case "javdb":
		return strings.EqualFold(u.Hostname(), "javdb.com") || strings.HasSuffix(strings.ToLower(u.Hostname()), ".javdb.com")
	case "javbus":
		return strings.EqualFold(u.Hostname(), "javbus.com") || strings.HasSuffix(strings.ToLower(u.Hostname()), ".javbus.com")
	case "javlibrary":
		return strings.EqualFold(u.Hostname(), "javlibrary.com") || strings.HasSuffix(strings.ToLower(u.Hostname()), ".javlibrary.com")
	default:
		return false
	}
}

func collectionSourcePath(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.EscapedPath()), "/")
}

func trimReleaseName(value string, maxRunes int) string {
	runes := []rune(strings.TrimSpace(value))
	if len(runes) > maxRunes {
		runes = runes[:maxRunes]
	}
	return string(runes)
}

func (s *server) listReleaseSubscriptions(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListReleaseSubscriptions()
	if err != nil {
		fail(w, http.StatusInternalServerError, "release_store_failed", "无法读取追更订阅")
		return
	}
	write(w, http.StatusOK, map[string]any{"subscriptions": items})
}

func (s *server) saveReleaseSubscription(w http.ResponseWriter, r *http.Request) {
	var item domain.ReleaseSubscription
	if !decode(w, r, &item) {
		return
	}
	if item.TargetType == "number_prefix" {
		for i := range item.Sources {
			if item.Sources[i].Kind == "direct" && strings.EqualFold(item.Sources[i].Provider, "javdb") {
				item.Sources[i].PageURL = javDBCodePrefixURL(item.TargetValue)
			}
		}
	}
	if r.Method == http.MethodPut {
		item.ID = r.PathValue("id")
	}
	if err := releasewatch.ValidateSubscription(item); err != nil {
		fail(w, http.StatusBadRequest, "invalid_release_subscription", err.Error())
		return
	}
	if item.WorkflowID == "" && item.AVDAListID != "" {
		exists, err := s.store.ReleaseListExists(item.AVDAListID)
		if err != nil {
			fail(w, http.StatusInternalServerError, "release_store_failed", "无法核对 AVDA 清单")
			return
		}
		if !exists {
			fail(w, http.StatusBadRequest, "release_list_not_found", "所选 AVDA 清单不存在")
			return
		}
	}
	saved, err := s.store.SaveReleaseSubscription(item)
	if err != nil {
		if errors.Is(err, store.ErrReleaseWatchNotFound) {
			fail(w, http.StatusNotFound, "not_found", "追更订阅不存在")
		} else if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			fail(w, http.StatusConflict, "release_subscription_conflict", "订阅名称已使用")
		} else {
			fail(w, http.StatusBadRequest, "invalid_release_subscription", "无法保存追更订阅")
		}
		return
	}
	write(w, http.StatusOK, map[string]any{"subscription": saved})
}

func (s *server) deleteReleaseSubscription(w http.ResponseWriter, r *http.Request) {
	err := s.store.DeleteReleaseSubscription(r.PathValue("id"))
	if errors.Is(err, store.ErrReleaseWatchNotFound) {
		fail(w, http.StatusNotFound, "not_found", "追更订阅不存在")
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "release_store_failed", "无法删除追更订阅")
		return
	}
	write(w, http.StatusOK, map[string]any{"deleted": true})
}

func (s *server) scanReleaseSubscription(w http.ResponseWriter, r *http.Request) {
	if s.opts.ReleaseWatch == nil {
		fail(w, http.StatusServiceUnavailable, "release_watch_unavailable", "追更调度器不可用")
		return
	}
	if err := s.opts.ReleaseWatch.TriggerScan(r.PathValue("id")); err != nil {
		if errors.Is(err, store.ErrReleaseWatchNotFound) {
			fail(w, http.StatusNotFound, "not_found", "追更订阅不存在")
		} else {
			fail(w, http.StatusConflict, "release_scan_unavailable", err.Error())
		}
		return
	}
	write(w, http.StatusAccepted, map[string]any{"queued": true})
}

func (s *server) listReleaseItems(w http.ResponseWriter, r *http.Request) {
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	listID := strings.TrimSpace(r.URL.Query().Get("list_id"))
	if status != "" && status != "new" && status != "seen" && status != "ignored" {
		fail(w, http.StatusBadRequest, "invalid_release_status", "作品状态无效")
		return
	}
	if listID == "" && status == "" {
		status = "new"
	}
	items, err := s.store.ListReleaseItems(status, listID, 500)
	if err != nil {
		fail(w, http.StatusInternalServerError, "release_store_failed", "无法读取新发现作品")
		return
	}
	settings, err := s.store.Settings()
	if err != nil {
		fail(w, http.StatusInternalServerError, "release_store_failed", "无法读取追更黑名单")
		return
	}
	visible := items[:0]
	for _, item := range items {
		if kind, _ := releasewatch.BlacklistMatch(settings.ReleaseWatch, item.Number, item.Title, item.Actors); kind != "" {
			continue
		}
		visible = append(visible, item)
		if len(visible) == 200 {
			break
		}
	}
	write(w, http.StatusOK, map[string]any{"items": visible})
}

func (s *server) batchReleaseItems(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Action string   `json:"action"`
		IDs    []string `json:"ids"`
		Status string   `json:"status,omitempty"`
		ListID string   `json:"list_id,omitempty"`
	}
	if !decode(w, r, &input) {
		return
	}
	if len(input.IDs) == 0 || len(input.IDs) > 200 {
		fail(w, http.StatusBadRequest, "invalid_batch", "每次请选择 1 到 200 部作品")
		return
	}
	var affected int
	var err error
	switch input.Action {
	case "set_status":
		affected, err = s.store.BatchSetReleaseItemStatus(input.IDs, input.Status)
	case "add_to_list":
		affected, err = s.store.BatchAddReleaseItemsToList(input.ListID, input.IDs)
	case "remove_from_list":
		affected, err = s.store.BatchRemoveReleaseItemsFromList(input.ListID, input.IDs)
	case "delete":
		affected, err = s.store.DeleteReleaseItems(input.IDs)
	default:
		fail(w, http.StatusBadRequest, "invalid_batch_action", "批量操作类型无效")
		return
	}
	if errors.Is(err, store.ErrReleaseWatchNotFound) {
		fail(w, http.StatusNotFound, "release_item_not_found", "部分作品或目标清单已不存在，请刷新列表后重试")
		return
	}
	if errors.Is(err, store.ErrInvalidWorkflow) {
		fail(w, http.StatusBadRequest, "invalid_batch", "批量操作参数无效，请刷新列表后重试")
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "release_store_failed", "无法完成批量操作")
		return
	}
	write(w, http.StatusOK, map[string]any{"affected": affected, "skipped": len(input.IDs) - affected})
}

func (s *server) updateReleaseItem(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Status string `json:"status"`
	}
	if !decode(w, r, &input) {
		return
	}
	if err := s.store.SetReleaseItemStatus(r.PathValue("id"), input.Status); errors.Is(err, store.ErrReleaseWatchNotFound) {
		fail(w, http.StatusNotFound, "not_found", "发现作品不存在")
		return
	} else if err != nil {
		fail(w, http.StatusBadRequest, "invalid_release_status", "作品状态无效")
		return
	}
	item, err := s.store.GetReleaseItem(r.PathValue("id"))
	if err != nil {
		fail(w, http.StatusInternalServerError, "release_store_failed", "无法读取更新后的作品")
		return
	}
	write(w, http.StatusOK, map[string]any{"item": item})
}

func (s *server) addReleaseItemToList(w http.ResponseWriter, r *http.Request) {
	if err := s.store.AddReleaseItemToList(r.PathValue("listID"), r.PathValue("id")); errors.Is(err, store.ErrReleaseWatchNotFound) {
		fail(w, http.StatusNotFound, "not_found", "作品或 AVDA 清单不存在")
		return
	} else if err != nil {
		fail(w, http.StatusInternalServerError, "release_store_failed", "无法加入 AVDA 清单")
		return
	}
	item, err := s.store.GetReleaseItem(r.PathValue("id"))
	if err != nil {
		fail(w, http.StatusInternalServerError, "release_store_failed", "无法读取作品")
		return
	}
	write(w, http.StatusOK, map[string]any{"item": item})
}

func (s *server) removeReleaseItemFromList(w http.ResponseWriter, r *http.Request) {
	if err := s.store.RemoveReleaseItemFromList(r.PathValue("listID"), r.PathValue("id")); err != nil {
		fail(w, http.StatusInternalServerError, "release_store_failed", "无法从 AVDA 清单移除作品")
		return
	}
	item, err := s.store.GetReleaseItem(r.PathValue("id"))
	if err != nil {
		fail(w, http.StatusNotFound, "not_found", "发现作品不存在")
		return
	}
	write(w, http.StatusOK, map[string]any{"item": item})
}

func (s *server) addReleaseItemToJavDB(w http.ResponseWriter, r *http.Request) {
	if s.opts.JavDB == nil {
		fail(w, http.StatusServiceUnavailable, "javdb_unavailable", "JavDB 会话管理器不可用")
		return
	}
	var input struct {
		ListID string `json:"list_id"`
	}
	if !decode(w, r, &input) {
		return
	}
	item, err := s.store.GetReleaseItem(r.PathValue("id"))
	if errors.Is(err, store.ErrReleaseWatchNotFound) {
		fail(w, http.StatusNotFound, "not_found", "发现作品不存在")
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "release_store_failed", "无法读取发现作品")
		return
	}
	if item.Number == "" {
		fail(w, http.StatusConflict, "release_number_missing", "该作品没有可用于 JavDB 核对的番号")
		return
	}
	operation, err := releasewatch.CreateJavDBAddOperation(s.store, item.Number, input.ListID, item.ID)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_javdb_add", "请先选择 JavDB 目标清单")
		return
	}
	go s.executeOperation(operation.ID, operation.Input)
	w.Header().Set("Location", "/api/v1/operations/"+operation.ID)
	write(w, http.StatusAccepted, map[string]any{"operation": operation})
}

func (s *server) addReleaseItemToJavLibraryWant(w http.ResponseWriter, r *http.Request) {
	if s.opts.JavLibrary == nil {
		fail(w, http.StatusServiceUnavailable, "javlibrary_unavailable", "JavLibrary 会话管理器不可用")
		return
	}
	item, err := s.store.GetReleaseItem(r.PathValue("id"))
	if errors.Is(err, store.ErrReleaseWatchNotFound) {
		fail(w, http.StatusNotFound, "not_found", "发现作品不存在")
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "release_store_failed", "无法读取发现作品")
		return
	}
	if item.Number == "" {
		fail(w, http.StatusConflict, "release_number_missing", "该作品没有可用于 JavLibrary 核对的番号")
		return
	}
	operation, err := releasewatch.CreateJavLibraryWantOperation(s.store, item.Number, item.ID)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_javlibrary_want", "无法创建 JavLibrary 想看操作")
		return
	}
	go s.executeOperation(operation.ID, operation.Input)
	w.Header().Set("Location", "/api/v1/operations/"+operation.ID)
	write(w, http.StatusAccepted, map[string]any{"operation": operation})
}

func (s *server) listReleaseLists(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListReleaseLists()
	if err != nil {
		fail(w, http.StatusInternalServerError, "release_store_failed", "无法读取 AVDA 清单")
		return
	}
	write(w, http.StatusOK, map[string]any{"lists": items})
}

func (s *server) saveReleaseList(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &input) {
		return
	}
	id := ""
	if r.Method == http.MethodPut {
		id = r.PathValue("id")
	}
	item, err := s.store.SaveReleaseList(id, input.Name)
	if err != nil {
		if errors.Is(err, store.ErrReleaseWatchNotFound) {
			fail(w, http.StatusNotFound, "not_found", "AVDA 清单不存在")
		} else if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			fail(w, http.StatusConflict, "release_list_name_conflict", "清单名称已使用")
		} else {
			fail(w, http.StatusBadRequest, "invalid_release_list", "清单名称无效")
		}
		return
	}
	write(w, http.StatusOK, map[string]any{"list": item})
}

func (s *server) deleteReleaseList(w http.ResponseWriter, r *http.Request) {
	err := s.store.DeleteReleaseList(r.PathValue("id"))
	if errors.Is(err, store.ErrReleaseWatchNotFound) {
		fail(w, http.StatusNotFound, "not_found", "AVDA 清单不存在")
		return
	}
	if err != nil {
		fail(w, http.StatusConflict, "release_list_delete_rejected", "默认清单不能删除")
		return
	}
	write(w, http.StatusOK, map[string]any{"deleted": true})
}
