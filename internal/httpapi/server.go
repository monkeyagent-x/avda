package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"avda/internal/domain"
	"avda/internal/files"
	"avda/internal/imagecache"
	"avda/internal/integrationconfig"
	"avda/internal/integrations/collection"
	"avda/internal/integrations/javdb"
	"avda/internal/integrations/magnets"
	"avda/internal/integrations/mediaserver"
	"avda/internal/integrations/notion"
	"avda/internal/integrations/subtitlecat"
	"avda/internal/store"
)

type Options struct {
	FileConfig      files.Config
	Static          http.Handler
	Metadata        http.Handler
	MetadataRuntime interface {
		Configure(integrationconfig.Config) error
	}
	AdminToken string
	// MediaServer is the provider-neutral adapter used by application features.
	MediaServer mediaserver.Adapter
	// ConfigureMediaServer applies provider-neutral connection settings to the
	// configured runtime adapter and rolls back on persistence failure.
	ConfigureMediaServer mediaserver.Configurer
	// Jellyfin is retained as a compatibility alias while integration settings
	// and the public API are migrated in a later step.
	Jellyfin                              mediaserver.Adapter
	IntegrationConfig                     integrationconfig.Config
	IntegrationConfigPersistenceAvailable bool
	WorkflowScanTrigger                   WorkflowScanTrigger
	WorkflowCandidateResumer              WorkflowCandidateResumer
	WorkflowAria2CompletionInspector      Aria2CompletionInspector
	ReleaseWatch                          interface {
		TriggerScan(string) error
		ExecuteAddOperation(context.Context, string, []byte)
	}
	LocalSearchRoots             []string
	LocalSearchRootLabels        []string
	JavDB                        *javdb.SessionManager
	CollectionProviders          []collection.Provider
	JavDBEncryptionKey           []byte
	Aria2EncryptionKey           []byte
	JavDBPersistenceAvailable    bool
	JavDBCredentialStored        bool
	JavDBCredentialRestoreFailed bool
	JavDBBrowserFactory          func(context.Context) (javdb.InteractiveBrowserSession, error)
	JavDBBrowserBackend          string
	JavDBBrowserSession          javdb.InteractiveBrowserSession
	JavDBBrowserRestoreFailed    bool
	JavDBBrowserClearProfile     func() error
	Notion                       interface {
		Configured() bool
		CanAuthenticate() bool
		DataSourceID() string
		SetDataSourceID(string) error
		Recent(context.Context, int) ([]notion.Record, error)
		Search(context.Context, string, string, int) (notion.SearchResult, error)
		Schema(context.Context) (notion.SchemaInfo, error)
		CreateDatabase(context.Context, string, string) (notion.CreatedDatabase, error)
		FindByNumber(context.Context, string) (notion.Record, bool, error)
		UpsertByNumber(context.Context, notion.WritableRecord) (notion.SyncResult, error)
		UpdateByNumber(context.Context, notion.WritableRecord) (notion.SyncResult, error)
		ConfirmCreateOutcomeAbsent(string, bool) error
	}
	JavLibrary interface {
		Configured() bool
		Configure(string) error
		Check(context.Context) error
		SetWanted(context.Context, string) error
	}
	Subtitles               subtitlecat.Provider
	Magnets                 magnets.Provider
	RescrapeImageDownloader files.ImageDownloader
	ImageCache              *imagecache.Cache
}
type server struct {
	store                        *store.Store
	opts                         Options
	collectionProviders          *collection.Registry
	javdbCredentialStored        atomic.Bool
	javdbCredentialRestoreFailed atomic.Bool
	javdbCredentialMu            sync.Mutex
	javdbBrowserMu               sync.Mutex
	javdbBrowser                 javdb.InteractiveBrowserSession
	javdbBrowserPanelOpen        bool
	javdbBrowserRestoreFailed    atomic.Bool
	javdbBrowserError            string
	previewGrantMu               sync.Mutex
	previewGrants                map[string]*previewStreamGrant
	previewStreamSlots           chan struct{}
	operationSlots               chan struct{}
	operationCancelMu            sync.Mutex
	operationCancels             map[string]context.CancelFunc
	integrationConfigMu          sync.RWMutex
	integrationWriteMu           sync.Mutex
	actorFilmographyMu           sync.Mutex
	localSearchMu                sync.Mutex
	loginLimiter                 *loginRateLimiter
}

