package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"avda/internal/store"
)

func (s *server) activity(w http.ResponseWriter, r *http.Request) {
	limit := 20
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100 {
			fail(w, http.StatusBadRequest, "invalid_pagination", "活动记录分页参数无效")
			return
		}
		limit = parsed
	}
	cursor := r.URL.Query().Get("cursor")
	items, next, err := s.store.ActivityPage(limit, cursor)
	if err != nil {
		if errors.Is(err, store.ErrInvalidActivityCursor) || errors.Is(err, store.ErrInvalidActivityPagination) {
			fail(w, http.StatusBadRequest, "invalid_pagination", "活动记录分页参数无效")
			return
		}
		problem(w, err)
		return
	}
	for index := range items {
		items[index].Message = compactWorkbenchMessage(items[index].Message)
	}
	write(w, http.StatusOK, map[string]any{
		"checked_at":  time.Now().UTC().Format(time.RFC3339Nano),
		"items":       items,
		"next_cursor": next,
	})
}
