// Package aria2 implements a read-only download monitor over aria2 JSON-RPC.
package aria2

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"avda/internal/integrations/downloadmonitor"
)

const (
	defaultTimeout       = 8 * time.Second
	maxResponseBytes     = 2 << 20
	maxDownloadsPerState = 100
	maxFilesPerDownload  = 50
	maxNameBytes         = 1024
)

type ErrorKind string

const (
	ErrorConfiguration  ErrorKind = "configuration"
	ErrorAuthentication ErrorKind = "authentication"
	ErrorForbidden      ErrorKind = "forbidden"
	ErrorTimeout        ErrorKind = "timeout"
	ErrorUnavailable    ErrorKind = "unavailable"
	ErrorProtocol       ErrorKind = "protocol"
)

type Error struct{ Kind ErrorKind }

func (e *Error) Error() string {
	if e == nil {
		return "aria2 request failed"
	}
	switch e.Kind {
	case ErrorAuthentication:
		return "aria2 拒绝了 RPC 请求，请检查 Token"
	case ErrorForbidden:
		return "aria2 RPC 拒绝访问"
	case ErrorTimeout:
		return "aria2 RPC 请求超时"
	case ErrorUnavailable:
		return "aria2 实例暂不可访问"
	case ErrorProtocol:
		return "aria2 返回了无法识别的 RPC 数据"
	default:
		return "aria2 配置无效"
	}
}

type File = downloadmonitor.File
type Download = downloadmonitor.Download
type Statistics = downloadmonitor.Statistics
type Snapshot = downloadmonitor.Snapshot

type Aria2Adapter struct {
	endpoint *url.URL
	secret   string
	client   *http.Client
}

// CompletedFile preserves the selected file's local path returned by aria2.
// Callers must still constrain it to their own trusted import root.
type CompletedFile struct {
	Path           string `json:"path"`
	Size           int64  `json:"size"`
	CompletedBytes int64  `json:"completed_bytes"`
}

type CompletedDownload struct {
	GID            string          `json:"gid"`
	Status         string          `json:"status"`
	TotalBytes     int64           `json:"total_bytes"`
	CompletedBytes int64           `json:"completed_bytes"`
	Files          []CompletedFile `json:"files"`
}

func NormalizeURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 {
		return "", &Error{Kind: ErrorConfiguration}
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" ||
		(parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Opaque != "" {
		return "", &Error{Kind: ErrorConfiguration}
	}
	rpcPath := parsed.Path
	if rpcPath == "" || rpcPath == "/" {
		rpcPath = "/jsonrpc"
	} else if !validRPCPath(rpcPath, parsed.RawPath) {
		return "", &Error{Kind: ErrorConfiguration}
	}
	if parsed.Port() != "" {
		port, portErr := strconv.Atoi(parsed.Port())
		if portErr != nil || port < 1 || port > 65535 {
			return "", &Error{Kind: ErrorConfiguration}
		}
	}
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	if host == "" || strings.ContainsAny(host, " \t\r\n") {
		return "", &Error{Kind: ErrorConfiguration}
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsUnspecified() || ip.IsMulticast()) {
		return "", &Error{Kind: ErrorConfiguration}
	}
	parsed.Path = rpcPath
	parsed.RawPath = ""
	parsed.ForceQuery = false
	return parsed.String(), nil
}

func validRPCPath(value, raw string) bool {
	if raw != "" || !strings.HasSuffix(value, "/jsonrpc") || strings.Contains(value, "//") || strings.Contains(value, "\\") || path.Clean(value) != value {
		return false
	}
	for _, r := range value {
		if r == '/' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' || r == '~' {
			continue
		}
		return false
	}
	return true
}

