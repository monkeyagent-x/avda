// Package chromium provides the persistent, AVDA-owned Chromium implementation
// of javdb.InteractiveBrowserSession. It never exports browser cookies to Go.
package chromium

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"avda/internal/integrations/javdb"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"
)

const (
	javDBOrigin              = "https://javdb.com"
	profileMarkerName        = ".avda-javdb-profile"
	profileLockName          = ".avda-javdb.lock"
	profileMarkerContents    = "avda-javdb-profile-v1\n"
	defaultStartupTimeout    = 45 * time.Second
	maxStartupTimeout        = 2 * time.Minute
	defaultRequestTimeout    = 30 * time.Second
	maxRequestBodyBytes      = 1 << 20
	maxResponseBodyBytes     = 1 << 20
	maxScreenshotBytes       = 8 << 20
	maxURLBytes              = 4096
	maxHeaderValueBytes      = 4096
	maxBrowserInputTextBytes = 4096
)

var (
	ErrInvalidConfig         = errors.New("invalid JavDB Chromium configuration")
	ErrProfileInUse          = errors.New("JavDB Chromium profile is already in use")
	ErrProfileNotOwned       = errors.New("profile directory is not an AVDA-owned JavDB profile")
	ErrBrowserUnavailable    = errors.New("JavDB Chromium is unavailable")
	ErrBrowserClosed         = errors.New("JavDB Chromium session is closed")
	ErrUnsupportedURL        = errors.New("JavDB Chromium only accepts HTTPS JavDB URLs")
	ErrUnsupportedMethod     = errors.New("JavDB Chromium only accepts GET and POST requests")
	ErrRequestTooLarge       = errors.New("JavDB Chromium request body is too large")
	ErrResponseTooLarge      = errors.New("JavDB Chromium response body is too large")
	ErrUnsupportedHeader     = errors.New("JavDB Chromium request contains an unsupported header")
	ErrUnsupportedInput      = errors.New("unsupported JavDB browser input")
	ErrRedirectUninspectable = errors.New("JavDB redirected the browser request without an inspectable response")
)

// Config describes one dedicated Chromium installation and profile. ProfileDir
// must be a new, empty AVDA-owned directory on first use; Open refuses to
// adopt an existing non-empty browser profile. Leave ExecutablePath empty to
// use chromedp's system Chromium discovery.
//
// DebuggerURL selects an already running Chromium, such as the Docker sidecar
// listening on http://127.0.0.1:9222. In that mode Open only attaches, and
// Close disconnects without stopping the browser process. ProfileDir is unused.
type Config struct {
	ExecutablePath string
	ProfileDir     string
	DebuggerURL    string
	ViewportWidth  int
	ViewportHeight int
	StartupTimeout time.Duration
}

// Open starts a headless Chromium process with a persistent, AVDA-only profile
// and an OS-level nonblocking profile lock. It opens only about:blank; callers
// explicitly navigate to JavDB after the user starts login or restores a saved
// session. The browser does not expose a CDP TCP port; chromedp uses its local
// debugging pipe. The process must run as a non-root user so Chromium's sandbox
// remains enabled.
func Open(ctx context.Context, cfg Config) (javdb.InteractiveBrowserSession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.DebuggerURL) != "" {
		return openRemote(ctx, cfg)
	}
	cfg, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}
	if os.Getuid() == 0 || os.Geteuid() == 0 {
		// chromedp automatically adds --no-sandbox when started as root. Reject
		// that configuration instead of silently weakening Chromium isolation.
		return nil, ErrInvalidConfig
	}

	lease, err := acquireProfile(cfg.ProfileDir)
	if err != nil {
		return nil, err
	}
	cleanupLease := true
	defer func() {
		if cleanupLease {
			_ = lease.Close()
		}
	}()

	allocatorOptions := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	allocatorOptions = append(allocatorOptions,
		chromedp.UserDataDir(lease.dir),
		chromedp.WindowSize(cfg.ViewportWidth, cfg.ViewportHeight),
		chromedp.WSURLReadTimeout(cfg.StartupTimeout),
	)
	if cfg.ExecutablePath != "" {
		allocatorOptions = append(allocatorOptions, chromedp.ExecPath(cfg.ExecutablePath))
	}
	allocatorCtx, allocatorCancel := chromedp.NewExecAllocator(context.Background(), allocatorOptions...)
	loginCtx, loginCancel := chromedp.NewContext(allocatorCtx)
	cleanupBrowser := func() {
		loginCancel()
		allocatorCancel()
	}

	// The first chromedp.Run must use the long-lived context: the allocator binds
	// the Chromium process lifetime to the context used for initial allocation.
	// A goroutine/select still lets Open honor its caller's startup cancellation.
	started := make(chan error, 1)
	go func() {
		_, runErr := chromedp.Run(loginCtx, chromedp.Navigate("about:blank"))
		started <- runErr
	}()
	select {
	case err = <-started:
		if err != nil {
			cleanupBrowser()
			return nil, ErrBrowserUnavailable
		}
	case <-ctx.Done():
		cleanupBrowser()
		<-started
		return nil, ctx.Err()
	case <-time.After(cfg.StartupTimeout):
		cleanupBrowser()
		<-started
		return nil, ErrBrowserUnavailable
	}
	if err = ctx.Err(); err != nil {
		cleanupBrowser()
		return nil, err
	}

	controller := &chromedpController{
		loginCtx:        loginCtx,
		loginCancel:     loginCancel,
		allocatorCancel: allocatorCancel,
		startupTimeout:  cfg.StartupTimeout,
		requestTimeout:  defaultRequestTimeout,
		width:           cfg.ViewportWidth,
		height:          cfg.ViewportHeight,
	}
	if err = ctx.Err(); err != nil {
		_ = controller.Close()
		return nil, err
	}
	cleanupLease = false
	return &Session{controller: controller, profile: lease}, nil
}

