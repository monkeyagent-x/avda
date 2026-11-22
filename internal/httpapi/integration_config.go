package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"avda/internal/adapters"
	"avda/internal/integrationconfig"
	"avda/internal/integrations/jellyfin"
	"avda/internal/integrations/mediaserver"
	"avda/internal/integrations/notion"
	"avda/internal/metadata"
	"avda/internal/metadatapi"
)

type integrationConfigView struct {
	Notion struct {
		DataSourceID string `json:"data_source_id"`
		APIVersion   string `json:"api_version"`
		TokenSet     bool   `json:"token_set"`
	} `json:"notion"`
	Jellyfin struct {
		URL       string `json:"url"`
		UserID    string `json:"user_id"`
		APIKeySet bool   `json:"api_key_set"`
	} `json:"jellyfin"`
	MediaServer struct {
		Provider           string   `json:"provider"`
		AvailableProviders []string `json:"available_providers"`
		URL                string   `json:"url"`
		UserID             string   `json:"user_id"`
		APIKeySet          bool     `json:"api_key_set"`
	} `json:"media_server"`
	MetaTube struct {
		URL      string `json:"url"`
		TokenSet bool   `json:"token_set"`
	} `json:"metatube"`
	JavLibrary struct {
		CookieSet bool `json:"cookie_set"`
	} `json:"javlibrary"`
	CanSave bool `json:"can_save"`
}

