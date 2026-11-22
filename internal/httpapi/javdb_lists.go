package httpapi

import (
	"net/http"
	"strings"

	"avda/internal/integrations/javdb"
)

type javdbVideoListsRequest struct {
	VideoURL string `json:"video_url"`
}

type javdbPreviewURLRequest struct {
	ResolverURL string `json:"resolver_url"`
}

type javdbVideoListsResponse struct {
	VideoID  string             `json:"video_id"`
	VideoURL string             `json:"video_url"`
	Status   string             `json:"status"`
	Lists    []javdb.SimpleList `json:"lists"`
}

type javdbUserListsResponse struct {
	Status string           `json:"status"`
	Lists  []javdb.UserList `json:"lists"`
}

func (s *server) resolveJavDBPreviewURL(w http.ResponseWriter, r *http.Request) {
	var req javdbPreviewURLRequest
	if !decode(w, r, &req) {
		return
	}
	if s.opts.JavDB == nil {
		fail(w, http.StatusServiceUnavailable, "javdb_unavailable", "JavDB 会话管理器不可用。")
		return
	}
	status := s.opts.JavDB.Status()
	if status.Closed || !status.Configured {
		fail(w, http.StatusServiceUnavailable, "javdb_not_configured", "请先配置并登录 JavDB。")
		return
	}
	videoID, detailURL, err := javdb.ParsePreviewResolverURL(req.ResolverURL)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_javdb_preview_url", "JavDB 预告链接无效。")
		return
	}
	streamBase := strings.TrimSuffix(r.URL.Path, "/preview-url") + "/preview-stream/"
	token, err := s.createPreviewStreamGrant("javdb", videoID, req.ResolverURL, "", detailURL, streamBase)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "javdb_preview_unavailable", "当前预告播放数过多，请稍后再试。")
		return
	}
	write(w, http.StatusOK, map[string]string{"url": streamBase + token})
}

func (s *server) javdbUserLists(w http.ResponseWriter, r *http.Request) {
	if s.opts.JavDB == nil {
		write(w, http.StatusOK, javdbUserListsResponse{Status: "not_configured", Lists: []javdb.UserList{}})
		return
	}
	managerStatus := s.opts.JavDB.Status()
	if managerStatus.Closed {
		fail(w, http.StatusServiceUnavailable, "javdb_unavailable", "JavDB 会话管理器不可用。")
		return
	}
	if !managerStatus.Configured {
		write(w, http.StatusOK, javdbUserListsResponse{Status: "not_configured", Lists: []javdb.UserList{}})
		return
	}
	result := s.opts.JavDB.UserLists(r.Context())
	lists := result.Lists
	if lists == nil {
		lists = []javdb.UserList{}
	}
	write(w, http.StatusOK, javdbUserListsResponse{Status: string(result.Status), Lists: lists})
}

func (s *server) javdbVideoLists(w http.ResponseWriter, r *http.Request) {
	var req javdbVideoListsRequest
	if !decode(w, r, &req) {
		return
	}
	videoID, canonicalURL, err := javdb.ParseVideoDetailURL(req.VideoURL)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_javdb_video_url", "请提供 javdb.com 上格式正确的作品详情页链接。")
		return
	}

	if s.opts.JavDB == nil {
		fail(w, http.StatusServiceUnavailable, "javdb_unavailable", "JavDB 会话管理器不可用。")
		return
	}
	managerStatus := s.opts.JavDB.Status()
	if managerStatus.Closed {
		fail(w, http.StatusServiceUnavailable, "javdb_unavailable", "JavDB 会话管理器不可用。")
		return
	}
	if !managerStatus.Configured {
		write(w, http.StatusOK, javdbVideoListsResponse{
			VideoID: videoID, VideoURL: canonicalURL, Status: "not_configured", Lists: []javdb.SimpleList{},
		})
		return
	}

	result := s.opts.JavDB.SimpleLists(r.Context(), javdb.VideoID(videoID))
	lists := result.Lists
	if lists == nil {
		lists = []javdb.SimpleList{}
	}
	write(w, http.StatusOK, javdbVideoListsResponse{
		VideoID: videoID, VideoURL: canonicalURL, Status: string(result.Status), Lists: lists,
	})
}
