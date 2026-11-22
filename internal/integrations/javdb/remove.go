package javdb

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	removeHomePath     = "/"
	removeFromListPath = "/users/save_video_to_list"
	maxRemovePageBody  = 1 << 20
	maxCSRFTokenBytes  = 4096
)

// RemoveOutcome describes the verified result of one exact list mutation.
// It deliberately contains no response body, CSRF token, or transport error.
type RemoveOutcome string

const (
	RemoveRemoved       RemoveOutcome = "removed"
	RemoveAlreadyAbsent RemoveOutcome = "already_absent"
	RemoveListNotFound  RemoveOutcome = "list_not_found"
	RemoveUncertain     RemoveOutcome = "uncertain"
	RemoveNotAttempted  RemoveOutcome = "not_attempted"
)

// RemoveResult is a redacted classification of one exact JavDB list
// operation. Attempted is true once the single mutation POST is dispatched;
// callers must not automatically retry an uncertain attempted operation.
type RemoveResult struct {
	Status    CheckStatus   `json:"status"`
	Outcome   RemoveOutcome `json:"outcome"`
	Attempted bool          `json:"attempted"`
}

// RemoveFromList removes one explicitly identified JavDB video from one
// explicitly identified user list. It never searches by catalog number and
// never retries the mutation. The operation gate remains held from pre-read
// through readback, preventing replacement or clearing of the active session
// midway through a potentially non-idempotent request.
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
		// The operation gate guarantees this session remains active until the
		// deferred update and release. Status is only a coarse, non-sensitive
		// diagnostic for the existing settings surface.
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
		return RemoveResult{Status: StatusUnexpected, Outcome: RemoveNotAttempted}
	}
	return m.removeFromListLocked(ctx, client, videoID, listID)
}

func (m *SessionManager) removeFromListLocked(ctx context.Context, client *SessionCheckClient, videoID VideoID, listID string) RemoveResult {
	if ctx == nil {
		ctx = context.Background()
	}
	pre := fetchSimpleLists(ctx, client, videoID)
	if pre.Status != StatusAuthenticated {
		return RemoveResult{Status: pre.Status, Outcome: RemoveNotAttempted}
	}
	state, found := listState(pre.Lists, listID)
	if !found {
		return RemoveResult{Status: StatusAuthenticated, Outcome: RemoveListNotFound}
	}
	if !state.Checked {
		return RemoveResult{Status: StatusAuthenticated, Outcome: RemoveAlreadyAbsent}
	}
	if err := ctx.Err(); err != nil {
		return RemoveResult{Status: statusForContextError(err), Outcome: RemoveNotAttempted}
	}

	token, status := fetchCSRFToken(ctx, client)
	if status != StatusAuthenticated {
		return RemoveResult{Status: status, Outcome: RemoveNotAttempted}
	}
	if err := ctx.Err(); err != nil {
		return RemoveResult{Status: statusForContextError(err), Outcome: RemoveNotAttempted}
	}

	body, err := json.Marshal(struct {
		VideoID string `json:"video_id"`
		Checked bool   `json:"checked"`
		ListID  string `json:"list_id"`
	}{VideoID: string(videoID), Checked: false, ListID: listID})
	if err != nil {
		return RemoveResult{Status: StatusUnexpected, Outcome: RemoveNotAttempted}
	}
	req, status := newJavDBRequest(ctx, client.session, http.MethodPost, removeFromListPath, bytes.NewReader(body))
	if status != StatusAuthenticated {
		return RemoveResult{Status: status, Outcome: RemoveNotAttempted}
	}
	req.Header.Set("Accept", "application/json, text/javascript, */*; q=0.01")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("X-CSRF-Token", token)
	req.Header.Set("Referer", javDBOrigin(client.session)+removeHomePath)
	req.Header.Set("Origin", javDBOrigin(client.session))

	// From this point onward the single POST may have reached JavDB even if the
	// transport returns an error. Any result without a verified unchecked
	// readback is therefore explicitly uncertain and must not be retried here.
	if err := ctx.Err(); err != nil {
		return RemoveResult{Status: statusForContextError(err), Outcome: RemoveNotAttempted}
	}
	postResp, postErr := client.httpClient.Do(req)
	if postErr != nil {
		if ctx.Err() != nil {
			return RemoveResult{Status: statusForContextError(ctx.Err()), Outcome: RemoveUncertain, Attempted: true}
		}
		// The mutation may have been accepted before a transport failure. Make
		// one readback attempt when the caller context remains usable.
		return verifyRemovalReadback(ctx, client, videoID, listID, classifyRequestError(ctx, postErr))
	}
	if postResp == nil {
		return verifyRemovalReadback(ctx, client, videoID, listID, StatusUnexpected)
	}
	_, postReadStatus := readLimitedResponse(ctx, postResp, maxRemovePageBody)
	if ctx.Err() != nil {
		return RemoveResult{Status: statusForContextError(ctx.Err()), Outcome: RemoveUncertain, Attempted: true}
	}
	if postReadStatus == "" {
		postReadStatus = StatusAuthenticated
	}
	return verifyRemovalReadback(ctx, client, videoID, listID, postReadStatus)
}

