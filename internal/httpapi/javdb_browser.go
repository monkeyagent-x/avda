package httpapi

import (
	"context"
	"errors"
	"log"
	"math"
	"net/http"
	"time"

	"avda/internal/integrations/javdb"
)

const browserLoginTimeout = 60 * time.Second

type javdbBrowserStatus struct {
	Available bool   `json:"available"`
	Running   bool   `json:"running"`
	State     string `json:"state"`
	Backend   string `json:"backend,omitempty"`
	Error     string `json:"error,omitempty"`
}

func (s *server) javdbBrowserStatus(w http.ResponseWriter, r *http.Request) {
	write(w, http.StatusOK, s.javdbBrowserStatusValue())
}

func (s *server) javdbBrowserStatusValue() javdbBrowserStatus {
	result := javdbBrowserStatus{Available: s.opts.JavDBBrowserFactory != nil, State: "stopped", Backend: s.opts.JavDBBrowserBackend}
	if s.javdbBrowserRestoreFailed.Load() {
		result.State = "error"
		result.Error = "无法恢复上次的专用浏览器会话；请检查 Chromium 和 profile 配置后重新登录。"
		return result
	}
	if !result.Available {
		result.State = "disabled"
		return result
	}
	if s.opts.JavDB != nil {
		status := s.opts.JavDB.Status()
		if status.Configured && status.Mode == javdb.ModeExclusiveBrowser {
			result.State = "authenticated"
		}
	}
	s.javdbBrowserMu.Lock()
	result.Running = s.javdbBrowserPanelOpen && s.javdbBrowser != nil
	if result.Running && result.State != "authenticated" {
		result.State = "login_pending"
	}
	if s.javdbBrowserError != "" {
		result.State = "error"
		result.Error = s.javdbBrowserError
	}
	s.javdbBrowserMu.Unlock()
	return result
}

func (s *server) javdbBrowserStart(w http.ResponseWriter, r *http.Request) {
	if !javdbBrowserControlTransport(r) {
		fail(w, http.StatusUpgradeRequired, "secure_transport_required", "启动专用浏览器需要 HTTPS、localhost，或已启用的可信局域网代理入口。")
		return
	}
	if s.opts.JavDB == nil || s.opts.JavDBBrowserFactory == nil {
		fail(w, http.StatusServiceUnavailable, "javdb_browser_unavailable", "专用 Chromium 登录功能未配置。")
		return
	}
	s.javdbBrowserMu.Lock()
	defer s.javdbBrowserMu.Unlock()
	if s.javdbBrowser != nil {
		browser := s.javdbBrowser
		if err := browser.NavigateLogin(r.Context()); err != nil {
			if s.opts.JavDB.Status().Mode == javdb.ModeExclusiveBrowser {
				s.opts.JavDB.Clear()
			} else {
				_ = browser.Close()
			}
			s.javdbBrowser = nil
			s.javdbBrowserPanelOpen = false
			s.javdbBrowserRestoreFailed.Store(true)
			s.javdbBrowserError = "无法打开专用浏览器页面；检查 Chromium 运行状态后重试。"
			fail(w, http.StatusServiceUnavailable, "javdb_browser_start_failed", s.javdbBrowserError)
			return
		}
		s.javdbBrowserError = ""
		s.javdbBrowserRestoreFailed.Store(false)
		s.javdbBrowserPanelOpen = true
		write(w, http.StatusOK, s.javdbBrowserStatusValueLocked())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), browserLoginTimeout)
	defer cancel()
	browser, err := s.opts.JavDBBrowserFactory(ctx)
	if err != nil || browser == nil {
		s.javdbBrowserError = "无法启动专用 Chromium；检查浏览器安装、profile 目录锁和运行权限。"
		fail(w, http.StatusServiceUnavailable, "javdb_browser_start_failed", s.javdbBrowserError)
		return
	}
	if err := browser.NavigateLogin(ctx); err != nil {
		_ = browser.Close()
		s.javdbBrowserRestoreFailed.Store(true)
		s.javdbBrowserError = "无法打开 JavDB 登录页面；检查网络和 Chromium 运行状态。"
		fail(w, http.StatusServiceUnavailable, "javdb_browser_start_failed", s.javdbBrowserError)
		return
	}
	s.javdbBrowser = browser
	s.javdbBrowserPanelOpen = true
	s.javdbBrowserError = ""
	s.javdbBrowserRestoreFailed.Store(false)
	write(w, http.StatusOK, s.javdbBrowserStatusValueLocked())
}

