package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"avda/internal/domain"
	"avda/internal/integrations/javdb"
	"avda/internal/store"
)

const javDBActorFilmographyTTL = 24 * time.Hour

type mediaActorWorksResponse struct {
	Status   string            `json:"status"`
	Items    []javdb.SearchHit `json:"items"`
	Actor    string            `json:"actor"`
	ActorID  string            `json:"actor_id,omitempty"`
	CachedAt string            `json:"cached_at,omitempty"`
	Error    string            `json:"error,omitempty"`
}

func (s *server) mediaActorWorks(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" || len([]rune(name)) > 160 || strings.ContainsAny(name, "\r\n\x00") {
		fail(w, http.StatusBadRequest, "invalid_actor_name", "演员名称无效")
		return
	}
	refresh := r.URL.Query().Get("refresh") == "1"
	if cached, found, err := s.store.JavDBActorFilmography(name); err == nil && found {
		if !refresh && time.Now().Before(cached.ExpiresAt) {
			writeCachedActorWorks(w, cached, "cached", "")
			return
		}
	}
	s.actorFilmographyMu.Lock()
	defer s.actorFilmographyMu.Unlock()
	// Another request may have populated the cache while this one waited.
	if !refresh {
		if cached, found, err := s.store.JavDBActorFilmography(name); err == nil && found && time.Now().Before(cached.ExpiresAt) {
			writeCachedActorWorks(w, cached, "cached", "")
			return
		}
	}
	var stale store.JavDBActorFilmographyCache
	var hasStale bool
	if cached, found, err := s.store.JavDBActorFilmography(name); err == nil && found {
		stale, hasStale = cached, true
	}
	if s.opts.JavDB == nil || !s.opts.JavDB.Status().Configured {
		if hasStale {
			writeCachedActorWorks(w, stale, "stale", "JavDB 当前未连接，显示上次缓存")
		} else {
			fail(w, http.StatusServiceUnavailable, "javdb_unavailable", "请先连接 JavDB 后读取作品资料")
		}
		return
	}
	search := s.opts.JavDB.SearchActors(r.Context(), name)
	if search.Status != javdb.StatusAuthenticated {
		s.writeActorWorksFailure(w, stale, hasStale, "JavDB 演员搜索暂不可用")
		return
	}
	match, ambiguous := matchJavDBActor(search.Actors, name, true)
	if ambiguous {
		s.writeActorWorksFailure(w, stale, hasStale, "JavDB 返回多个同名演员，无法安全确定作品页")
		return
	}
	if match == nil {
		if settings, settingsErr := s.store.Settings(); settingsErr == nil {
			for _, alias := range actorDirectoryAliasCandidates(name, settings.Processing.ActorDirectoryAliases) {
				aliasSearch := s.opts.JavDB.SearchActors(r.Context(), alias)
				if aliasSearch.Status != javdb.StatusAuthenticated {
					s.writeActorWorksFailure(w, stale, hasStale, "JavDB 演员搜索暂不可用")
					return
				}
				aliasMatch, aliasAmbiguous := matchJavDBActor(aliasSearch.Actors, alias, false)
				if aliasAmbiguous {
					s.writeActorWorksFailure(w, stale, hasStale, "JavDB 返回多个同名演员，无法安全确定作品页")
					return
				}
				if aliasMatch != nil {
					match = aliasMatch
					break
				}
			}
		}
	}
	if match == nil {
		s.writeActorWorksFailure(w, stale, hasStale, "JavDB 没有找到同名演员")
		return
	}
	filmography, err := s.opts.JavDB.ActorFilmography(r.Context(), match.ID, match.Name)
	if err != nil {
		s.writeActorWorksFailure(w, stale, hasStale, "JavDB 作品列表读取失败")
		return
	}
	payload, err := json.Marshal(filmography)
	if err != nil {
		fail(w, http.StatusInternalServerError, "actor_works_encode_failed", "作品列表无法缓存")
		return
	}
	now := time.Now().UTC()
	entry := store.JavDBActorFilmographyCache{ActorID: filmography.ActorID, Actor: filmography.Actor, Payload: payload, CachedAt: now, ExpiresAt: now.Add(javDBActorFilmographyTTL)}
	if err = s.store.SaveJavDBActorFilmography(name, entry); err != nil {
		write(w, http.StatusOK, mediaActorWorksResponse{Status: "fresh", Items: filmography.Items, Actor: filmography.Actor, ActorID: filmography.ActorID, CachedAt: now.Format(time.RFC3339)})
		return
	}
	write(w, http.StatusOK, mediaActorWorksResponse{Status: "fresh", Items: filmography.Items, Actor: filmography.Actor, ActorID: filmography.ActorID, CachedAt: now.Format(time.RFC3339)})
}

func matchJavDBActor(actors []javdb.ActorHit, query string, allowSingleFallback bool) (*javdb.ActorHit, bool) {
	var match *javdb.ActorHit
	normalized := normalizeActorName(query)
	for i := range actors {
		if normalizeActorName(actors[i].Name) != normalized {
			continue
		}
		if match != nil && match.ID != actors[i].ID {
			return nil, true
		}
		match = &actors[i]
	}
	if match == nil && allowSingleFallback && len(actors) == 1 {
		// Direct search can return a single canonical spelling for an NFO alias.
		// Keep this only when the result set has no competing actor identity.
		match = &actors[0]
	}
	return match, false
}

func actorDirectoryAliasCandidates(name string, rules []domain.ActorDirectoryAliasRule) []string {
	target := normalizeActorName(name)
	if target == "" || len(rules) == 0 {
		return nil
	}
	seen := map[string]bool{target: true}
	var candidates []string
	for _, rule := range rules {
		group := make([]string, 0, 1+len(rule.Aliases))
		matched := false
		for _, raw := range append([]string{rule.Canonical}, rule.Aliases...) {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				continue
			}
			group = append(group, trimmed)
			if normalizeActorName(trimmed) == target {
				matched = true
			}
		}
		if !matched {
			continue
		}
		for _, member := range group {
			norm := normalizeActorName(member)
			if seen[norm] {
				continue
			}
			seen[norm] = true
			candidates = append(candidates, member)
		}
	}
	return candidates
}

func normalizeActorName(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(value)), " "))
}

func writeCachedActorWorks(w http.ResponseWriter, cached store.JavDBActorFilmographyCache, status, message string) {
	var filmography javdb.ActorFilmography
	if err := json.Unmarshal(cached.Payload, &filmography); err != nil {
		fail(w, http.StatusInternalServerError, "actor_works_cache_invalid", "演员作品缓存无法读取")
		return
	}
	write(w, http.StatusOK, mediaActorWorksResponse{Status: status, Items: filmography.Items, Actor: filmography.Actor, ActorID: cached.ActorID, CachedAt: cached.CachedAt.Format(time.RFC3339), Error: message})
}

func (s *server) writeActorWorksFailure(w http.ResponseWriter, cached store.JavDBActorFilmographyCache, hasStale bool, message string) {
	if hasStale {
		writeCachedActorWorks(w, cached, "stale", message)
		return
	}
	fail(w, http.StatusBadGateway, "javdb_actor_works_unavailable", message)
}
