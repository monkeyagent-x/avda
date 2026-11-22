package javdb

import (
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
	"unicode"
)

const (
	simpleListsPath       = "/users/simple_lists"
	userListsPath         = "/users/lists"
	maxSimpleListsBody    = 1 << 20
	maxSimpleListCount    = 512
	maxSimpleListIDBytes  = 128
	maxSimpleListNameSize = 512
	maxVideoIDBytes       = 64
)

var errInvalidVideoID = errors.New("invalid JavDB video ID")

// VideoID is an opaque identifier taken from an explicit JavDB video page's
// /v/<id> path. It is not an AVID, title, search query, or an ID to be
// discovered by searching. Call ParseVideoID before using it; SimpleLists
// also revalidates values to protect callers that convert strings directly.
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
// JavDB's simple_lists endpoint. It contains no raw HTML or response data.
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
// It intentionally omits movie state and other account details.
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
// or changing a movie. The response is deliberately reduced to list IDs and
// display names before it leaves the integration boundary.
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

	transport := m.cookieTransport
	if active.Mode() == ModeExclusiveBrowser {
		transport = nil
	}
	client, err := NewSessionCheckClient(active, transport, m.timeout)
	if err != nil {
		return UserListsResult{Status: StatusUnexpected}
	}
	result := fetchUserLists(ctx, client)

	m.mu.Lock()
	if !m.closed && m.active == active {
		m.lastCheck = result.Status
		m.checkedAt = time.Now().UTC()
	}
	m.mu.Unlock()
	return result
}

func fetchUserLists(ctx context.Context, client *SessionCheckClient) UserListsResult {
	if client == nil || client.session == nil || client.httpClient == nil {
		return UserListsResult{Status: StatusUnexpected}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return UserListsResult{Status: statusForContextError(err)}
	}
	mode, originHost, cookies, _, open := client.session.snapshot()
	if !open || mode != ModeImportedCookie && mode != ModeExclusiveBrowser || !isJavDBHost(originHost) {
		return UserListsResult{Status: StatusUnexpected}
	}

	u := url.URL{Scheme: "https", Host: originHost, Path: userListsPath}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return UserListsResult{Status: StatusUnexpected}
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	setJavDBBrowserHeaders(req.Header)
	client.session.applyImportedHeaders(req.Header)
	req.Header.Set("Referer", "https://"+originHost+"/")
	req.Header.Set("Origin", "https://"+originHost)
	if mode == ModeImportedCookie {
		for i := range cookies {
			req.AddCookie(&cookies[i])
		}
	}

	resp, err := client.httpClient.Do(req)
	if err != nil {
		return UserListsResult{Status: classifyRequestError(ctx, err)}
	}
	if resp == nil || resp.Body == nil {
		return UserListsResult{Status: StatusUnexpected}
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxSimpleListsBody+1))
	if readErr != nil {
		return UserListsResult{Status: classifyRequestError(ctx, readErr)}
	}
	if len(body) > maxSimpleListsBody {
		return UserListsResult{Status: StatusUnexpected}
	}
	if status := classifyUserListsPage(resp, body); status != StatusAuthenticated {
		return UserListsResult{Status: status}
	}
	lists, err := parseUserListsDocument(body)
	if err != nil {
		return UserListsResult{Status: StatusUnexpected}
	}
	return UserListsResult{Status: StatusAuthenticated, Lists: lists}
}

func classifyUserListsPage(resp *http.Response, body []byte) CheckStatus {
	if resp == nil {
		return StatusUnexpected
	}
	text := strings.ToLower(string(body))
	if isChallenge(resp.Header, text) {
		return StatusChallenge
	}
	if resp.StatusCode != http.StatusOK {
		return classifySimpleListsHTTP(resp, body)
	}
	if strings.Contains(text, "登出") || strings.Contains(text, "sign_out") || strings.Contains(text, "list-item") {
		return StatusAuthenticated
	}
	if hasLoginMarker(text) {
		return StatusUnauthenticated
	}
	return classifyResponse(resp, body)
}