func New(st *store.Store, opts Options) http.Handler {
	if opts.MediaServer == nil {
		opts.MediaServer = opts.Jellyfin
	}
	providers := collection.NewRegistry(opts.CollectionProviders...)
	if _, ok := providers.Get("javdb"); !ok {
		providers.Register(javdb.NewCollectionProvider(opts.JavDB))
	}
	_ = st.RecoverInterruptedActorDirectoryAudits()
	s := &server{store: st, opts: opts, collectionProviders: providers, operationSlots: make(chan struct{}, 4), operationCancels: make(map[string]context.CancelFunc), previewGrants: make(map[string]*previewStreamGrant), previewStreamSlots: make(chan struct{}, 4), loginLimiter: newLoginRateLimiter()}
	s.javdbCredentialStored.Store(opts.JavDBCredentialStored)
	s.javdbCredentialRestoreFailed.Store(opts.JavDBCredentialRestoreFailed)
	s.javdbBrowser = opts.JavDBBrowserSession
	s.javdbBrowserRestoreFailed.Store(opts.JavDBBrowserRestoreFailed)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		write(w, 200, map[string]any{"status": "ok"})
	})
	mux.HandleFunc("GET /api/v1/auth/status", s.authStatus)
	mux.HandleFunc("POST /api/v1/auth/setup", s.authSetup)
	mux.HandleFunc("POST /api/v1/auth/login", s.authLogin)
	mux.HandleFunc("POST /api/v1/auth/logout", s.authLogout)
	mux.HandleFunc("GET /api/v1/auth/me", s.authMe)
	mux.HandleFunc("POST /api/v1/auth/password", s.authChangePassword)
	mux.HandleFunc("GET /api/v1/auth/sessions", s.listAuthSessions)
	mux.HandleFunc("DELETE /api/v1/auth/sessions/{id}", s.deleteAuthSession)
	mux.HandleFunc("GET /api/v1/auth/api-keys", s.listAPIKeys)
	mux.HandleFunc("POST /api/v1/auth/api-keys", s.createAPIKey)
	mux.HandleFunc("DELETE /api/v1/auth/api-keys/{id}", s.revokeAPIKey)
	mux.HandleFunc("GET /api/v1/operations", s.listOperations)
	mux.HandleFunc("GET /api/v1/operations/{id}", s.operationDetail)
	mux.HandleFunc("POST /api/v1/operations/{id}/cancel", s.cancelOperation)
	mux.HandleFunc("POST /api/v1/operations/{id}/close-inbox", s.closeOperationInbox)
	mux.HandleFunc("POST /api/v1/operations/{id}/reopen-inbox", s.reopenOperationInbox)
	mux.HandleFunc("POST /api/v1/operations/{id}/retry", s.retryOperation)
	mux.HandleFunc("POST /api/v1/operations/metadata-lookup", s.createMetadataOperation)
	mux.HandleFunc("POST /api/v1/subtitles/search", s.searchSubtitles)
	mux.HandleFunc("POST /api/v1/magnets/search", s.searchMagnets)
	mux.HandleFunc("POST /api/v1/operations/subtitle-download", s.createSubtitleDownloadOperation)
	mux.HandleFunc("POST /api/v1/operations/folder-preview", s.createFolderPreviewOperation)
	mux.HandleFunc("POST /api/v1/operations/library-rescrape-preview", s.createLibraryRescrapePreviewOperation)
	mux.HandleFunc("POST /api/v1/operations/library-rescrape-batch-preview", s.createLibraryRescrapeBatchPreviewOperation)
	mux.HandleFunc("POST /api/v1/operations/{id}/apply", s.createFileApplyOperation)
	mux.HandleFunc("POST /api/v1/operations/notion-upsert", s.createNotionUpsertOperation)
	mux.HandleFunc("GET /api/v1/workflows", s.listWorkflows)
	mux.HandleFunc("POST /api/v1/workflows", s.saveWorkflow)
	mux.HandleFunc("GET /api/v1/workflows/{id}", s.getWorkflow)
	mux.HandleFunc("PUT /api/v1/workflows/{id}", s.saveWorkflow)
	mux.HandleFunc("DELETE /api/v1/workflows/{id}", s.deleteWorkflow)
	mux.HandleFunc("GET /api/v1/workflows/{id}/runs", s.listWorkflowRuns)
	mux.HandleFunc("GET /api/v1/workflows/{id}/runs/{runID}", s.getWorkflowRun)
	mux.HandleFunc("GET /api/v1/workflow-runs", s.listAllWorkflowRuns)
	mux.HandleFunc("POST /api/v1/workflows/{id}/runs/{runID}/cancel", s.cancelWorkflowRun)
	mux.HandleFunc("POST /api/v1/workflows/{id}/scan", s.workflowScanHandler(opts.WorkflowScanTrigger))
	mux.HandleFunc("POST /api/v1/workflows/aria2-complete", s.aria2WorkflowCompleteHandler(opts.WorkflowScanTrigger))
	mux.HandleFunc("GET /api/v1/workflows/{id}/runs/{runID}/candidates", s.listWorkflowCandidates)
	mux.HandleFunc("POST /api/v1/workflows/{id}/runs/{runID}/candidates/{candidateID}/close-inbox", s.closeWorkflowCandidateInbox)
	mux.HandleFunc("POST /api/v1/workflows/{id}/runs/{runID}/candidates/{candidateID}/confirm", s.confirmWorkflowCandidate(opts.WorkflowCandidateResumer))
	mux.HandleFunc("POST /api/v1/workflows/{id}/runs/{runID}/candidates/{candidateID}/repair", s.repairWorkflowCandidate(opts.WorkflowCandidateResumer))
	mux.HandleFunc("POST /api/v1/workflows/{id}/runs/{runID}/candidates/{candidateID}/retry", s.retryWorkflowCandidate(opts.WorkflowCandidateResumer))
	mux.HandleFunc("POST /api/v1/workflows/{id}/runs/{runID}/candidates/{candidateID}/recover-operation", s.recoverWorkflowCandidateOperation(opts.WorkflowCandidateResumer))
	mux.HandleFunc("POST /api/v1/workflows/{id}/runs/{runID}/candidates/{candidateID}/javdb-removal/reconcile", s.reconcileWorkflowJavDBRemoval(opts.WorkflowCandidateResumer))
	mux.HandleFunc("POST /api/v1/workflows/{id}/runs/{runID}/candidates/{candidateID}/regenerate-preview", s.regenerateWorkflowCandidatePreview(opts.WorkflowCandidateResumer))
	mux.HandleFunc("POST /api/v1/workflows/{id}/runs/{runID}/candidates/{candidateID}/subtitle-download", s.createWorkflowSubtitleDownload)
	mux.HandleFunc("POST /api/v1/search", s.unifiedSearch)
	mux.HandleFunc("GET /api/v1/downloads", s.downloadsSnapshot)
	mux.HandleFunc("GET /api/v1/downloads/instances", s.listDownloadInstances)
	mux.HandleFunc("PUT /api/v1/downloads/instances", s.saveDownloadInstances)
	mux.HandleFunc("GET /api/v1/capabilities", s.capabilities)
	mux.HandleFunc("GET /api/v1/workbench", s.workbench)
	mux.HandleFunc("POST /api/v1/work-contexts/resolve", s.resolveWorkContext)
	mux.HandleFunc("GET /api/v1/work-contexts/{id}", s.getWorkContext)
	mux.HandleFunc("GET /api/v1/work-contexts/{id}/operations", s.listWorkContextOperations)
	mux.HandleFunc("POST /api/v1/work-contexts/{id}/operations", s.associateWorkContextOperations)
	mux.HandleFunc("GET /api/v1/work-contexts/{id}/candidates", s.listWorkContextCandidates)
	mux.HandleFunc("GET /api/v1/work-contexts/{id}/references", s.listWorkContextReferences)
	mux.HandleFunc("POST /api/v1/work-contexts/{id}/references", s.linkWorkContextFile)
	mux.HandleFunc("DELETE /api/v1/work-contexts/{id}/references", s.unlinkWorkContextFile)
	mux.HandleFunc("PATCH /api/v1/work-contexts/{id}/identity", s.updateWorkContextIdentity)
	mux.HandleFunc("GET /api/v1/activity", s.activity)
	mux.HandleFunc("GET /api/v1/records", s.records)
	mux.HandleFunc("POST /api/v1/integrations/check", s.checkIntegrations)
	mux.HandleFunc("GET /api/v1/settings", s.settings)
	mux.HandleFunc("PATCH /api/v1/settings", s.settings)
	mux.HandleFunc("GET /api/v1/maintenance/database", s.databaseMaintenanceStatus)
	mux.HandleFunc("GET /api/v1/maintenance/image-cache", s.imageCacheStatus)
	mux.HandleFunc("DELETE /api/v1/maintenance/image-cache", s.clearImageCache)
	mux.HandleFunc("GET /api/v1/maintenance/database/cleanup-preview", s.databaseCleanupPreview)
	mux.HandleFunc("POST /api/v1/maintenance/database/cleanup", s.databaseCleanup)
	mux.HandleFunc("POST /api/v1/maintenance/database/compact", s.databaseCompact)
	mux.HandleFunc("GET /api/v1/directories", s.directories)
	mux.HandleFunc("PUT /api/v1/directories", s.directories)
	mux.HandleFunc("GET /api/v1/media/directory", s.mediaDirectory)
	mux.HandleFunc("GET /api/v1/media/catalog", s.mediaCatalog)
	mux.HandleFunc("GET /api/v1/media/actor-works", s.mediaActorWorks)
	mux.HandleFunc("GET /api/v1/media/image", s.mediaImage)
	mux.HandleFunc("GET /api/v1/media/nfo", s.mediaNFO)
	mux.HandleFunc("GET /api/v1/media/strm", s.mediaSTRM)
	mux.HandleFunc("POST /api/v1/media/image-preview", s.metadataImagePreview)
	mux.HandleFunc("GET /api/v1/directory-audits", s.listActorDirectoryAudits)
	mux.HandleFunc("POST /api/v1/directory-audits", s.createActorDirectoryAudit)
	mux.HandleFunc("GET /api/v1/directory-audits/{id}", s.getActorDirectoryAudit)
	mux.HandleFunc("POST /api/v1/directory-audits/{id}/cancel", s.cancelActorDirectoryAudit)
	mux.HandleFunc("POST /api/v1/directory-audits/{id}/groups", s.createActorDirectoryAuditGroup)
	mux.HandleFunc("PUT /api/v1/directory-audits/{id}/groups/{groupID}", s.updateActorDirectoryAuditGroup)
	mux.HandleFunc("POST /api/v1/directory-audits/{id}/groups/{groupID}/apply", s.applyActorDirectoryAuditGroup)
	mux.HandleFunc("POST /api/v1/nfo-preview", s.nfoPreview)
	mux.HandleFunc("GET /api/v1/integrations/config", s.integrationConfig)
	mux.HandleFunc("PUT /api/v1/integrations/config", s.integrationConfig)
	mux.HandleFunc("GET /api/v1/integrations/upstreams", s.integrationUpstreams)
	mux.HandleFunc("GET /api/v1/integrations/javdb", s.javdbStatus)
	mux.HandleFunc("GET /api/v1/integrations/jellyfin/libraries", s.jellyfinLibraries)
	mux.HandleFunc("GET /api/v1/integrations/jellyfin/libraries/{id}/items", s.jellyfinLibraryItems)
	mux.HandleFunc("GET /api/v1/integrations/jellyfin/items/{id}/image", s.jellyfinItemImage)
	mux.HandleFunc("GET /api/v1/integrations/jellyfin/items/{id}/link", s.mediaServerItemLink)
	// Provider-neutral routes are the preferred entry point for new clients;
	// Jellyfin routes above remain aliases for existing frontend versions.
	mux.HandleFunc("GET /api/v1/integrations/media-server/libraries", s.jellyfinLibraries)
	mux.HandleFunc("GET /api/v1/integrations/media-server/libraries/{id}/items", s.jellyfinLibraryItems)
	mux.HandleFunc("GET /api/v1/integrations/media-server/items/{id}/image", s.jellyfinItemImage)
	mux.HandleFunc("GET /api/v1/integrations/media-server/items/{id}/link", s.mediaServerItemLink)
	mux.HandleFunc("GET /api/v1/integrations/notion/schema", s.notionSchema)
	mux.HandleFunc("PATCH /api/v1/integrations/notion/config", s.notionConfig)
	mux.HandleFunc("POST /api/v1/integrations/notion/databases", s.notionCreateDatabase)
	mux.HandleFunc("POST /api/v1/integrations/notion/data-source", s.notionSelectDataSource)
	mux.HandleFunc("GET /api/v1/integrations/notion/search", s.notionSearch)
	mux.HandleFunc("POST /api/v1/integrations/javdb/cookie", s.javdbImportCookie)
	mux.HandleFunc("GET /api/v1/integrations/javdb/browser", s.javdbBrowserStatus)
	mux.HandleFunc("POST /api/v1/integrations/javdb/browser/start", s.javdbBrowserStart)
	mux.HandleFunc("GET /api/v1/integrations/javdb/browser/screenshot", s.javdbBrowserScreenshot)
	mux.HandleFunc("POST /api/v1/integrations/javdb/browser/input", s.javdbBrowserInput)
	mux.HandleFunc("POST /api/v1/integrations/javdb/browser/complete", s.javdbBrowserComplete)
	mux.HandleFunc("POST /api/v1/integrations/javdb/browser/cancel", s.javdbBrowserCancel)
	mux.HandleFunc("POST /api/v1/integrations/javdb/check", s.javdbCheck)
	mux.HandleFunc("POST /api/v1/integrations/javdb/preview-url", s.resolveJavDBPreviewURL)
	mux.HandleFunc("GET /api/v1/integrations/javdb/preview-stream/{token}", s.servePreviewPlaylist)
	mux.HandleFunc("GET /api/v1/integrations/javdb/preview-stream/{token}/resource/{resource}", s.servePreviewResourcePath)
	mux.HandleFunc("GET /api/v1/integrations/javdb/lists", s.javdbUserLists)
	mux.HandleFunc("GET /api/v1/integrations/collections/providers", s.listCollectionProviders)
	mux.HandleFunc("GET /api/v1/integrations/collections/{provider}", s.listExternalCollections)
	mux.HandleFunc("POST /api/v1/integrations/collections/{provider}/import", s.importExternalCollections)
	mux.HandleFunc("POST /api/v1/integrations/javdb/video-lists", s.javdbVideoLists)
	mux.HandleFunc("GET /api/v1/release/subscriptions", s.listReleaseSubscriptions)
	mux.HandleFunc("POST /api/v1/release/subscriptions", s.saveReleaseSubscription)
	mux.HandleFunc("PUT /api/v1/release/subscriptions/{id}", s.saveReleaseSubscription)
	mux.HandleFunc("DELETE /api/v1/release/subscriptions/{id}", s.deleteReleaseSubscription)
	mux.HandleFunc("POST /api/v1/release/subscriptions/{id}/scan", s.scanReleaseSubscription)
	mux.HandleFunc("POST /api/v1/release/preview-url", s.resolveReleasePreviewURL)
	mux.HandleFunc("GET /api/v1/release/preview-stream/{token}", s.servePreviewPlaylist)
	mux.HandleFunc("GET /api/v1/release/preview-stream/{token}/resource/{resource}", s.servePreviewResourcePath)
	mux.HandleFunc("GET /api/v1/release/items", s.listReleaseItems)
	mux.HandleFunc("POST /api/v1/release/items/add", s.addWorkToReleaseDestination)
	mux.HandleFunc("POST /api/v1/release/items/batch", s.batchReleaseItems)
	mux.HandleFunc("PATCH /api/v1/release/items/{id}", s.updateReleaseItem)
	mux.HandleFunc("POST /api/v1/release/items/{id}/lists/{listID}", s.addReleaseItemToList)
	mux.HandleFunc("DELETE /api/v1/release/items/{id}/lists/{listID}", s.removeReleaseItemFromList)
	mux.HandleFunc("POST /api/v1/release/items/{id}/javdb-add", s.addReleaseItemToJavDB)
	mux.HandleFunc("POST /api/v1/release/items/{id}/javlibrary-want", s.addReleaseItemToJavLibraryWant)
	mux.HandleFunc("GET /api/v1/release/lists", s.listReleaseLists)
	mux.HandleFunc("POST /api/v1/release/lists", s.saveReleaseList)
	mux.HandleFunc("PUT /api/v1/release/lists/{id}", s.saveReleaseList)
	mux.HandleFunc("DELETE /api/v1/release/lists/{id}", s.deleteReleaseList)
	mux.HandleFunc("DELETE /api/v1/integrations/javdb", s.javdbClear)
	mux.HandleFunc("GET /api/v1/events", s.events)
	if opts.Metadata != nil {
		mux.Handle("/api/v1/metadata/", opts.Metadata)
	}
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { fail(w, 404, "not_found", "接口不存在") })
	if opts.Static != nil {
		mux.Handle("/", opts.Static)
	} else {
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { fail(w, 404, "not_found", "页面不存在") })
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
			if r.Method != "GET" && r.Method != "HEAD" {
				if origin := r.Header.Get("Origin"); origin != "" {
					parsed, err := url.Parse(origin)
					if err != nil || !strings.EqualFold(parsed.Host, r.Host) {
						fail(w, 403, "origin_rejected", "请求来源不匹配")
						return
					}
				}
			}
			if !s.isPublicAPIPath(r) {
				principal, authed, explicitRejected := s.resolvePrincipal(r)
				if explicitRejected {
					fail(w, 401, "unauthorized", "凭证无效或已过期")
					return
				}
				if !authed {
					authReq, _ := s.authRequired()
					if authReq {
						fail(w, 401, "unauthorized", "需要登录或提供有效凭证")
						return
					}
					principal = authPrincipal{Method: "open"}
				}
				r = r.WithContext(context.WithValue(r.Context(), authPrincipalKey{}, principal))
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *server) mediaServer() mediaserver.Adapter {
	if s == nil {
		return nil
	}
	if s.opts.MediaServer != nil {
		return s.opts.MediaServer
	}
	return s.opts.Jellyfin
}