func verifyRemovalReadback(ctx context.Context, client *SessionCheckClient, videoID VideoID, listID string, fallback CheckStatus) RemoveResult {
	if ctx.Err() != nil {
		return RemoveResult{Status: statusForContextError(ctx.Err()), Outcome: RemoveUncertain, Attempted: true}
	}
	readback := fetchSimpleLists(ctx, client, videoID)
	if readback.Status != StatusAuthenticated {
		return RemoveResult{Status: readback.Status, Outcome: RemoveUncertain, Attempted: true}
	}
	state, found := listState(readback.Lists, listID)
	if found && !state.Checked {
		return RemoveResult{Status: StatusAuthenticated, Outcome: RemoveRemoved, Attempted: true}
	}
	if fallback != StatusAuthenticated {
		return RemoveResult{Status: fallback, Outcome: RemoveUncertain, Attempted: true}
	}
	return RemoveResult{Status: StatusAuthenticated, Outcome: RemoveUncertain, Attempted: true}
}

func listState(lists []SimpleList, id string) (SimpleList, bool) {
	for _, list := range lists {
		if list.ID == id {
			return list, true
		}
	}
	return SimpleList{}, false
}

func fetchCSRFToken(ctx context.Context, client *SessionCheckClient) (string, CheckStatus) {
	req, status := newJavDBRequest(ctx, client.session, http.MethodGet, removeHomePath, nil)
	if status != StatusAuthenticated {
		return "", status
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	setJavDBBrowserHeaders(req.Header)
	client.session.applyImportedHeaders(req.Header)
	resp, err := client.httpClient.Do(req)
	if err != nil {
		return "", classifyRequestError(ctx, err)
	}
	body, readStatus := readLimitedResponse(ctx, resp, maxRemovePageBody)
	if readStatus != "" {
		return "", readStatus
	}
	if status := classifyResponse(resp, body); status != StatusAuthenticated {
		return "", status
	}
	token, ok := parseCSRFMetaToken(body)
	if !ok {
		return "", StatusUnexpected
	}
	return token, StatusAuthenticated
}

func newJavDBRequest(ctx context.Context, session *SessionConfig, method, path string, body io.Reader) (*http.Request, CheckStatus) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, statusForContextError(err)
	}
	mode, host, cookies, _, open := session.snapshot()
	if !open || mode != ModeImportedCookie && mode != ModeExclusiveBrowser || !isJavDBHost(host) {
		return nil, StatusUnexpected
	}
	u := &url.URL{Scheme: "https", Host: host, Path: path}
	if !isAllowedJavDBURL(u) {
		return nil, StatusUnexpected
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, StatusUnexpected
	}
	setJavDBBrowserHeaders(req.Header)
	session.applyImportedHeaders(req.Header)
	if mode == ModeImportedCookie {
		for i := range cookies {
			req.AddCookie(&cookies[i])
		}
	}
	return req, StatusAuthenticated
}

func javDBOrigin(session *SessionConfig) string {
	_, host, _, _, open := session.snapshot()
	if !open || !isJavDBHost(host) {
		return "https://" + javdbHost
	}
	return "https://" + host
}

func readLimitedResponse(ctx context.Context, resp *http.Response, maxBytes int64) ([]byte, CheckStatus) {
	if resp == nil || resp.Body == nil {
		return nil, StatusUnexpected
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, classifyRequestError(ctx, err)
	}
	if int64(len(body)) > maxBytes {
		return nil, StatusUnexpected
	}
	return body, ""
}

func classifyRequestError(ctx context.Context, err error) CheckStatus {
	if ctx != nil && ctx.Err() != nil {
		return statusForContextError(ctx.Err())
	}
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr) && netErr.Timeout() {
		return StatusTimeout
	}
	if errors.Is(err, context.Canceled) {
		return StatusCancelled
	}
	return StatusNetworkError
}

