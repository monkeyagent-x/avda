package javdb

import (
	"context"
	"time"
)

type AddOutcome string

const (
	AddAdded        AddOutcome = "added"
	AddAlreadyAdded AddOutcome = "already_added"
	AddListNotFound AddOutcome = "list_not_found"
	AddUncertain    AddOutcome = "uncertain"
	AddNotAttempted AddOutcome = "not_attempted"
)

type AddResult struct {
	Status    CheckStatus `json:"status"`
	Outcome   AddOutcome  `json:"outcome"`
	Attempted bool        `json:"attempted"`
}

// AddToList adds one explicitly identified video to one user list and verifies
// the result with a readback. It sends at most one mutation request.
func (m *SessionManager) AddToList(ctx context.Context, videoID VideoID, listID string) (result AddResult) {
	if m == nil || !validVideoID(string(videoID)) || !validListID(listID) {
		return AddResult{Status: StatusUnexpected, Outcome: AddNotAttempted}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !m.acquire(ctx) {
		return AddResult{Status: statusForContextError(ctxErr(ctx)), Outcome: AddNotAttempted}
	}
	defer m.release()
	m.mu.RLock()
	active, closed := m.active, m.closed
	m.mu.RUnlock()
	if closed || active == nil {
		return AddResult{Status: StatusUnexpected, Outcome: AddNotAttempted}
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
		return AddResult{Status: StatusUnexpected, Outcome: AddNotAttempted}
	}
	return addToListApp(ctx, m, appClient, videoID, listID)
}
