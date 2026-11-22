package javdb

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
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
	transport := m.cookieTransport
	if active.Mode() == ModeExclusiveBrowser {
		transport = nil
	}
	client, err := NewSessionCheckClient(active, transport, m.timeout)
	if err != nil {
		return AddResult{Status: StatusUnexpected, Outcome: AddNotAttempted}
	}
	pre := fetchSimpleLists(ctx, client, videoID)
	if pre.Status != StatusAuthenticated {
		return AddResult{Status: pre.Status, Outcome: AddNotAttempted}
	}
	state, found := listState(pre.Lists, listID)
	if !found {
		return AddResult{Status: StatusAuthenticated, Outcome: AddListNotFound}
	}
	if state.Checked {
		return AddResult{Status: StatusAuthenticated, Outcome: AddAlreadyAdded}
	}
	if err := ctx.Err(); err != nil {
		return AddResult{Status: statusForContextError(err), Outcome: AddNotAttempted}
	}
	token, status := fetchCSRFToken(ctx, client)
	if status != StatusAuthenticated {
		return AddResult{Status: status, Outcome: AddNotAttempted}
	}
	body, err := json.Marshal(struct {
		VideoID string `json:"video_id"`
		Checked bool   `json:"checked"`
		ListID  string `json:"list_id"`
	}{VideoID: string(videoID), Checked: true, ListID: listID})
	if err != nil {
		return AddResult{Status: StatusUnexpected, Outcome: AddNotAttempted}
	}
	req, status := newJavDBRequest(ctx, client.session, http.MethodPost, removeFromListPath, bytes.NewReader(body))
	if status != StatusAuthenticated {
		return AddResult{Status: status, Outcome: AddNotAttempted}
	}
	req.Header.Set("Accept", "application/json, text/javascript, */*; q=0.01")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("X-CSRF-Token", token)
	req.Header.Set("Referer", javDBOrigin(client.session)+removeHomePath)
	req.Header.Set("Origin", javDBOrigin(client.session))
	if err := ctx.Err(); err != nil {
		return AddResult{Status: statusForContextError(err), Outcome: AddNotAttempted}
	}
	resp, postErr := client.httpClient.Do(req)
	if postErr != nil {
		if ctx.Err() != nil {
			return AddResult{Status: statusForContextError(ctx.Err()), Outcome: AddUncertain, Attempted: true}
		}
		return verifyAddReadback(ctx, client, videoID, listID, classifyRequestError(ctx, postErr))
	}
	if resp == nil {
		return verifyAddReadback(ctx, client, videoID, listID, StatusUnexpected)
	}
	_, postStatus := readLimitedResponse(ctx, resp, maxRemovePageBody)
	if ctx.Err() != nil {
		return AddResult{Status: statusForContextError(ctx.Err()), Outcome: AddUncertain, Attempted: true}
	}
	if postStatus == "" {
		postStatus = StatusAuthenticated
	}
	return verifyAddReadback(ctx, client, videoID, listID, postStatus)
}

func verifyAddReadback(ctx context.Context, client *SessionCheckClient, videoID VideoID, listID string, fallback CheckStatus) AddResult {
	if ctx.Err() != nil {
		return AddResult{Status: statusForContextError(ctx.Err()), Outcome: AddUncertain, Attempted: true}
	}
	readback := fetchSimpleLists(ctx, client, videoID)
	if readback.Status != StatusAuthenticated {
		return AddResult{Status: readback.Status, Outcome: AddUncertain, Attempted: true}
	}
	state, found := listState(readback.Lists, listID)
	if found && state.Checked {
		return AddResult{Status: StatusAuthenticated, Outcome: AddAdded, Attempted: true}
	}
	if fallback != StatusAuthenticated {
		return AddResult{Status: fallback, Outcome: AddUncertain, Attempted: true}
	}
	return AddResult{Status: StatusAuthenticated, Outcome: AddUncertain, Attempted: true}
}
