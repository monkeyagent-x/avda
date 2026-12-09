package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"avda/internal/dbmaintenance"
	"avda/internal/domain"
	"avda/internal/httpapi"
	"avda/internal/imagecache"
	"avda/internal/integrationconfig"
	"avda/internal/integrations/emby"
	"avda/internal/integrations/javdb"
	"avda/internal/integrations/javdb/chromium"
	"avda/internal/integrations/javlibrary"
	"avda/internal/integrations/jellyfin"
	"avda/internal/integrations/magnets"
	"avda/internal/integrations/mediaserver"
	"avda/internal/integrations/notion"
	"avda/internal/integrations/subtitlecat"
	"avda/internal/metadata"
	"avda/internal/metadatapi"
	"avda/internal/releasewatch"
	"avda/internal/runtimeconfig"
	"avda/internal/store"
	"avda/internal/webui"
	"avda/internal/workflowprocessor"
	"avda/internal/workflowruntime"
)

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func mountAtBasePath(basePath string, next http.Handler) http.Handler {
	basePath = strings.TrimRight(strings.TrimSpace(basePath), "/")
	if basePath == "" || basePath == "/" {
		return next
	}
	if !strings.HasPrefix(basePath, "/") {
		basePath = "/" + basePath
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == basePath {
			http.Redirect(w, r, basePath+"/", http.StatusPermanentRedirect)
			return
		}
		if !strings.HasPrefix(r.URL.Path, basePath+"/") {
			http.NotFound(w, r)
			return
		}
		cloned := r.Clone(r.Context())
		cloned.URL.Path = strings.TrimPrefix(r.URL.Path, basePath)
		if r.URL.RawPath != "" {
			cloned.URL.RawPath = strings.TrimPrefix(r.URL.RawPath, basePath)
		}
		next.ServeHTTP(w, cloned)
	})
}

func loadJavDBEncryptionKey(path string) ([]byte, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	encoded, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("unable to read AVDA_JAVDB_KEY_FILE")
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(encoded)))
	if err != nil || len(key) != 32 {
		return nil, errors.New("AVDA_JAVDB_KEY_FILE must contain a base64-encoded 32-byte key")
	}
	return key, nil
}

func loadAria2EncryptionKey(path string) ([]byte, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	encoded, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("unable to read AVDA_ARIA2_KEY_FILE")
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(encoded)))
	if err != nil || len(key) != 32 {
		return nil, errors.New("AVDA_ARIA2_KEY_FILE must contain a base64-encoded 32-byte key")
	}
	return key, nil
}

func loadOrCreateEncryptionKey(path, envName string) ([]byte, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("%s key path is empty", envName)
	}
	if _, err := os.Stat(path); err == nil {
		return readEncryptionKey(path, envName)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("unable to access %s", envName)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, fmt.Errorf("unable to create private key directory for %s", envName)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("unable to generate %s encryption key", envName)
	}
	contents := []byte(base64.StdEncoding.EncodeToString(key) + "\n")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return readEncryptionKey(path, envName)
	}
	if err != nil {
		return nil, fmt.Errorf("unable to create private key file for %s", envName)
	}
	if _, err = file.Write(contents); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return nil, fmt.Errorf("unable to write private key file for %s", envName)
	}
	if err = file.Sync(); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("unable to persist private key file for %s", envName)
	}
	if err = file.Close(); err != nil {
		return nil, fmt.Errorf("unable to close private key file for %s", envName)
	}
	return key, nil
}

func readEncryptionKey(path, envName string) ([]byte, error) {
	encoded, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("unable to read %s", envName)
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(encoded)))
	if err != nil || len(key) != 32 {
		return nil, fmt.Errorf("%s must contain a base64-encoded 32-byte key", envName)
	}
	return key, nil
}

func newJavDBTransport() (http.RoundTripper, func(), error) {
	log.Printf("JavDB Cookie requests use HTTP")
	return javdb.NewHTTPTransport()
}