func (s *server) javdbStatus(w http.ResponseWriter, r *http.Request) {
	write(w, http.StatusOK, s.javdbStatusValue(r))
}

func (s *server) javdbImportCookie(w http.ResponseWriter, r *http.Request) {
	if !javdbCookieImportTransport(r) {
		fail(w, http.StatusUpgradeRequired, "secure_transport_required", "导入 JavDB Cookie 需要 HTTPS、localhost，或明确启用的可信局域网 HTTP。")
		return
	}
	if s.opts.JavDB == nil {
		fail(w, http.StatusServiceUnavailable, "javdb_unavailable", "JavDB 会话管理器不可用。")
		return
	}
	if !s.opts.JavDBPersistenceAvailable || len(s.opts.JavDBEncryptionKey) != 32 {
		fail(w, http.StatusServiceUnavailable, "javdb_persistence_unavailable", "JavDB Cookie 加密存储当前不可用；请检查服务端密钥文件权限。")
		return
	}
	var req struct {
		Cookie string `json:"cookie"`
	}
	if !decode(w, r, &req) {
		return
	}
	s.javdbCredentialMu.Lock()
	defer s.javdbCredentialMu.Unlock()
	result, err := s.opts.JavDB.ReplaceCookiePersisted(r.Context(), req.Cookie, s.opts.JavDBEncryptionKey, func(ciphertext []byte) error {
		return s.store.SaveIntegrationCredentialWithPreference("javdb_cookie", ciphertext, "javdb_auth_mode", string(javdb.ModeImportedCookie))
	})
	if err != nil {
		if errors.Is(err, javdb.ErrVaultInput) {
			fail(w, http.StatusBadRequest, "invalid_javdb_cookie", "Cookie 或 cURL 内容无效；请检查后重试。")
			return
		}
		fail(w, http.StatusInternalServerError, "javdb_persistence_failed", "JavDB 会话未能安全保存；原有有效会话保持不变。请检查数据库和加密密钥文件。")
		return
	}
	if result.Status == javdb.StatusAuthenticated {
		s.javdbCredentialStored.Store(true)
		s.javdbCredentialRestoreFailed.Store(false)
		s.closeJavDBBrowserCandidate(false)
		s.triggerReleaseMediaRefresh()
	}
	write(w, http.StatusOK, map[string]any{"status": string(result.Status), "session": s.javdbStatusValue(r)})
}