// Session implements javdb.InteractiveBrowserSession and javdb.BrowserSession.
// Its profile lock is retained until Close completes the Chromium shutdown.
type Session struct {
	mu         sync.Mutex
	closed     bool
	controller browserController
	profile    *profileLease
}

var _ javdb.InteractiveBrowserSession = (*Session)(nil)

func (s *Session) NavigateLogin(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrBrowserClosed
	}
	return s.controller.NavigateLogin(ctx)
}

func (s *Session) Screenshot(ctx context.Context) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrBrowserClosed
	}
	return s.controller.Screenshot(ctx)
}

func (s *Session) Input(ctx context.Context, action javdb.BrowserInput) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrBrowserClosed
	}
	return s.controller.Input(ctx, action)
}

// RoundTrip runs an authenticated fetch inside the dedicated Chromium profile.
// Browser cookies and browser-managed headers remain inside Chromium. Only
// GET/POST requests to an HTTPS JavDB host are accepted.
func (s *Session) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil || !allowedJavDBURL(req.URL) || len(req.URL.String()) > maxURLBytes {
		return nil, ErrUnsupportedURL
	}
	if req.Host != "" && !strings.EqualFold(req.Host, req.URL.Host) {
		return nil, ErrUnsupportedURL
	}
	if req.Method != http.MethodGet && req.Method != http.MethodPost {
		return nil, ErrUnsupportedMethod
	}
	ctx := req.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	body, err := readRequestBody(req)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(body)

	headers, err := browserRequestHeaders(req.Header)
	if err != nil {
		return nil, err
	}
	referer, err := safeJavDBReferrer(req)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrBrowserClosed
	}
	result, err := s.controller.Fetch(ctx, fetchRequest{
		URL:        req.URL.String(),
		Method:     req.Method,
		Headers:    headers,
		Referrer:   referer,
		BodyBase64: base64.StdEncoding.EncodeToString(body),
	})
	if err != nil {
		return nil, err
	}
	if result.Redirected {
		return nil, ErrRedirectUninspectable
	}
	if result.TooLarge {
		return nil, ErrResponseTooLarge
	}
	if result.StatusCode < 100 || result.StatusCode > 599 {
		return nil, ErrBrowserUnavailable
	}
	responseBody, err := base64.StdEncoding.DecodeString(result.BodyBase64)
	if err != nil || len(responseBody) > maxResponseBodyBytes {
		zeroBytes(responseBody)
		return nil, ErrResponseTooLarge
	}
	responseHeaders := make(http.Header)
	if len(result.Headers) > 128 {
		zeroBytes(responseBody)
		return nil, ErrBrowserUnavailable
	}
	for _, header := range result.Headers {
		if len(header) != 2 || len(header[0]) > 256 || len(header[1]) > maxHeaderValueBytes || strings.ContainsAny(header[1], "\r\n\x00") {
			zeroBytes(responseBody)
			return nil, ErrBrowserUnavailable
		}
		name := http.CanonicalHeaderKey(header[0])
		if name == "Set-Cookie" || name == "Set-Cookie2" {
			continue
		}
		responseHeaders.Add(name, header[1])
	}
	// Use a standard reason phrase instead of reflecting a server-controlled
	// status line into net/http's response object.
	statusText := http.StatusText(result.StatusCode)
	return &http.Response{
		Status:        fmt.Sprintf("%d %s", result.StatusCode, statusText),
		StatusCode:    result.StatusCode,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        responseHeaders,
		Body:          io.NopCloser(bytes.NewReader(responseBody)),
		ContentLength: int64(len(responseBody)),
		Request:       req,
	}, nil
}