// javdbLoginBrowser chooses the interactive login browser. AVDA_JAVDB_BROWSER_MODE
// is "system" or "docker". An empty mode uses the Docker sidecar when
// AVDA_JAVDB_BROWSER_URL is set, and otherwise uses the system Chromium.
func javdbLoginBrowser() (mode, debuggerURL string) {
	mode = strings.ToLower(strings.TrimSpace(os.Getenv("AVDA_JAVDB_BROWSER_MODE")))
	debuggerURL = strings.TrimSpace(os.Getenv("AVDA_JAVDB_BROWSER_URL"))
	switch mode {
	case "", "system", "chromium":
		if mode == "" && debuggerURL != "" {
			return "docker", debuggerURL
		}
		return "system", ""
	case "docker", "sidecar":
		if debuggerURL == "" {
			debuggerURL = "http://127.0.0.1:9222"
		}
		return "docker", debuggerURL
	default:
		log.Printf("unknown AVDA_JAVDB_BROWSER_MODE %q; JavDB login uses system Chromium", mode)
		return "system", ""
	}
}

func chromiumExecutableFromEnv() string {
	if configured := strings.TrimSpace(os.Getenv("AVDA_CHROMIUM_PATH")); configured != "" {
		if path, err := exec.LookPath(configured); err == nil {
			return path
		}
		return ""
	}
	for _, candidate := range []string{
		"chromium", "chromium-browser", "google-chrome", "google-chrome-stable",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
	} {
		if path, err := exec.LookPath(candidate); err == nil {
			return path
		}
	}
	return ""
}