func (s *server) javdbCheck(w http.ResponseWriter, r *http.Request) {
	if s.opts.JavDB == nil {
		fail(w, http.StatusServiceUnavailable, "javdb_unavailable", "JavDB 会话管理器不可用。")
		return
	}
	s.javdbCredentialMu.Lock()
	defer s.javdbCredentialMu.Unlock()
	result := s.opts.JavDB.CheckActive(r.Context())
	if !s.opts.JavDB.Status().Configured && s.javdbCredentialStored.Load() &&
		s.opts.JavDBPersistenceAvailable && len(s.opts.JavDBEncryptionKey) == 32 {
		mode, modeErr := s.store.IntegrationPreference("javdb_auth_mode")
		if (modeErr == nil && mode == string(javdb.ModeImportedCookie)) || errors.Is(modeErr, sql.ErrNoRows) {
			if encryptedCookie, loadErr := s.store.LoadIntegrationCredential("javdb_cookie"); loadErr == nil {
				restoreResult, restoreErr := s.opts.JavDB.RestoreCookie(r.Context(), encryptedCookie, s.opts.JavDBEncryptionKey)
				if restoreErr == nil {
					result = restoreResult
					if result.Status == javdb.StatusAuthenticated {
						s.javdbCredentialRestoreFailed.Store(false)
					}
				} else if errors.Is(restoreErr, javdb.ErrVaultKey) || errors.Is(restoreErr, javdb.ErrVaultData) {
					s.javdbCredentialRestoreFailed.Store(true)
					result = javdb.CheckResult{Status: javdb.StatusUnexpected}
				}
			}
		}
	}
	if result.Status == javdb.StatusAuthenticated {
		s.triggerReleaseMediaRefresh()
	}
	write(w, http.StatusOK, map[string]any{"status": string(result.Status), "session": s.javdbStatusValue(r)})
}

