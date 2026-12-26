package javdb

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
)

const (
	maxSimpleListCount    = 512
	maxSimpleListIDBytes  = 128
	maxSimpleListNameSize = 512
	maxVideoIDBytes       = 64
)

var errInvalidVideoID = errors.New("invalid JavDB video ID")

// VideoID is an opaque identifier taken from an explicit JavDB video page's
// /v/<id> path.
type VideoID string

// ParseVideoID validates one opaque JavDB video path segment. It does not
// resolve AVIDs or make a request.
func ParseVideoID(raw string) (VideoID, error) {
	if !validVideoID(raw) {
		return "", errInvalidVideoID
	}
	return VideoID(raw), nil
}

func validVideoID(value string) bool {
	if value == "" || len(value) > maxVideoIDBytes {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// SimpleList is a sanitized snapshot of one list checkbox returned by
// JavDB's simple_lists endpoint.
type SimpleList struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Checked bool   `json:"checked"`
}

// SimpleListsResult contains only a classification and sanitized list states.
// Lists is empty unless Status is StatusAuthenticated.
type SimpleListsResult struct {
	Status CheckStatus  `json:"status"`
	Lists  []SimpleList `json:"lists,omitempty"`
}

// UserList is a sanitized entry from the authenticated account's list catalog.
type UserList struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// UserListsResult contains only the status and names/IDs needed by workflow
// configuration. Lists is empty unless Status is StatusAuthenticated.
type UserListsResult struct {
	Status CheckStatus `json:"status"`
	Lists  []UserList  `json:"lists,omitempty"`
}

// UserLists reads the authenticated user's own list catalog without querying
// or changing a movie.
func (m *SessionManager) UserLists(ctx context.Context) UserListsResult {
	if m == nil {
		return UserListsResult{Status: StatusUnexpected}
	}
	if !m.acquire(ctx) {
		return UserListsResult{Status: statusForContextError(ctxErr(ctx))}
	}
	defer m.release()

	m.mu.RLock()
	active, closed := m.active, m.closed
	m.mu.RUnlock()
	if closed || active == nil {
		return UserListsResult{Status: StatusUnexpected}
	}
	appClient, ok := active.snapshotApp()
	if !ok {
		return UserListsResult{Status: StatusUnexpected}
	}
	result := userListsApp(ctx, m, appClient)

	m.mu.Lock()
	if !m.closed && m.active == active {
		m.lastCheck = result.Status
		m.checkedAt = time.Now().UTC()
	}
	m.mu.Unlock()
	return result
}

// SimpleLists queries the list checkboxes for one exact, caller-supplied
// JavDB video ID using the active App session.
func (m *SessionManager) SimpleLists(ctx context.Context, videoID VideoID) SimpleListsResult {
	if m == nil || !validVideoID(string(videoID)) {
		return SimpleListsResult{Status: StatusUnexpected}
	}
	if !m.acquire(ctx) {
		return SimpleListsResult{Status: statusForContextError(ctxErr(ctx))}
	}
	defer m.release()

	m.mu.RLock()
	active, closed := m.active, m.closed
	m.mu.RUnlock()
	if closed || active == nil {
		return SimpleListsResult{Status: StatusUnexpected}
	}
	appClient, ok := active.snapshotApp()
	if !ok {
		return SimpleListsResult{Status: StatusUnexpected}
	}
	result := simpleListsApp(ctx, appClient, videoID)

	m.mu.Lock()
	if !m.closed && m.active == active {
		m.lastCheck = result.Status
		m.checkedAt = time.Now().UTC()
	}
	m.mu.Unlock()
	return result
}

func validListID(value string) bool {
	if value == "" || len(value) > maxSimpleListIDBytes {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func cleanListName(value string) string {
	var out strings.Builder
	space := true
	for _, r := range value {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			if !space && out.Len() < maxSimpleListNameSize {
				out.WriteByte(' ')
			}
			space = true
			continue
		}
		if out.Len()+len(string(r)) > maxSimpleListNameSize {
			return ""
		}
		out.WriteRune(r)
		space = false
	}
	return strings.TrimSpace(out.String())
}
