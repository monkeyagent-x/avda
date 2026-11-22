package httpapi

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"avda/internal/domain"
	"avda/internal/metadata"
	"avda/internal/releasewatch"
	"avda/internal/store"
)

type addWorkToReleaseDestinationInput struct {
	Destination string `json:"destination"`
	ListID      string `json:"list_id"`
	Work        struct {
		Number     string   `json:"number"`
		Title      string   `json:"title"`
		Date       string   `json:"date"`
		CoverURL   string   `json:"cover_url"`
		Actors     []string `json:"actors"`
		Source     string   `json:"source"`
		SourceID   string   `json:"source_id"`
		SourceURL  string   `json:"source_url"`
		SourcePath string   `json:"source_path"`
	} `json:"work"`
}

func (s *server) addWorkToReleaseDestination(w http.ResponseWriter, r *http.Request) {
	var input addWorkToReleaseDestinationInput
	if !decode(w, r, &input) {
		return
	}
	input.Destination = strings.ToLower(strings.TrimSpace(input.Destination))
	input.ListID = strings.TrimSpace(input.ListID)
	input.Work.Number = metadata.NormalizeNumber(input.Work.Number)
	input.Work.Title = strings.TrimSpace(input.Work.Title)
	input.Work.Date = strings.TrimSpace(input.Work.Date)
	input.Work.SourceID = strings.TrimSpace(input.Work.SourceID)
	input.Work.SourcePath = strings.TrimSpace(input.Work.SourcePath)
	input.Work.Source = normalizeWorkSource(input.Work.Source)

	if len(input.Work.Number) > 80 || !validWorkNumber(input.Work.Number) {
		if input.Destination != "avda" {
			fail(w, http.StatusBadRequest, "invalid_work_number", "作品番号格式无效")
			return
		}
		input.Work.Number = ""
	}
	if input.Work.Title == "" {
		input.Work.Title = input.Work.Number
	}
	if input.Work.Title == "" || len(input.Work.Title) > 1024 || len(input.Work.Date) > 40 || len(input.Work.SourceID) > 512 || len(input.Work.SourcePath) > 2048 {
		fail(w, http.StatusBadRequest, "invalid_work", "作品信息不完整或长度超出限制")
		return
	}
	if len(input.Work.Actors) > 20 {
		fail(w, http.StatusBadRequest, "invalid_work_actors", "演员数量超出限制")
		return
	}
	for _, actor := range input.Work.Actors {
		if len(strings.TrimSpace(actor)) > 120 {
			fail(w, http.StatusBadRequest, "invalid_work_actors", "演员名称过长")
			return
		}
	}
	coverURL, ok := normalizedWorkURL(input.Work.CoverURL)
	if !ok {
		fail(w, http.StatusBadRequest, "invalid_work_cover", "作品封面地址无效")
		return
	}
	detailURL, ok := normalizedWorkURL(input.Work.SourceURL)
	if !ok {
		fail(w, http.StatusBadRequest, "invalid_work_source", "作品来源地址无效")
		return
	}

	switch input.Destination {
	case "avda":
		settings, err := s.store.Settings()
		if err != nil {
			fail(w, http.StatusInternalServerError, "release_store_failed", "无法读取追更黑名单")
			return
		}
		if kind, rule := releasewatch.BlacklistMatch(settings.ReleaseWatch, input.Work.Number, input.Work.Title, input.Work.Actors); kind != "" {
			fail(w, http.StatusConflict, "release_blacklisted", "作品命中追更黑名单（"+kind+"："+rule+"），无法加入 AVDA 清单")
			return
		}
		if input.ListID == "" || len(input.ListID) > 128 {
			fail(w, http.StatusBadRequest, "release_list_required", "请选择 AVDA 清单")
			return
		}
		exists, err := s.store.ReleaseListExists(input.ListID)
		if err != nil {
			fail(w, http.StatusInternalServerError, "release_store_failed", "无法核对 AVDA 清单")
			return
		}
		if !exists {
			fail(w, http.StatusNotFound, "not_found", "AVDA 清单不存在，请刷新后重试")
			return
		}
	case "javdb":
		if input.Work.Number == "" {
			fail(w, http.StatusConflict, "release_number_missing", "添加到 JavDB 需要作品番号")
			return
		}
		if input.ListID == "" || len(input.ListID) > 128 {
			fail(w, http.StatusBadRequest, "javdb_list_required", "请选择 JavDB 用户清单")
			return
		}
		if s.opts.JavDB == nil || !s.opts.JavDB.Status().Configured {
			fail(w, http.StatusServiceUnavailable, "javdb_unavailable", "请先登录 JavDB")
			return
		}
	case "javlibrary":
		if input.Work.Number == "" {
			fail(w, http.StatusConflict, "release_number_missing", "添加到 JavLibrary 需要作品番号")
			return
		}
		if s.opts.JavLibrary == nil || !s.opts.JavLibrary.Configured() {
			fail(w, http.StatusServiceUnavailable, "javlibrary_unavailable", "请先配置 JavLibrary 登录信息")
			return
		}
	default:
		fail(w, http.StatusBadRequest, "invalid_release_destination", "清单来源无效")
		return
	}

	identityKey := input.Work.Number
	sourceID := input.Work.SourceID
	if sourceID == "" {
		sourceID = input.Work.SourcePath
	}
	if sourceID == "" {
		sourceID = input.Work.Number
	}
	if sourceID == "" {
		sourceID = input.Work.Title
	}
	if identityKey == "" {
		identityKey = "search:" + input.Work.Source + ":" + sourceID
	}
	if detailURL == "" {
		detailURL = "avda://source/" + url.PathEscape(input.Work.Source) + "/" + url.PathEscape(sourceID)
	}
	link := domain.ReleaseSourceLink{
		SourceID:  sourceID,
		Kind:      "direct",
		Provider:  input.Work.Source,
		Title:     input.Work.Title,
		DetailURL: detailURL,
	}
	item, _, err := s.store.UpsertReleaseItemWithActors(identityKey, input.Work.Number, input.Work.Title, input.Work.Date, coverURL, input.Work.Actors, "", "seen", link)
	if err != nil {
		fail(w, http.StatusBadRequest, "release_store_failed", "无法保存作品信息")
		return
	}

	switch input.Destination {
	case "avda":
		if err := s.store.AddReleaseItemToList(input.ListID, item.ID); errors.Is(err, store.ErrReleaseWatchNotFound) {
			fail(w, http.StatusNotFound, "not_found", "AVDA 清单不存在，请刷新后重试")
			return
		} else if err != nil {
			fail(w, http.StatusInternalServerError, "release_store_failed", "无法加入 AVDA 清单")
			return
		}
		item, err = s.store.GetReleaseItem(item.ID)
		if err != nil {
			fail(w, http.StatusInternalServerError, "release_store_failed", "作品已加入，但无法读取清单状态")
			return
		}
		write(w, http.StatusOK, map[string]any{"item": item, "destination": input.Destination})
	case "javdb":
		operation, err := releasewatch.CreateJavDBAddOperation(s.store, item.Number, input.ListID, item.ID)
		if err != nil {
			fail(w, http.StatusBadRequest, "invalid_javdb_add", "请先选择 JavDB 目标清单")
			return
		}
		go s.executeOperation(operation.ID, operation.Input)
		w.Header().Set("Location", "/api/v1/operations/"+operation.ID)
		write(w, http.StatusAccepted, map[string]any{"item": item, "operation": operation, "destination": input.Destination})
	case "javlibrary":
		operation, err := releasewatch.CreateJavLibraryWantOperation(s.store, item.Number, item.ID)
		if err != nil {
			fail(w, http.StatusBadRequest, "invalid_javlibrary_want", "无法创建 JavLibrary 想看操作")
			return
		}
		go s.executeOperation(operation.ID, operation.Input)
		w.Header().Set("Location", "/api/v1/operations/"+operation.ID)
		write(w, http.StatusAccepted, map[string]any{"item": item, "operation": operation, "destination": input.Destination})
	}
}

func normalizeWorkSource(source string) string {
	source = strings.ToLower(strings.TrimSpace(source))
	switch source {
	case "javdb", "metatube", "r18dev", "jellyfin", "local", "notion", "media_server", "workflow", "release_watch", "operation", "aria2":
		return source
	default:
		return "workbench"
	}
}

func validWorkNumber(number string) bool {
	for i, r := range number {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || (i > 0 && (r == '-' || r == '_' || r == '.')) {
			continue
		}
		return false
	}
	return true
}

func normalizedWorkURL(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", true
	}
	if len(value) > 2048 {
		return "", false
	}
	parsed, err := url.ParseRequestURI(value)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
		return "", false
	}
	return parsed.String(), true
}