func (s *Session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	var closeErr error
	if s.controller != nil {
		closeErr = s.controller.Close()
	}
	if s.profile != nil {
		if err := s.profile.Close(); closeErr == nil {
			closeErr = err
		}
	}
	return closeErr
}

func normalizeConfig(cfg Config) (Config, error) {
	cfg, err := normalizeWindow(cfg)
	if err != nil {
		return Config{}, err
	}
	if strings.TrimSpace(cfg.ProfileDir) == "" {
		return Config{}, ErrInvalidConfig
	}
	profile, err := filepath.Abs(filepath.Clean(cfg.ProfileDir))
	if err != nil {
		return Config{}, ErrInvalidConfig
	}
	cfg.ProfileDir = profile
	return cfg, nil
}

func normalizeWindow(cfg Config) (Config, error) {
	if cfg.StartupTimeout == 0 {
		cfg.StartupTimeout = defaultStartupTimeout
	}
	if cfg.StartupTimeout < time.Second || cfg.StartupTimeout > maxStartupTimeout {
		return Config{}, ErrInvalidConfig
	}
	if cfg.ViewportWidth == 0 {
		cfg.ViewportWidth = 1280
	}
	if cfg.ViewportHeight == 0 {
		cfg.ViewportHeight = 900
	}
	if cfg.ViewportWidth < 320 || cfg.ViewportWidth > 3840 || cfg.ViewportHeight < 240 || cfg.ViewportHeight > 2160 {
		return Config{}, ErrInvalidConfig
	}
	return cfg, nil
}

func normalizeDebuggerURL(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", ErrInvalidConfig
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", ErrInvalidConfig
	}
	return parsed.String(), nil
}

func openRemote(ctx context.Context, cfg Config) (javdb.InteractiveBrowserSession, error) {
	cfg, err := normalizeWindow(cfg)
	if err != nil {
		return nil, err
	}
	debuggerURL, err := normalizeDebuggerURL(cfg.DebuggerURL)
	if err != nil {
		return nil, err
	}
	allocatorCtx, allocatorCancel := remote.NewAllocator(context.Background(), debuggerURL)
	loginCtx, loginCancel := chromedp.NewContext(allocatorCtx)
	cleanupBrowser := func() {
		loginCancel()
		allocatorCancel()
	}
	started := make(chan error, 1)
	go func() {
		_, runErr := chromedp.Run(loginCtx, chromedp.Navigate("about:blank"))
		started <- runErr
	}()
	select {
	case err = <-started:
		if err != nil {
			cleanupBrowser()
			return nil, ErrBrowserUnavailable
		}
	case <-ctx.Done():
		cleanupBrowser()
		<-started
		return nil, ctx.Err()
	case <-time.After(cfg.StartupTimeout):
		cleanupBrowser()
		<-started
		return nil, ErrBrowserUnavailable
	}
	if err = ctx.Err(); err != nil {
		cleanupBrowser()
		return nil, err
	}
	return &Session{controller: &chromedpController{
		loginCtx:        loginCtx,
		loginCancel:     loginCancel,
		allocatorCancel: allocatorCancel,
		startupTimeout:  cfg.StartupTimeout,
		requestTimeout:  defaultRequestTimeout,
		width:           cfg.ViewportWidth,
		height:          cfg.ViewportHeight,
	}}, nil
}