func (s *server) javdbBrowserStatusValueLocked() javdbBrowserStatus {
	result := javdbBrowserStatus{Available: s.opts.JavDBBrowserFactory != nil, State: "stopped", Backend: s.opts.JavDBBrowserBackend}
	if !result.Available {
		result.State = "disabled"
		return result
	}
	if s.opts.JavDB != nil {
		status := s.opts.JavDB.Status()
		if status.Configured && status.Mode == javdb.ModeExclusiveBrowser {
			result.State = "authenticated"
		}
	}
	result.Running = s.javdbBrowserPanelOpen && s.javdbBrowser != nil
	if result.Running && result.State != "authenticated" {
		result.State = "login_pending"
	}
	if s.javdbBrowserError != "" {
		result.State = "error"
		result.Error = s.javdbBrowserError
	}
	return result
}

func (s *server) javdbBrowserScreenshot(w http.ResponseWriter, r *http.Request) {
	if !javdbBrowserControlTransport(r) {
		fail(w, http.StatusUpgradeRequired, "secure_transport_required", "查看专用浏览器需要 HTTPS、localhost，或已启用的可信局域网代理入口。")
		return
	}
	s.javdbBrowserMu.Lock()
	defer s.javdbBrowserMu.Unlock()
	if !s.javdbBrowserPanelOpen || s.javdbBrowser == nil {
		fail(w, http.StatusConflict, "javdb_browser_not_open", "专用浏览器登录面板当前未打开。")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), browserLoginTimeout)
	defer cancel()
	image, err := s.javdbBrowser.Screenshot(ctx)
	if err != nil || len(image) == 0 || len(image) > 8<<20 {
		fail(w, http.StatusServiceUnavailable, "javdb_browser_screenshot_failed", "无法获取专用浏览器画面；请重新打开登录面板。")
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(image)
}