// parseCSRFMetaToken accepts exactly one real meta element with
// name="csrf-token" and one safe, non-empty content value. It skips comments,
// declarations, and raw-text elements so markup-looking script text cannot
// introduce a token. Duplicate attributes or duplicate token elements fail
// closed. Attribute order and HTML character references are supported.
func parseCSRFMetaToken(document []byte) (string, bool) {
	if len(document) == 0 || len(document) > maxRemovePageBody {
		return "", false
	}
	lower := bytes.ToLower(document)
	var found string
	count := 0
	templateDepth := 0
	for pos := 0; pos < len(document); {
		startRel := bytes.IndexByte(document[pos:], '<')
		if startRel < 0 {
			break
		}
		start := pos + startRel
		if bytes.HasPrefix(document[start:], []byte("<!--")) {
			endRel := bytes.Index(document[start+4:], []byte("-->"))
			if endRel < 0 {
				return "", false
			}
			pos = start + 4 + endRel + 3
			continue
		}
		if start+1 >= len(document) {
			break
		}
		if document[start+1] == '!' || document[start+1] == '?' {
			end, ok := htmlTagEnd(string(document), start+2)
			if !ok {
				return "", false
			}
			pos = end + 1
			continue
		}
		isClosing := document[start+1] == '/'
		nameStart := start + 1
		if isClosing {
			nameStart++
		}
		nameEnd := nameStart
		for nameEnd < len(document) && isHTMLTagNameByte(document[nameEnd]) {
			nameEnd++
		}
		if nameEnd == nameStart {
			pos = start + 1
			continue
		}
		name := string(lower[nameStart:nameEnd])
		end, ok := htmlTagEnd(string(document), nameEnd)
		if !ok {
			return "", false
		}
		if !isClosing && name == "meta" && templateDepth == 0 {
			attrs, attrErr := parseHTMLAttributes(document[nameEnd:end])
			if attrErr != nil {
				return "", false
			}
			if strings.EqualFold(strings.TrimSpace(attrs["name"]), "csrf-token") {
				count++
				value, hasContent := attrs["content"]
				value = htmlUnescape(value)
				if !hasContent || !validCSRFHeaderToken(value) {
					return "", false
				}
				found = value
			}
		}
		if name == "template" {
			if isClosing {
				if templateDepth > 0 {
					templateDepth--
				}
			} else {
				templateDepth++
			}
		}
		pos = end + 1
		if !isClosing && isRawTextTag(name) {
			closeStart := findRawTextClose(lower, pos, name)
			if closeStart < 0 {
				return "", false
			}
			pos = closeStart
		}
	}
	if count != 1 {
		return "", false
	}
	return found, true
}

func isHTMLTagNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == ':'
}

func isRawTextTag(name string) bool {
	switch name {
	case "script", "style", "textarea", "title", "xmp", "iframe", "noembed", "noframes", "noscript":
		return true
	default:
		return false
	}
}

func findRawTextClose(lower []byte, from int, name string) int {
	needle := []byte("</" + name)
	for from < len(lower) {
		rel := bytes.Index(lower[from:], needle)
		if rel < 0 {
			return -1
		}
		start := from + rel
		after := start + len(needle)
		if after == len(lower) || lower[after] == '>' || lower[after] == '/' || isHTMLSpace(lower[after]) {
			return start
		}
		from = after
	}
	return -1
}

func parseHTMLAttributes(raw []byte) (map[string]string, error) {
	attrs := make(map[string]string)
	for pos := 0; pos < len(raw); {
		for pos < len(raw) && isHTMLSpace(raw[pos]) {
			pos++
		}
		if pos >= len(raw) || raw[pos] == '/' {
			break
		}
		start := pos
		for pos < len(raw) && !isHTMLSpace(raw[pos]) && raw[pos] != '=' && raw[pos] != '/' && raw[pos] != '>' {
			pos++
		}
		if start == pos {
			return nil, errInvalidCSRFMeta
		}
		name := strings.ToLower(string(raw[start:pos]))
		if _, exists := attrs[name]; exists {
			return nil, errInvalidCSRFMeta
		}
		for pos < len(raw) && isHTMLSpace(raw[pos]) {
			pos++
		}
		value := ""
		if pos < len(raw) && raw[pos] == '=' {
			pos++
			for pos < len(raw) && isHTMLSpace(raw[pos]) {
				pos++
			}
			if pos < len(raw) && (raw[pos] == '\'' || raw[pos] == '"') {
				quote := raw[pos]
				pos++
				start = pos
				for pos < len(raw) && raw[pos] != quote {
					pos++
				}
				if pos >= len(raw) {
					return nil, errInvalidCSRFMeta
				}
				value = string(raw[start:pos])
				pos++
			} else {
				start = pos
				for pos < len(raw) && !isHTMLSpace(raw[pos]) && raw[pos] != '>' {
					pos++
				}
				value = string(raw[start:pos])
			}
		}
		attrs[name] = value
	}
	return attrs, nil
}

var errInvalidCSRFMeta = errors.New("invalid JavDB CSRF metadata")

func htmlUnescape(value string) string {
	return html.UnescapeString(value)
}

func validCSRFHeaderToken(value string) bool {
	if value == "" || len(value) > maxCSRFTokenBytes || strings.TrimSpace(value) != value {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 0x21 || value[i] > 0x7e {
			return false
		}
	}
	return true
}
