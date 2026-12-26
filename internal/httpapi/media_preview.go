package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"avda/internal/files"
	"avda/internal/integrations/javdb"
	"avda/internal/metadata"
)

func (s *server) mediaDirectory(w http.ResponseWriter, r *http.Request) {
	listing, err := files.BrowseMediaDirectory(s.currentFileConfig(), r.URL.Query().Get("root"), r.URL.Query().Get("path"))
	if err != nil {
		writeMediaError(w, err)
		return
	}
	write(w, http.StatusOK, listing)
}

func (s *server) mediaCatalog(w http.ResponseWriter, r *http.Request) {
	catalog, err := s.buildMediaCatalog(r)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		writeMediaError(w, err)
		return
	}
	write(w, http.StatusOK, catalog)
}

type mediaCatalogSource struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Count  int    `json:"count"`
	Detail string `json:"detail,omitempty"`
}

type mediaCatalogResponse struct {
	Items      []files.MediaCatalogItem `json:"items"`
	Truncated  bool                     `json:"truncated"`
	LocalKnown bool                     `json:"local_known"`
	Sources    []mediaCatalogSource     `json:"sources"`
}

func (s *server) buildMediaCatalog(r *http.Request) (mediaCatalogResponse, error) {
	ctx := r.Context()
	response := mediaCatalogResponse{Items: []files.MediaCatalogItem{}, Sources: []mediaCatalogSource{}}
	byIdentity := make(map[string]int)
	add := func(item files.MediaCatalogItem) {
		key := strings.ToUpper(strings.Join(strings.Fields(strings.NewReplacer("-", "", " ", "").Replace(item.Number)), ""))
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(item.Title))
		}
		if key == "" {
			key = item.ID
		}
		if index, ok := byIdentity[key]; ok {
			current := &response.Items[index]
			for _, source := range item.Sources {
				if source != "" && !containsCatalogSource(current.Sources, source) {
					current.Sources = append(current.Sources, source)
				}
			}
			if item.IsLocal {
				current.IsLocal, current.LocalKnown = true, true
			}
			if current.Root == "" && item.Root != "" {
				current.Root, current.RootLabel, current.Path = item.Root, item.RootLabel, item.Path
			}
			if current.Number == "" {
				current.Number = item.Number
			}
			if current.Title == "" {
				current.Title = item.Title
			}
			if current.Maker == "" {
				current.Maker = item.Maker
			}
			if current.CoverPath == "" {
				current.CoverPath = item.CoverPath
			}
			if current.CoverURL == "" {
				current.CoverURL = item.CoverURL
			}
			if current.SourceID == "" {
				current.SourceID, current.SourceURL = item.SourceID, item.SourceURL
			}
			current.Actors = mergeCatalogNames(current.Actors, item.Actors)
			return
		}
		if item.Sources == nil {
			item.Sources = []string{item.Source}
		}
		if !item.LocalKnown {
			item.LocalKnown = response.LocalKnown
		}
		byIdentity[key] = len(response.Items)
		response.Items = append(response.Items, item)
	}

	media := s.mediaServer()
	mediaConfigured := media != nil && media.Configured()
	if mediaConfigured {
		libraries, err := media.Libraries(ctx)
		if err != nil {
			response.Sources = append(response.Sources, mediaCatalogSource{ID: "jellyfin", Name: "Jellyfin", Status: "error", Detail: "无法读取媒体库 API"})
		} else {
			count := 0
			sourceStatus, sourceDetail := "ok", ""
		jellyfinLibraries:
			for _, library := range libraries {
				if library.CollectionType != "" && !strings.EqualFold(library.CollectionType, "movies") {
					continue
				}
				for start := 0; start < 1000000; {
					page, pageErr := media.BrowseLibrary(ctx, library.ID, "Movie", start, 100)
					if pageErr != nil {
						sourceStatus, sourceDetail = "partial", "Jellyfin 分页读取中断，显示已读取部分"
						break
					}
					for _, movie := range page.Items {
						root, relative, _, matched := files.ConfiguredMediaReference(s.currentFileConfig(), movie.Path)
						item := files.MediaCatalogItem{ID: "jellyfin:" + movie.ID, Source: "jellyfin", SourceID: movie.ID, SourceURL: movie.URL, Sources: []string{"jellyfin"}, LocalKnown: true, RootLabel: "Jellyfin", Number: movie.Number, Title: movie.Name, Maker: strings.Join(movie.Studios, "、"), Actors: movie.Actors, CoverURL: "/api/v1/integrations/media-server/items/" + movie.ID + "/image"}
						if movie.PremiereDate != nil {
							item.Date = movie.PremiereDate.Format("2006-01-02")
						}
						if matched {
							item.Root, item.Path, item.RootLabel = root, relative, "媒体库"
							item.IsLocal = true
						}
						add(item)
						count++
						if count >= 20000 {
							sourceStatus, sourceDetail, response.Truncated = "limited", "达到 20,000 部作品的读取上限", true
							break jellyfinLibraries
						}
					}
					start += len(page.Items)
					if len(page.Items) == 0 || start >= page.Total {
						break
					}
				}
			}
			response.LocalKnown = true
			response.Sources = append(response.Sources, mediaCatalogSource{ID: "jellyfin", Name: "Jellyfin", Status: sourceStatus, Count: count, Detail: sourceDetail})
		}
	}

	releases, releaseErr := s.store.ListReleaseItems("", "", 500)
	if releaseErr == nil {
		for _, release := range releases {
			item := files.MediaCatalogItem{ID: "release:" + release.ID, Source: "release_watch", SourceID: release.ID, Sources: []string{"release_watch"}, Number: release.Number, Title: release.Title, Actors: release.Actors, CoverURL: release.CoverURL, Date: release.ReleaseDate, LocalKnown: response.LocalKnown}
			if len(release.Sources) > 0 {
				item.SourceURL = release.Sources[0].DetailURL
			}
			add(item)
		}
		status, detail := "ok", ""
		if len(releases) == 500 {
			status, detail, response.Truncated = "limited", "显示最新 500 条已发现作品", true
		}
		response.Sources = append(response.Sources, mediaCatalogSource{ID: "release_watch", Name: "追更记录", Status: status, Count: len(releases), Detail: detail})
	}

	notionConfigured := s.opts.Notion != nil && s.opts.Notion.Configured()
	if notionConfigured {
		records, notionErr := s.opts.Notion.Recent(ctx, 500)
		if notionErr != nil {
			response.Sources = append(response.Sources, mediaCatalogSource{ID: "notion", Name: "Notion", Status: "error", Detail: "无法读取 Notion API"})
		} else {
			for _, record := range records {
				date := ""
				if record.Date != nil {
					date = record.Date.Start
				}
				add(files.MediaCatalogItem{ID: "notion:" + record.ID, Source: "notion", SourceID: record.ID, SourceURL: record.URL, Sources: []string{"notion"}, Number: record.Number, Title: record.Title, Actors: record.Actors, Date: date, LocalKnown: response.LocalKnown})
			}
			response.Sources = append(response.Sources, mediaCatalogSource{ID: "notion", Name: "Notion", Status: "ok", Count: len(records)})
		}
	}

	metadataSources := []struct{ id, name string }{{"javdb", "JavDB"}, {"metatube", "MetaTube"}, {"r18dev", "R18.dev"}, {"dmm", "DMM/FANZA"}}
	for _, source := range metadataSources {
		if s.configuredMetadataAdapter(source.id) {
			response.Sources = append(response.Sources, mediaCatalogSource{ID: source.id, Name: source.name, Status: "lookup_only", Detail: "当前 adapter 支持按番号查资料，不提供可分页的全量目录"})
		}
	}

	// Directory traversal is a fallback only when no catalog-capable API is
	// configured. A configured Jellyfin or Notion source is always read via API.
	if !mediaConfigured && !notionConfigured {
		local, err := files.BuildMediaCatalog(ctx, s.currentFileConfig())
		if err != nil {
			return response, err
		}
		response.LocalKnown = true
		for _, item := range local.Items {
			add(item)
		}
		response.Truncated = response.Truncated || local.Truncated
		response.Sources = append(response.Sources, mediaCatalogSource{ID: "local", Name: "本地目录", Status: "ok", Count: len(local.Items), Detail: "没有可分页的媒体库 API，使用配置目录作为本地状态来源"})
	} else if !mediaConfigured {
		for i := range response.Items {
			response.Items[i].LocalKnown = false
		}
	}
	for i := range response.Items {
		response.Items[i].LocalKnown = response.LocalKnown
		if response.Items[i].Sources == nil {
			response.Items[i].Sources = []string{response.Items[i].Source}
		}
		if response.Items[i].Actors == nil {
			response.Items[i].Actors = []string{}
		}
	}
	return response, nil
}

