package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"avda/internal/adapters"
	"avda/internal/integrationconfig"
	"avda/internal/integrations/emby"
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
		Provider           string                    `json:"provider"`
		AvailableProviders []string                  `json:"available_providers"`
		URL                string                    `json:"url"`
		UserID             string                    `json:"user_id"`
		APIKeySet          bool                      `json:"api_key_set"`
		PathMapping        mediaserver.PathMapping   `json:"path_mapping"`
		LibraryFilter      mediaserver.LibraryFilter `json:"library_filter,omitempty"`
	} `json:"media_server"`
	MediaServers []mediaServerInstanceView `json:"media_servers"`
	MetaTube     struct {
		URL      string `json:"url"`
		TokenSet bool   `json:"token_set"`
	} `json:"metatube"`
	JavLibrary struct {
		CookieSet bool `json:"cookie_set"`
	} `json:"javlibrary"`
	CanSave bool `json:"can_save"`
}

type mediaServerInstanceView struct {
	ID            string                    `json:"id"`
	Name          string                    `json:"name"`
	Enabled       bool                      `json:"enabled"`
	Provider      string                    `json:"provider"`
	URL           string                    `json:"url"`
	UserID        string                    `json:"user_id"`
	APIKeySet     bool                      `json:"api_key_set"`
	PathMapping   mediaserver.PathMapping   `json:"path_mapping"`
	LibraryFilter mediaserver.LibraryFilter `json:"library_filter,omitempty"`
}

type mediaServerConfigInput struct {
	Provider      string                     `json:"provider"`
	URL           string                     `json:"url"`
	APIKey        string                     `json:"api_key"`
	APIKeySet     bool                       `json:"api_key_set"`
	ClearAPIKey   bool                       `json:"clear_api_key"`
	UserID        string                     `json:"user_id"`
	PathMapping   *mediaserver.PathMapping   `json:"path_mapping"`
	LibraryFilter *mediaserver.LibraryFilter `json:"library_filter"`
}

type mediaServerInstanceInput struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	mediaServerConfigInput
}

