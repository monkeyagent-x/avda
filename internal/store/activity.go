package store

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"
)

var ErrInvalidActivityCursor = errors.New("invalid activity cursor")
var ErrInvalidActivityPagination = errors.New("invalid activity pagination")

type ActivityEvent struct {
	ID            int64  `json:"id"`
	Source        string `json:"source"`
	RecordID      string `json:"record_id"`
	Identity      string `json:"identity"`
	Type          string `json:"type"`
	Message       string `json:"message"`
	CreatedAt     string `json:"created_at"`
	WorkContextID string `json:"work_context_id,omitempty"`
	SortAt        string `json:"-"`
}

type activityCursor struct {
	SortAt string `json:"sort_at"`
	Source string `json:"source"`
	ID     int64  `json:"id"`
}

// ActivityPage reads operation audit logs without exposing the retired
// fixed-task history. The opaque keyset cursor remains stable as new events
// are written while a user pages through older activity.
func (s *Store) ActivityPage(limit int, cursor string) ([]ActivityEvent, string, error) {
	if limit < 1 || limit > 100 {
		return nil, "", ErrInvalidActivityPagination
	}
	if len(cursor) > 768 {
		return nil, "", ErrInvalidActivityCursor
	}

	query := `SELECT event_id,source,record_id,identity,type,message,created_at,sort_at,work_context_id FROM (
		SELECT e.id AS event_id,'operation' AS source,e.operation_id AS record_id,o.media_key AS identity,
			e.type AS type,e.message AS message,e.created_at AS created_at,
			CASE WHEN instr(e.created_at,'.')>0
				THEN substr(e.created_at,1,20)||substr(replace(substr(e.created_at,21),'Z','')||'000000000',1,9)
				ELSE substr(e.created_at,1,19)||'.000000000' END AS sort_at,
			COALESCE(o.work_context_id,'') AS work_context_id
			FROM operation_events e JOIN operations o ON o.id=e.operation_id
	) activity WHERE type!='archive_progress' AND record_id IN (SELECT id FROM operations WHERE workflow_candidate_id='')`
	args := make([]any, 0, 8)
	if cursor != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil {
			return nil, "", ErrInvalidActivityCursor
		}
		var point activityCursor
		if err = json.Unmarshal(decoded, &point); err != nil || point.ID < 1 || point.Source != "operation" {
			return nil, "", ErrInvalidActivityCursor
		}
		if _, err = time.Parse("2006-01-02T15:04:05.000000000", point.SortAt); err != nil {
			return nil, "", ErrInvalidActivityCursor
		}
		query += ` AND (sort_at < ? OR (sort_at = ? AND source < ?) OR (sort_at = ? AND source = ? AND event_id < ?))`
		args = append(args, point.SortAt, point.SortAt, point.Source, point.SortAt, point.Source, point.ID)
	}
	query += ` ORDER BY sort_at DESC,source DESC,event_id DESC LIMIT ?`
	args = append(args, limit+1)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	items := make([]ActivityEvent, 0, limit+1)
	for rows.Next() {
		var item ActivityEvent
		if err = rows.Scan(&item.ID, &item.Source, &item.RecordID, &item.Identity, &item.Type, &item.Message, &item.CreatedAt, &item.SortAt, &item.WorkContextID); err != nil {
			return nil, "", err
		}
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		return nil, "", err
	}
	if len(items) <= limit {
		return items, "", nil
	}
	items = items[:limit]
	last := items[len(items)-1]
	next, err := json.Marshal(activityCursor{SortAt: last.SortAt, Source: last.Source, ID: last.ID})
	if err != nil {
		return nil, "", err
	}
	return items, base64.RawURLEncoding.EncodeToString(next), nil
}
