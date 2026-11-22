// Package emby implements the media server adapter for Emby.
package emby

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"avda/internal/integrations/mediaserver"
)

const (
	defaultTimeout          = 10 * time.Second
	defaultMaxResponseBytes = 2 << 20
	maxResponseBytes        = 8 << 20
	embyPrefix              = "/emby"
)

var (
	ErrInvalidConfiguration = errors.New("invalid Emby configuration")
	ErrInvalidPath          = errors.New("invalid Emby media path")
	ErrInvalidChangeType    = errors.New("invalid Emby media update type")

	safeID = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
)

type Config struct {
	URL              string
	APIKey           string
	UserID           string
	Client           *http.Client
	Timeout          time.Duration
	MaxResponseBytes int64
}

type Client struct {
	baseURL          *url.URL
	apiKey           string
	userID           string
	httpClient       *http.Client
	timeout          time.Duration
	maxResponseBytes int64
	connection       atomic.Pointer[serverConnection]
}

type serverConnection struct {
	prefix string
	id     string
}

type systemInfo struct {
	ID         string `json:"Id"`
	ServerName string `json:"ServerName"`
	Version    string `json:"Version"`
}

var (
	_ mediaserver.Adapter         = (*Client)(nil)
	_ mediaserver.ItemLinkBuilder = (*Client)(nil)
)