func (s *server) integrationConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		write(w, http.StatusOK, s.integrationConfigView())
		return
	}
	if !s.opts.IntegrationConfigPersistenceAvailable || len(s.opts.JavDBEncryptionKey) != 32 {
		fail(w, http.StatusServiceUnavailable, "integration_config_encryption_unavailable", "服务端尚未配置集成凭据加密密钥，无法保存这些设置。")
		return
	}
	s.integrationWriteMu.Lock()
	defer s.integrationWriteMu.Unlock()
	var req struct {
		CanSave bool `json:"can_save"`
		Notion  struct {
			Token        string `json:"token"`
			TokenSet     bool   `json:"token_set"`
			ClearToken   bool   `json:"clear_token"`
			DataSourceID string `json:"data_source_id"`
			APIVersion   string `json:"api_version"`
		} `json:"notion"`
		Jellyfin *struct {
			URL         string `json:"url"`
			APIKeySet   bool   `json:"api_key_set"`
			APIKey      string `json:"api_key"`
			ClearAPIKey bool   `json:"clear_api_key"`
			UserID      string `json:"user_id"`
		} `json:"jellyfin"`
		MediaServer *struct {
			Provider    string `json:"provider"`
			URL         string `json:"url"`
			APIKey      string `json:"api_key"`
			ClearAPIKey bool   `json:"clear_api_key"`
			UserID      string `json:"user_id"`
		} `json:"media_server"`
		MetaTube struct {
			URL        string `json:"url"`
			TokenSet   bool   `json:"token_set"`
			Token      string `json:"token"`
			ClearToken bool   `json:"clear_token"`
		} `json:"metatube"`
		JavLibrary struct {
			Cookie      string `json:"cookie"`
			ClearCookie bool   `json:"clear_cookie"`
		} `json:"javlibrary"`
	}
	if !decode(w, r, &req) {
		return
	}
	s.integrationConfigMu.RLock()
	previousConfig := integrationconfig.Normalize(s.opts.IntegrationConfig)
	c := previousConfig
	s.integrationConfigMu.RUnlock()
	if dataSourceID, preferenceErr := s.store.IntegrationPreference("notion_data_source_id"); preferenceErr == nil {
		previousConfig.Notion.DataSourceID = dataSourceID
		c.Notion.DataSourceID = dataSourceID
	}
	if strings.TrimSpace(req.Notion.DataSourceID) != "" || req.Notion.ClearToken {
		c.Notion.DataSourceID = strings.TrimSpace(req.Notion.DataSourceID)
	}
	c.Notion.APIVersion = strings.TrimSpace(req.Notion.APIVersion)
	if req.Notion.ClearToken {
		c.Notion.Token = ""
	} else if strings.TrimSpace(req.Notion.Token) != "" {
		c.Notion.Token = strings.TrimSpace(req.Notion.Token)
	}
	if req.MediaServer != nil {
		mediaServer := c.MediaServer
		if strings.TrimSpace(req.MediaServer.Provider) != "" {
			mediaServer.Provider = strings.TrimSpace(req.MediaServer.Provider)
		}
		mediaServer.URL = strings.TrimSpace(req.MediaServer.URL)
		mediaServer.UserID = strings.TrimSpace(req.MediaServer.UserID)
		if req.MediaServer.ClearAPIKey {
			mediaServer.APIKey = ""
		} else if strings.TrimSpace(req.MediaServer.APIKey) != "" {
			mediaServer.APIKey = strings.TrimSpace(req.MediaServer.APIKey)
		}
		c.MediaServer = mediaServer
	} else if req.Jellyfin != nil {
		c.MediaServer = integrationconfig.MediaServerConfig{
			Provider: integrationconfig.ProviderJellyfin,
			URL:      strings.TrimSpace(req.Jellyfin.URL), UserID: strings.TrimSpace(req.Jellyfin.UserID),
			APIKey: c.Jellyfin.APIKey,
		}
		if req.Jellyfin.ClearAPIKey {
			c.MediaServer.APIKey = ""
		} else if strings.TrimSpace(req.Jellyfin.APIKey) != "" {
			c.MediaServer.APIKey = strings.TrimSpace(req.Jellyfin.APIKey)
		}
	}
	c = integrationconfig.Normalize(c)
	c.MetaTube.URL = strings.TrimSpace(req.MetaTube.URL)
	if req.MetaTube.ClearToken {
		c.MetaTube.Token = ""
	} else if strings.TrimSpace(req.MetaTube.Token) != "" {
		c.MetaTube.Token = strings.TrimSpace(req.MetaTube.Token)
	}
	if req.JavLibrary.ClearCookie {
		c.JavLibrary.Cookie = ""
	} else if strings.TrimSpace(req.JavLibrary.Cookie) != "" {
		c.JavLibrary.Cookie = strings.TrimSpace(req.JavLibrary.Cookie)
	}
	if err := integrationconfig.Validate(c); err != nil {
		fail(w, http.StatusBadRequest, "invalid_integration_config", "集成凭据格式无效或超出长度限制。")
		return
	}
	if c.MediaServer.Provider == integrationconfig.ProviderJellyfin {
		if _, err := jellyfin.New(jellyfin.Config{URL: c.MediaServer.URL, APIKey: c.MediaServer.APIKey, UserID: c.MediaServer.UserID}); err != nil {
			fail(w, http.StatusBadRequest, "invalid_jellyfin_config", "Jellyfin 地址或用户 ID 格式无效。")
			return
		}
	}
	if providers, ok := s.mediaServer().(interface{ Providers() []string }); ok {
		supported := false
		for _, provider := range providers.Providers() {
			if provider == c.MediaServer.Provider {
				supported = true
				break
			}
		}
		if !supported {
			fail(w, http.StatusBadRequest, "unsupported_media_server_provider", "当前版本尚未启用所选媒体服务器类型。")
			return
		}
	}
	if _, err := notion.NewConfig(c.Notion.Token, c.Notion.DataSourceID, c.Notion.APIVersion); err != nil {
		fail(w, http.StatusBadRequest, "invalid_notion_config", "Notion Token、data source ID 或 API 版本格式无效。")
		return
	}
	if _, _, err := metadatapi.RegistryFromConfig(c); err != nil {
		fail(w, http.StatusBadRequest, "invalid_metadata_config", "MetaTube 地址或凭据格式无效。")
		return
	}
	blob, err := integrationconfig.Encrypt(c, s.opts.JavDBEncryptionKey)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_integration_config", "集成配置无法安全保存。")
		return
	}
	settings, settingsErr := s.store.Settings()
	if settingsErr != nil {
		problem(w, settingsErr)
		return
	}
	if err = s.applyIntegrationConfig(previousConfig, c); err != nil {
		fail(w, http.StatusServiceUnavailable, "integration_hot_reload_failed", "服务配置未保存：当前运行中的连接无法切换，请检查服务状态后重试。")
		return
	}
	preference := c.Notion.DataSourceID
	if err = s.store.SaveIntegrationSettings("integration_settings", blob, "notion_data_source_id", &preference, settings); err != nil {
		_ = s.applyIntegrationConfig(c, previousConfig)
		problem(w, err)
		return
	}
	s.integrationConfigMu.Lock()
	s.opts.IntegrationConfig = c
	s.integrationConfigMu.Unlock()
	write(w, http.StatusOK, map[string]any{"config": s.integrationConfigView(), "applied_immediately": true, "javlibrary_applied_immediately": previousConfig.JavLibrary.Cookie != c.JavLibrary.Cookie})
}

