package domain

import (
	"avda/internal/metadata"
	"encoding/json"
)

// Operation records one atomic capability, optionally owned by a work context
// or by a workflow candidate. Ownership is explicit and never inferred from
// the media identity alone.
type Operation struct {
	ID                   string          `json:"id"`
	Kind                 string          `json:"kind"`
	Status               string          `json:"status"`
	MediaKey             string          `json:"media_key,omitempty"`
	WorkContextID        string          `json:"work_context_id,omitempty"`
	WorkflowCandidateID  string          `json:"workflow_candidate_id,omitempty"`
	WorkflowID           string          `json:"workflow_id,omitempty"`
	WorkflowRunID        string          `json:"workflow_run_id,omitempty"`
	WorkflowSourceRootID string          `json:"workflow_source_root_id,omitempty"`
	WorkflowSourcePath   string          `json:"workflow_source_path,omitempty"`
	InboxClosedAt        string          `json:"inbox_closed_at,omitempty"`
	GroupID              string          `json:"group_id,omitempty"`
	RetryOf              string          `json:"retry_of,omitempty"`
	IdempotencyKey       string          `json:"idempotency_key,omitempty"`
	Input                json.RawMessage `json:"input,omitempty"`
	Result               json.RawMessage `json:"result,omitempty"`
	Progress             json.RawMessage `json:"progress,omitempty"`
	ErrorCode            string          `json:"error_code,omitempty"`
	ErrorMessage         string          `json:"error_message,omitempty"`
	Attempts             int             `json:"attempts"`
	MaxAttempts          int             `json:"max_attempts"`
	CreatedAt            string          `json:"created_at"`
	UpdatedAt            string          `json:"updated_at"`
	Title                string          `json:"-"`
	CoverURL             string          `json:"-"`
}

// OperationProgress is a small durable snapshot for long-running independent
// operations. It is deliberately not an event stream: the newest position is
// enough to resume the UI after a refresh.
type OperationProgress struct {
	Phase       string `json:"phase"`
	CurrentFile string `json:"current_file,omitempty"`
	BytesDone   int64  `json:"bytes_done"`
	BytesTotal  int64  `json:"bytes_total"`
	UpdatedAt   string `json:"updated_at"`
}

type OperationEvent struct {
	ID          int64  `json:"id"`
	OperationID string `json:"operation_id"`
	Type        string `json:"type"`
	Message     string `json:"message"`
	CreatedAt   string `json:"created_at"`
}

// RescrapeBatchSummary holds compact per-batch counts stored on the parent
// operation's progress_json / result_json without embedding all item plans.
type RescrapeBatchSummary struct {
	PreviewOperationID string `json:"preview_operation_id,omitempty"`
	Total              int    `json:"total"`
	Pending            int    `json:"pending"`
	Running            int    `json:"running"`
	Succeeded          int    `json:"succeeded"`
	NeedsReview        int    `json:"needs_review"`
	Failed             int    `json:"failed"`
	Skipped            int    `json:"skipped"`
	Saved              int    `json:"saved,omitempty"`
	Unchanged          int    `json:"unchanged,omitempty"`
}

// RescrapeBatchItem stores the durable per-work progress, plan, and apply
// receipt for one entry in a batch library rescrape operation.
type RescrapeBatchItem struct {
	ID                int64           `json:"id"`
	OperationID       string          `json:"operation_id"`
	ItemIndex         int             `json:"item_index"`
	TargetPath        string          `json:"target_path"`
	Number            string          `json:"number"`
	Status            string          `json:"status"`
	PlanVersion       string          `json:"plan_version,omitempty"`
	ErrorCode         string          `json:"error_code,omitempty"`
	ErrorMessage      string          `json:"error_message,omitempty"`
	Warnings          []string        `json:"warnings,omitempty"`
	Blockers          []string        `json:"blockers,omitempty"`
	PreviewResult     json.RawMessage `json:"preview_result,omitempty"`
	ApplyStatus       string          `json:"apply_status,omitempty"`
	ApplyErrorCode    string          `json:"apply_error_code,omitempty"`
	ApplyErrorMessage string          `json:"apply_error_message,omitempty"`
	ApplyResult       json.RawMessage `json:"apply_result,omitempty"`
	CreatedAt         string          `json:"created_at"`
	UpdatedAt         string          `json:"updated_at"`
}

func IsEmbyDirectoryOutput(nfo, poster, cover string) bool {
	return nfo == "movie.nfo" && poster == "poster" && cover == "fanart"
}

