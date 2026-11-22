// Package metadatapi exposes explicitly requested metadata previews. It never
// performs file operations or updates Jellyfin, Notion or JavDB.
package metadatapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"avda/internal/adapters"
	"avda/internal/integrationconfig"
	"avda/internal/integrations/javdb"
	"avda/internal/metadata"
)

type adapterInfo struct {
	ID         string   `json:"id"`
	Configured bool     `json:"configured"`
	Upstreams  []string `json:"upstreams"`
}

type adapterCheck struct {
	ID         string   `json:"id"`
	Configured bool     `json:"configured"`
	Upstreams  []string `json:"upstreams"`
	Status     string   `json:"status"`
	Error      string   `json:"error,omitempty"`
	ErrorKind  string   `json:"error_kind,omitempty"`
	Retryable  bool     `json:"retryable,omitempty"`
}

type handler struct {
	registry map[string]metadata.Adapter
	infos    []adapterInfo
	runtime  *Runtime
}

func (h *handler) adapterInfos() []adapterInfo {
	if h.runtime != nil {
		return h.runtime.adapterInfos()
	}
	return h.infos
}

// RegistryFromEnv only accepts operator-owned endpoints and credentials. The HTTP
// request cannot redirect a credential-bearing lookup to an arbitrary endpoint.
func RegistryFromEnv() (map[string]metadata.Adapter, []adapterInfo, error) {
	return RegistryFromConfig(integrationconfig.DefaultsFromEnv(os.Getenv))
}

func RegistryFromConfig(settings integrationconfig.Config, javdbSessions ...*javdb.SessionManager) (map[string]metadata.Adapter, []adapterInfo, error) {
	h := &handler{registry: map[string]metadata.Adapter{}}
	h.registry["r18dev"] = adapters.NewR18Dev(nil)
	h.infos = append(h.infos, adapterInfo{ID: "r18dev", Configured: true, Upstreams: []string{"r18.dev"}})
	var javdbSession *javdb.SessionManager
	if len(javdbSessions) > 0 {
		javdbSession = javdbSessions[0]
	}
	javdbAdapter := adapters.NewJavDB(javdbSession)
	h.registry["javdb"] = javdbAdapter
	h.infos = append(h.infos, adapterInfo{ID: "javdb", Configured: javdbAdapter.Configured(), Upstreams: []string{"JavDB"}})
	dmmAdapter := adapters.NewDMM(nil)
	h.registry["dmm"] = dmmAdapter
	h.infos = append(h.infos, adapterInfo{ID: "dmm", Configured: true, Upstreams: []string{"DMM/FANZA"}})
	{
		id, endpoint, token := "metatube", strings.TrimSpace(settings.MetaTube.URL), settings.MetaTube.Token
		h.infos = append(h.infos, adapterInfo{ID: id, Configured: endpoint != "", Upstreams: []string{}})
		if endpoint == "" {
			h.registry[id] = unavailableAdapter{id: id}
		} else {
			config := adapters.Config{Endpoint: endpoint, Token: token, Timeout: 30 * time.Second}
			adapter, err := adapters.NewMetaTube(config)
			if err != nil {
				// Constructors return safe errors, but include no operator configuration.
				return nil, nil, errors.New("invalid " + id + " configuration")
			}
			h.registry[id] = adapter
		}
	}
	return h.registry, h.infos, nil
}

func NewFromEnv() (http.Handler, error) {
	registry, infos, err := RegistryFromEnv()
	if err != nil {
		return nil, err
	}
	return New(registry, infos), nil
}
func New(registry map[string]metadata.Adapter, infos []adapterInfo) http.Handler {
	return (&handler{registry: registry, infos: infos}).routes()
}

func (h *handler) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/metadata/adapters", func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusOK, map[string]any{"items": h.adapterInfos()})
	})
	mux.HandleFunc("POST /api/v1/metadata/check", h.check)
	mux.HandleFunc("POST /api/v1/metadata/lookup", h.lookup)
	return mux
}