func (s *server) triggerReleaseMediaRefresh() {
	refresher, ok := s.opts.ReleaseWatch.(interface{ TriggerReleaseMediaRefresh() error })
	if !ok {
		return
	}
	if err := refresher.TriggerReleaseMediaRefresh(); err != nil {
		log.Printf("release watch media refresh after JavDB authentication failed: %v", err)
	}
}

func (s *server) javdbClear(w http.ResponseWriter, r *http.Request) {
	if s.opts.JavDB == nil {
		fail(w, http.StatusServiceUnavailable, "javdb_unavailable", "JavDB 会话管理器不可用。")
		return
	}
	s.javdbCredentialMu.Lock()
	defer s.javdbCredentialMu.Unlock()
	if err := s.store.DeleteIntegrationCredentialAndPreference("javdb_cookie", "javdb_auth_mode"); err != nil {
		fail(w, http.StatusInternalServerError, "javdb_clear_failed", "无法清除加密保存的 JavDB 会话；当前会话仍保留。")
		return
	}
	s.closeJavDBBrowserCandidate(true)
	s.opts.JavDB.Clear()
	s.javdbCredentialStored.Store(false)
	s.javdbCredentialRestoreFailed.Store(false)
	s.javdbBrowserRestoreFailed.Store(false)
	if s.opts.JavDBBrowserClearProfile != nil {
		if err := s.opts.JavDBBrowserClearProfile(); err != nil {
			fail(w, http.StatusInternalServerError, "javdb_profile_clear_failed", "会话已清除，但专用浏览器资料未能删除；检查服务目录权限后重试清除。")
			return
		}
	}
	write(w, http.StatusOK, s.javdbStatusValue(r))
}