func containsCatalogSource(sources []string, source string) bool {
	for _, value := range sources {
		if value == source {
			return true
		}
	}
	return false
}

func mergeCatalogNames(first, second []string) []string {
	seen := make(map[string]bool, len(first)+len(second))
	out := make([]string, 0, len(first)+len(second))
	for _, value := range append(append([]string(nil), first...), second...) {
		value = strings.TrimSpace(value)
		key := strings.ToLower(value)
		if value != "" && !seen[key] {
			seen[key] = true
			out = append(out, value)
		}
	}
	return out
}

func (s *server) mediaImage(w http.ResponseWriter, r *http.Request) {
	preview, err := files.ReadMediaImage(s.currentFileConfig(), r.URL.Query().Get("root"), r.URL.Query().Get("path"))
	if err != nil {
		writeMediaError(w, err)
		return
	}
	writePreviewImage(w, preview)
}

func (s *server) mediaNFO(w http.ResponseWriter, r *http.Request) {
	content, err := files.ReadMediaNFO(s.currentFileConfig(), r.URL.Query().Get("root"), r.URL.Query().Get("path"))
	if err != nil {
		writeMediaError(w, err)
		return
	}
	write(w, http.StatusOK, map[string]any{"content": content, "evidence": files.ParseNFOEvidence(content)})
}

