package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"avda/internal/adapters"
	"avda/internal/files"
	"avda/internal/integrations/javdb"
	"avda/internal/integrations/mediaserver"
	"avda/internal/metadata"
	"avda/internal/search"
)

type searchRequest struct {
	Query   string   `json:"query"`
	Sources []string `json:"sources"`
}

func (s *server) unifiedSearch(w http.ResponseWriter, r *http.Request) {
	var input searchRequest
	if !decode(w, r, &input) {
		return
	}
	input.Query = strings.TrimSpace(input.Query)
	if input.Query == "" || utf8.RuneCountInString(input.Query) > 200 || hasSearchControl(input.Query) {
		fail(w, http.StatusBadRequest, "invalid_query", "查询内容需为 1 到 200 个字符，且不能包含控制字符")
		return
	}
	sources := make([]search.Source, 0, len(input.Sources))
	for _, requested := range input.Sources {
		source := search.Source(strings.TrimSpace(requested))
		switch source {
		case search.SourceJavDB, search.SourceMetaTube, search.SourceR18Dev, search.SourceJellyfin, search.SourceMediaServer, search.SourceLocal, search.SourceNotion:
			sources = append(sources, source)
		default:
			fail(w, http.StatusBadRequest, "invalid_search_source", "只支持 JavDB、R18.dev、媒体服务器、本地目录和 Notion 查询来源")
			return
		}
	}
	if len(sources) == 0 {
		sources = append(sources, search.DefaultSources...)
		if s.configuredMetadataAdapter("metatube") {
			sources = replaceSearchSource(sources, search.SourceR18Dev, search.SourceMetaTube)
		}
	}

	fileConfig := s.currentFileConfig()
	searchRoots, searchLabels, rootKeys := make([]string, 0), make([]string, 0), make([]string, 0)
	importRoots := fileConfig.ImportRoots
	if len(importRoots) == 0 && fileConfig.ImportRoot != "" {
		importRoots = []string{fileConfig.ImportRoot}
	}
	for index, root := range importRoots {
		searchRoots = append(searchRoots, root)
		searchLabels = append(searchLabels, fmt.Sprintf("导入目录 %d · %s", index+1, filepath.Base(root)))
		rootKeys = append(rootKeys, files.ConfiguredImportRootKeys(files.Config{ImportRoots: []string{root}})[0])
	}
	if fileConfig.LibraryRoot != "" {
		searchRoots = append(searchRoots, fileConfig.LibraryRoot)
		searchLabels = append(searchLabels, "媒体库")
		rootKeys = append(rootKeys, "library")
	}
	// Keep the explicit search-root options available for embedders and tests
	// that do not configure the media directory settings store. Persisted
	// directory settings remain authoritative whenever they define any roots.
	if len(searchRoots) == 0 && len(s.opts.LocalSearchRoots) > 0 {
		searchRoots = append(searchRoots, s.opts.LocalSearchRoots...)
		configuredKeys := files.ConfiguredImportRootKeys(files.Config{ImportRoots: s.opts.LocalSearchRoots})
		for index, root := range s.opts.LocalSearchRoots {
			label := ""
			if index < len(s.opts.LocalSearchRootLabels) {
				label = strings.TrimSpace(s.opts.LocalSearchRootLabels[index])
			}
			if label == "" {
				label = fmt.Sprintf("本地目录 %d · %s", index+1, filepath.Base(root))
			}
			searchLabels = append(searchLabels, label)
			if index < len(configuredKeys) {
				rootKeys = append(rootKeys, configuredKeys[index])
			} else {
				rootKeys = append(rootKeys, fmt.Sprintf("local-%d", index+1))
			}
		}
	}
	mediaServerSearch := search.AdapterFunc(func(ctx context.Context, query string, limit int) ([]search.Item, error) {
		client := s.mediaServer()
		if client == nil || !client.Configured() {
			return nil, search.ErrNotConfigured
		}
		items, err := client.Search(ctx, query, limit)
		if err != nil {
			if errorKind, classified := mediaserver.KindOf(err); classified {
				status := "error"
				switch errorKind {
				case mediaserver.ErrorAuthentication:
					status = "authentication_required"
				case mediaserver.ErrorRateLimited:
					status = "rate_limited"
				case mediaserver.ErrorTimeout:
					status = "timeout"
				case mediaserver.ErrorUnavailable:
					status = "unavailable"
				case mediaserver.ErrorCancelled:
					status = "cancelled"
				}
				return nil, &search.AdapterError{Status: status, Message: safeIntegrationError(err)}
			}
			return nil, errors.New(safeIntegrationError(err))
		}
		results := make([]search.Item, 0, len(items))
		for _, item := range items {
			summary := item.Filename
			if item.ProductionYear != nil {
				if summary != "" {
					summary += " · "
				}
				summary += strconv.Itoa(*item.ProductionYear)
			}
			date := ""
			if item.DateCreated != nil {
				date = item.DateCreated.Format(time.RFC3339)
			}
			if item.PremiereDate != nil {
				date = item.PremiereDate.Format(time.RFC3339)
			}
			results = append(results, search.Item{
				ID: item.ID, Title: item.Name, Number: item.Number, Kind: item.Type, Summary: summary,
				Actors: item.Actors, Genres: item.Genres, Description: item.Overview, Director: item.Director,
				Studio: strings.Join(item.Studios, "、"), Series: item.SeriesName, Runtime: item.RuntimeMinutes,
				Date: date, URL: item.URL,
			})
		}
		return results, nil
	})
	service := search.New(map[search.Source]search.Adapter{
		search.SourceJavDB:    search.AdapterFunc(s.searchJavDB),
		search.SourceMetaTube: search.AdapterFunc(s.searchMetaTube),
		search.SourceR18Dev: search.AdapterFunc(func(ctx context.Context, query string, limit int) ([]search.Item, error) {
			candidates, err := adapters.NewR18Dev(nil).Lookup(ctx, metadata.MetadataQuery{MediaType: "jav", Number: query})
			if err != nil {
				var metadataError *metadata.Error
				if errors.As(err, &metadataError) && metadataError.Kind == metadata.InvalidQuery {
					return nil, &search.AdapterError{Status: "unsupported_query", Message: "R18.dev 仅支持可识别的作品番号"}
				}
				if errors.As(err, &metadataError) && metadataError.Kind == metadata.NotFound {
					return []search.Item{}, nil
				}
				if errors.As(err, &metadataError) {
					switch metadataError.Kind {
					case metadata.IdentityConflict:
						return nil, &search.AdapterError{Status: "identity_conflict", Message: "R18.dev 返回的作品身份与查询番号不一致，已拦截该结果。"}
					case metadata.RateLimited:
						return nil, &search.AdapterError{Status: "rate_limited", Message: "R18.dev 限制了当前请求频率，请稍后再试。"}
					case metadata.Protocol:
						return nil, &search.AdapterError{Status: "protocol_error", Message: "R18.dev 返回的数据格式不符合预期。"}
					case metadata.Unavailable:
						return nil, &search.AdapterError{Status: "unavailable", Message: "R18.dev 暂时无法连接，请稍后重试。"}
					}
				}
				return nil, &search.AdapterError{Status: "unavailable", Message: "R18.dev 暂时无法查询，请稍后重试"}
			}
			items := make([]search.Item, 0, len(candidates))
			for _, candidate := range candidates {
				items = append(items, search.Item{
					ID: candidate.Source.UpstreamID, Title: candidate.Metadata.Title, Number: candidate.Metadata.Number,
					Kind: "R18.dev 作品", Actors: candidate.Metadata.Actors, ActorLinks: candidate.Metadata.ActorLinks,
					Genres: candidate.Metadata.Genres, Description: candidate.Metadata.Description,
					Director: candidate.Metadata.Director, Studio: candidate.Metadata.Maker, Series: candidate.Metadata.Series,
					Runtime: candidate.Metadata.Runtime, URL: candidate.Source.URL, Thumbnail: candidate.Metadata.CoverURL,
				})
			}
			if limit > 0 && len(items) > limit {
				items = items[:limit]
			}
			return items, nil
		}),
		search.SourceLocal: search.AdapterFunc(func(ctx context.Context, query string, limit int) ([]search.Item, error) {
			if !s.localSearchMu.TryLock() {
				return nil, &search.AdapterError{Status: "busy", Message: "本地目录仍在等待存储响应，已跳过本次扫描"}
			}
			defer s.localSearchMu.Unlock()
			return search.NewLocalAdapterWithRootKeys(searchRoots, searchLabels, rootKeys).Search(ctx, query, limit)
		}),
		search.SourceJellyfin:    mediaServerSearch,
		search.SourceMediaServer: mediaServerSearch,
		search.SourceNotion: search.AdapterFunc(func(ctx context.Context, query string, limit int) ([]search.Item, error) {
			client := s.opts.Notion
			if client == nil || !client.Configured() {
				return nil, search.ErrNotConfigured
			}
			page, err := client.Search(ctx, query, "", limit)
			if err != nil {
				return nil, errors.New(safeIntegrationError(err))
			}
			results := make([]search.Item, 0, len(page.Records))
			for _, record := range page.Records {
				date := ""
				if record.Date != nil {
					date = record.Date.Start
				}
				results = append(results, search.Item{ID: record.ID, Title: record.Title, Number: record.Number, Kind: "Notion", Actors: record.Actors, Genres: record.Tags, Date: date, URL: record.URL, StatusLabel: record.DownloadStatus})
			}
			return results, nil
		}),
	}, 12*time.Second)
	response := service.Search(r.Context(), input.Query, sources)
	write(w, http.StatusOK, response)
}