func (s *server) applyIntegrationConfig(previous, current integrationconfig.Config) error {
	previous, current = integrationconfig.Normalize(previous), integrationconfig.Normalize(current)
	var rollback []func()
	applyFailed := func(message string) error {
		for index := len(rollback) - 1; index >= 0; index-- {
			rollback[index]()
		}
		return errors.New(message)
	}
	notionChanged := previous.Notion.Token != current.Notion.Token || previous.Notion.DataSourceID != current.Notion.DataSourceID || previous.Notion.APIVersion != current.Notion.APIVersion
	if notionChanged {
		if runtime, ok := s.opts.Notion.(interface{ Configure(notion.Config) error }); ok {
			config, err := notion.NewConfig(current.Notion.Token, current.Notion.DataSourceID, current.Notion.APIVersion)
			if err != nil {
				return applyFailed("Notion configuration is invalid")
			}
			if err = runtime.Configure(config); err != nil {
				return applyFailed("Notion configuration could not be applied")
			}
			previousConfig, previousErr := notion.NewConfig(previous.Notion.Token, previous.Notion.DataSourceID, previous.Notion.APIVersion)
			rollback = append(rollback, func() {
				if previousErr == nil {
					_ = runtime.Configure(previousConfig)
				}
			})
		} else {
			return applyFailed("Notion runtime does not support configuration updates")
		}
	}
	mediaServerChanged := previous.MediaServer != current.MediaServer
	if mediaServerChanged {
		configure := func(config mediaserver.Config) error { return nil }
		configured := false
		if s.opts.ConfigureMediaServer != nil {
			configure = s.opts.ConfigureMediaServer.Configure
			configured = true
		} else {
			if runtime, ok := s.opts.Jellyfin.(interface{ Configure(jellyfin.Config) error }); ok {
				if current.MediaServer.Provider != integrationconfig.ProviderJellyfin {
					return applyFailed("configured media server provider is not available")
				}
				configure = func(config mediaserver.Config) error {
					return runtime.Configure(jellyfin.Config{URL: config.URL, APIKey: config.APIKey, UserID: config.UserID})
				}
				configured = true
			}
		}
		if !configured {
			return applyFailed("media server runtime does not support configuration updates")
		}
		if err := configure(mediaserver.Config{Provider: current.MediaServer.Provider, URL: current.MediaServer.URL, APIKey: current.MediaServer.APIKey, UserID: current.MediaServer.UserID}); err != nil {
			return applyFailed("media server configuration could not be applied")
		}
		rollback = append(rollback, func() {
			_ = configure(mediaserver.Config{Provider: previous.MediaServer.Provider, URL: previous.MediaServer.URL, APIKey: previous.MediaServer.APIKey, UserID: previous.MediaServer.UserID})
		})
	}
	metadataChanged := previous.MetaTube.URL != current.MetaTube.URL || previous.MetaTube.Token != current.MetaTube.Token
	if metadataChanged {
		if s.opts.MetadataRuntime == nil {
			return applyFailed("metadata runtime does not support configuration updates")
		}
		if err := s.opts.MetadataRuntime.Configure(current); err != nil {
			return applyFailed("metadata configuration could not be applied")
		}
		rollback = append(rollback, func() { _ = s.opts.MetadataRuntime.Configure(previous) })
	}
	javlibraryChanged := previous.JavLibrary.Cookie != current.JavLibrary.Cookie
	if javlibraryChanged {
		if s.opts.JavLibrary == nil {
			return applyFailed("JavLibrary runtime does not support configuration updates")
		}
		if err := s.opts.JavLibrary.Configure(current.JavLibrary.Cookie); err != nil {
			return applyFailed("JavLibrary configuration could not be applied")
		}
		rollback = append(rollback, func() { _ = s.opts.JavLibrary.Configure(previous.JavLibrary.Cookie) })
	}
	return nil
}