func (s *server) javdbStatusValue(r *http.Request) map[string]any {
	if s.opts.JavDB == nil {
		return map[string]any{"configured": false, "mode": "", "status": "not_configured", "secure_transport": secureCredentialTransport(r), "cookie_import_allowed": javdbCookieImportTransport(r), "browser_control_allowed": javdbBrowserControlTransport(r), "persistence_available": s.opts.JavDBPersistenceAvailable, "credential_stored": s.javdbCredentialStored.Load(), "credential_locked": s.javdbCredentialStored.Load() && !s.opts.JavDBPersistenceAvailable, "credential_restore_failed": s.javdbCredentialRestoreFailed.Load()}
	}
	status := s.opts.JavDB.Status()
	lastCheckedAt := ""
	if !status.LastCheckedAt.IsZero() {
		lastCheckedAt = status.LastCheckedAt.UTC().Format(time.RFC3339)
	}
	state := string(status.LastCheck)
	if !status.Configured && status.LastCheck == "" {
		state = "not_configured"
	}
	return map[string]any{
		"configured":                status.Configured,
		"mode":                      string(status.Mode),
		"status":                    state,
		"last_checked_at":           lastCheckedAt,
		"closed":                    status.Closed,
		"secure_transport":          secureCredentialTransport(r),
		"cookie_import_allowed":     javdbCookieImportTransport(r),
		"browser_control_allowed":   javdbBrowserControlTransport(r),
		"persistence_available":     s.opts.JavDBPersistenceAvailable,
		"credential_stored":         s.javdbCredentialStored.Load(),
		"credential_locked":         s.javdbCredentialStored.Load() && !s.opts.JavDBPersistenceAvailable,
		"credential_restore_failed": s.javdbCredentialRestoreFailed.Load(),
	}
}

func trustedLANHTTPTransport(r *http.Request, optInEnv string) bool {
	if secureCredentialTransport(r) {
		return true
	}
	if !strings.EqualFold(strings.TrimSpace(os.Getenv(optInEnv)), "true") {
		return false
	}
	return trustedProxyRequest(r) || trustedClientCIDRRequest(r, "AVDA_HTTP_BROWSER_CONTROL_CIDRS")
}

func javdbCookieImportTransport(r *http.Request) bool {
	return trustedLANHTTPTransport(r, "AVDA_ALLOW_HTTP_COOKIE_IMPORT")
}

func javdbBrowserControlTransport(r *http.Request) bool {
	return trustedLANHTTPTransport(r, "AVDA_ALLOW_HTTP_BROWSER_CONTROL")
}