func replaceSearchSource(sources []search.Source, from, to search.Source) []search.Source {
	result := make([]search.Source, 0, len(sources))
	replaced := false
	for _, source := range sources {
		if source == from {
			if !replaced {
				result = append(result, to)
				replaced = true
			}
			continue
		}
		result = append(result, source)
	}
	return result
}

func (s *server) metadataAdapterRegistry() map[string]metadata.Adapter {
	registryProvider, ok := s.opts.MetadataRuntime.(interface {
		Adapters() map[string]metadata.Adapter
	})
	if !ok {
		return nil
	}
	return registryProvider.Adapters()
}

func (s *server) configuredMetadataAdapter(id string) bool {
	adapter := s.metadataAdapterRegistry()[id]
	if adapter == nil {
		return false
	}
	if availability, ok := adapter.(interface{ Configured() bool }); ok {
		return availability.Configured()
	}
	return true
}

func (s *server) searchMetaTube(ctx context.Context, query string, limit int) ([]search.Item, error) {
	adapter := s.metadataAdapterRegistry()["metatube"]
	if adapter == nil || !s.configuredMetadataAdapter("metatube") {
		return nil, search.ErrNotConfigured
	}
	candidates, err := adapter.Lookup(ctx, metadata.MetadataQuery{MediaType: "jav", Number: query})
	if err != nil {
		var metadataError *metadata.Error
		if errors.As(err, &metadataError) {
			switch metadataError.Kind {
			case metadata.InvalidQuery:
				return nil, &search.AdapterError{Status: "unsupported_query", Message: "MetaTube 仅支持可识别的作品番号"}
			case metadata.NotFound:
				return []search.Item{}, nil
			case metadata.IdentityConflict:
				return nil, &search.AdapterError{Status: "identity_conflict", Message: "MetaTube 返回的作品身份与查询番号不一致，已拦截该结果。"}
			case metadata.RateLimited:
				return nil, &search.AdapterError{Status: "rate_limited", Message: "MetaTube 上游限制了当前请求频率，请稍后再试。"}
			case metadata.Authentication:
				return nil, &search.AdapterError{Status: "authentication_required", Message: "MetaTube 服务认证失败，请检查服务配置。"}
			case metadata.Protocol:
				return nil, &search.AdapterError{Status: "protocol_error", Message: "MetaTube 返回的数据格式不符合预期。"}
			case metadata.Cancelled:
				return nil, &search.AdapterError{Status: "cancelled", Message: "查询已取消"}
			default:
				return nil, &search.AdapterError{Status: "unavailable", Message: "MetaTube 暂时无法连接，请稍后重试。"}
			}
		}
		return nil, &search.AdapterError{Status: "unavailable", Message: "MetaTube 暂时无法查询，请稍后重试。"}
	}
	items := make([]search.Item, 0, len(candidates))
	for _, candidate := range candidates {
		items = append(items, search.Item{
			ID: candidate.Source.UpstreamID, Title: candidate.Metadata.Title, Number: candidate.Metadata.Number,
			Kind: "MetaTube 作品 · " + candidate.Source.Upstream, Actors: candidate.Metadata.Actors,
			ActorLinks: candidate.Metadata.ActorLinks, Genres: candidate.Metadata.Genres, Description: candidate.Metadata.Description,
			Director: candidate.Metadata.Director, Studio: candidate.Metadata.Maker, Series: candidate.Metadata.Series,
			Runtime: candidate.Metadata.Runtime, Date: candidate.Metadata.ReleaseDate, URL: candidate.Source.URL,
			Thumbnail: candidate.Metadata.CoverURL,
		})
	}
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

func (s *server) searchJavDB(ctx context.Context, query string, limit int) ([]search.Item, error) {
	manager := s.opts.JavDB
	if manager == nil {
		return nil, search.ErrNotConfigured
	}
	state := manager.Status()
	if state.Closed || !state.Configured {
		return nil, search.ErrNotConfigured
	}
	page := manager.Search(ctx, query)
	if page.Status != javdb.StatusAuthenticated {
		status, message := mapJavDBSearchStatus(page.Status, page.Error)
		return nil, &search.AdapterError{Status: status, Message: message}
	}
	if limit > 0 && len(page.Items) > limit {
		page.Items = page.Items[:limit]
	}
	items := make([]search.Item, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, search.Item{ID: item.VideoID, Number: item.Number, Title: item.Title, Kind: "JavDB 作品", Date: item.ReleaseDate, Actors: item.Actors, URL: item.URL, Thumbnail: javdb.PreferOriginalCoverURL(item.Thumbnail)})
	}
	return items, nil
}

func mapJavDBSearchStatus(status javdb.CheckStatus, fallback string) (string, string) {
	if fallback == "" {
		fallback = "JavDB 搜索失败，请检查连接状态后重试"
	}
	switch status {
	case javdb.StatusUnauthenticated:
		return "authentication_required", fallback
	case javdb.StatusChallenge:
		return "challenge", fallback
	case javdb.StatusRateLimited:
		return "rate_limited", fallback
	case javdb.StatusTimeout:
		return "timeout", fallback
	case javdb.StatusUnavailable, javdb.StatusNetworkError:
		return "unavailable", fallback
	case javdb.StatusForbidden:
		return "forbidden", fallback
	case javdb.StatusCancelled:
		return "cancelled", fallback
	default:
		return "error", fallback
	}
}

func hasSearchControl(value string) bool {
	for _, char := range value {
		if char < 0x20 || char == 0x7f {
			return true
		}
	}
	return false
}