// check probes only the configured adapters selected by the caller. Results are
// bounded, ordered like the request, and contain no remote response bodies.
func (h *handler) check(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Adapters []string `json:"adapters"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		failure(w, http.StatusBadRequest, "invalid_request", "请求内容或字段不正确")
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		failure(w, http.StatusBadRequest, "invalid_request", "请求必须只包含一个 JSON 对象")
		return
	}
	if len(req.Adapters) == 0 || len(req.Adapters) > 4 {
		failure(w, http.StatusBadRequest, "invalid_adapters", "请选择一到四个元数据来源")
		return
	}

	infos := h.adapterInfos()
	infoByID := make(map[string]adapterInfo, len(infos))
	for _, info := range infos {
		infoByID[info.ID] = info
	}
	seen := make(map[string]struct{}, len(req.Adapters))
	selected := make([]adapterInfo, 0, len(req.Adapters))
	for _, id := range req.Adapters {
		info, ok := infoByID[id]
		if !ok {
			failure(w, http.StatusBadRequest, "invalid_adapters", "元数据服务选择不正确")
			return
		}
		if _, duplicate := seen[id]; duplicate {
			failure(w, http.StatusBadRequest, "invalid_adapters", "不能重复选择同一个元数据服务")
			return
		}
		seen[id] = struct{}{}
		selected = append(selected, info)
	}

	type result struct {
		index int
		value adapterCheck
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	results := make(chan result, len(selected))
	for i, info := range selected {
		go func(index int, info adapterInfo) {
			value := adapterCheck{ID: info.ID, Configured: info.Configured, Upstreams: append([]string(nil), info.Upstreams...)}
			if !info.Configured {
				value.Status = "not_configured"
				results <- result{index: index, value: value}
				return
			}
			adapter := h.registry[info.ID]
			if adapter == nil {
				value.Status = "error"
				value.Error = "元数据服务检查不可用"
				results <- result{index: index, value: value}
				return
			}
			if err := adapter.Check(ctx); err != nil {
				value.Status = "error"
				value.Error = "元数据服务连接检查失败"
				var classified *metadata.Error
				if errors.As(err, &classified) {
					value.Error = classified.Message
					value.ErrorKind = string(classified.Kind)
					value.Retryable = classified.Retryable
				}
			} else {
				value.Status = "connected"
			}
			results <- result{index: index, value: value}
		}(i, info)
	}

	items := make([]adapterCheck, len(selected))
	completed := make([]bool, len(selected))
	remaining := len(selected)
	for remaining > 0 {
		select {
		case result := <-results:
			if !completed[result.index] {
				items[result.index] = result.value
				completed[result.index] = true
				remaining--
			}
		case <-ctx.Done():
			// Adapters are expected to honor their context. Keep the API bounded
			// even if a future adapter does not, and let its buffered result send
			// finish without blocking after this handler returns.
			for remaining > 0 {
				select {
				case result := <-results:
					if !completed[result.index] {
						items[result.index] = result.value
						completed[result.index] = true
						remaining--
					}
				default:
					remaining = 0
				}
			}
			for i, info := range selected {
				if completed[i] {
					continue
				}
				value := adapterCheck{ID: info.ID, Configured: info.Configured, Upstreams: append([]string(nil), info.Upstreams...), Status: "error", Retryable: errors.Is(ctx.Err(), context.DeadlineExceeded)}
				if value.Retryable {
					value.Error = "元数据服务连接检查超时"
					value.ErrorKind = string(metadata.Unavailable)
				} else {
					value.Error = "元数据服务连接检查已取消"
					value.ErrorKind = string(metadata.Cancelled)
				}
				items[i] = value
			}
		}
	}
	respond(w, http.StatusOK, map[string]any{"checked_at": time.Now().UTC().Format(time.RFC3339), "items": items})
}

func (h *handler) lookup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Number                    string                       `json:"number"`
		Adapters                  []string                     `json:"adapters"`
		Selection                 []metadata.AdapterSelection  `json:"selection,omitempty"`
		Overrides                 map[string]metadata.Override `json:"overrides,omitempty"`
		Normalization             metadata.NormalizationRules  `json:"normalization,omitempty"`
		RequireReviewOnDifference bool                         `json:"require_review_on_difference,omitempty"`
		AcceptReview              bool                         `json:"accept_review,omitempty"`
		SkipLookup                bool                         `json:"skip_lookup,omitempty"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		failure(w, http.StatusBadRequest, "invalid_request", "请求内容或字段不正确")
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		failure(w, http.StatusBadRequest, "invalid_request", "请求必须只包含一个 JSON 对象")
		return
	}
	selection := metadata.Selection{Adapters: append([]metadata.AdapterSelection(nil), req.Selection...), Overrides: req.Overrides, Normalization: req.Normalization, RequireReviewOnDifference: req.RequireReviewOnDifference}
	if len(selection.Adapters) == 0 {
		for _, id := range req.Adapters {
			selection.Adapters = append(selection.Adapters, metadata.AdapterSelection{Adapter: id})
		}
	} else if len(req.Adapters) > 0 {
		if len(req.Adapters) != len(selection.Adapters) {
			failure(w, http.StatusBadRequest, "invalid_adapters", "元数据来源配置不一致")
			return
		}
		for i, id := range req.Adapters {
			if id != selection.Adapters[i].Adapter {
				failure(w, http.StatusBadRequest, "invalid_adapters", "元数据来源配置不一致")
				return
			}
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()
	result, err := (metadata.Coordinator{Adapters: h.registry}).Lookup(ctx, metadata.MetadataQuery{MediaType: "jav", Number: req.Number}, selection)
	if err != nil {
		var classified *metadata.Error
		if errors.As(err, &classified) {
			status := http.StatusBadRequest
			if classified.Kind == metadata.Cancelled {
				status = http.StatusRequestTimeout
			}
			failure(w, status, string(classified.Kind), classified.Message)
		} else {
			failure(w, http.StatusInternalServerError, "lookup_failed", "元数据查询未完成")
		}
		return
	}
	respond(w, http.StatusOK, result)
}

func respond(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func failure(w http.ResponseWriter, status int, code, message string) {
	respond(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

type unavailableAdapter struct{ id string }

func (a unavailableAdapter) Capabilities() metadata.Capabilities {
	return metadata.Capabilities{ID: a.id, Lookup: true, MediaTypes: []string{"jav"}}
}
func (a unavailableAdapter) Check(context.Context) error {
	return metadata.NewError(metadata.Unavailable, "metadata adapter is not configured", false)
}
func (a unavailableAdapter) Lookup(context.Context, metadata.MetadataQuery) ([]metadata.Candidate, error) {
	return nil, a.Check(context.Background())
}
