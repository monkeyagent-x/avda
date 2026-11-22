package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"avda/internal/integrations/magnets"
	"avda/internal/metadata"
)

func (s *server) searchMagnets(w http.ResponseWriter, r *http.Request) {
	if s.opts.Magnets == nil {
		fail(w, http.StatusServiceUnavailable, "magnet_search_unavailable", "磁力搜索当前不可用")
		return
	}
	var request struct {
		Query  string `json:"query"`
		Number string `json:"number"`
	}
	if !decode(w, r, &request) {
		return
	}
	query := strings.TrimSpace(request.Query)
	legacyNumber := query == ""
	if legacyNumber {
		query = strings.TrimSpace(request.Number)
	}
	if query == "" || utf8.RuneCountInString(query) > 200 || hasSearchControl(query) {
		fail(w, http.StatusBadRequest, "invalid_query", "请提供 1 到 200 个字符的搜索词")
		return
	}
	number := metadata.NormalizeNumber(query)
	numberQuery := metadata.ValidateQuery(metadata.MetadataQuery{MediaType: "jav", Number: number}) == nil
	if (legacyNumber || numberQuery) && !numberQuery {
		fail(w, http.StatusBadRequest, "invalid_number", "请提供格式正确的作品番号")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 18*time.Second)
	defer cancel()
	var (
		result magnets.Result
		err    error
	)
	if numberQuery {
		result, err = s.opts.Magnets.Search(ctx, number)
	} else if keywordSearch, ok := s.opts.Magnets.(interface {
		SearchQuery(context.Context, string) (magnets.Result, error)
	}); ok {
		result, err = keywordSearch.SearchQuery(ctx, query)
	} else {
		fail(w, http.StatusBadRequest, "unsupported_query", "当前磁力搜索服务只支持作品番号查询")
		return
	}
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			status = http.StatusGatewayTimeout
		}
		fail(w, status, "magnet_search_failed", "磁力搜索没有完成")
		return
	}
	write(w, http.StatusOK, result)
}