func New(endpoint, secret string) (*Aria2Adapter, error) {
	normalized, err := NormalizeURL(endpoint)
	if err != nil || hasControl(secret) || len(secret) > 4096 {
		return nil, &Error{Kind: ErrorConfiguration}
	}
	parsed, _ := url.Parse(normalized)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	client := &http.Client{
		Timeout:   defaultTimeout,
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &Aria2Adapter{endpoint: parsed, secret: secret, client: client}, nil
}

func (a *Aria2Adapter) Read(ctx context.Context) (Snapshot, error) {
	if a == nil || a.endpoint == nil || a.client == nil {
		return Snapshot{}, &Error{Kind: ErrorConfiguration}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	keys := []string{"gid", "status", "totalLength", "completedLength", "downloadSpeed", "uploadSpeed", "errorCode", "files", "numSeeders", "seeder"}
	requests := []rpcRequest{
		a.call("global", "aria2.getGlobalStat", nil),
		a.call("active", "aria2.tellActive", []any{keys}),
		a.call("waiting", "aria2.tellWaiting", []any{0, maxDownloadsPerState, keys}),
		a.call("stopped", "aria2.tellStopped", []any{0, maxDownloadsPerState, keys}),
	}
	body, err := json.Marshal(requests)
	if err != nil {
		return Snapshot{}, &Error{Kind: ErrorProtocol}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return Snapshot{}, &Error{Kind: ErrorConfiguration}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	response, err := a.client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
			return Snapshot{}, &Error{Kind: ErrorTimeout}
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return Snapshot{}, &Error{Kind: ErrorUnavailable}
		}
		return Snapshot{}, &Error{Kind: ErrorUnavailable}
	}
	if response == nil || response.Body == nil {
		return Snapshot{}, &Error{Kind: ErrorProtocol}
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized {
		return Snapshot{}, &Error{Kind: ErrorAuthentication}
	}
	if response.StatusCode == http.StatusForbidden {
		return Snapshot{}, &Error{Kind: ErrorForbidden}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return Snapshot{}, &Error{Kind: ErrorUnavailable}
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil || len(data) > maxResponseBytes {
		return Snapshot{}, &Error{Kind: ErrorProtocol}
	}
	var replies []rpcResponse
	if err := json.Unmarshal(data, &replies); err != nil || len(replies) != len(requests) {
		return Snapshot{}, &Error{Kind: ErrorProtocol}
	}
	byID := make(map[string]rpcResponse, len(replies))
	for _, reply := range replies {
		if reply.JSONRPC != "2.0" || reply.ID == "" || (reply.Result == nil) == (reply.Error == nil) {
			return Snapshot{}, &Error{Kind: ErrorProtocol}
		}
		if _, duplicate := byID[reply.ID]; duplicate {
			return Snapshot{}, &Error{Kind: ErrorProtocol}
		}
		byID[reply.ID] = reply
	}
	global, ok := byID["global"]
	if !ok || global.Error != nil {
		return Snapshot{}, mapRPCError(global.Error)
	}
	var rawGlobal map[string]string
	if err := json.Unmarshal(global.Result, &rawGlobal); err != nil || len(rawGlobal) == 0 {
		return Snapshot{}, &Error{Kind: ErrorProtocol}
	}
	downloadSpeed, validDownloadSpeed := parseNonnegativeInt64(rawGlobal["downloadSpeed"])
	uploadSpeed, validUploadSpeed := parseNonnegativeInt64(rawGlobal["uploadSpeed"])
	active, validActive := parseNonnegativeInt(rawGlobal["numActive"])
	waiting, validWaiting := parseNonnegativeInt(rawGlobal["numWaiting"])
	stopped, validStopped := parseNonnegativeInt(rawGlobal["numStopped"])
	if !validDownloadSpeed || !validUploadSpeed || !validActive || !validWaiting || !validStopped {
		return Snapshot{}, &Error{Kind: ErrorProtocol}
	}
	result := Snapshot{Downloads: make([]Download, 0, maxDownloadsPerState*2)}
	result.Statistics = Statistics{
		DownloadSpeed: downloadSpeed,
		UploadSpeed:   uploadSpeed,
		Active:        active,
		Waiting:       waiting,
		Stopped:       stopped,
	}
	for _, entry := range []struct{ id, fallbackStatus string }{{"active", "active"}, {"waiting", "waiting"}, {"stopped", "stopped"}} {
		reply, exists := byID[entry.id]
		if !exists || reply.Error != nil {
			return Snapshot{}, mapRPCError(reply.Error)
		}
		var downloads []rpcDownload
		if err := json.Unmarshal(reply.Result, &downloads); err != nil {
			return Snapshot{}, &Error{Kind: ErrorProtocol}
		}
		if len(downloads) > maxDownloadsPerState {
			return Snapshot{}, &Error{Kind: ErrorProtocol}
		}
		for _, remote := range downloads {
			item, err := convertDownload(remote, entry.fallbackStatus)
			if err != nil {
				return Snapshot{}, err
			}
			result.Downloads = append(result.Downloads, item)
		}
	}
	return result, nil
}

// InspectDownload asks aria2 for one exact GID and only returns selected file
// paths after aria2 reports status=complete. This endpoint is read-only.
func (a *Aria2Adapter) InspectDownload(ctx context.Context, gid string) (CompletedDownload, error) {
	if a == nil || a.endpoint == nil || a.client == nil || !validGID(gid) {
		return CompletedDownload{}, &Error{Kind: ErrorConfiguration}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	keys := []string{"gid", "status", "totalLength", "completedLength", "files"}
	request := a.call("inspect", "aria2.tellStatus", []any{gid, keys})
	body, err := json.Marshal(request)
	if err != nil {
		return CompletedDownload{}, &Error{Kind: ErrorProtocol}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return CompletedDownload{}, &Error{Kind: ErrorConfiguration}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	response, err := a.client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
			return CompletedDownload{}, &Error{Kind: ErrorTimeout}
		}
		return CompletedDownload{}, &Error{Kind: ErrorUnavailable}
	}
	if response == nil || response.Body == nil {
		return CompletedDownload{}, &Error{Kind: ErrorProtocol}
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized {
		return CompletedDownload{}, &Error{Kind: ErrorAuthentication}
	}
	if response.StatusCode == http.StatusForbidden {
		return CompletedDownload{}, &Error{Kind: ErrorForbidden}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return CompletedDownload{}, &Error{Kind: ErrorUnavailable}
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil || len(data) > maxResponseBytes {
		return CompletedDownload{}, &Error{Kind: ErrorProtocol}
	}
	var reply rpcResponse
	if json.Unmarshal(data, &reply) != nil || reply.JSONRPC != "2.0" || reply.ID != "inspect" || (reply.Result == nil) == (reply.Error == nil) {
		return CompletedDownload{}, &Error{Kind: ErrorProtocol}
	}
	if reply.Error != nil {
		return CompletedDownload{}, mapRPCError(reply.Error)
	}
	var remote rpcDownload
	if json.Unmarshal(reply.Result, &remote) != nil || remote.GID != gid || remote.Status != "complete" || len(remote.Files) == 0 || len(remote.Files) > maxFilesPerDownload {
		return CompletedDownload{}, &Error{Kind: ErrorProtocol}
	}
	total, okTotal := parseNonnegativeInt64(remote.TotalLength)
	completed, okCompleted := parseNonnegativeInt64(remote.CompletedLength)
	if !okTotal || !okCompleted || total != completed {
		return CompletedDownload{}, &Error{Kind: ErrorProtocol}
	}
	result := CompletedDownload{GID: gid, Status: remote.Status, TotalBytes: total, CompletedBytes: completed, Files: make([]CompletedFile, 0, len(remote.Files))}
	for _, file := range remote.Files {
		if file.Selected != "true" {
			continue
		}
		fileSize, sizeOK := parseNonnegativeInt64(file.Length)
		fileCompleted, completedOK := parseNonnegativeInt64(file.CompletedLength)
		if !sizeOK || !completedOK || fileSize != fileCompleted || file.Path == "" || len(file.Path) > 4096 || hasControl(file.Path) {
			return CompletedDownload{}, &Error{Kind: ErrorProtocol}
		}
		result.Files = append(result.Files, CompletedFile{Path: file.Path, Size: fileSize, CompletedBytes: fileCompleted})
	}
	if len(result.Files) == 0 {
		return CompletedDownload{}, &Error{Kind: ErrorProtocol}
	}
	return result, nil
}

func validGID(gid string) bool {
	if gid == "" || len(gid) > 64 {
		return false
	}
	for i := 0; i < len(gid); i++ {
		c := gid[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			return false
		}
	}
	return true
}

func (a *Aria2Adapter) call(id, method string, args []any) rpcRequest {
	params := make([]any, 0, len(args)+1)
	if a.secret != "" {
		params = append(params, "token:"+a.secret)
	}
	params = append(params, args...)
	return rpcRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params}
}

func convertDownload(remote rpcDownload, fallbackStatus string) (Download, error) {
	if remote.GID == "" || len(remote.GID) > 64 || hasControl(remote.GID) {
		return Download{}, &Error{Kind: ErrorProtocol}
	}
	status := remote.Status
	if status == "" {
		status = fallbackStatus
	}
	switch status {
	case "active", "waiting", "stopped", "paused", "complete", "error", "removed":
	default:
		return Download{}, &Error{Kind: ErrorProtocol}
	}
	totalBytes, validTotalBytes := parseNonnegativeInt64(remote.TotalLength)
	completedBytes, validCompletedBytes := parseNonnegativeInt64(remote.CompletedLength)
	downloadSpeed, validDownloadSpeed := parseNonnegativeInt64(remote.DownloadSpeed)
	uploadSpeed, validUploadSpeed := parseNonnegativeInt64(remote.UploadSpeed)
	if !validTotalBytes || !validCompletedBytes || !validDownloadSpeed || !validUploadSpeed {
		return Download{}, &Error{Kind: ErrorProtocol}
	}
	result := Download{
		GID: remote.GID, Status: status, TotalBytes: totalBytes,
		CompletedBytes: completedBytes, DownloadSpeed: downloadSpeed,
		UploadSpeed: uploadSpeed, ErrorCode: safeCode(remote.ErrorCode), Files: make([]File, 0),
	}
	fileLimit := len(remote.Files)
	if fileLimit > maxFilesPerDownload {
		fileLimit = maxFilesPerDownload
	}
	for _, remoteFile := range remote.Files[:fileLimit] {
		name := path.Base(strings.ReplaceAll(remoteFile.Path, "\\", "/"))
		if name == "." || name == "/" || name == "" {
			continue
		}
		if len(name) > maxNameBytes || hasControl(name) {
			return Download{}, &Error{Kind: ErrorProtocol}
		}
		fileTotal, validFileTotal := parseNonnegativeInt64(remoteFile.Length)
		fileCompleted, validFileCompleted := parseNonnegativeInt64(remoteFile.CompletedLength)
		if !validFileTotal || !validFileCompleted {
			return Download{}, &Error{Kind: ErrorProtocol}
		}
		file := File{Name: name, TotalBytes: fileTotal, CompletedBytes: fileCompleted, Selected: remoteFile.Selected == "true"}
		result.Files = append(result.Files, file)
		if result.Name == "" && file.Selected {
			result.Name = file.Name
		}
	}
	if result.Name == "" && len(result.Files) > 0 {
		result.Name = result.Files[0].Name
	}
	if result.Name == "" {
		result.Name = "未命名下载 " + remote.GID
	}
	if len(result.Name) > maxNameBytes {
		return Download{}, &Error{Kind: ErrorProtocol}
	}
	return result, nil
}

func mapRPCError(remote *rpcError) error {
	if remote == nil {
		return &Error{Kind: ErrorProtocol}
	}
	// The RPC error's code varies by aria2 version. Inspect the message only to
	// classify authentication failures; never include the raw message in errors.
	message := strings.ToLower(remote.Message)
	if strings.Contains(message, "auth") || strings.Contains(message, "token") || strings.Contains(message, "secret") {
		return &Error{Kind: ErrorAuthentication}
	}
	return &Error{Kind: ErrorUnavailable}
}

func parseNonnegativeInt64(value string) (int64, bool) {
	if value == "" {
		return 0, false
	}
	number, err := strconv.ParseInt(value, 10, 64)
	return number, err == nil && number >= 0
}

func parseNonnegativeInt(value string) (int, bool) {
	if value == "" {
		return 0, false
	}
	number, err := strconv.Atoi(value)
	return number, err == nil && number >= 0
}

func safeCode(value string) string {
	if len(value) > 32 || hasControl(value) {
		return ""
	}
	for _, character := range value {
		if character < '0' || character > '9' {
			return ""
		}
	}
	return value
}

func hasControl(value string) bool {
	for _, character := range value {
		if character < 0x20 || character == 0x7f {
			return true
		}
	}
	return false
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      string `json:"id"`
	Method  string `json:"method"`
	Params  []any  `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      string          `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *rpcError       `json:"error"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcDownload struct {
	GID             string    `json:"gid"`
	Status          string    `json:"status"`
	TotalLength     string    `json:"totalLength"`
	CompletedLength string    `json:"completedLength"`
	DownloadSpeed   string    `json:"downloadSpeed"`
	UploadSpeed     string    `json:"uploadSpeed"`
	ErrorCode       string    `json:"errorCode"`
	Files           []rpcFile `json:"files"`
}

type rpcFile struct {
	Path            string `json:"path"`
	Length          string `json:"length"`
	CompletedLength string `json:"completedLength"`
	Selected        string `json:"selected"`
}