func main() {
	if err := run(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
func run() error {
	addr := env("AVDA_ADDR", "127.0.0.1:8787")
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid AVDA_ADDR: %w", err)
	}
	token := os.Getenv("AVDA_ADMIN_TOKEN")
	databasePath := env("AVDA_DB_PATH", "data/avda.db")
	javdbKeyPath := strings.TrimSpace(os.Getenv("AVDA_JAVDB_KEY_FILE"))
	if javdbKeyPath == "" {
		javdbKeyPath = databasePath + ".javdb.key"
	}
	aria2KeyPath := strings.TrimSpace(os.Getenv("AVDA_ARIA2_KEY_FILE"))
	if aria2KeyPath == "" {
		aria2KeyPath = databasePath + ".aria2.key"
	}
	javdbEncryptionKey, err := loadOrCreateEncryptionKey(javdbKeyPath, "AVDA_JAVDB_KEY_FILE")
	if err != nil {
		return err
	}
	aria2EncryptionKey, err := loadOrCreateEncryptionKey(aria2KeyPath, "AVDA_ARIA2_KEY_FILE")
	if err != nil {
		return err
	}
	fileConfig, err := runtimeconfig.FilesFromEnv()
	if err != nil {
		return err
	}
	st, err := store.Open(databasePath)
	if err != nil {
		return err
	}
	defer st.Close()
	bootstrapUser := strings.TrimSpace(os.Getenv("AVDA_ADMIN_USERNAME"))
	bootstrapPass := os.Getenv("AVDA_ADMIN_PASSWORD")
	if bootstrapUser != "" || bootstrapPass != "" {
		if bootstrapUser == "" || bootstrapPass == "" {
			return errors.New("AVDA_ADMIN_USERNAME and AVDA_ADMIN_PASSWORD must both be set when bootstrapping an admin account")
		}
		created, err := st.EnsureBootstrapAdmin(bootstrapUser, bootstrapPass)
		if err != nil {
			return fmt.Errorf("bootstrap admin account: %w", err)
		}
		if created {
			log.Printf("initialized admin account %q from environment", bootstrapUser)
		}
	}
	hasAuthUsers, err := st.HasAuthUsers()
	if err != nil {
		return fmt.Errorf("check auth users: %w", err)
	}
	ip := net.ParseIP(host)
	if host != "localhost" && (ip == nil || !ip.IsLoopback()) && token == "" && !hasAuthUsers {
		return errors.New("AVDA_ADMIN_TOKEN or AVDA_ADMIN_USERNAME/AVDA_ADMIN_PASSWORD (or an initialized admin account) is required when listening beyond loopback")
	}
	appSettings, err := st.Settings()
	if err != nil {
		return fmt.Errorf("load application settings: %w", err)
	}
	if !appSettings.Runtime.Configured {
		uid, gid := fileConfig.UID, fileConfig.GID
		appSettings.Runtime = domain.RuntimeSettings{
			Configured:    true,
			FileMode:      fmt.Sprintf("%04o", fileConfig.FileMode),
			DirectoryMode: fmt.Sprintf("%04o", fileConfig.DirMode),
			UID:           uid,
			GID:           gid,
		}
		if err = st.SaveSettings(appSettings); err != nil {
			return fmt.Errorf("initialize runtime settings: %w", err)
		}
	}
	fileMode, parseErr := strconv.ParseUint(appSettings.Runtime.FileMode, 8, 12)
	if parseErr != nil {
		return errors.New("saved file mode is invalid")
	}
	directoryMode, parseErr := strconv.ParseUint(appSettings.Runtime.DirectoryMode, 8, 12)
	if parseErr != nil {
		return errors.New("saved directory mode is invalid")
	}
	fileConfig.FileMode = os.FileMode(fileMode)
	fileConfig.DirMode = os.FileMode(directoryMode)
	fileConfig.UID = appSettings.Runtime.UID
	fileConfig.GID = appSettings.Runtime.GID
	if err = st.EnsureDefaultWorkflow(); err != nil {
		return fmt.Errorf("initialize default workflow: %w", err)
	}
	if err = st.EnsureActorDirectoryAuditWorkflow(); err != nil {
		return fmt.Errorf("initialize actor directory audit task: %w", err)
	}
	directoryConfig, err := st.DirectoryConfig()
	if err != nil {
		return err
	}
	if directoryConfig.Configured {
		directoryConfig = domain.NormalizeDirectoryConfig(directoryConfig)
		fileConfig.ImportRoots = append([]string(nil), directoryConfig.ImportRoots...)
		fileConfig.ImportRoot = directoryConfig.ImportRoot
		fileConfig.LibraryRoot = directoryConfig.LibraryRoot
	} else if fileConfig.ImportRoot != "" {
		fileConfig.ImportRoots = []string{fileConfig.ImportRoot}
	}
	st.SetActiveDirectoryConfig(domain.NormalizeDirectoryConfig(domain.DirectoryConfig{ImportRoot: fileConfig.ImportRoot, ImportRoots: fileConfig.ImportRoots, LibraryRoot: fileConfig.LibraryRoot, Configured: true}))
	configuredIntegrations := integrationconfig.DefaultsFromEnv(os.Getenv)
	storedIntegrationConfig, configErr := st.LoadIntegrationCredential("integration_settings")
	if configErr == nil {
		configuredIntegrations, err = integrationconfig.Decrypt(storedIntegrationConfig, javdbEncryptionKey)
		if err != nil {
			return errors.New("saved integration settings could not be decrypted; verify AVDA_JAVDB_KEY_FILE")
		}
	} else if !errors.Is(configErr, sql.ErrNoRows) {
		return configErr
	}
	mediaServerRegistry := mediaserver.NewRegistry()
	if err = mediaServerRegistry.Register(integrationconfig.ProviderJellyfin, func(config mediaserver.Config) (mediaserver.Adapter, error) {
		return jellyfin.New(jellyfin.Config{URL: config.URL, APIKey: config.APIKey, UserID: config.UserID})
	}); err != nil {
		return err
	}
	if err = mediaServerRegistry.Register(integrationconfig.ProviderEmby, func(config mediaserver.Config) (mediaserver.Adapter, error) {
		return emby.New(emby.Config{URL: config.URL, APIKey: config.APIKey, UserID: config.UserID})
	}); err != nil {
		return err
	}
	mediaServers, err := mediaserver.NewFleet(mediaServerRegistry, configuredIntegrations.MediaServerInstances())
	if err != nil {
		return err
	}
	defer mediaServers.Close()
	dataSourceID := configuredIntegrations.Notion.DataSourceID
	dataSourcePreference, preferenceErr := st.IntegrationPreference("notion_data_source_id")
	if preferenceErr == nil && configuredIntegrations.Notion.Token != "" {
		dataSourceID = dataSourcePreference
	} else if preferenceErr != nil && !errors.Is(preferenceErr, sql.ErrNoRows) {
		return preferenceErr
	}
	notionConfig, err := notion.NewConfig(configuredIntegrations.Notion.Token, dataSourceID, configuredIntegrations.Notion.APIVersion)
	if err != nil {
		return err
	}
	notionManager, err := notion.NewManager(notionConfig)
	if err != nil {
		return err
	}
	defer notionManager.Close()
	javlibraryManager, err := javlibrary.NewManager(configuredIntegrations.JavLibrary.Cookie)
	if err != nil {
		return errors.New("invalid saved JavLibrary session")
	}
	defer javlibraryManager.Close()
	javdbTransport, closeJavDBTransport, err := newJavDBTransport()
	if err != nil {
		return errors.New("failed to initialize JavDB HTTP transport")
	}
	defer closeJavDBTransport()
	javdbManager, err := javdb.NewSessionManager(javdbTransport, 0)
	if err != nil {
		return err
	}
	var browserFactoryOwner *managedJavDBBrowserFactory
	defer func() {
		javdbManager.Close()
		browserFactoryOwner.CloseAll()
	}()
	profileDir := strings.TrimSpace(os.Getenv("AVDA_JAVDB_PROFILE_DIR"))
	if profileDir == "" {
		profileDir = filepath.Join(filepath.Dir(env("AVDA_DB_PATH", "data/avda.db")), "javdb-profile")
	}
	profileDir, err = filepath.Abs(profileDir)
	if err != nil {
		return errors.New("invalid AVDA_JAVDB_PROFILE_DIR")
	}
	chromiumPath := chromiumExecutableFromEnv()
	browserMode, browserURL := javdbLoginBrowser()
	var javdbBrowserFactory func(context.Context) (javdb.InteractiveBrowserSession, error)
	javdbBrowserClearProfile := func() error { return chromium.ClearProfile(profileDir) }
	switch browserMode {
	case "docker":
		browserFactoryOwner = &managedJavDBBrowserFactory{config: chromium.Config{
			DebuggerURL:    browserURL,
			ViewportWidth:  1280,
			ViewportHeight: 1080,
			StartupTimeout: 20 * time.Second,
		}}
		javdbBrowserFactory = browserFactoryOwner.Open
		javdbBrowserClearProfile = func() error {
			clearCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			return chromium.ClearRemoteCookies(clearCtx, browserURL)
		}
		log.Printf("JavDB login browser attaches to the Docker sidecar")
	default:
		if chromiumPath != "" {
			browserFactoryOwner = &managedJavDBBrowserFactory{config: chromium.Config{
				ExecutablePath: chromiumPath,
				ProfileDir:     profileDir,
				ViewportWidth:  1280,
				ViewportHeight: 1080,
				StartupTimeout: 20 * time.Second,
			}}
			javdbBrowserFactory = browserFactoryOwner.Open
			log.Printf("JavDB login browser uses system Chromium")
		}
	}
	credentialStored := false
	credentialRestoreFailed := false
	browserRestoreFailed := false
	var startupBrowser javdb.InteractiveBrowserSession
	authMode, modeErr := st.IntegrationPreference("javdb_auth_mode")
	if modeErr != nil && !errors.Is(modeErr, sql.ErrNoRows) {
		return errors.New("unable to read the saved JavDB session mode")
	}
	if encryptedCookie, loadErr := st.LoadIntegrationCredential("javdb_cookie"); loadErr == nil {
		credentialStored = true
		if authMode != string(javdb.ModeExclusiveBrowser) && len(javdbEncryptionKey) == 32 {
			restoreCtx, cancelRestore := context.WithTimeout(context.Background(), 20*time.Second)
			_, restoreErr := javdbManager.RestoreCookie(restoreCtx, encryptedCookie, javdbEncryptionKey)
			cancelRestore()
			credentialRestoreFailed = restoreErr != nil
		}
	} else if !errors.Is(loadErr, sql.ErrNoRows) {
		return errors.New("unable to read the saved JavDB credential")
	}
	if authMode == string(javdb.ModeExclusiveBrowser) {
		if javdbBrowserFactory == nil {
			browserRestoreFailed = true
		} else {
			restoreCtx, cancelRestore := context.WithTimeout(context.Background(), 25*time.Second)
			browser, openErr := javdbBrowserFactory(restoreCtx)
			if openErr != nil {
				browserRestoreFailed = true
			} else {
				startupBrowser = browser
				if navErr := browser.NavigateLogin(restoreCtx); navErr != nil {
					_ = browser.Close()
					startupBrowser = nil
					browserRestoreFailed = true
				} else if check := javdbManager.CheckBrowserCandidate(restoreCtx, browser); check.Status == javdb.StatusAuthenticated {
					if installed := javdbManager.ReplaceBrowserSession(restoreCtx, browser); installed.Status == javdb.StatusAuthenticated {
						browserRestoreFailed = false
					} else {
						startupBrowser = nil
						browserRestoreFailed = true
					}
				}
			}
			cancelRestore()
		}
	}
	metadataRuntime, err := metadatapi.NewRuntime(configuredIntegrations, javdbManager)
	if err != nil {
		return err
	}
	registry := metadataRuntime.Adapters()
	metadataHandler := metadataRuntime.Handler()
	coordinator := metadata.Coordinator{Adapters: registry}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	runtimeCtx, cancelRuntime := context.WithCancel(ctx)
	defer cancelRuntime()
	go dbmaintenance.Run(runtimeCtx, st)
	imageCache, err := imagecache.NewPersistent(databasePath + ".image-cache")
	if err != nil {
		return fmt.Errorf("initialize image cache: %w", err)
	}
	imageCache.Configure(imagecache.PolicyFromSettings(appSettings.ImageCache))
	go imageCache.Run(runtimeCtx)
	subtitleProvider := subtitlecat.NewClient(nil)
	workflowProcessor := workflowprocessor.NewWithJavLibraryAndSubtitles(st, coordinator, fileConfig, notionManager, mediaServers, javdbManager, javlibraryManager, subtitleProvider)
	workflowScheduler := workflowruntime.NewScheduler(st, fileConfig.ImportRoot, workflowProcessor)
	workflowDone := make(chan error, 1)
	go func() { workflowDone <- workflowScheduler.Run(runtimeCtx) }()
	releasePoller := releasewatch.NewPoller(st, javdbManager)
	releasePoller.SetMetadataAdapters(registry)
	releasePoller.SetWorkflowDispatcher(workflowScheduler)
	releaseDone := make(chan error, 1)
	go func() { releaseDone <- releasePoller.Run(runtimeCtx) }()
	handler := httpapi.New(st, httpapi.Options{FileConfig: fileConfig, AdminToken: token, Static: webui.Handler(), Metadata: metadataHandler, MetadataRuntime: metadataRuntime, MediaServer: mediaServers, LocalSearchRoots: []string{fileConfig.ImportRoot, fileConfig.LibraryRoot}, LocalSearchRootLabels: []string{"导入目录", "媒体库"}, JavDB: javdbManager, JavDBEncryptionKey: javdbEncryptionKey, Aria2EncryptionKey: aria2EncryptionKey, JavDBPersistenceAvailable: len(javdbEncryptionKey) == 32, JavDBCredentialStored: credentialStored, JavDBCredentialRestoreFailed: credentialRestoreFailed, JavDBBrowserFactory: javdbBrowserFactory, JavDBBrowserBackend: browserMode, JavDBBrowserSession: startupBrowser, JavDBBrowserRestoreFailed: browserRestoreFailed, JavDBBrowserClearProfile: javdbBrowserClearProfile, Notion: notionManager, JavLibrary: javlibraryManager, Subtitles: subtitleProvider, Magnets: magnets.NewClient(nil), ImageCache: imageCache, IntegrationConfig: configuredIntegrations, IntegrationConfigPersistenceAvailable: len(javdbEncryptionKey) == 32, WorkflowScanTrigger: workflowScheduler, WorkflowCandidateResumer: workflowScheduler, ReleaseWatch: releasePoller})
	handler = mountAtBasePath(os.Getenv("AVDA_BASE_PATH"), handler)
	server := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx }, IdleTimeout: 60 * time.Second}
	serveDone := make(chan error, 1)
	go func() {
		log.Printf("AVDA listening on %s", addr)
		serveDone <- server.ListenAndServe()
	}()
	var runErr error
	workflowExited := false
	releaseExited := false
	select {
	case <-ctx.Done():
	case runErr = <-workflowDone:
		workflowExited = true
	case runErr = <-releaseDone:
		releaseExited = true
	case runErr = <-serveDone:
		if errors.Is(runErr, http.ErrServerClosed) {
			runErr = nil
		}
	}
	cancelRuntime()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err = server.Shutdown(shutdownCtx); err != nil {
		server.Close()
		if runErr == nil {
			runErr = err
		}
	}
	if !workflowExited {
		if err = <-workflowDone; runErr == nil {
			runErr = err
		}
	}
	if !releaseExited {
		if err = <-releaseDone; runErr == nil {
			runErr = err
		}
	}
	return runErr
}