func (s *server) mediaSTRM(w http.ResponseWriter, r *http.Request) {
	reference, err := files.ReadSTRMReference(s.currentFileConfig(), r.URL.Query().Get("root"), r.URL.Query().Get("path"))
	if err != nil {
		writeMediaError(w, err)
		return
	}
	write(w, http.StatusOK, reference)
}

func (s *server) metadataImagePreview(w http.ResponseWriter, r *http.Request) {
	var request struct {
		URL string `json:"url"`
	}
	if !decode(w, r, &request) {
		return
	}
	if len(request.URL) == 0 || len(request.URL) > 4096 {
		fail(w, http.StatusBadRequest, "invalid_image_url", "图片地址无效")
		return
	}
	preview, err := s.readRemoteImage(r.Context(), javdb.PreferOriginalCoverURL(request.URL))
	if err != nil {
		if errors.Is(err, files.ErrRemoteImageUnavailable) {
			fail(w, http.StatusUnprocessableEntity, "image_unavailable", "图片地址无法安全读取或内容不受支持")
			return
		}
		if r.Context().Err() != nil {
			return
		}
		fail(w, http.StatusUnprocessableEntity, "image_unavailable", "图片暂时无法读取，请检查图片来源后重试")
		return
	}
	writePreviewImage(w, preview)
}

func (s *server) nfoPreview(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Metadata metadata.Metadata `json:"metadata"`
	}
	if !decode(w, r, &request) {
		return
	}
	content, err := files.NFOPreview(request.Metadata)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_metadata", err.Error())
		return
	}
	write(w, http.StatusOK, map[string]string{"content": string(content)})
}

func writePreviewImage(w http.ResponseWriter, preview files.MediaPreview) {
	w.Header().Set("Content-Type", preview.ContentType)
	w.Header().Set("Content-Disposition", "inline")
	w.Header().Set("Content-Length", strconv.Itoa(len(preview.Data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(preview.Data)
}

func writeMediaError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, files.ErrMediaRootInvalid):
		fail(w, http.StatusBadRequest, "invalid_media_root", "目录类型无效")
	case errors.Is(err, files.ErrMediaRootUnavailable):
		fail(w, http.StatusServiceUnavailable, "media_root_unavailable", "所选媒体目录未配置或暂时无法读取")
	case errors.Is(err, files.ErrMediaPathInvalid):
		fail(w, http.StatusBadRequest, "invalid_media_path", "只能浏览媒体根目录内的相对路径")
	case errors.Is(err, files.ErrMediaEntryNotFound):
		fail(w, http.StatusNotFound, "media_entry_not_found", "目录或文件不存在，或当前无法读取")
	case errors.Is(err, files.ErrMediaPreviewUnsupported):
		fail(w, http.StatusUnsupportedMediaType, "media_preview_unsupported", "此文件类型或内容不支持预览")
	case errors.Is(err, files.ErrMediaPreviewTooLarge):
		fail(w, http.StatusRequestEntityTooLarge, "media_preview_too_large", "文件超过预览大小限制")
	case errors.Is(err, files.ErrMediaTextInvalid):
		fail(w, http.StatusUnprocessableEntity, "media_text_invalid", "NFO 文件不是有效的 UTF-8 文本")
	default:
		fail(w, http.StatusInternalServerError, "media_read_failed", "读取媒体目录失败")
	}
}
