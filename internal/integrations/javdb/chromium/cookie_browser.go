package chromium

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"
)

// NewDebuggerTransport attaches to an already running Chromium debugger.
// Cookie requests no longer use it. Close only detaches and leaves the browser
// process running.
func NewDebuggerTransport(debuggerURL string) (http.RoundTripper, func(), error) {
	debuggerURL = strings.TrimSpace(debuggerURL)
	if debuggerURL == "" || strings.ContainsAny(debuggerURL, "\r\n") {
		return nil, nil, ErrInvalidConfig
	}
	transport := &debuggerTransport{debuggerURL: debuggerURL}
	if err := transport.dial(); err != nil {
		return nil, nil, err
	}
	return transport, transport.Close, nil
}

type debuggerTransport struct {
	mu          sync.Mutex
	debuggerURL string
	ctx         context.Context
	cancel      context.CancelFunc
	originReady bool
}

func (t *debuggerTransport) Close() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closeLocked()
}

func (t *debuggerTransport) closeLocked() {
	if t.cancel != nil {
		t.cancel()
		t.cancel = nil
	}
	t.ctx = nil
	t.originReady = false
}

func (t *debuggerTransport) dial() error {
	t.closeLocked()
	allocCtx, allocCancel := remote.NewAllocator(context.Background(), t.debuggerURL)
	ctx, cancel := chromedp.NewContext(allocCtx)
	if err := chromedp.Do(ctx, chromedp.Navigate("about:blank")); err != nil {
		cancel()
		allocCancel()
		return ErrBrowserUnavailable
	}
	t.ctx = ctx
	t.cancel = func() {
		cancel()
		allocCancel()
	}
	t.originReady = false
	return nil
}

func (t *debuggerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil || !allowedJavDBURL(req.URL) || len(req.URL.String()) > maxURLBytes {
		return nil, ErrUnsupportedURL
	}
	if req.Host != "" && !strings.EqualFold(req.Host, req.URL.Host) {
		return nil, ErrUnsupportedURL
	}
	if req.Method != http.MethodGet && req.Method != http.MethodPost {
		return nil, ErrUnsupportedMethod
	}
	if req.Context() != nil && req.Context().Err() != nil {
		return nil, req.Context().Err()
	}
	body, err := readRequestBody(req)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(body)

	t.mu.Lock()
	defer t.mu.Unlock()
	response, err := t.roundTripLocked(req, body)
	if err == nil {
		return response, nil
	}
	if req.Context() != nil && req.Context().Err() != nil {
		return nil, req.Context().Err()
	}
	// A failed POST may already have reached JavDB. Only a safe read is retried
	// after attaching to the browser again.
	if req.Method != http.MethodGet {
		return nil, err
	}
	if dialErr := t.dial(); dialErr != nil {
		return nil, err
	}
	return t.roundTripLocked(req, body)
}

func (t *debuggerTransport) roundTripLocked(req *http.Request, body []byte) (*http.Response, error) {
	if t.ctx == nil {
		if err := t.dial(); err != nil {
			return nil, err
		}
	}
	actionCtx, cancel := context.WithTimeout(t.ctx, 45*time.Second)
	defer cancel()
	if req.Context() != nil {
		var stop context.CancelFunc
		actionCtx, stop = context.WithCancel(actionCtx)
		defer stop()
		go func() {
			select {
			case <-req.Context().Done():
				stop()
			case <-actionCtx.Done():
			}
		}()
	}
	if err := chromedp.Do(actionCtx, chromedp.Func(func(ctx context.Context, _ *chromedp.Target) error {
		if _, err := chromedp.Call(ctx, emulation.SetUserAgentOverride, userAgentOverride(req.Header)); err != nil {
			return err
		}
		for _, cookie := range splitCookieHeader(req.Header.Values("Cookie")) {
			httpOnly := cookie[0] == "_jdb_session" || cookie[0] == "cf_clearance"
			secure := true
			if _, err := chromedp.Call(ctx, network.SetCookie, network.SetCookieParams{
				Name:     cookie[0],
				Value:    cookie[1],
				URL:      "https://" + req.URL.Hostname() + "/",
				Domain:   req.URL.Hostname(),
				Path:     "/",
				Secure:   &secure,
				HTTPOnly: &httpOnly,
			}); err != nil {
				return err
			}
		}
		return nil
	})); err != nil {
		return nil, ErrBrowserUnavailable
	}
	if !t.originReady {
		origin := "https://" + req.URL.Hostname() + "/"
		if _, err := chromedp.Run(actionCtx, chromedp.Navigate(origin)); err != nil {
			return nil, ErrBrowserUnavailable
		}
		t.originReady = true
	}
	headers := map[string]string{}
	for _, name := range []string{"Accept", "Content-Type", "X-Requested-With", "X-CSRF-Token"} {
		if value := req.Header.Get(name); value != "" && len(value) <= maxHeaderValueBytes && !strings.ContainsAny(value, "\r\n") {
			headers[name] = value
		}
	}
	referer, err := safeJavDBReferrer(req)
	if err != nil {
		return nil, err
	}
	expression, err := buildFetchExpression(fetchRequest{
		URL:        req.URL.String(),
		Method:     req.Method,
		Headers:    headers,
		Referrer:   referer,
		BodyBase64: base64.StdEncoding.EncodeToString(body),
	})
	if err != nil {
		return nil, ErrBrowserUnavailable
	}
	result, err := chromedp.Run(actionCtx, chromedp.Evaluate[fetchResult](expression, chromedp.EvalAwaitPromise))
	if err != nil {
		return nil, ErrBrowserUnavailable
	}
	return responseFromFetch(req, result)
}