func (input mediaServerConfigInput) apply(config integrationconfig.MediaServerConfig) integrationconfig.MediaServerConfig {
	if provider := strings.ToLower(strings.TrimSpace(input.Provider)); provider != "" && provider != config.Provider {
		config.Provider = provider
		config.APIKey = ""
	}
	config.URL = strings.TrimSpace(input.URL)
	config.UserID = strings.TrimSpace(input.UserID)
	if input.PathMapping != nil {
		config.PathMapping = *input.PathMapping
	}
	if input.LibraryFilter != nil {
		config.LibraryFilter = input.LibraryFilter.Normalize()
	}
	if input.ClearAPIKey {
		config.APIKey = ""
	} else if key := strings.TrimSpace(input.APIKey); key != "" {
		config.APIKey = key
	}
	return config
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
		Notion  *struct {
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
		MediaServer  *mediaServerConfigInput    `json:"media_server"`
		MediaServers []mediaServerInstanceInput `json:"media_servers"`
		MetaTube     *struct {
			URL        string `json:"url"`
			TokenSet   bool   `json:"token_set"`
			Token      string `json:"token"`
			ClearToken bool   `json:"clear_token"`
		} `json:"metatube"`
		JavLibrary *struct {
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
	var preference *string
	if req.Notion != nil {
		if dataSourceID, err := s.store.IntegrationPreference(notionDataSourcePreference); err == nil {
			previousConfig.Notion.DataSourceID = dataSourceID
			c.Notion.DataSourceID = dataSourceID
		}
		if strings.TrimSpace(req.Notion.DataSourceID) != "" || req.Notion.ClearToken {
			c.Notion.DataSourceID = strings.TrimSpace(req.Notion.DataSourceID)
		}
		c.Notion.APIVersion = strings.TrimSpace(req.Notion.APIVersion)
		if req.Notion.ClearToken {
			c.Notion.Token = ""
		} else if token := strings.TrimSpace(req.Notion.Token); token != "" {
			c.Notion.Token = token
		}
		preference = &c.Notion.DataSourceID
	}
	if req.MediaServers != nil {
		if len(req.MediaServers) == 0 && req.Notion == nil && req.MetaTube == nil && req.JavLibrary == nil {
			s.writeIntegrationConfigUpdate(w, false)
			return
		}
		if len(req.MediaServers) != 0 {
			instances, ok := updateMediaServers(w, c.MediaServers, req.MediaServers)
			if !ok {
				return
			}
			c.MediaServers = instances
		}
	} else if req.MediaServer != nil {
		updateLegacyMediaServer(&c, req.MediaServer.apply(c.MediaServer))
	} else if req.Jellyfin != nil {
		previous := integrationconfig.MediaServerConfig{Provider: integrationconfig.ProviderJellyfin}
		if c.MediaServer.Provider == integrationconfig.ProviderJellyfin {
			previous = c.MediaServer
		}
		input := mediaServerConfigInput{
			URL: req.Jellyfin.URL, UserID: req.Jellyfin.UserID, APIKey: req.Jellyfin.APIKey, ClearAPIKey: req.Jellyfin.ClearAPIKey,
		}
		updateLegacyMediaServer(&c, input.apply(previous))
	}
	c = integrationconfig.Normalize(c)
	if req.MetaTube != nil {
		c.MetaTube.URL = strings.TrimSpace(req.MetaTube.URL)
		if req.MetaTube.ClearToken {
			c.MetaTube.Token = ""
		} else if token := strings.TrimSpace(req.MetaTube.Token); token != "" {
			c.MetaTube.Token = token
		}
	}
	if req.JavLibrary != nil {
		if req.JavLibrary.ClearCookie {
			c.JavLibrary.Cookie = ""
		} else if cookie := strings.TrimSpace(req.JavLibrary.Cookie); cookie != "" {
			c.JavLibrary.Cookie = cookie
		}
	}
	for _, instance := range c.MediaServers {
		if !instance.PathMapping.Valid() {
			fail(w, http.StatusBadRequest, "invalid_media_server_path_mapping", "请同时填写两个绝对目录；使用相同挂载路径时可留空。")
			return
		}
		if !instance.LibraryFilter.Valid() {
			fail(w, http.StatusBadRequest, "invalid_media_server_library_filter", "媒体库过滤规则无效，请检查过滤模式和媒体库 ID。")
			return
		}
	}
	if err := integrationconfig.Validate(c); err != nil {
		fail(w, http.StatusBadRequest, "invalid_integration_config", "集成凭据格式无效或超出长度限制。")
		return
	}
	if !s.validateMediaServerConnections(w, c.MediaServers) {
		return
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
	legacyMediaUpdate := req.MediaServers == nil
	if err = s.applyIntegrationConfig(previousConfig, c, legacyMediaUpdate); err != nil {
		fail(w, http.StatusServiceUnavailable, "integration_hot_reload_failed", "服务配置未保存：当前运行中的连接无法切换，请检查服务状态后重试。")
		return
	}
	if err = s.store.SaveIntegrationSettings("integration_settings", blob, notionDataSourcePreference, preference, settings); err != nil {
		_ = s.applyIntegrationConfig(c, previousConfig, legacyMediaUpdate)
		problem(w, err)
		return
	}
	s.integrationConfigMu.Lock()
	s.opts.IntegrationConfig = c
	s.integrationConfigMu.Unlock()
	s.writeIntegrationConfigUpdate(w, previousConfig.JavLibrary.Cookie != c.JavLibrary.Cookie)
}

func (s *server) writeIntegrationConfigUpdate(w http.ResponseWriter, javlibraryChanged bool) {
	write(w, http.StatusOK, map[string]any{"config": s.integrationConfigView(), "applied_immediately": true, "javlibrary_applied_immediately": javlibraryChanged})
}

func updateMediaServers(w http.ResponseWriter, existing []integrationconfig.MediaServerInstance, updates []mediaServerInstanceInput) ([]integrationconfig.MediaServerInstance, bool) {
	if len(updates) > integrationconfig.MaxMediaServers {
		fail(w, http.StatusBadRequest, "too_many_media_servers", "最多配置 16 个媒体服务器。")
		return nil, false
	}
	instances := slices.Clone(existing)
	positions := make(map[string]int, len(existing))
	for index, instance := range existing {
		positions[instance.ID] = index
	}
	updated := make(map[string]bool, len(updates))
	for _, input := range updates {
		id := strings.TrimSpace(input.ID)
		name := strings.TrimSpace(input.Name)
		if name == "" || utf8.RuneCountInString(name) > 64 || strings.ContainsFunc(name, unicode.IsControl) {
			fail(w, http.StatusBadRequest, "invalid_media_server_name", "媒体服务器名称无效。")
			return nil, false
		}
		if id == "" {
			if len(instances) >= integrationconfig.MaxMediaServers {
				fail(w, http.StatusBadRequest, "too_many_media_servers", "最多配置 16 个媒体服务器。")
				return nil, false
			}
			var random [16]byte
			if _, err := rand.Read(random[:]); err != nil {
				fail(w, http.StatusInternalServerError, "media_server_id_failed", "无法生成媒体服务器 ID。")
				return nil, false
			}
			id = "ms_" + hex.EncodeToString(random[:])
			if _, exists := positions[id]; exists || updated[id] {
				fail(w, http.StatusInternalServerError, "media_server_id_failed", "无法生成媒体服务器 ID。")
				return nil, false
			}
			provider := strings.ToLower(strings.TrimSpace(input.Provider))
			if provider == "" {
				provider = integrationconfig.ProviderJellyfin
			}
			instanceConfig := input.apply(integrationconfig.MediaServerConfig{Provider: provider})
			instances = append(instances, integrationconfig.MediaServerInstance{
				ID:                id,
				Name:              name,
				Enabled:           input.Enabled,
				MediaServerConfig: instanceConfig,
			})
			positions[id] = len(instances) - 1
			updated[id] = true
			continue
		}
		if !integrationconfig.ValidMediaServerInstanceID(id) {
			fail(w, http.StatusBadRequest, "invalid_media_server_id", "媒体服务器 ID 无效。")
			return nil, false
		}
		index, exists := positions[id]
		if !exists {
			fail(w, http.StatusBadRequest, "invalid_media_server_id", "媒体服务器 ID 不存在。")
			return nil, false
		}
		if updated[id] {
			fail(w, http.StatusBadRequest, "duplicate_media_server_id", "媒体服务器 ID 重复。")
			return nil, false
		}
		updated[id] = true
		instance := &instances[index]
		instance.Name = name
		instance.Enabled = input.Enabled
		instance.MediaServerConfig = input.apply(instance.MediaServerConfig)
	}
	return instances, true
}

func updateLegacyMediaServer(c *integrationconfig.Config, config integrationconfig.MediaServerConfig) {
	if c.MediaServer.Equal(config) {
		return
	}
	c.MediaServers = slices.Clone(c.MediaServers)
	for i := range c.MediaServers {
		if c.MediaServers[i].ID == mediaserver.DefaultInstanceID {
			c.MediaServers[i].MediaServerConfig = config
			return
		}
	}
	c.MediaServers = append(c.MediaServers, integrationconfig.MediaServerInstance{
		ID:                mediaserver.DefaultInstanceID,
		Name:              config.Provider,
		Enabled:           true,
		MediaServerConfig: config,
	})
}

func (s *server) validateMediaServerConnections(w http.ResponseWriter, instances []integrationconfig.MediaServerInstance) bool {
	registry, ok := s.mediaServer().(interface{ Providers() []string })
	var providers []string
	if ok {
		providers = registry.Providers()
	}
	for _, instance := range instances {
		switch instance.Provider {
		case integrationconfig.ProviderJellyfin:
			if _, err := jellyfin.New(jellyfin.Config{URL: instance.URL, APIKey: instance.APIKey, UserID: instance.UserID}); err != nil {
				fail(w, http.StatusBadRequest, "invalid_jellyfin_config", "Jellyfin 地址或用户 ID 格式无效。")
				return false
			}
		case integrationconfig.ProviderEmby:
			if _, err := emby.New(emby.Config{URL: instance.URL, APIKey: instance.APIKey, UserID: instance.UserID}); err != nil {
				fail(w, http.StatusBadRequest, "invalid_emby_config", "Emby 地址或用户 ID 格式无效。")
				return false
			}
		}
		if ok && !slices.Contains(providers, instance.Provider) {
			fail(w, http.StatusBadRequest, "unsupported_media_server_provider", "当前版本尚未启用所选媒体服务器类型。")
			return false
		}
	}
	return true
}

func (s *server) applyIntegrationConfig(previous, current integrationconfig.Config, legacyMediaUpdate bool) error {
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
	mediaServersChanged := !slices.EqualFunc(previous.MediaServers, current.MediaServers, func(a, b integrationconfig.MediaServerInstance) bool {
		return a.Equal(b)
	}) || !previous.MediaServer.Equal(current.MediaServer)
	if mediaServersChanged {
		mediaAdapter := s.opts.MediaServer
		if mediaAdapter == nil {
			mediaAdapter = s.opts.Jellyfin
		}
		if runtime, ok := mediaAdapter.(interface {
			ConfigureInstances([]mediaserver.InstanceConfig) error
		}); ok {
			if err := runtime.ConfigureInstances(current.MediaServerInstances()); err != nil {
				return applyFailed("media server configuration could not be applied")
			}
			rollback = append(rollback, func() {
				_ = runtime.ConfigureInstances(previous.MediaServerInstances())
			})
		} else if legacyMediaUpdate {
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
			if err := configure(current.MediaServer.RuntimeConfig()); err != nil {
				return applyFailed("media server configuration could not be applied")
			}
			rollback = append(rollback, func() {
				_ = configure(previous.MediaServer.RuntimeConfig())
			})
		} else {
			return applyFailed("media server runtime does not support instance configuration")
		}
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
	view.MediaServer.PathMapping = c.MediaServer.PathMapping
	view.MediaServer.LibraryFilter = c.MediaServer.LibraryFilter
	view.MediaServers = make([]mediaServerInstanceView, 0, len(c.MediaServers))
	for _, inst := range c.MediaServers {
		view.MediaServers = append(view.MediaServers, mediaServerInstanceView{
			ID:            inst.ID,
			Name:          inst.Name,
			Enabled:       inst.Enabled,
			Provider:      inst.Provider,
			URL:           inst.URL,
			UserID:        inst.UserID,
			APIKeySet:     inst.APIKey != "",
			PathMapping:   inst.PathMapping,
			LibraryFilter: inst.LibraryFilter,
		})
	}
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

// mediaServerInstanceLibraries queries a media server instance directly (bypassing
// any configured LibraryFilter) so the settings UI can display all remote libraries
// for include/exclude selection.
func (s *server) mediaServerInstanceLibraries(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID       string `json:"id"`
		Provider string `json:"provider"`
		URL      string `json:"url"`
		UserID   string `json:"user_id"`
		APIKey   string `json:"api_key"`
	}
	if !decode(w, r, &req) {
		return
	}
	id := strings.TrimSpace(req.ID)
	provider := strings.ToLower(strings.TrimSpace(req.Provider))
	serverURL := strings.TrimSpace(req.URL)
	userID := strings.TrimSpace(req.UserID)
	apiKey := strings.TrimSpace(req.APIKey)

	if id != "" {
		s.integrationConfigMu.RLock()
		c := integrationconfig.Normalize(s.opts.IntegrationConfig)
		s.integrationConfigMu.RUnlock()
		for _, inst := range c.MediaServers {
			if inst.ID == id {
				if provider == "" {
					provider = inst.Provider
				}
				if serverURL == "" {
					serverURL = inst.URL
				}
				if userID == "" {
					userID = inst.UserID
				}
				if apiKey == "" && provider == inst.Provider {
					apiKey = inst.APIKey
				}
				break
			}
		}
	}
	if provider == "" {
		provider = integrationconfig.ProviderJellyfin
	}
	if serverURL == "" || apiKey == "" {
		fail(w, http.StatusBadRequest, "media_server_not_configured", "请先填写服务地址和 API Key（或使用已保存的实例）再读取媒体库列表。")
		return
	}
	var adapter mediaserver.Adapter
	var err error
	switch provider {
	case integrationconfig.ProviderJellyfin:
		adapter, err = jellyfin.New(jellyfin.Config{URL: serverURL, APIKey: apiKey, UserID: userID})
	case integrationconfig.ProviderEmby:
		adapter, err = emby.New(emby.Config{URL: serverURL, APIKey: apiKey, UserID: userID})
	default:
		fail(w, http.StatusBadRequest, "unsupported_media_server_provider", "不支持的媒体服务器类型。")
		return
	}
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_media_server_config", "媒体服务器地址、API Key 或用户 ID 格式无效。")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	libraries, err := adapter.Libraries(ctx)
	if err != nil {
		fail(w, http.StatusBadGateway, "media_server_libraries_failed", "无法读取媒体服务器库列表："+safeIntegrationError(err))
		return
	}
	if libraries == nil {
		libraries = []mediaserver.Library{}
	}
	write(w, http.StatusOK, map[string]any{"items": libraries})
}