type Settings struct {
	EnabledAdapters     []string                    `json:"enabled_adapters"`
	DirectoryLayout     string                      `json:"directory_layout"`
	MaxAttempts         int                         `json:"max_attempts"`
	Processing          ProcessingSettings          `json:"processing"`
	Runtime             RuntimeSettings             `json:"runtime"`
	ReleaseWatch        ReleaseWatchSettings        `json:"release_watch"`
	DatabaseMaintenance DatabaseMaintenanceSettings `json:"database_maintenance"`
	ImageCache          ImageCacheSettings          `json:"image_cache"`
}

type ImageCacheSettings struct {
	MemoryEnabled     bool `json:"memory_enabled"`
	DiskEnabled       bool `json:"disk_enabled"`
	MemoryMaxMiB      int  `json:"memory_max_mib"`
	DiskMaxGiB        int  `json:"disk_max_gib"`
	RefreshMinutes    int  `json:"refresh_minutes"`
	MemoryIdleMinutes int  `json:"memory_idle_minutes"`
	DiskIdleDays      int  `json:"disk_idle_days"`
	ConcurrentFetches int  `json:"concurrent_fetches"`
	StaleOnError      bool `json:"stale_on_error"`
}

// DatabaseMaintenanceSettings controls retention of terminal history. User-curated
// release items and lists are intentionally outside the automatic cleanup scope.
type DatabaseMaintenanceSettings struct {
	AutomaticCleanupEnabled    bool `json:"automatic_cleanup_enabled"`
	AutomaticCompactionEnabled bool `json:"automatic_compaction_enabled"`
	RetentionDays              int  `json:"retention_days"`
}

type ReleaseWatchSettings struct {
	DefaultAddAction   string   `json:"default_add_action"`
	DefaultAVDAListID  string   `json:"default_avda_list_id"`
	DefaultJavDBListID string   `json:"default_javdb_list_id"`
	BlacklistKeywords  []string `json:"blacklist_keywords"`
	BlacklistNumbers   []string `json:"blacklist_numbers"`
	BlacklistActresses []string `json:"blacklist_actresses"`
}

// RuntimeSettings stores file permission defaults. Write actions are selected
// explicitly by workflows or direct user actions, so no process-wide gate is
// part of this configuration.
type RuntimeSettings struct {
	Configured    bool   `json:"configured"`
	FileMode      string `json:"file_mode"`
	DirectoryMode string `json:"directory_mode"`
	UID           *int   `json:"uid,omitempty"`
	GID           *int   `json:"gid,omitempty"`
}
type ProcessingSettings struct {
	FolderTemplate         string                      `json:"folder_template"`
	FileTemplate           string                      `json:"file_template"`
	NFOFilename            string                      `json:"nfo_filename"`
	CoverFilename          string                      `json:"cover_filename"`
	PosterFilename         string                      `json:"poster_filename"`
	ScreenshotFormat       string                      `json:"screenshot_format"`
	MaxTitleLength         int                         `json:"max_title_length"`
	MaxPathLength          int                         `json:"max_path_length"`
	MultiActorPolicy       string                      `json:"multi_actor_policy"`
	ConflictPolicy         string                      `json:"conflict_policy"`
	ActorSeparator         string                      `json:"actor_separator"`
	IncludeSidecars        bool                        `json:"include_sidecars"`
	SidecarExtensions      []string                    `json:"sidecar_extensions"`
	WriteNFO               bool                        `json:"write_nfo"`
	DownloadCover          bool                        `json:"download_cover"`
	DownloadPoster         bool                        `json:"download_poster"`
	DownloadScreenshots    bool                        `json:"download_screenshots"`
	DownloadTimeoutSeconds int                         `json:"download_timeout_seconds"`
	Normalization          metadata.NormalizationRules `json:"normalization"`
	FavoriteGenres         []string                    `json:"favorite_genres"`
	ActorDirectoryAliases  []ActorDirectoryAliasRule   `json:"actor_directory_aliases"`
}

// ActorDirectoryAliasRule keeps a confirmed directory spelling for future
// actor-layout imports without changing the actor name stored in metadata/NFO.
type ActorDirectoryAliasRule struct {
	Canonical string   `json:"canonical"`
	Aliases   []string `json:"aliases"`
}

