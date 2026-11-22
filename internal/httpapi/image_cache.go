package httpapi

import (
	"context"
	"net/http"

	"avda/internal/files"
	"avda/internal/imagecache"
)

func (s *server) imageCacheStatus(w http.ResponseWriter, r *http.Request) {
	if s.opts.ImageCache == nil {
		write(w, http.StatusOK, imagecache.New().Stats())
		return
	}
	write(w, http.StatusOK, s.opts.ImageCache.Stats())
}

func (s *server) clearImageCache(w http.ResponseWriter, r *http.Request) {
	if s.opts.ImageCache == nil {
		write(w, http.StatusOK, imagecache.GCResult{})
		return
	}
	result := s.opts.ImageCache.Clear()
	write(w, http.StatusOK, map[string]any{"result": result, "status": s.opts.ImageCache.Stats()})
}

func (s *server) readRemoteImage(ctx context.Context, rawURL string) (files.MediaPreview, error) {
	if s.opts.ImageCache == nil {
		return files.ReadRemoteImagePreview(ctx, rawURL)
	}
	return s.opts.ImageCache.ReadRemoteImage(ctx, rawURL)
}