func secureCredentialTransport(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") && trustedProxyRequest(r) {
		return true
	}
	if !loopbackRequestHost(r.Host) {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// AVDA_TRUSTED_PROXY_CIDRS identifies reverse proxies allowed to assert the
// original HTTPS scheme and, with an explicit opt-in, to carry LAN HTTP browser
// control. Never trust forwarded headers from arbitrary clients.
func trustedProxyRequest(r *http.Request) bool {
	return trustedClientCIDRRequest(r, "AVDA_TRUSTED_PROXY_CIDRS")
}

func trustedClientCIDRRequest(r *http.Request, envName string) bool {
	remoteHost, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	remoteIP := net.ParseIP(remoteHost)
	if remoteIP == nil {
		return false
	}
	for _, value := range strings.Split(os.Getenv(envName), ",") {
		_, network, err := net.ParseCIDR(strings.TrimSpace(value))
		if err == nil && network.Contains(remoteIP) {
			return true
		}
	}
	return false
}

func loopbackRequestHost(hostPort string) bool {
	host := hostPort
	if parsedHost, _, err := net.SplitHostPort(hostPort); err == nil {
		host = parsedHost
	} else if strings.HasPrefix(hostPort, "[") && strings.HasSuffix(hostPort, "]") {
		host = hostPort[1 : len(hostPort)-1]
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
func write(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}
func fail(w http.ResponseWriter, status int, code, message string) {
	write(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}
func problem(w http.ResponseWriter, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, 404, "not_found", "任务不存在")
	} else if errors.Is(err, store.ErrConflict) {
		fail(w, 409, "invalid_state", err.Error())
	} else {
		fail(w, 500, "internal_error", "任务账本操作失败")
	}
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		fail(w, 400, "invalid_json", "请求内容不是有效 JSON 或含未知字段")
		return false
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		fail(w, 400, "invalid_json", "请求只允许一个 JSON 对象")
		return false
	}
	return true
}

type recordsSource struct {
	Status  string `json:"status"`
	Records any    `json:"records"`
	Error   string `json:"error,omitempty"`
}

func (s *server) records(w http.ResponseWriter, r *http.Request) {
	limit := 10
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 50 {
			fail(w, 400, "invalid_limit", "limit 必须在 1 到 50 之间")
			return
		}
		limit = n
	}
	type result struct {
		name   string
		source recordsSource
	}
	results := make(chan result, 3)
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	go func() {
		client := s.mediaServer()
		source := recordsSource{Status: "not_configured", Records: []mediaserver.Item{}}
		if client != nil {
			source.Status = client.ConfigStatus()
			if client.Configured() {
				items, err := client.Recent(ctx, limit)
				if err != nil {
					source.Status = "error"
					source.Error = safeIntegrationError(err)
				} else {
					source.Records = items
					if source.Status != "user_id_missing" {
						source.Status = "connected"
					}
				}
			}
		}
		results <- result{name: "jellyfin", source: source}
	}()
	go func() {
		source := recordsSource{Status: "not_configured", Records: []notion.Record{}}
		if s.opts.Notion != nil && s.opts.Notion.Configured() {
			records, err := s.opts.Notion.Recent(ctx, limit)
			if err != nil {
				source.Status = "error"
				source.Error = safeIntegrationError(err)
			} else {
				source.Status = "connected"
				source.Records = records
			}
		}
		results <- result{name: "notion", source: source}
	}()
	out := map[string]recordsSource{}
	for range 2 {
		value := <-results
		out[value.name] = value.source
	}
	write(w, 200, map[string]any{"media_server": out["jellyfin"], "jellyfin": out["jellyfin"], "notion": out["notion"], "checked_at": time.Now().UTC().Format(time.RFC3339)})
}

type integrationCheckSource struct {
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

type mediaServerCheck struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	integrationCheckSource
}

// checkIntegrations verifies bounded read access and deliberately discards the
// records used for the probe, so connection checks cannot expose library data.
func (s *server) checkIntegrations(w http.ResponseWriter, r *http.Request) {
	type result struct {
		name         string
		source       integrationCheckSource
		mediaServers []mediaServerCheck
	}
	results := make(chan result, 3)
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	go func() {
		source := integrationCheckSource{Status: "not_configured"}
		client := s.mediaServer()
		if fleet, ok := client.(interface {
			CheckInstances(context.Context) []mediaserver.InstanceHealth
		}); ok {
			checks := fleet.CheckInstances(ctx)
			instances := make([]mediaServerCheck, 0, len(checks))
			for _, check := range checks {
				status := integrationCheckSource{Status: check.Status, Error: safeIntegrationError(check.Err)}
				instances = append(instances, mediaServerCheck{ID: check.ID, Name: check.Name, integrationCheckSource: status})
				if status.Status == "error" || status.Status == "connected" && source.Status != "error" || status.Status == "user_id_missing" && source.Status == "not_configured" {
					source = status
				}
			}
			results <- result{name: "jellyfin", source: source, mediaServers: instances}
			return
		}
		if client != nil && client.Configured() {
			_, err := client.Recent(ctx, 1)
			if err != nil {
				source.Status = "error"
				source.Error = safeIntegrationError(err)
			} else if client.ConfigStatus() == "user_id_missing" {
				source.Status = "user_id_missing"
			} else {
				source.Status = "connected"
			}
		}
		results <- result{name: "jellyfin", source: source}
	}()
	go func() {
		source := integrationCheckSource{Status: "not_configured"}
		if s.opts.Notion != nil && s.opts.Notion.Configured() {
			_, err := s.opts.Notion.Recent(ctx, 1)
			if err != nil {
				source.Status = "error"
				source.Error = safeIntegrationError(err)
			} else {
				source.Status = "connected"
			}
		}
		results <- result{name: "notion", source: source}
	}()
	go func() {
		source := integrationCheckSource{Status: "not_configured"}
		if s.opts.JavLibrary != nil && s.opts.JavLibrary.Configured() {
			if err := s.opts.JavLibrary.Check(ctx); err != nil {
				source.Status = "error"
				source.Error = safeIntegrationError(err)
			} else {
				source.Status = "connected"
			}
		}
		results <- result{name: "javlibrary", source: source}
	}()
	out := make(map[string]integrationCheckSource, 3)
	var mediaServers []mediaServerCheck
	for range 3 {
		value := <-results
		out[value.name] = value.source
		if value.name == "jellyfin" {
			mediaServers = value.mediaServers
		}
	}
	write(w, http.StatusOK, map[string]any{
		"checked_at":    time.Now().UTC().Format(time.RFC3339),
		"media_server":  out["jellyfin"],
		"media_servers": mediaServers,
		"jellyfin":      out["jellyfin"],
		"notion":        out["notion"],
		"javlibrary":    out["javlibrary"],
	})
}