func responseFromFetch(req *http.Request, result fetchResult) (*http.Response, error) {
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
	return &http.Response{
		Status:        fmt.Sprintf("%d %s", result.StatusCode, http.StatusText(result.StatusCode)),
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

func splitCookieHeader(values []string) [][2]string {
	var cookies [][2]string
	seen := map[string]struct{}{}
	for _, value := range values {
		for _, part := range strings.Split(value, ";") {
			part = strings.TrimSpace(part)
			name, cookieValue, ok := strings.Cut(part, "=")
			name = strings.TrimSpace(name)
			if !ok || name == "" || strings.ContainsAny(name, " \t\r\n") {
				continue
			}
			if _, exists := seen[name]; exists {
				continue
			}
			seen[name] = struct{}{}
			cookies = append(cookies, [2]string{name, cookieValue})
		}
	}
	return cookies
}

func userAgentOverride(header http.Header) emulation.SetUserAgentOverrideParams {
	ua := strings.TrimSpace(header.Get("User-Agent"))
	if ua == "" || strings.Contains(strings.ToLower(ua), "headless") {
		ua = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/155.0.0.0 Safari/537.36"
	}
	major := "155"
	if _, after, ok := strings.Cut(ua, "Chrome/"); ok {
		digits := after
		if end := strings.IndexByte(digits, '.'); end > 0 {
			digits = digits[:end]
		}
		if digits != "" && len(digits) <= 4 {
			major = digits
		}
	}
	full := strings.Trim(header.Get("Sec-Ch-Ua-Full-Version"), `"`)
	if full == "" {
		full = major + ".0.0.0"
	}
	platform := strings.Trim(header.Get("Sec-Ch-Ua-Platform"), `"`)
	navigatorPlatform := "Win32"
	if platform == "" {
		if strings.Contains(ua, "Macintosh") {
			platform = "macOS"
			navigatorPlatform = "MacIntel"
		} else {
			platform = "Windows"
		}
	} else if platform == "macOS" {
		navigatorPlatform = "MacIntel"
	} else if platform != "Windows" {
		navigatorPlatform = platform
	}
	platformVersion := strings.Trim(header.Get("Sec-Ch-Ua-Platform-Version"), `"`)
	if platformVersion == "" {
		if platform == "Windows" {
			platformVersion = "19.0.0"
		} else {
			platformVersion = "10.15.7"
		}
	}
	architecture := strings.Trim(header.Get("Sec-Ch-Ua-Arch"), `"`)
	if architecture == "" {
		architecture = "x86"
	}
	bitness := strings.Trim(header.Get("Sec-Ch-Ua-Bitness"), `"`)
	if bitness == "" {
		bitness = "64"
	}
	model := strings.Trim(header.Get("Sec-Ch-Ua-Model"), `"`)
	language := header.Get("Accept-Language")
	if language == "" {
		language = "zh-CN,zh;q=0.9,zh-TW;q=0.8,en;q=0.7"
	}
	return emulation.SetUserAgentOverrideParams{
		UserAgent:      ua,
		AcceptLanguage: language,
		Platform:       navigatorPlatform,
		UserAgentMetadata: &emulation.UserAgentMetadata{
			Brands: []*emulation.UserAgentBrandVersion{
				{Brand: "Google Chrome", Version: major},
				{Brand: "Chromium", Version: major},
				{Brand: "Not(A:Brand", Version: "24"},
			},
			FullVersionList: []*emulation.UserAgentBrandVersion{
				{Brand: "Google Chrome", Version: full},
				{Brand: "Chromium", Version: full},
				{Brand: "Not(A:Brand", Version: "24.0.0.0"},
			},
			Platform:        platform,
			PlatformVersion: platformVersion,
			Architecture:    architecture,
			Model:           model,
			Mobile:          header.Get("Sec-Ch-Ua-Mobile") == "?1",
			Bitness:         bitness,
		},
	}
}

// ClearRemoteCookies deletes cookies in an already running Chromium. It does
// not stop the browser process.
func ClearRemoteCookies(ctx context.Context, debuggerURL string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	debuggerURL, err := normalizeDebuggerURL(debuggerURL)
	if err != nil {
		return err
	}
	allocatorCtx, allocatorCancel := remote.NewAllocator(context.Background(), debuggerURL)
	defer allocatorCancel()
	tabCtx, tabCancel := chromedp.NewContext(allocatorCtx)
	defer tabCancel()
	actionCtx, cancel := context.WithCancel(tabCtx)
	defer cancel()
	go func() {
		select {
		case <-ctx.Done():
			cancel()
		case <-actionCtx.Done():
		}
	}()
	if _, err = chromedp.Run(actionCtx, chromedp.Navigate("about:blank")); err != nil {
		return ErrBrowserUnavailable
	}
	return chromedp.Do(actionCtx, chromedp.Func(func(ctx context.Context, _ *chromedp.Target) error {
		_, err := chromedp.Call(ctx, network.ClearBrowserCookies, cdp.Empty{})
		return err
	}))
}
