package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type JavDBActorFilmographyCache struct {
	ActorID   string
	Actor     string
	Payload   json.RawMessage
	CachedAt  time.Time
	ExpiresAt time.Time
}

func normalizeActorCacheKey(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(name)), " "))
}

func (s *Store) JavDBActorFilmography(name string) (JavDBActorFilmographyCache, bool, error) {
	var value JavDBActorFilmographyCache
	var payload, cachedAt, expiresAt string
	err := s.db.QueryRow(`SELECT actor_id,actor_name,payload_json,cached_at,expires_at FROM javdb_actor_filmography_cache WHERE actor_key=?`, normalizeActorCacheKey(name)).Scan(&value.ActorID, &value.Actor, &payload, &cachedAt, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return value, false, nil
	}
	if err != nil {
		return value, false, err
	}
	value.Payload = json.RawMessage(payload)
	value.CachedAt, err = time.Parse(time.RFC3339Nano, cachedAt)
	if err != nil {
		return JavDBActorFilmographyCache{}, false, err
	}
	value.ExpiresAt, err = time.Parse(time.RFC3339Nano, expiresAt)
	if err != nil {
		return JavDBActorFilmographyCache{}, false, err
	}
	return value, true, nil
}

func (s *Store) SaveJavDBActorFilmography(name string, value JavDBActorFilmographyCache) error {
	payload, err := json.Marshal(value.Payload)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO javdb_actor_filmography_cache(actor_key,actor_id,actor_name,payload_json,cached_at,expires_at) VALUES(?,?,?,?,?,?)
		ON CONFLICT(actor_key) DO UPDATE SET actor_id=excluded.actor_id,actor_name=excluded.actor_name,payload_json=excluded.payload_json,cached_at=excluded.cached_at,expires_at=excluded.expires_at`,
		normalizeActorCacheKey(name), value.ActorID, value.Actor, string(payload), value.CachedAt.UTC().Format(time.RFC3339Nano), value.ExpiresAt.UTC().Format(time.RFC3339Nano))
	if err == nil {
		cutoff := time.Now().UTC().Add(-30 * 24 * time.Hour).Format(time.RFC3339Nano)
		_, err = s.db.Exec(`DELETE FROM javdb_actor_filmography_cache WHERE expires_at < ?`, cutoff)
	}
	return err
}