// parseUserListsDocument reads the signed-in /users/lists page. JavDB's
// /api/v1/lists/simple endpoint belongs to the mobile client and rejects
// browser sessions that do not send its jdsignature parameter.
func parseUserListsDocument(body []byte) ([]UserList, error) {
	if len(body) == 0 || int64(len(body)) > maxSimpleListsBody {
		return nil, errInvalidSimpleLists
	}
	text := string(body)
	lower := strings.ToLower(text)
	lists := make([]UserList, 0)
	seen := make(map[string]struct{})
	pos := 0
	for {
		rel := strings.Index(lower[pos:], `id="list-`)
		quote := byte('"')
		if rel < 0 {
			rel = strings.Index(lower[pos:], `id='list-`)
			quote = '\''
		}
		if rel < 0 {
			break
		}
		idStart := pos + rel + len(`id="list-`)
		if idStart > len(text) {
			return nil, errInvalidSimpleLists
		}
		idEnd := strings.IndexByte(text[idStart:], quote)
		if idEnd < 0 {
			return nil, errInvalidSimpleLists
		}
		id := text[idStart : idStart+idEnd]
		if !validListID(id) {
			return nil, errInvalidSimpleLists
		}
		regionStart := idStart + idEnd
		regionEnd := regionStart + 2000
		if regionEnd > len(text) {
			regionEnd = len(text)
		}
		region := text[regionStart:regionEnd]
		regionLower := lower[regionStart:regionEnd]
		nameRel := strings.Index(regionLower, "list-name")
		if nameRel < 0 {
			return nil, errInvalidSimpleLists
		}
		gt := strings.IndexByte(region[nameRel:], '>')
		if gt < 0 {
			return nil, errInvalidSimpleLists
		}
		nameStart := nameRel + gt + 1
		nameEnd := strings.Index(regionLower[nameStart:], "</strong>")
		if nameEnd < 0 {
			return nil, errInvalidSimpleLists
		}
		name := cleanListName(html.UnescapeString(region[nameStart : nameStart+nameEnd]))
		if name == "" || len(name) > maxSimpleListNameSize {
			return nil, errInvalidSimpleLists
		}
		if _, duplicate := seen[id]; duplicate {
			return nil, errInvalidSimpleLists
		}
		seen[id] = struct{}{}
		lists = append(lists, UserList{ID: id, Name: name})
		if len(lists) > maxSimpleListCount {
			return nil, errInvalidSimpleLists
		}
		pos = regionStart
	}
	return lists, nil
}

func parseUserListCatalog(body []byte) ([]UserList, CheckStatus) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, StatusUnexpected
	}
	if success, ok := envelope["success"]; ok && !jsonSuccess(success) {
		if strings.Contains(strings.ToLower(string(body)), "jwtverificationerror") {
			return nil, StatusUnauthenticated
		}
		return nil, StatusUnexpected
	}
	rawLists, ok := envelope["lists"]
	if !ok {
		var data map[string]json.RawMessage
		if rawData := envelope["data"]; len(rawData) > 0 && json.Unmarshal(rawData, &data) == nil {
			rawLists, ok = data["lists"]
		}
	}
	if !ok || len(rawLists) == 0 || strings.EqualFold(string(rawLists), "null") {
		return nil, StatusUnexpected
	}
	var entries []map[string]json.RawMessage
	if err := json.Unmarshal(rawLists, &entries); err != nil || entries == nil || len(entries) > maxSimpleListCount {
		return nil, StatusUnexpected
	}
	lists := make([]UserList, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		rawID, ok := entry["id"]
		if !ok {
			rawID = entry["list_id"]
		}
		id, ok := parseUserListID(rawID)
		if !ok || !validListID(id) {
			return nil, StatusUnexpected
		}
		if _, duplicate := seen[id]; duplicate {
			return nil, StatusUnexpected
		}
		seen[id] = struct{}{}
		var name string
		if rawName := entry["name"]; len(rawName) > 0 {
			_ = json.Unmarshal(rawName, &name)
		}
		name = cleanListName(html.UnescapeString(name))
		lists = append(lists, UserList{ID: id, Name: name})
	}
	return lists, StatusAuthenticated
}

func jsonSuccess(raw json.RawMessage) bool {
	var value any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return false
	}
	switch typed := value.(type) {
	case bool:
		return typed
	case json.Number:
		return typed == "1"
	case string:
		return typed == "1" || strings.EqualFold(typed, "true")
	default:
		return false
	}
}

func parseUserListID(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || strings.EqualFold(string(raw), "null") {
		return "", false
	}
	var value any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return "", false
	}
	switch typed := value.(type) {
	case string:
		return typed, true
	case json.Number:
		return typed.String(), true
	default:
		return "", false
	}
}

// SimpleLists queries the list checkboxes for one exact, caller-supplied
// JavDB video ID using the currently active imported-Cookie or exclusive
// browser session. It never searches for or infers an ID. Requests are
// serialized with session replacement/clear, use only the injected transport,
// reject redirects, and are bounded by the manager timeout and body limit.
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

	transport := m.cookieTransport
	if active.Mode() == ModeExclusiveBrowser {
		transport = nil
	}
	client, err := NewSessionCheckClient(active, transport, m.timeout)
	if err != nil {
		return SimpleListsResult{Status: StatusUnexpected}
	}
	result := fetchSimpleLists(ctx, client, videoID)

	m.mu.Lock()
	if !m.closed && m.active == active {
		m.lastCheck = result.Status
		m.checkedAt = time.Now().UTC()
	}
	m.mu.Unlock()
	return result
}

