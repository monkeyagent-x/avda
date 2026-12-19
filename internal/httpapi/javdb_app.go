package httpapi

import (
	"encoding/base64"
	"errors"
	"log"
	"net/http"
	"strings"

	"avda/internal/integrations/javdb"
)

type javdbAppLoginRequest struct {
	Username      string `json:"username"`
	Password      string `json:"password"`
	CaptchaKey    string `json:"captcha_key"`
	CaptchaAnswer string `json:"captcha_answer"`
	Token         string `json:"token"`
	Host          string `json:"host"`
}

func (s *server) javdbAppCaptcha(w http.ResponseWriter, r *http.Request) {
	if !javdbCookieImportTransport(r) {
		fail(w, http.StatusUpgradeRequired, "secure_transport_required", "JavDB App 登录需要 HTTPS、localhost，或已启用的可信局域网代理入口。")
		return
	}
	if s.opts.JavDB == nil {
		fail(w, http.StatusServiceUnavailable, "javdb_unavailable", "JavDB 会话管理器不可用。")
		return
	}
	host := strings.TrimSpace(r.URL.Query().Get("host"))
	captcha, err := s.opts.JavDB.FetchAppCaptcha(r.Context(), host)
	if err != nil {
		log.Printf("javdb app captcha failed (host=%q): %v", host, err)
		fail(w, http.StatusBadGateway, "javdb_captcha_failed", "无法获取 JavDB 登录验证码，请检查网络或代理设置后重试。")
		return
	}
	write(w, http.StatusOK, map[string]any{
		"captcha_key":        captcha.Key,
		"image_data_url":     "data:image/gif;base64," + base64.StdEncoding.EncodeToString(captcha.Image),
		"expires_in_seconds": captcha.ExpiresIn,
	})
}

func (s *server) javdbAppLogin(w http.ResponseWriter, r *http.Request) {
	if !javdbCookieImportTransport(r) {
		fail(w, http.StatusUpgradeRequired, "secure_transport_required", "JavDB App 登录需要 HTTPS、localhost，或已启用的可信局域网代理入口。")
		return
	}
	if s.opts.JavDB == nil {
		fail(w, http.StatusServiceUnavailable, "javdb_unavailable", "JavDB 会话管理器不可用。")
		return
	}
	if !s.opts.JavDBPersistenceAvailable || len(s.opts.JavDBEncryptionKey) != 32 {
		fail(w, http.StatusServiceUnavailable, "javdb_persistence_unavailable", "JavDB App Token 加密存储当前不可用；请检查服务端加密密钥配置。")
		return
	}
	var req javdbAppLoginRequest
	if !decode(w, r, &req) {
		return
	}
	s.javdbCredentialMu.Lock()
	defer s.javdbCredentialMu.Unlock()
	persist := func(ciphertext []byte) error {
		return s.store.SaveIntegrationCredentialWithPreference("javdb_app_token", ciphertext, "javdb_auth_mode", string(javdb.ModeAppToken))
	}
	var result javdb.CheckResult
	var err error
	loginMode := "password"
	if strings.TrimSpace(req.Token) != "" {
		loginMode = "token"
		result, err = s.opts.JavDB.ReplaceAppTokenPersisted(r.Context(), req.Token, req.Host, s.opts.JavDBEncryptionKey, persist)
	} else {
		result, err = s.opts.JavDB.LoginAppPersisted(r.Context(), req.Username, req.Password, req.CaptchaKey, req.CaptchaAnswer, req.Host, s.opts.JavDBEncryptionKey, persist)
	}
	if err != nil {
		switch {
		case errors.Is(err, javdb.ErrVaultInput):
			log.Printf("javdb app login failed (mode=%s host=%q status=%s): invalid_input", loginMode, strings.TrimSpace(req.Host), result.Status)
			fail(w, http.StatusBadRequest, "invalid_javdb_app_credentials", "请提供有效的 JavDB App 账号密码或 Token。")
		case errors.Is(err, javdb.ErrVaultPersistence):
			log.Printf("javdb app login failed (mode=%s host=%q status=%s): persistence_failed", loginMode, strings.TrimSpace(req.Host), result.Status)
			fail(w, http.StatusInternalServerError, "javdb_persistence_failed", "JavDB App Token 未能安全保存；原有会话保持不变。")
		default:
			log.Printf("javdb app login failed (mode=%s host=%q status=%s): %v", loginMode, strings.TrimSpace(req.Host), result.Status, err)
			switch result.Status {
			case javdb.StatusNetworkError, javdb.StatusTimeout, javdb.StatusUnavailable, javdb.StatusChallenge:
				fail(w, http.StatusBadGateway, "javdb_app_upstream_failed", "无法连接 JavDB App API，请检查网络或代理设置后重试。")
			case javdb.StatusRateLimited:
				fail(w, http.StatusTooManyRequests, "javdb_app_rate_limited", "JavDB 请求过于频繁，请稍后重试。")
			default:
				fail(w, http.StatusBadRequest, "javdb_app_login_failed", "JavDB App 登录失败，请检查账号、密码或验证码。")
			}
		}
		return
	}
	if result.Status == javdb.StatusAuthenticated {
		log.Printf("javdb app login succeeded (mode=%s host=%q)", loginMode, strings.TrimSpace(req.Host))
		s.javdbCredentialStored.Store(true)
		s.javdbCredentialRestoreFailed.Store(false)
		s.triggerReleaseMediaRefresh()
	} else {
		log.Printf("javdb app login incomplete (mode=%s host=%q status=%s)", loginMode, strings.TrimSpace(req.Host), result.Status)
	}
	write(w, http.StatusOK, map[string]any{"status": string(result.Status), "session": s.javdbStatusValue(r)})
}