func safeIntegrationError(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
func (s *server) settings(w http.ResponseWriter, r *http.Request) {
	if r.Method == "PATCH" {
		s.integrationWriteMu.Lock()
		defer s.integrationWriteMu.Unlock()
	}
	value, err := s.store.Settings()
	if err != nil {
		problem(w, err)
		return
	}
	if !value.Runtime.Configured {
		value.Runtime = s.runtimeSettings()
	}
	if r.Method == "PATCH" {
		var patch struct {
			EnabledAdapters     *[]string                           `json:"enabled_adapters"`
			DirectoryLayout     *string                             `json:"directory_layout"`
			MaxAttempts         *int                                `json:"max_attempts"`
			Processing          *domain.ProcessingSettings          `json:"processing"`
			Runtime             *domain.RuntimeSettings             `json:"runtime"`
			ReleaseWatch        *domain.ReleaseWatchSettings        `json:"release_watch"`
			DatabaseMaintenance *domain.DatabaseMaintenanceSettings `json:"database_maintenance"`
			ImageCache          *domain.ImageCacheSettings          `json:"image_cache"`
		}
		if !decode(w, r, &patch) {
			return
		}
		if patch.EnabledAdapters != nil {
			value.EnabledAdapters = *patch.EnabledAdapters
		}
		if patch.DirectoryLayout != nil {
			value.DirectoryLayout = *patch.DirectoryLayout
		}
		if patch.MaxAttempts != nil {
			value.MaxAttempts = *patch.MaxAttempts
		}
		if patch.Processing != nil {
			value.Processing = *patch.Processing
		}
		if patch.Runtime != nil {
			value.Runtime = *patch.Runtime
			value.Runtime.Configured = true
		}
		if patch.ReleaseWatch != nil {
			value.ReleaseWatch = *patch.ReleaseWatch
		}
		if patch.DatabaseMaintenance != nil {
			value.DatabaseMaintenance = *patch.DatabaseMaintenance
		}
		if patch.ImageCache != nil {
			value.ImageCache = *patch.ImageCache
		}
		if err = s.store.SaveSettings(value); err != nil {
			fail(w, 400, "invalid_settings", err.Error())
			return
		}
		value.Runtime = s.runtimeSettings()
		if s.opts.ImageCache != nil {
			s.opts.ImageCache.Configure(imagecache.PolicyFromSettings(value.ImageCache))
		}
	}
	write(w, 200, value)
}

func directoryConfigPayload(value domain.DirectoryConfig, configured bool) map[string]any {
	return map[string]any{
		"import_root":        value.ImportRoot,
		"import_roots":       value.ImportRoots,
		"import_directories": importDirectoryChoices(value.ImportRoots),
		"library_root":       value.LibraryRoot,
		"configured":         configured,
	}
}

func (s *server) directories(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		value := domain.NormalizeDirectoryConfig(s.currentDirectoryConfig())
		write(w, http.StatusOK, directoryConfigPayload(value, value.Configured))
		return
	}
	var value domain.DirectoryConfig
	if !decode(w, r, &value) {
		return
	}
	value = domain.NormalizeDirectoryConfig(value)
	value.LibraryRoot = strings.TrimSpace(value.LibraryRoot)
	if err := validateDirectoryConfig(value); err != nil {
		fail(w, http.StatusBadRequest, "invalid_directories", err.Error())
		return
	}
	if err := s.store.SaveDirectoryConfig(value); err != nil {
		problem(w, err)
		return
	}
	s.store.SetActiveDirectoryConfig(value)
	write(w, http.StatusOK, directoryConfigPayload(value, true))
}
func (s *server) events(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		fail(w, 500, "stream_unavailable", "实时通知不可用")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		if _, err := fmt.Fprint(w, "event: invalidate\ndata: {}\n\n"); err != nil {
			return
		}
		flusher.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *server) capabilities(w http.ResponseWriter, r *http.Request) {
	cfg := s.currentFileConfig()
	settings, settingsErr := s.store.Settings()
	conflictPolicy := "skip"
	if settingsErr == nil && settings.Processing.ConflictPolicy != "" {
		conflictPolicy = settings.Processing.ConflictPolicy
	}
	fm, dm := cfg.FileMode, cfg.DirMode
	if fm == 0 {
		fm = 0644
	}
	if dm == 0 {
		dm = 0755
	}
	write(w, 200, map[string]any{"file_mode": fmt.Sprintf("%04o", fm), "directory_mode": fmt.Sprintf("%04o", dm), "conflict_policy": conflictPolicy, "uid": cfg.UID, "gid": cfg.GID, "import_root_configured": len(files.ConfiguredImportRootKeys(cfg)) > 0, "import_directories": importDirectoryChoices(cfg.ImportRoots), "library_root_configured": strings.TrimSpace(cfg.LibraryRoot) != ""})
}