func allowedJavDBURL(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.Fragment != "" {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host != "javdb.com" && !strings.HasSuffix(host, ".javdb.com") {
		return false
	}
	port := u.Port()
	return port == "" || port == "443"
}

func safeJavDBReferrer(req *http.Request) (string, error) {
	if req == nil || req.URL == nil || strings.TrimSpace(req.Header.Get("Referer")) == "" {
		return "", nil
	}
	referrer, err := url.Parse(strings.TrimSpace(req.Header.Get("Referer")))
	if err != nil || !allowedJavDBURL(referrer) || !strings.EqualFold(referrer.Host, req.URL.Host) ||
		referrer.RawQuery != "" || referrer.ForceQuery || referrer.Fragment != "" || referrer.RawFragment != "" {
		return "", ErrUnsupportedURL
	}
	return referrer.String(), nil
}

func readRequestBody(req *http.Request) ([]byte, error) {
	if req.Body == nil || req.Body == http.NoBody {
		return nil, nil
	}
	defer req.Body.Close()
	body, err := io.ReadAll(io.LimitReader(req.Body, maxRequestBodyBytes+1))
	if err != nil {
		zeroBytes(body)
		if req.Context() != nil && req.Context().Err() != nil {
			return nil, req.Context().Err()
		}
		return nil, ErrBrowserUnavailable
	}
	if len(body) > maxRequestBodyBytes {
		zeroBytes(body)
		return nil, ErrRequestTooLarge
	}
	if req.Method == http.MethodGet && len(body) != 0 {
		zeroBytes(body)
		return nil, ErrUnsupportedMethod
	}
	return body, nil
}

func browserRequestHeaders(source http.Header) (map[string]string, error) {
	allowed := map[string]string{
		"accept":           "Accept",
		"content-type":     "Content-Type",
		"x-requested-with": "X-Requested-With",
		"x-csrf-token":     "X-CSRF-Token",
	}
	result := make(map[string]string)
	for name, values := range source {
		lower := strings.ToLower(name)
		canonical := allowed[lower]
		if canonical == "" {
			switch lower {
			case "user-agent", "origin", "referer", "content-length", "accept-encoding", "connection":
				// These values are owned by Chromium/the page context.
				continue
			default:
				// In particular, never copy Cookie or Authorization values into Go's
				// page-evaluation payload.
				return nil, ErrUnsupportedHeader
			}
		}
		if len(values) > 1 {
			return nil, ErrUnsupportedHeader
		}
		if len(values) == 1 {
			if len(values[0]) > maxHeaderValueBytes || strings.ContainsAny(values[0], "\r\n") {
				return nil, ErrUnsupportedHeader
			}
			result[canonical] = values[0]
		}
	}
	return result, nil
}

func zeroBytes(value []byte) {
	for i := range value {
		value[i] = 0
	}
}

type fetchRequest struct {
	URL        string            `json:"url"`
	Method     string            `json:"method"`
	Headers    map[string]string `json:"headers"`
	Referrer   string            `json:"referrer,omitempty"`
	BodyBase64 string            `json:"body_base64"`
}

type fetchResult struct {
	StatusCode int         `json:"status"`
	StatusText string      `json:"status_text"`
	Redirected bool        `json:"redirected"`
	TooLarge   bool        `json:"too_large"`
	BodyBase64 string      `json:"body_base64"`
	Headers    [][2]string `json:"headers"`
}

type browserController interface {
	NavigateLogin(context.Context) error
	Screenshot(context.Context) ([]byte, error)
	Input(context.Context, javdb.BrowserInput) error
	Fetch(context.Context, fetchRequest) (fetchResult, error)
	Close() error
}

type chromedpController struct {
	loginCtx        context.Context
	loginCancel     context.CancelFunc
	allocatorCancel context.CancelFunc
	startupTimeout  time.Duration
	requestTimeout  time.Duration
	width           int
	height          int
	closeOnce       sync.Once
	closeErr        error
}

func (c *chromedpController) NavigateLogin(ctx context.Context) error {
	return c.run(ctx, c.loginCtx, c.startupTimeout, chromedp.Navigate(javDBOrigin+"/"))
}

func (c *chromedpController) assertLoginOrigin(ctx context.Context) error {
	origin, err := runEval[string](c.loginCtx, ctx, c.requestTimeout, "location.origin")
	if err != nil {
		return err
	}
	u, err := url.Parse(origin)
	if err != nil || !allowedJavDBURL(u) || u.Path != "" || u.RawQuery != "" {
		return ErrUnsupportedURL
	}
	return nil
}

func (c *chromedpController) Screenshot(ctx context.Context) ([]byte, error) {
	if err := c.assertLoginOrigin(ctx); err != nil {
		return nil, err
	}
	quality := int64(75)
	result, err := runAction(c.loginCtx, ctx, c.requestTimeout, func(actionCtx context.Context, _ *chromedp.Target) (page.CaptureScreenshotResult, error) {
		return chromedp.Call(actionCtx, page.CaptureScreenshot, page.CaptureScreenshotParams{
			Format:  page.CaptureScreenshotFormatJpeg,
			Quality: &quality,
		})
	})
	if err != nil {
		return nil, err
	}
	if len(result.Data) == 0 || len(result.Data) > maxScreenshotBytes {
		return nil, ErrResponseTooLarge
	}
	return result.Data, nil
}

func (c *chromedpController) Input(ctx context.Context, action javdb.BrowserInput) error {
	if err := validateInput(action, c.width, c.height); err != nil {
		return err
	}
	if err := c.assertLoginOrigin(ctx); err != nil {
		return err
	}
	operationCtx, cancel := operationContext(c.loginCtx, ctx, c.requestTimeout)
	defer cancel()
	switch action.Type {
	case "click":
		if err := cdpDo(operationCtx, func(ctx context.Context) error {
			_, err := chromedp.Call(ctx, input.DispatchMouseEvent, input.DispatchMouseEventParams{
				Type: input.DispatchMouseEventTypeMouseMoved, X: action.X, Y: action.Y,
			})
			return err
		}); err != nil {
			return ErrBrowserUnavailable
		}
		if err := cdpDo(operationCtx, func(ctx context.Context) error {
			_, err := chromedp.Call(ctx, input.DispatchMouseEvent, input.DispatchMouseEventParams{
				Type: input.DispatchMouseEventTypeMousePressed, X: action.X, Y: action.Y,
				Button: input.MouseButtonLeft, Buttons: 1, ClickCount: 1,
			})
			return err
		}); err != nil {
			return ErrBrowserUnavailable
		}
		if err := cdpDo(operationCtx, func(ctx context.Context) error {
			_, err := chromedp.Call(ctx, input.DispatchMouseEvent, input.DispatchMouseEventParams{
				Type: input.DispatchMouseEventTypeMouseReleased, X: action.X, Y: action.Y,
				Button: input.MouseButtonLeft, ClickCount: 1,
			})
			return err
		}); err != nil {
			return ErrBrowserUnavailable
		}
		return nil
	case "scroll":
		_, err := chromedp.Run(operationCtx, func(ctx context.Context, _ *chromedp.Target) (chromedp.Void, error) {
			_, callErr := chromedp.Call(ctx, input.DispatchMouseEvent, input.DispatchMouseEventParams{
				Type: input.DispatchMouseEventTypeMouseWheel,
				X:    float64(c.width) / 2, Y: float64(c.height) / 2, DeltaY: action.Y,
			})
			return chromedp.Void{}, callErr
		})
		if err != nil {
			return ErrBrowserUnavailable
		}
		return nil
	case "text":
		if err := cdpDo(operationCtx, func(ctx context.Context) error {
			_, err := chromedp.Call(ctx, input.InsertText, input.InsertTextParams{Text: action.Text})
			return err
		}); err != nil {
			return ErrBrowserUnavailable
		}
		return nil
	case "key":
		key, code, virtualKeyCode, err := keyMapping(action.Key)
		if err != nil {
			return err
		}
		for _, kind := range []input.DispatchKeyEventType{input.DispatchKeyEventTypeKeyDown, input.DispatchKeyEventTypeKeyUp} {
			if err := cdpDo(operationCtx, func(ctx context.Context) error {
				_, err := chromedp.Call(ctx, input.DispatchKeyEvent, input.DispatchKeyEventParams{
					Type: kind, Key: key, Code: code, WindowsVirtualKeyCode: virtualKeyCode,
				})
				return err
			}); err != nil {
				return ErrBrowserUnavailable
			}
		}
		return nil
	default:
		return ErrUnsupportedInput
	}
}

func (c *chromedpController) Fetch(ctx context.Context, request fetchRequest) (fetchResult, error) {
	started := time.Now()
	stage := "validate"
	defer func() {
		log.Printf("JavDB Chromium fetch stage=%s elapsed=%s", stage, time.Since(started).Round(time.Millisecond))
	}()
	parsed, err := url.Parse(request.URL)
	if err != nil || !allowedJavDBURL(parsed) {
		return fetchResult{}, ErrUnsupportedURL
	}
	origin := "https://" + strings.ToLower(parsed.Hostname())
	// Execute the same-origin request in the initialized login target. A second
	// target created from this context can navigate yet fail to service its first
	// Runtime evaluation on some Chromium builds.
	current, err := runEval[string](c.loginCtx, ctx, c.requestTimeout, "location.origin")
	if err != nil {
		stage = "initial_origin_error"
		return fetchResult{}, err
	}
	if current != origin {
		stage = "navigate_origin"
		if err := c.run(ctx, c.loginCtx, c.startupTimeout, chromedp.Navigate(origin+"/")); err != nil {
			stage = "navigate_origin_error"
			return fetchResult{}, err
		}
		stage = "verify_origin"
		current, err = runEval[string](c.loginCtx, ctx, c.requestTimeout, "location.origin")
		if err != nil {
			stage = "verify_origin_error"
			return fetchResult{}, err
		}
		if current != origin {
			stage = "origin_mismatch"
			return fetchResult{}, ErrUnsupportedURL
		}
	}
	if ctx != nil && ctx.Err() != nil {
		return fetchResult{}, ctx.Err()
	}
	expression, err := buildFetchExpression(request)
	if err != nil {
		stage = "build_fetch_error"
		return fetchResult{}, ErrBrowserUnavailable
	}
	stage = "fetch_request"
	result, err := runEval[fetchResult](c.loginCtx, ctx, c.requestTimeout, expression, chromedp.EvalAwaitPromise)
	if err != nil {
		stage = "fetch_request_error"
		return fetchResult{}, err
	}
	stage = fmt.Sprintf("fetch_status_%d", result.StatusCode)
	return result, nil
}

func buildFetchExpression(request fetchRequest) (string, error) {
	encoded, err := json.Marshal(request)
	if err != nil {
		return "", err
	}
	// The request data is JSON-encoded, never interpolated into JavaScript source
	// as raw user-controlled text. fetch stays on the already validated origin.
	return `(async()=>{
const a=` + string(encoded) + `;
const raw=atob(a.body_base64);
const body=a.method === "GET" || raw.length === 0 ? undefined : Uint8Array.from(raw, c=>c.charCodeAt(0));
const init={method:a.method,headers:a.headers,body,credentials:"include",cache:"no-store",redirect:"manual"};if(a.referrer)init.referrer=a.referrer;
const r=await fetch(a.url,init);
if(r.type === "opaqueredirect") return {status:0,status_text:"",redirected:true,body_base64:"",headers:[]};
const reader=r.body ? r.body.getReader() : null;
const chunks=[]; let size=0;
if(reader){for(;;){const part=await reader.read();if(part.done)break;size+=part.value.byteLength;if(size>` + fmt.Sprint(maxResponseBodyBytes) + `){await reader.cancel();return {status:r.status,status_text:r.statusText,redirected:false,too_large:true,body_base64:"",headers:[]};}chunks.push(part.value);}}
const all=new Uint8Array(size);let offset=0;for(const chunk of chunks){all.set(chunk,offset);offset+=chunk.byteLength;}
let binary="";for(let i=0;i<all.length;i+=0x8000)binary+=String.fromCharCode(...all.subarray(i,Math.min(i+0x8000,all.length)));
return {status:r.status,status_text:r.statusText,redirected:false,too_large:false,body_base64:btoa(binary),headers:Array.from(r.headers.entries()).filter(([n])=>n.toLowerCase()!=="set-cookie"&&n.toLowerCase()!=="set-cookie2")};
})()`, nil
}

func (c *chromedpController) run(ctx context.Context, base context.Context, timeout time.Duration, action chromedp.Action[chromedp.Void]) error {
	_, err := runAction(base, ctx, timeout, action)
	return err
}

func (c *chromedpController) Close() error {
	c.closeOnce.Do(func() {
		if c.loginCtx != nil {
			// chromedp.Cancel needs the browser context values as well as a
			// deadline, so derive the bounded shutdown context from loginCtx.
			closeCtx, cancel := context.WithTimeout(c.loginCtx, 8*time.Second)
			c.closeErr = chromedp.Cancel(closeCtx)
			cancel()
		}
		if c.loginCancel != nil {
			c.loginCancel()
		}
		if c.allocatorCancel != nil {
			c.allocatorCancel()
		}
	})
	return c.closeErr
}

func runEval[T any](base, caller context.Context, timeout time.Duration, expression string, opts ...chromedp.EvaluateOption) (T, error) {
	return runAction(base, caller, timeout, chromedp.Evaluate[T](expression, opts...))
}

func runAction[T any](base, caller context.Context, timeout time.Duration, action chromedp.Action[T]) (T, error) {
	operationCtx, cancel := operationContext(base, caller, timeout)
	defer cancel()
	value, err := chromedp.Run(operationCtx, action)
	if err != nil {
		var zero T
		if caller != nil && caller.Err() != nil {
			return zero, caller.Err()
		}
		if operationCtx.Err() != nil {
			return zero, operationCtx.Err()
		}
		return zero, ErrBrowserUnavailable
	}
	return value, nil
}

func cdpDo(ctx context.Context, call func(context.Context) error) error {
	_, err := chromedp.Run(ctx, func(actionCtx context.Context, _ *chromedp.Target) (chromedp.Void, error) {
		return chromedp.Void{}, call(actionCtx)
	})
	return err
}

func operationContext(base, caller context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if base == nil {
		base = context.Background()
	}
	if caller == nil {
		caller = context.Background()
	}
	ctx, cancel := context.WithTimeout(base, timeout)
	stop := context.AfterFunc(caller, cancel)
	return ctx, func() { stop(); cancel() }
}

func validateInput(action javdb.BrowserInput, width, height int) error {
	switch action.Type {
	case "click":
		if math.IsNaN(action.X) || math.IsNaN(action.Y) || math.IsInf(action.X, 0) || math.IsInf(action.Y, 0) || action.X < 0 || action.Y < 0 || action.X >= float64(width) || action.Y >= float64(height) {
			return ErrUnsupportedInput
		}
	case "scroll":
		if math.IsNaN(action.Y) || math.IsInf(action.Y, 0) || action.Y < -2000 || action.Y > 2000 {
			return ErrUnsupportedInput
		}
	case "text":
		if action.Text == "" || len(action.Text) > maxBrowserInputTextBytes || action.Key != "" {
			return ErrUnsupportedInput
		}
	case "key":
		if action.Text != "" || len(action.Key) > 24 {
			return ErrUnsupportedInput
		}
		if _, _, _, err := keyMapping(action.Key); err != nil {
			return err
		}
	default:
		return ErrUnsupportedInput
	}
	return nil
}

func keyMapping(value string) (string, string, int64, error) {
	known := map[string]struct {
		key, code      string
		virtualKeyCode int64
	}{
		"Enter": {"Enter", "Enter", 13}, "Tab": {"Tab", "Tab", 9}, "Backspace": {"Backspace", "Backspace", 8},
		"Delete": {"Delete", "Delete", 46}, "Escape": {"Escape", "Escape", 27}, "ArrowUp": {"ArrowUp", "ArrowUp", 38},
		"ArrowDown": {"ArrowDown", "ArrowDown", 40}, "ArrowLeft": {"ArrowLeft", "ArrowLeft", 37}, "ArrowRight": {"ArrowRight", "ArrowRight", 39},
		"Home": {"Home", "Home", 36}, "End": {"End", "End", 35}, "PageUp": {"PageUp", "PageUp", 33}, "PageDown": {"PageDown", "PageDown", 34},
		"Space": {" ", "Space", 32},
	}
	if pair, ok := known[value]; ok {
		return pair.key, pair.code, pair.virtualKeyCode, nil
	}
	if len(value) == 1 && (value[0] >= 'a' && value[0] <= 'z' || value[0] >= 'A' && value[0] <= 'Z' || value[0] >= '0' && value[0] <= '9') {
		code := "Key" + strings.ToUpper(value)
		virtualKeyCode := int64(strings.ToUpper(value)[0])
		if value[0] >= '0' && value[0] <= '9' {
			code = "Digit" + value
			virtualKeyCode = int64(value[0])
		}
		return value, code, virtualKeyCode, nil
	}
	return "", "", 0, ErrUnsupportedInput
}
