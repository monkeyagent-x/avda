package javdb

import (
	"context"
	"time"
)

// RemoveOutcome describes the verified result of one exact list mutation.
type RemoveOutcome string

const (
	RemoveRemoved       RemoveOutcome = "removed"
	RemoveAlreadyAbsent RemoveOutcome = "already_absent"
	RemoveListNotFound  RemoveOutcome = "list_not_found"
	RemoveUncertain     RemoveOutcome = "uncertain"
	RemoveNotAttempted  RemoveOutcome = "not_attempted"
)

// RemoveResult is a redacted classification of one exact JavDB list
// operation.
type RemoveResult struct {
	Status    CheckStatus   `json:"status"`
	Outcome   RemoveOutcome `json:"outcome"`
	Attempted bool          `json:"attempted"`
}

// RemoveFromList removes one explicitly identified JavDB video from one
// explicitly identified user list via the active App session.
func (m *SessionManager) RemoveFromList(ctx context.Context, videoID VideoID, listID string) (result RemoveResult) {
	if m == nil || !validVideoID(string(videoID)) || !validListID(listID) {
		return RemoveResult{Status: StatusUnexpected, Outcome: RemoveNotAttempted}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !m.acquire(ctx) {
		return RemoveResult{Status: statusForContextError(ctxErr(ctx)), Outcome: RemoveNotAttempted}
	}
	defer m.release()

	m.mu.RLock()
	active, closed := m.active, m.closed
	m.mu.RUnlock()
	if closed || active == nil {
		return RemoveResult{Status: StatusUnexpected, Outcome: RemoveNotAttempted}
	}
	defer func() {
		m.mu.Lock()
		if !m.closed && m.active == active {
			m.lastCheck = result.Status
			m.checkedAt = time.Now().UTC()
		}
		m.mu.Unlock()
	}()

	appClient, ok := active.snapshotApp()
	if !ok {
		return RemoveResult{Status: StatusUnexpected, Outcome: RemoveNotAttempted}
	}
	return removeFromListApp(ctx, m, appClient, videoID, listID)
}