func (s *server) integrationConfigView() integrationConfigView {
	s.integrationConfigMu.RLock()
	c := s.opts.IntegrationConfig
	s.integrationConfigMu.RUnlock()
	c = integrationconfig.Normalize(c)
	if dataSourceID, err := s.store.IntegrationPreference("notion_data_source_id"); err == nil {
		c.Notion.DataSourceID = dataSourceID
	}
	var view integrationConfigView
	view.Notion.DataSourceID, view.Notion.APIVersion, view.Notion.TokenSet = c.Notion.DataSourceID, c.Notion.APIVersion, c.Notion.Token != ""
	view.Jellyfin.URL, view.Jellyfin.UserID, view.Jellyfin.APIKeySet = c.Jellyfin.URL, c.Jellyfin.UserID, c.Jellyfin.APIKey != ""
	view.MediaServer.Provider, view.MediaServer.URL, view.MediaServer.UserID, view.MediaServer.APIKeySet = c.MediaServer.Provider, c.MediaServer.URL, c.MediaServer.UserID, c.MediaServer.APIKey != ""
	if providers, ok := s.mediaServer().(interface{ Providers() []string }); ok {
		view.MediaServer.AvailableProviders = providers.Providers()
	} else {
		view.MediaServer.AvailableProviders = []string{}
	}
	view.MetaTube.URL, view.MetaTube.TokenSet = c.MetaTube.URL, c.MetaTube.Token != ""
	view.JavLibrary.CookieSet = c.JavLibrary.Cookie != ""
	view.CanSave = s.opts.IntegrationConfigPersistenceAvailable && len(s.opts.JavDBEncryptionKey) == 32
	return view
}

type upstreamInventory struct {
	Items     []string `json:"items"`
	Error     string   `json:"error,omitempty"`
	ErrorKind string   `json:"error_kind,omitempty"`
}

func (s *server) integrationUpstreams(w http.ResponseWriter, r *http.Request) {
	s.integrationConfigMu.RLock()
	c := s.opts.IntegrationConfig
	s.integrationConfigMu.RUnlock()
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	metatube := upstreamInventory{Items: []string{}}
	if strings.TrimSpace(c.MetaTube.URL) == "" {
		metatube.Error = "请先填写服务地址并保存"
	} else {
		adapter, err := adapters.NewMetaTube(adapters.Config{Endpoint: c.MetaTube.URL, Token: c.MetaTube.Token, Timeout: 5 * time.Second})
		if err == nil {
			metatube.Items, err = adapter.AvailableUpstreams(ctx)
		}
		if err != nil {
			var metadataErr *metadata.Error
			if errors.As(err, &metadataErr) {
				metatube.Error, metatube.ErrorKind = metadataErr.Message, string(metadataErr.Kind)
			} else {
				metatube.Error = "无法读取上游列表，请检查服务连接"
			}
		}
	}
	out := map[string]upstreamInventory{
		"metatube": metatube,
		"r18dev":   {Items: []string{"r18.dev"}},
	}
	write(w, http.StatusOK, out)
}
