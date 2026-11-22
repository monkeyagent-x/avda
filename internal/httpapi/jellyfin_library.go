package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"avda/internal/files"
	"avda/internal/integrationconfig"
	"avda/internal/integrations/jellyfin"
	"avda/internal/integrations/mediaserver"
)

func (s *server) jellyfinLibraries(w http.ResponseWriter, r *http.Request) {
	client := s.mediaServer()
	if client == nil {
		fail(w, http.StatusServiceUnavailable, "jellyfin_unavailable", "Jellyfin 媒体库暂时不可用，请检查集成配置")
		return
	}
	items, err := client.Libraries(r.Context())
	if err != nil {
		writeJellyfinLibraryError(w, err)
		return
	}
	write(w, http.StatusOK, map[string]any{"items": items})
}

func (s *server) jellyfinLibraryItems(w http.ResponseWriter, r *http.Request) {
	client := s.mediaServer()
	if client == nil {
		fail(w, http.StatusServiceUnavailable, "jellyfin_unavailable", "Jellyfin 媒体库暂时不可用，请检查集成配置")
		return
	}
	start, err := strconv.Atoi(r.URL.Query().Get("start"))
	if err != nil || start < 0 {
		start = 0
	}
	limit, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || limit < 1 || limit > 100 {
		limit = 48
	}
	itemType := r.URL.Query().Get("type")
	if itemType == "" {
		itemType = "Movie"
	}
	page, err := client.BrowseLibrary(r.Context(), r.PathValue("id"), itemType, start, limit)
	if err != nil {
		writeJellyfinLibraryError(w, err)
		return
	}
	write(w, http.StatusOK, page)
}

func (s *server) mediaServerItemLink(w http.ResponseWriter, r *http.Request) {
	client := s.mediaServer()
	if client == nil {
		fail(w, http.StatusServiceUnavailable, "media_server_unavailable", "媒体服务器暂时不可用，请检查集成配置")
		return
	}
	linkBuilder, ok := client.(mediaserver.ItemLinkBuilder)
	if !ok {
		fail(w, http.StatusNotImplemented, "media_server_item_link_unavailable", "当前媒体服务器不支持直接打开媒体条目")
		return
	}
	itemURL, err := linkBuilder.WebItemURL(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, mediaserver.ErrItemLinkUnavailable) {
			fail(w, http.StatusNotImplemented, "media_server_item_link_unavailable", "当前媒体服务器不支持直接打开媒体条目")
			return
		}
		writeJellyfinLibraryError(w, err)
		return
	}
	parsed, err := url.Parse(itemURL)
	if err != nil || parsed.User != nil || parsed.Host == "" || parsed.RawQuery != "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		fail(w, http.StatusBadGateway, "media_server_invalid_item_link", "媒体服务器返回的跳转链接无效")
		return
	}
	write(w, http.StatusOK, map[string]string{"url": parsed.String()})
}

func (s *server) jellyfinItemImage(w http.ResponseWriter, r *http.Request) {
	client := s.mediaServer()
	if client == nil {
		fail(w, http.StatusServiceUnavailable, "jellyfin_unavailable", "Jellyfin 图片暂时不可用，请检查集成配置")
		return
	}
	itemID := r.PathValue("id")
	var image files.MediaPreview
	var err error
	if s.opts.ImageCache != nil {
		s.integrationConfigMu.RLock()
		config := integrationconfig.Normalize(s.opts.IntegrationConfig).MediaServer
		s.integrationConfigMu.RUnlock()
		provider := config.Provider
		if provider == "" {
			provider = integrationconfig.ProviderJellyfin
		}
		baseURL := strings.TrimRight(config.URL, "/")
		image, err = s.opts.ImageCache.Get(r.Context(), provider+"-primary:"+baseURL+":"+itemID, func(ctx context.Context) (files.MediaPreview, error) {
			remote, fetchErr := client.PrimaryImage(ctx, itemID)
			if fetchErr != nil {
				return files.MediaPreview{}, fetchErr
			}
			return files.MediaPreview{Data: remote.Data, ContentType: remote.ContentType}, nil
		})
	} else {
		var remote mediaserver.Image
		remote, err = client.PrimaryImage(r.Context(), itemID)
		image = files.MediaPreview{Data: remote.Data, ContentType: remote.ContentType}
	}
	if err != nil {
		writeJellyfinLibraryError(w, err)
		return
	}
	w.Header().Set("Content-Type", image.ContentType)
	w.Header().Set("Content-Disposition", "inline")
	w.Header().Set("Content-Length", strconv.Itoa(len(image.Data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(image.Data)
}

func writeJellyfinLibraryError(w http.ResponseWriter, err error) {
	if kind, ok := mediaserver.KindOf(err); ok {
		switch kind {
		case mediaserver.ErrorAuthentication:
			fail(w, http.StatusBadGateway, "jellyfin_authentication_failed", "Jellyfin 拒绝了当前连接，请检查 API Key 和用户权限")
		case mediaserver.ErrorRateLimited:
			fail(w, http.StatusServiceUnavailable, "jellyfin_rate_limited", "Jellyfin 请求过于频繁，请稍后重试")
		case mediaserver.ErrorTimeout:
			fail(w, http.StatusGatewayTimeout, "jellyfin_timeout", "Jellyfin 响应超时，请稍后重试")
		case mediaserver.ErrorUnavailable, mediaserver.ErrorCancelled:
			fail(w, http.StatusBadGateway, "jellyfin_unavailable", "暂时无法连接 Jellyfin，请检查服务状态后重试")
		case mediaserver.ErrorResponseTooLarge:
			fail(w, http.StatusRequestEntityTooLarge, "jellyfin_image_too_large", "Jellyfin 返回的图片超过安全读取限制")
		default:
			fail(w, http.StatusBadGateway, "jellyfin_invalid_response", "Jellyfin 返回的数据暂时无法显示")
		}
		return
	}
	if errors.Is(err, mediaserver.ErrNotConfigured) || errors.Is(err, jellyfin.ErrNotConfigured) {
		fail(w, http.StatusServiceUnavailable, "jellyfin_not_configured", "请先在设置中配置 Jellyfin 连接")
		return
	}
	fail(w, http.StatusBadGateway, "jellyfin_unavailable", "Jellyfin 媒体库暂时无法读取，请稍后重试")
}