type ActorDirectoryAuditTask struct {
	ID          string                          `json:"id"`
	Root        string                          `json:"root"`
	Status      string                          `json:"status"`
	Directories []ActorDirectoryAuditEntry      `json:"directories"`
	Suggestions []ActorDirectoryAuditSuggestion `json:"suggestions"`
	Groups      []ActorDirectoryAuditGroup      `json:"groups"`
	Error       string                          `json:"error,omitempty"`
	CreatedAt   string                          `json:"created_at"`
	UpdatedAt   string                          `json:"updated_at"`
}

type ActorDirectoryAuditSuggestion struct {
	CanonicalName  string   `json:"canonical_name"`
	DirectoryPaths []string `json:"directory_paths"`
	Aliases        []string `json:"aliases"`
	Reason         string   `json:"reason"`
}

type ActorDirectoryWorkEvidence struct {
	Path           string   `json:"path"`
	Number         string   `json:"number,omitempty"`
	NumberConflict bool     `json:"number_conflict,omitempty"`
	ActorNames     []string `json:"actor_names,omitempty"`
	VideoCount     int      `json:"video_count"`
	TotalBytes     int64    `json:"total_bytes"`
}

type ActorDirectoryAuditEntry struct {
	Path       string                       `json:"path"`
	Name       string                       `json:"name"`
	WorkCount  int                          `json:"work_count"`
	VideoCount int                          `json:"video_count"`
	NFOCount   int                          `json:"nfo_count"`
	TotalBytes int64                        `json:"total_bytes"`
	ActorNames []string                     `json:"actor_names,omitempty"`
	Works      []ActorDirectoryWorkEvidence `json:"works,omitempty"`
}

type ActorDirectoryAuditGroup struct {
	ID                string                           `json:"id"`
	DirectoryPaths    []string                         `json:"directory_paths"`
	CanonicalName     string                           `json:"canonical_name"`
	Aliases           []string                         `json:"aliases"`
	IdentityStatus    string                           `json:"identity_status,omitempty"`
	IdentityEvidence  []ActorDirectoryIdentityEvidence `json:"identity_evidence,omitempty"`
	State             string                           `json:"state"`
	Preview           []ActorDirectoryMovePreview      `json:"preview,omitempty"`
	WorkPreview       []ActorDirectoryWorkPreview      `json:"work_preview,omitempty"`
	SelectedWorkPaths []string                         `json:"selected_work_paths,omitempty"`
	MoveCount         int                              `json:"move_count"`
	IdenticalCount    int                              `json:"identical_count"`
	ConflictCount     int                              `json:"conflict_count"`
	TotalBytes        int64                            `json:"total_bytes"`
	Blockers          []string                         `json:"blockers,omitempty"`
	Message           string                           `json:"message,omitempty"`
	AppliedAt         string                           `json:"applied_at,omitempty"`
	AliasesSaved      bool                             `json:"aliases_saved"`
}

type ActorDirectoryIdentityEvidence struct {
	DirectoryPath string   `json:"directory_path"`
	QueryName     string   `json:"query_name"`
	CanonicalName string   `json:"canonical_name"`
	Aliases       []string `json:"aliases,omitempty"`
	Source        string   `json:"source"`
	Provider      string   `json:"provider,omitempty"`
	ProviderID    string   `json:"provider_id,omitempty"`
	Homepage      string   `json:"homepage,omitempty"`
	LookupStatus  string   `json:"lookup_status,omitempty"`
	Error         string   `json:"error,omitempty"`
	Matched       bool     `json:"matched"`
}

type ActorDirectoryWorkPreview struct {
	SourcePath string                      `json:"source_path"`
	TargetPath string                      `json:"target_path"`
	Selected   bool                        `json:"selected"`
	Action     string                      `json:"action"`
	MoveCount  int                         `json:"move_count"`
	TotalBytes int64                       `json:"total_bytes"`
	Files      []ActorDirectoryMovePreview `json:"files"`
}

type ActorDirectoryMovePreview struct {
	Source      string `json:"source"`
	Target      string `json:"target"`
	WorkPath    string `json:"work_path,omitempty"`
	Size        int64  `json:"size"`
	Action      string `json:"action"`
	Reason      string `json:"reason,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
}
type DirectoryConfig struct {
	// ImportRoot is retained as a compatibility alias for the first configured
	// root. New clients should read and write ImportRoots.
	ImportRoot  string   `json:"import_root,omitempty"`
	ImportRoots []string `json:"import_roots,omitempty"`
	LibraryRoot string   `json:"library_root"`
	Configured  bool     `json:"configured"`
}