func (s *server) javdbBrowserInput(w http.ResponseWriter, r *http.Request) {
	if !javdbBrowserControlTransport(r) {
		fail(w, http.StatusUpgradeRequired, "secure_transport_required", "控制专用浏览器需要 HTTPS、localhost，或已启用的可信局域网代理入口。")
		return
	}
	var input javdb.BrowserInput
	if !decode(w, r, &input) {
		return
	}
	if err := validateJavDBBrowserInput(input); err != nil {
		fail(w, http.StatusBadRequest, "invalid_javdb_browser_input", "浏览器输入内容无效。")
		return
	}
	s.javdbBrowserMu.Lock()
	defer s.javdbBrowserMu.Unlock()
	if !s.javdbBrowserPanelOpen || s.javdbBrowser == nil {
		fail(w, http.StatusConflict, "javdb_browser_not_open", "专用浏览器登录面板当前未打开。")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if err := s.javdbBrowser.Input(ctx, input); err != nil {
		// Do not log text pasted or typed into the dedicated browser. The action
		// type and sanitized error are enough to diagnose a disconnected session.
		log.Printf("JavDB browser input failed (type=%q): %v", input.Type, err)
		fail(w, http.StatusServiceUnavailable, "javdb_browser_input_failed", "专用浏览器暂时无法接收输入。")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func validateJavDBBrowserInput(input javdb.BrowserInput) error {
	invalid := errors.New("invalid JavDB browser input")
	switch input.Type {
	case "click":
		if !finiteCoordinate(input.X) || !finiteCoordinate(input.Y) || input.X < 0 || input.Y < 0 || input.X > 4096 || input.Y > 4096 || input.Text != "" || input.Key != "" {
			return invalid
		}
	case "scroll":
		if !finiteCoordinate(input.Y) || input.Y < -2000 || input.Y > 2000 || input.X != 0 || input.Text != "" || input.Key != "" {
			return invalid
		}
	case "text":
		if input.Text == "" || len(input.Text) > 4096 || input.X != 0 || input.Y != 0 || input.Key != "" {
			return invalid
		}
	case "key":
		switch input.Key {
		case "Enter", "Tab", "Escape", "Backspace", "Delete", "ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown", "Home", "End", "PageUp", "PageDown", "Insert", "CapsLock":
		default:
			return invalid
		}
		if input.Text != "" || input.X != 0 || input.Y != 0 {
			return invalid
		}
	default:
		return invalid
	}
	return nil
}

func finiteCoordinate(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

func (s *server) javdbBrowserComplete(w http.ResponseWriter, r *http.Request) {
	if !javdbBrowserControlTransport(r) {
		fail(w, http.StatusUpgradeRequired, "secure_transport_required", "检查专用浏览器登录需要 HTTPS、localhost，或已启用的可信局域网代理入口。")
		return
	}
	if s.opts.JavDB == nil {
		fail(w, http.StatusServiceUnavailable, "javdb_unavailable", "JavDB 会话管理器不可用。")
		return
	}
	s.javdbCredentialMu.Lock()
	defer s.javdbCredentialMu.Unlock()
	s.javdbBrowserMu.Lock()
	defer s.javdbBrowserMu.Unlock()
	if s.javdbBrowser == nil {
		fail(w, http.StatusConflict, "javdb_browser_not_open", "请先启动专用浏览器并完成登录。")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), browserLoginTimeout)
	defer cancel()
	result, persistErr := s.opts.JavDB.ReplaceBrowserSessionPersisted(ctx, s.javdbBrowser, func() error {
		return s.store.SaveIntegrationPreference("javdb_auth_mode", string(javdb.ModeExclusiveBrowser))
	})
	if persistErr != nil {
		fail(w, http.StatusInternalServerError, "javdb_browser_preference_failed", "登录已验证，但无法保存默认会话模式；当前会话保持不变，请重试。")
		return
	}
	if result.Status == javdb.StatusAuthenticated {
		s.javdbBrowserRestoreFailed.Store(false)
		s.javdbBrowserError = ""
		s.triggerReleaseMediaRefresh()
	} else if s.opts.JavDB.Status().Mode != javdb.ModeExclusiveBrowser {
		// The manager closes an unaccepted candidate. Forget it so the user can
		// start a fresh browser after transient browser/network failures.
		s.javdbBrowser = nil
		s.javdbBrowserPanelOpen = false
	}
	write(w, http.StatusOK, map[string]any{"status": string(result.Status), "session": s.javdbStatusValue(r), "browser": s.javdbBrowserStatusValueLocked()})
}

func (s *server) javdbBrowserCancel(w http.ResponseWriter, r *http.Request) {
	if !javdbBrowserControlTransport(r) {
		fail(w, http.StatusUpgradeRequired, "secure_transport_required", "关闭专用浏览器面板需要 HTTPS、localhost，或已启用的可信局域网代理入口。")
		return
	}
	s.javdbBrowserMu.Lock()
	if s.javdbBrowser != nil && (s.opts.JavDB == nil || s.opts.JavDB.Status().Mode != javdb.ModeExclusiveBrowser) {
		_ = s.javdbBrowser.Close()
		s.javdbBrowser = nil
	}
	s.javdbBrowserPanelOpen = false
	s.javdbBrowserError = ""
	status := s.javdbBrowserStatusValueLocked()
	s.javdbBrowserMu.Unlock()
	write(w, http.StatusOK, status)
}

// closeJavDBBrowserCandidate forgets the UI handle after a mode switch. The
// session manager owns and closes an active backend; an uninstalled candidate
// is closed here so its profile lock cannot leak.
func (s *server) closeJavDBBrowserCandidate(clear bool) {
	s.javdbBrowserMu.Lock()
	active := s.opts.JavDB != nil && s.opts.JavDB.Status().Mode == javdb.ModeExclusiveBrowser
	if s.javdbBrowser != nil && !active {
		_ = s.javdbBrowser.Close()
	}
	s.javdbBrowser = nil
	s.javdbBrowserPanelOpen = false
	s.javdbBrowserError = ""
	if clear {
		s.javdbBrowserRestoreFailed.Store(false)
	}
	s.javdbBrowserMu.Unlock()
}