// New permits missing settings so AVDA can report a disconnected provider.
func New(config Config) (*Client, error) {
	config.URL = strings.TrimSpace(config.URL)
	config.APIKey = strings.TrimSpace(config.APIKey)
	config.UserID = strings.TrimSpace(config.UserID)
	if hasControl(config.APIKey) || strings.ContainsAny(config.APIKey, `"\`) ||
		(config.UserID != "" && !safeID.MatchString(config.UserID)) {
		return nil, ErrInvalidConfiguration
	}

	var base *url.URL
	if config.URL != "" {
		var err error
		base, err = url.Parse(config.URL)
		if err != nil || base.Hostname() == "" || (base.Scheme != "http" && base.Scheme != "https") ||
			base.User != nil || base.ForceQuery || base.RawQuery != "" || base.Fragment != "" {
			return nil, ErrInvalidConfiguration
		}
		base.Path = strings.TrimRight(base.Path, "/")
		base.RawPath = ""
	}

	client := http.Client{}
	if config.Client != nil {
		client = *config.Client
	}
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	if config.Timeout <= 0 {
		config.Timeout = defaultTimeout
	}
	if config.MaxResponseBytes <= 0 {
		config.MaxResponseBytes = defaultMaxResponseBytes
	}
	return &Client{
		baseURL:          base,
		apiKey:           config.APIKey,
		userID:           config.UserID,
		httpClient:       &client,
		timeout:          config.Timeout,
		maxResponseBytes: min(config.MaxResponseBytes, maxResponseBytes),
	}, nil
}

func (c *Client) Configured() bool {
	return c != nil && c.baseURL != nil && c.apiKey != ""
}

func (c *Client) ConfigStatus() string {
	switch {
	case !c.Configured():
		return "not_configured"
	case c.userID == "":
		return "user_id_missing"
	default:
		return "configured"
	}
}

func (c *Client) Health(ctx context.Context) (mediaserver.Health, error) {
	if !c.Configured() {
		return mediaserver.Health{Status: "not_configured"}, nil
	}
	info, err := c.readSystemInfo(ctx, "/System/Info")
	if err != nil {
		return mediaserver.Health{}, err
	}
	status := "connected"
	if c.userID == "" {
		status = "user_id_missing"
	}
	return mediaserver.Health{Status: status, Connected: true, ServerName: info.ServerName, Version: info.Version}, nil
}

// WebItemURL opens the Emby web app using only the item and server identifiers.
func (c *Client) WebItemURL(ctx context.Context, id string) (string, error) {
	if !c.Configured() {
		return "", mediaserver.ErrNotConfigured
	}
	if !safeID.MatchString(id) {
		return "", invalidResponse()
	}
	connection := c.connection.Load()
	if connection == nil {
		if _, err := c.readSystemInfo(ctx, "/System/Info/Public"); err != nil {
			return "", err
		}
		connection = c.connection.Load()
	}
	base := *c.baseURL
	base.Path += "/web/index.html"
	return base.String() + "#!/item?id=" + url.QueryEscape(id) + "&serverId=" + url.QueryEscape(connection.id), nil
}

func (c *Client) readSystemInfo(ctx context.Context, endpoint string) (systemInfo, error) {
	if connection := c.connection.Load(); connection != nil {
		return c.systemInfoAt(ctx, connection.prefix, endpoint)
	}
	info, err := c.systemInfoAt(ctx, "", endpoint)
	if err != nil && !strings.HasSuffix(c.baseURL.Path, embyPrefix) &&
		(missingRoute(err) || mediaserver.IsKind(err, mediaserver.ErrorInvalidResponse)) {
		return c.systemInfoAt(ctx, embyPrefix, endpoint)
	}
	return info, err
}

func (c *Client) systemInfoAt(ctx context.Context, prefix, endpoint string) (systemInfo, error) {
	var info systemInfo
	if err := c.jsonAt(ctx, http.MethodGet, prefix+endpoint, nil, nil, &info); err != nil {
		return systemInfo{}, err
	}
	if !safeID.MatchString(info.ID) {
		return systemInfo{}, invalidResponse()
	}
	c.connection.Store(&serverConnection{prefix: prefix, id: info.ID})
	return info, nil
}

// Resolve the API prefix with a read before issuing a mutation. HTTP errors
// from the mutation itself are returned directly to the caller.
func (c *Client) apiPrefix(ctx context.Context) (string, error) {
	if connection := c.connection.Load(); connection != nil {
		return connection.prefix, nil
	}
	if strings.HasSuffix(c.baseURL.Path, embyPrefix) {
		return "", nil
	}
	if _, err := c.readSystemInfo(ctx, "/System/Info/Public"); err != nil {
		return "", err
	}
	return c.connection.Load().prefix, nil
}

func (c *Client) jsonRequest(ctx context.Context, method, endpoint string, query url.Values, body, destination any) error {
	prefix, err := c.apiPrefix(ctx)
	if err != nil {
		return err
	}
	return c.jsonAt(ctx, method, prefix+endpoint, query, body, destination)
}

func (c *Client) jsonAt(ctx context.Context, method, endpoint string, query url.Values, body, destination any) error {
	data, err := c.request(ctx, method, endpoint, query, body, "application/json")
	if err != nil {
		return err
	}
	if destination != nil && json.Unmarshal(data, destination) != nil {
		return invalidResponse()
	}
	return nil
}

func (c *Client) request(ctx context.Context, method, endpoint string, query url.Values, body any, accept string) ([]byte, error) {
	if ctx == nil {
		return nil, &mediaserver.Error{Kind: mediaserver.ErrorRequest}
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	target := *c.baseURL
	target.Path += endpoint
	target.RawQuery = query.Encode()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, &mediaserver.Error{Kind: mediaserver.ErrorRequest}
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), reader)
	if err != nil {
		return nil, &mediaserver.Error{Kind: mediaserver.ErrorRequest}
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "AVDA/0.1")
	req.Header.Set("X-Emby-Token", c.apiKey)
	req.Header.Set("Authorization", `MediaBrowser Client="AVDA", Device="AVDA server", DeviceId="avda", Version="0.1", Token="`+c.apiKey+`"`)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := c.httpClient.Do(req)
	if err != nil {
		return nil, transportError(ctx, err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, statusError(response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, c.maxResponseBytes+1))
	if err != nil {
		return nil, transportError(ctx, err)
	}
	if int64(len(data)) > c.maxResponseBytes {
		return nil, &mediaserver.Error{Kind: mediaserver.ErrorResponseTooLarge}
	}
	return data, nil
}

func transportError(ctx context.Context, err error) error {
	kind := mediaserver.ErrorUnavailable
	switch {
	case errors.Is(ctx.Err(), context.Canceled), errors.Is(err, context.Canceled):
		kind = mediaserver.ErrorCancelled
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		kind = mediaserver.ErrorTimeout
	}
	return &mediaserver.Error{Kind: kind}
}

func statusError(status int) error {
	kind := mediaserver.ErrorRequest
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		kind = mediaserver.ErrorAuthentication
	case status == http.StatusTooManyRequests:
		kind = mediaserver.ErrorRateLimited
	case status >= http.StatusInternalServerError:
		kind = mediaserver.ErrorUnavailable
	}
	return &mediaserver.Error{Kind: kind, StatusCode: status}
}

func missingRoute(err error) bool {
	var remote *mediaserver.Error
	return errors.As(err, &remote) && (remote.StatusCode == http.StatusNotFound || remote.StatusCode == http.StatusMethodNotAllowed)
}

func invalidResponse() error {
	return &mediaserver.Error{Kind: mediaserver.ErrorInvalidResponse}
}

func hasControl(value string) bool {
	for _, char := range value {
		if char < 0x20 || char == 0x7f {
			return true
		}
	}
	return false
}