func fetchSimpleLists(ctx context.Context, client *SessionCheckClient, videoID VideoID) SimpleListsResult {
	if client == nil || client.session == nil || client.httpClient == nil {
		return SimpleListsResult{Status: StatusUnexpected}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return SimpleListsResult{Status: statusForContextError(err)}
	}
	mode, originHost, cookies, _, open := client.session.snapshot()
	if !open || mode != ModeImportedCookie && mode != ModeExclusiveBrowser || !validVideoID(string(videoID)) || !isJavDBHost(originHost) {
		return SimpleListsResult{Status: StatusUnexpected}
	}

	query := url.Values{}
	query.Set("vid", string(videoID))
	u := url.URL{Scheme: "https", Host: originHost, Path: simpleListsPath, RawQuery: query.Encode()}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return SimpleListsResult{Status: StatusUnexpected}
	}
	req.Header.Set("Accept", "application/json, text/javascript, */*; q=0.01")
	setJavDBBrowserHeaders(req.Header)
	client.session.applyImportedHeaders(req.Header)
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Referer", "https://"+originHost+"/")
	req.Header.Set("Origin", "https://"+originHost)
	if mode == ModeImportedCookie {
		for i := range cookies {
			req.AddCookie(&cookies[i])
		}
	}

	resp, err := client.httpClient.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return SimpleListsResult{Status: statusForContextError(ctxErr)}
		}
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr) && netErr.Timeout() {
			return SimpleListsResult{Status: StatusTimeout}
		}
		if errors.Is(err, context.Canceled) {
			return SimpleListsResult{Status: StatusCancelled}
		}
		return SimpleListsResult{Status: StatusNetworkError}
	}
	if resp == nil {
		return SimpleListsResult{Status: StatusUnexpected}
	}
	if resp.Body == nil {
		return SimpleListsResult{Status: StatusUnexpected}
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxSimpleListsBody+1))
	if readErr != nil {
		return SimpleListsResult{Status: classifyRequestError(ctx, readErr)}
	}
	if len(body) > maxSimpleListsBody {
		return SimpleListsResult{Status: StatusUnexpected}
	}
	if status := classifySimpleListsHTTP(resp, body); status != StatusAuthenticated {
		return SimpleListsResult{Status: status}
	}

	var payload struct {
		Lists *string `json:"lists"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.Lists == nil {
		return SimpleListsResult{Status: StatusUnexpected}
	}
	if strings.TrimSpace(*payload.Lists) == "" {
		return SimpleListsResult{Status: StatusUnexpected}
	}
	lists, err := parseSimpleListsHTML(*payload.Lists, videoID)
	if err != nil || len(lists) == 0 {
		return SimpleListsResult{Status: StatusUnexpected}
	}
	return SimpleListsResult{Status: StatusAuthenticated, Lists: lists}
}

func classifySimpleListsHTTP(resp *http.Response, body []byte) CheckStatus {
	if resp == nil {
		return StatusUnexpected
	}
	text := strings.ToLower(string(body))
	if isChallenge(resp.Header, text) {
		return StatusChallenge
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return StatusUnauthenticated
	case http.StatusForbidden:
		return StatusForbidden
	case http.StatusTooManyRequests:
		return StatusRateLimited
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return StatusTimeout
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable:
		return StatusUnavailable
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		location, err := url.Parse(resp.Header.Get("Location"))
		if err == nil && (strings.Contains(strings.ToLower(location.Path), "sign_in") || strings.Contains(strings.ToLower(location.Path), "login")) {
			return StatusUnauthenticated
		}
		return StatusUnexpected
	case http.StatusOK:
		if hasLoginMarker(text) {
			return StatusUnauthenticated
		}
		return StatusAuthenticated
	default:
		return StatusUnexpected
	}
}

func parseSimpleListsHTML(fragment string, videoID VideoID) ([]SimpleList, error) {
	inputs, err := inputElements(fragment)
	if err != nil {
		return nil, err
	}
	lists := make([]SimpleList, 0, len(inputs))
	seen := make(map[string]struct{}, len(inputs))
	for _, input := range inputs {
		if !strings.EqualFold(input.attrs["type"], "checkbox") {
			continue
		}
		listID, hasListID := input.attrs["data-list-id"]
		if !hasListID {
			continue
		}
		if !validListID(listID) {
			return nil, errInvalidSimpleLists
		}
		value, hasValue := input.attrs["value"]
		if !hasValue || value != string(videoID) {
			return nil, errInvalidSimpleLists
		}
		if _, duplicate := seen[listID]; duplicate {
			return nil, errInvalidSimpleLists
		}
		seen[listID] = struct{}{}
		name := labelText(fragment, input.start, input.end)
		if name == "" {
			name = cleanListName(input.attrs["data-list-name"])
		}
		if len(name) > maxSimpleListNameSize {
			return nil, errInvalidSimpleLists
		}
		lists = append(lists, SimpleList{ID: listID, Name: name, Checked: input.hasChecked})
		if len(lists) > maxSimpleListCount {
			return nil, errInvalidSimpleLists
		}
	}
	if len(lists) == 0 {
		return nil, errInvalidSimpleLists
	}
	return lists, nil
}

var errInvalidSimpleLists = errors.New("invalid JavDB simple list response")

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

type inputElement struct {
	start      int
	end        int
	attrs      map[string]string
	hasChecked bool
}

// inputElements recognizes input tags without treating a > within a quoted
// attribute (for example data-action="change->list#toggle") as tag end.
func inputElements(fragment string) ([]inputElement, error) {
	lower := strings.ToLower(fragment)
	inputs := make([]inputElement, 0)
	for pos := 0; pos < len(fragment); {
		start := strings.IndexByte(fragment[pos:], '<')
		if start < 0 {
			break
		}
		start += pos
		if strings.HasPrefix(fragment[start:], "<!--") {
			end := strings.Index(fragment[start+4:], "-->")
			if end < 0 {
				return nil, errInvalidSimpleLists
			}
			pos = start + 4 + end + 3
			continue
		}
		if !strings.HasPrefix(lower[start:], "<input") || !tagNameBoundary(fragment, start+6) {
			pos = start + 1
			continue
		}
		end, ok := htmlTagEnd(fragment, start+6)
		if !ok {
			return nil, errInvalidSimpleLists
		}
		attrs, checked, err := parseInputAttributes(fragment[start+6 : end])
		if err != nil {
			return nil, err
		}
		inputs = append(inputs, inputElement{start: start, end: end + 1, attrs: attrs, hasChecked: checked})
		pos = end + 1
		if len(inputs) > maxSimpleListCount*4 {
			return nil, errInvalidSimpleLists
		}
	}
	return inputs, nil
}

func tagNameBoundary(value string, at int) bool {
	if at >= len(value) {
		return true
	}
	c := value[at]
	return c == '>' || c == '/' || c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f'
}

func htmlTagEnd(value string, pos int) (int, bool) {
	var quote byte
	for i := pos; i < len(value); i++ {
		c := value[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
		} else if c == '>' {
			return i, true
		}
	}
	return 0, false
}

func parseInputAttributes(raw string) (map[string]string, bool, error) {
	attrs := make(map[string]string)
	checked := false
	for pos := 0; pos < len(raw); {
		for pos < len(raw) && isHTMLSpace(raw[pos]) {
			pos++
		}
		if pos >= len(raw) || raw[pos] == '/' {
			break
		}
		start := pos
		for pos < len(raw) && !isHTMLSpace(raw[pos]) && raw[pos] != '=' && raw[pos] != '/' {
			pos++
		}
		if start == pos {
			return nil, false, errInvalidSimpleLists
		}
		name := strings.ToLower(raw[start:pos])
		if _, exists := attrs[name]; exists || len(name) > 128 {
			return nil, false, errInvalidSimpleLists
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
					return nil, false, errInvalidSimpleLists
				}
				value = raw[start:pos]
				pos++
			} else {
				start = pos
				for pos < len(raw) && !isHTMLSpace(raw[pos]) && raw[pos] != '/' {
					pos++
				}
				value = raw[start:pos]
			}
		}
		value = html.UnescapeString(value)
		if len(value) >= 2 && (value[0] == '\'' && value[len(value)-1] == '\'' || value[0] == '"' && value[len(value)-1] == '"') {
			value = value[1 : len(value)-1]
		}
		attrs[name] = value
		if name == "checked" {
			checked = true
		}
	}
	return attrs, checked, nil
}

func isHTMLSpace(value byte) bool {
	return value == ' ' || value == '\t' || value == '\r' || value == '\n' || value == '\f'
}

func labelText(fragment string, inputStart, inputEnd int) string {
	lower := strings.ToLower(fragment)
	labelStart := strings.LastIndex(lower[:inputStart], "<label")
	if labelStart < 0 || !tagNameBoundary(fragment, labelStart+6) {
		return ""
	}
	if strings.LastIndex(lower[:inputStart], "</label") > labelStart {
		return ""
	}
	labelEnd := strings.Index(lower[inputEnd:], "</label")
	if labelEnd < 0 {
		return ""
	}
	return cleanListName(stripHTMLTags(fragment[labelStart : inputEnd+labelEnd]))
}

func stripHTMLTags(value string) string {
	var out strings.Builder
	inTag := false
	var quote byte
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !inTag {
			if c == '<' {
				inTag = true
				continue
			}
			out.WriteByte(c)
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
		} else if c == '>' {
			inTag = false
		}
	}
	return html.UnescapeString(out.String())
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
