package httpapi

import (
	"net/http"
	"strings"

	"avda/internal/integrationconfig"
	"avda/internal/integrations/notion"
)

func (s *server) notionConfig(w http.ResponseWriter, r *http.Request) {
	if !s.opts.IntegrationConfigPersistenceAvailable || len(s.opts.JavDBEncryptionKey) != 32 {
		fail(w, http.StatusServiceUnavailable, "integration_config_encryption_unavailable", "服务端尚未配置凭据加密密钥，无法保存 Notion 设置。")
		return
	}
	s.integrationWriteMu.Lock()
	defer s.integrationWriteMu.Unlock()
	var req struct {
		Token      string  `json:"token"`
		ClearToken bool    `json:"clear_token"`
		APIVersion *string `json:"api_version"`
	}
	if !decode(w, r, &req) {
		return
	}

	s.integrationConfigMu.RLock()
	previous := s.opts.IntegrationConfig
	s.integrationConfigMu.RUnlock()
	if dataSourceID, err := s.store.IntegrationPreference(notionDataSourcePreference); err == nil {
		previous.Notion.DataSourceID = dataSourceID
	}
	current := previous
	if req.ClearToken {
		current.Notion.Token = ""
		current.Notion.DataSourceID = ""
	} else if token := strings.TrimSpace(req.Token); token != "" {
		current.Notion.Token = token
	}
	if req.APIVersion != nil {
		current.Notion.APIVersion = strings.TrimSpace(*req.APIVersion)
	}
	if _, err := notion.NewConfig(current.Notion.Token, current.Notion.DataSourceID, current.Notion.APIVersion); err != nil {
		fail(w, http.StatusBadRequest, "invalid_notion_config", "Notion Token、data source ID 或 API 版本格式无效。")
		return
	}
	blob, err := integrationconfig.Encrypt(current, s.opts.JavDBEncryptionKey)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_notion_config", "Notion 设置无法安全保存。")
		return
	}
	settings, err := s.store.Settings()
	if err != nil {
		problem(w, err)
		return
	}
	if err = s.applyIntegrationConfig(previous, current, false); err != nil {
		fail(w, http.StatusServiceUnavailable, "integration_hot_reload_failed", "Notion 设置未保存：当前运行中的连接无法切换，请检查服务状态后重试。")
		return
	}
	preference := current.Notion.DataSourceID
	if err = s.store.SaveIntegrationSettings("integration_settings", blob, notionDataSourcePreference, &preference, settings); err != nil {
		_ = s.applyIntegrationConfig(current, previous, false)
		problem(w, err)
		return
	}
	s.integrationConfigMu.Lock()
	s.opts.IntegrationConfig = current
	s.integrationConfigMu.Unlock()
	write(w, http.StatusOK, map[string]any{
		"config":              s.integrationConfigView(),
		"applied_immediately": true,
	})
}
