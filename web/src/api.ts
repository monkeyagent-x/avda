export type Adapter = "metatube" | "r18dev" | "javdb" | "dmm";
export interface OperationEvent {
  id: number;
  operation_id: string;
  type: string;
  message: string;
  created_at: string;
}
export interface Operation {
  id: string;
  kind: string;
  status: "pending" | "running" | "succeeded" | "failed" | "cancelled" | "needs_review";
  media_key?: string;
  work_context_id?: string;
  workflow_candidate_id?: string;
  workflow_id?: string;
  workflow_run_id?: string;
  workflow_source_root_id?: string;
  workflow_source_path?: string;
  inbox_closed_at?: string;
  group_id?: string;
  retry_of?: string;
  input?: Record<string, unknown>;
  result?: unknown;
  error_code?: string;
  error_message?: string;
  progress?: { phase: string; current_file?: string; bytes_done: number; bytes_total: number; updated_at: string };
  attempts: number;
  max_attempts: number;
  created_at: string;
  updated_at: string;
}
export interface WorkbenchItem {
  source: "operation";
  id: string;
  identity: string;
  title?: string;
  cover_url?: string;
  kind: string;
  status: Operation["status"];
  step?: string;
  updated_at: string;
  message?: string;
}
export interface WorkbenchSnapshot {
  checked_at: string;
  operation_counts: Partial<Record<Operation["status"], number>>;
  items: WorkbenchItem[];
}
export interface ActivityItem {
  id: number;
  source: "operation";
  record_id: string;
  identity: string;
  type: string;
  message: string;
  created_at: string;
  work_context_id?: string;
}
export interface ActivityPage {
  checked_at: string;
  items: ActivityItem[];
  next_cursor: string;
}
export type ReleaseTargetType = "number_prefix" | "actress" | "series";
export type ReleaseSourceKind = "rsshub" | "direct";
export type ReleaseItemStatus = "new" | "seen" | "ignored";
export interface ReleaseSource {
  id: string;
  kind: ReleaseSourceKind;
  provider: "javdb" | "javbus" | "javlibrary";
  feed_url?: string;
  page_url: string;
  enabled: boolean;
}
export interface ReleaseSubscription {
  id: string;
  external_provider?: string;
  external_type?: string;
  external_id?: string;
  workflow_id?: string;
  name: string;
  target_type: ReleaseTargetType;
  target_value: string;
  enabled: boolean;
  interval_minutes: number;
  include_existing: boolean;
  baseline_complete: boolean;
  sources: ReleaseSource[];
  avda_list_id?: string;
  javdb_list_id?: string;
  javdb_add_mode: "off" | "manual" | "automatic";
  start_after?: string;
  last_checked_at?: string;
  last_success_at?: string;
  next_scan_at?: string;
  last_error?: string;
  created_at: string;
  updated_at: string;
}
export interface ReleaseWorkflowOption {
  id: string;
  name: string;
  enabled: boolean;
  trigger: "media" | "release_watch";
}
export interface ReleaseSourceLink {
  source_id: string;
  kind: ReleaseSourceKind;
  provider: string;
  title?: string;
  detail_url: string;
  feed_url?: string;
  seen_at: string;
}
export interface ReleasePreviewImage {
  url: string;
  provider?: string;
}
export interface ReleaseMediaLink {
  kind: "preview_video" | "download";
  label?: string;
  url: string;
  provider?: string;
  resolve_url?: string;
  resolve_provider?: string;
}
export interface ReleaseItem {
  id: string;
  number?: string;
  title: string;
  release_date?: string;
  cover_url?: string;
  actors?: string[];
  gallery?: ReleasePreviewImage[];
  media_links?: ReleaseMediaLink[];
  media_checked_at?: string;
  gallery_checked_at?: string;
  status: ReleaseItemStatus;
  sources: ReleaseSourceLink[];
  subscription_ids: string[];
  list_ids: string[];
  first_seen_at: string;
  last_seen_at: string;
  updated_at: string;
}
export interface ReleaseList {
  id: string;
  name: string;
  item_count: number;
  created_at: string;
  updated_at: string;
}
export type ReleaseAddDestination = "avda" | "javdb" | "javlibrary";
export interface ReleaseAddWork {
  number?: string;
  title: string;
  date?: string;
  cover_url?: string;
  actors?: string[];
  source?: string;
  source_id?: string;
  source_url?: string;
  source_path?: string;
}
export interface ReleaseAddResponse {
  destination: ReleaseAddDestination;
  item: ReleaseItem;
  operation?: Operation;
}
export interface WorkflowListItem {
  id: string;
  name: string;
  enabled?: boolean;
  deleted?: boolean;
  trigger?: "media" | "release_watch";
}
export interface WorkflowRunItem {
  id: string;
  workflow_id: string;
  workflow_version?: number;
  status: string;
  trigger: string;
  source?: string;
  candidate_count: number;
  created_at?: string;
  started_at?: string;
  finished_at?: string;
  updated_at?: string;
  error?: string;
  progress_message?: string;
  next_check_at?: string;
  special_status?: string;
  record_count?: number;
  preview_count?: number;
}
export interface Settings {
  enabled_adapters: Adapter[];
  directory_layout: "actor" | "identity";
  max_attempts: number;
  processing: ProcessingSettings;
  runtime: RuntimeSettings;
  release_watch: ReleaseWatchSettings;
  database_maintenance: DatabaseMaintenanceSettings;
  image_cache: ImageCacheSettings;
}
export interface ImageCacheSettings {
  memory_enabled: boolean;
  disk_enabled: boolean;
  memory_max_mib: number;
  disk_max_gib: number;
  refresh_minutes: number;
  memory_idle_minutes: number;
  disk_idle_days: number;
  concurrent_fetches: number;
  stale_on_error: boolean;
}
export interface DatabaseMaintenanceSettings {
  automatic_cleanup_enabled: boolean;
  automatic_compaction_enabled: boolean;
  retention_days: number;
}
export interface DatabaseMaintenanceStatus {
  database_file: string;
  database_bytes: number;
  wal_bytes: number;
  page_count: number;
  page_size: number;
  free_pages: number;
  estimated_reclaimable_bytes: number;
  last_cleanup_attempt_at?: string;
  last_cleanup_at?: string;
  last_cleanup_source?: string;
  last_cleanup_error?: string;
  last_automatic_cleanup_attempt_at?: string;
  last_automatic_cleanup_at?: string;
  last_automatic_cleanup_retention_days: number;
  last_cleanup_result?: HistoryCleanupResult;
  last_compaction_at?: string;
  last_compaction_attempt_at?: string;
  last_compaction_before_bytes: number;
  last_compaction_after_bytes: number;
  last_compaction_backup?: string;
  last_compaction_error?: string;
}
export interface HistoryCleanupPreview {
  retention_days: number;
  cutoff: string;
  operations: number;
  operation_events: number;
  workflow_runs: number;
  workflow_candidates: number;
  workflow_versions: number;
  workflow_scan_observations: number;
  workflow_aria2_events: number;
}
export interface HistoryCleanupResult extends HistoryCleanupPreview {
  source: "manual" | "automatic";
  completed_at: string;
}
export interface DatabaseCompactionResult {
  before_bytes: number;
  after_bytes: number;
  freed_bytes: number;
  backup_file: string;
  completed_at: string;
}

export interface ImageCacheStatus {
  entries: number;
  bytes: number;
  max_bytes: number;
  fresh_for: string;
  idle_retention: string;
  hits: number;
  misses: number;
  evicted: number;
  last_gc_at?: string;
  memory_entries: number;
  memory_bytes: number;
  memory_max_bytes: number;
  disk_entries: number;
  disk_bytes: number;
  disk_max_bytes: number;
  memory_enabled: boolean;
  disk_enabled: boolean;
  memory_retention: string;
  disk_retention: string;
  concurrent_fetches: number;
  stale_on_error: boolean;
}

export interface ImageCacheGCResult {
  before_entries: number;
  after_entries: number;
  before_bytes: number;
  after_bytes: number;
  removed: number;
  removed_bytes: number;
  completed_at?: string;
  disk_removed: number;
  disk_bytes: number;
}
export interface ReleaseWatchSettings {
  default_add_action: "avda" | "javdb" | "javlibrary";
  default_avda_list_id: string;
  default_javdb_list_id: string;
  blacklist_keywords: string[];
  blacklist_numbers: string[];
  blacklist_actresses: string[];
}
export interface RuntimeSettings {
  configured: boolean;
  file_mode: string;
  directory_mode: string;
  uid: number | null;
  gid: number | null;
}
export interface ProcessingSettings {
  folder_template: string;
  file_template: string;
  nfo_filename: string;
  cover_filename: string;
  poster_filename: string;
  screenshot_format: string;
  max_title_length: number;
  max_path_length: number;
  multi_actor_policy: "separate" | "first" | "group";
  conflict_policy: "skip" | "overwrite";
  actor_separator: string;
  include_sidecars: boolean;
  sidecar_extensions: string[];
  write_nfo: boolean;
  download_cover: boolean;
  download_poster: boolean;
  download_screenshots: boolean;
  download_timeout_seconds: number;
  normalization: {
    word_replacements: { from: string; to: string; match_mode: "exact" | "wildcard" }[];
    genre_replacements: { from: string; to: string }[];
    ignored_genres: string[];
    favorite_genres: string[];
  };
  favorite_genres: string[];
  actor_directory_aliases: { canonical: string; aliases: string[] }[];
}
export interface DirectoryConfig {
  import_root: string;
  import_roots: string[];
  import_directories?: { id: string; label: string }[];
  library_root: string;
  configured: boolean;
}
export type MediaRoot = "import" | `import:${string}` | "library";
export interface MediaDirectoryEntry {
  name: string;
  path: string;
  kind: "directory" | "image" | "nfo" | "video" | "subtitle" | "strm" | "file";
  size: number;
  previewable?: boolean;
  identity?: { number?: string; confidence: "none" | "recognized" | "needs_review"; variants?: string[]; known_suffix?: string; unknown_suffix?: string };
}
export interface MediaDirectoryListing {
  root: MediaRoot;
  path: string;
  entries: MediaDirectoryEntry[];
  truncated: boolean;
}
export interface MediaCatalogItem {
  id: string;
  root?: MediaRoot;
  root_label?: string;
  path?: string;
  cover_path?: string;
  cover_url?: string;
  source: "local" | "jellyfin" | "release_watch" | "notion" | "javdb";
  source_id?: string;
  source_url?: string;
  sources: string[];
  is_local: boolean;
  local_known: boolean;
  number?: string;
  title: string;
  maker?: string;
  actors: string[];
  date?: string;
}
export interface ActorWorks {
  status: "cached" | "fresh" | "stale";
  items: { video_id: string; number: string; title: string; release_date?: string; url: string; thumbnail?: string; actors?: string[] }[];
  actor: string;
  actor_id?: string;
  cached_at?: string;
  error?: string;
}
export interface MediaCatalog {
  items: MediaCatalogItem[];
  truncated: boolean;
  local_known: boolean;
  sources: { id: string; name: string; status: string; count: number; detail?: string }[];
}
export interface ActorDirectoryAuditEntry {
  path: string;
  name: string;
  work_count: number;
  video_count: number;
  nfo_count: number;
  total_bytes: number;
  actor_names?: string[];
  works?: { path: string; number?: string; number_conflict?: boolean; actor_names?: string[]; video_count: number; total_bytes: number }[];
}
export interface ActorDirectoryMovePreview {
  source: string;
  target: string;
  work_path?: string;
  size: number;
  action: "move" | "skip_identical" | "conflict" | "keep";
  reason?: string;
}
export interface ActorDirectoryIdentityEvidence {
  directory_path: string;
  query_name: string;
  canonical_name: string;
  aliases?: string[];
  source: string;
  provider?: string;
  provider_id?: string;
  homepage?: string;
  lookup_status?: string;
  error?: string;
  matched: boolean;
}
export interface ActorDirectoryWorkPreview {
  source_path: string;
  target_path: string;
  selected: boolean;
  action: string;
  move_count: number;
  total_bytes: number;
  files: ActorDirectoryMovePreview[];
}
export interface ActorDirectoryAuditGroup {
  id: string;
  directory_paths: string[];
  canonical_name: string;
  aliases: string[];
  identity_status?: "confirmed" | "needs_review" | "ambiguous" | "unverified" | "unavailable" | "not_configured" | "unsupported" | string;
  identity_evidence?: ActorDirectoryIdentityEvidence[];
  state: "ready" | "blocked" | "applying" | "completed" | "partial" | "stale" | "cancelled" | "failed";
  preview?: ActorDirectoryMovePreview[];
  work_preview?: ActorDirectoryWorkPreview[];
  selected_work_paths?: string[];
  move_count: number;
  identical_count: number;
  conflict_count: number;
  total_bytes: number;
  blockers?: string[];
  message?: string;
  applied_at?: string;
  aliases_saved: boolean;
}
export interface ActorDirectoryAuditTask {
  id: string;
  root: "library";
  status: "scanning" | "ready" | "applying" | "cancelled" | "failed" | "interrupted";
  directories: ActorDirectoryAuditEntry[];
  suggestions: { canonical_name: string; directory_paths: string[]; aliases: string[]; reason: string }[];
  groups: ActorDirectoryAuditGroup[];
  error?: string;
  created_at: string;
  updated_at: string;
}
export interface NFOPreviewResponse {
  content: string;
  evidence?: {
    number?: string;
    title?: string;
    description?: string;
    release_date?: string;
    runtime?: number;
    director?: string;
    maker?: string;
    series?: string;
    actors?: string[];
    genres?: string[];
    images?: { role: string; path: string }[];
    valid: boolean;
    warning?: string;
  };
}
export interface STRMReferenceResponse { content: string; valid: boolean; target?: string; warning?: string }
export type MediaServerLibraryFilterMode = "" | "include" | "exclude";
export interface MediaServerLibraryFilter {
  mode?: MediaServerLibraryFilterMode;
  library_ids?: string[];
}
export interface MediaServerInstance {
  id: string;
  name: string;
  enabled: boolean;
  provider: string;
  url: string;
  user_id: string;
  api_key_set: boolean;
  path_mapping?: { local_prefix: string; media_server_prefix: string };
  library_filter?: MediaServerLibraryFilter;
}
export interface IntegrationConfig {
  can_save: boolean;
  notion: { data_source_id: string; api_version: string; token_set: boolean };
  jellyfin: { url: string; user_id: string; api_key_set: boolean };
  media_server?: {
    provider: string; available_providers?: string[]; url: string; user_id: string; api_key_set: boolean;
    path_mapping?: { local_prefix: string; media_server_prefix: string };
    library_filter?: MediaServerLibraryFilter;
  };
  media_servers?: MediaServerInstance[];
  metatube: { url: string; token_set: boolean };
  javlibrary: { cookie_set: boolean };
}
export interface IntegrationUpstreams {
  metatube: { items: string[]; error?: string; error_kind?: string };
  r18dev: { items: string[]; error?: string; error_kind?: string };
}
export interface MetadataConnectionCheck {
  checked_at: string;
  items: {
    id: Adapter;
    configured: boolean;
    upstreams: string[];
    status: "connected" | "not_configured" | "error";
    error?: string;
    error_kind?: string;
    retryable?: boolean;
  }[];
}
export type ExternalConnectionStatus =
  | "connected"
  | "not_configured"
  | "user_id_missing"
  | "error";
export interface JellyfinRecord {
  id: string;
  name: string;
  type: string;
  date_created?: string;
  production_year?: number;
  url?: string;
}
export interface JellyfinLibrary { id: string; name: string; collection_type?: string; server_name?: string }
export interface JellyfinLibraryItem { id: string; name: string; type: string; date_created?: string; production_year?: number; url?: string }
export interface JellyfinLibraryPage { items: JellyfinLibraryItem[]; total: number }
export interface NotionRecord {
  id: string;
  url: string;
  title: string;
  number: string;
  actors?: string[];
  tags?: string[];
  date?: { start: string; end?: string };
  download_status: string;
  last_edited_time: string;
}
export interface NotionSchemaInfo {
  can_authenticate: boolean;
  configured: boolean;
  can_create_database: boolean;
  data_source_id: string;
  compatible?: boolean;
  properties: { name: string; type: string }[];
}
export interface NotionSearchResult {
  records: NotionRecord[];
  has_more: boolean;
  next_cursor?: string;
}
export interface NotionUpsertInput {
  number: string;
  title?: string;
  actors?: string[];
  tags?: string[];
  date?: { start: string; end?: string };
  download_status?: string;
  url?: string;
  allow_create: boolean;
}
export type SearchSource = "javdb" | "metatube" | "r18dev" | "jellyfin" | "local" | "notion";
export interface UnifiedSearchItem {
  id: string;
  title: string;
  number?: string;
  kind?: string;
  summary?: string;
  actors?: string[];
  actor_links?: Record<string, string>;
  genres?: string[];
  description?: string;
  director?: string;
  studio?: string;
  series?: string;
  runtime?: number;
  root_label?: string;
  root_key?: string;
  source_path?: string;
  date?: string;
  url?: string;
  thumbnail?: string;
  status_label?: string;
}
export interface UnifiedSearchSourceResult {
  source: SearchSource;
  status: "ok" | "not_configured" | "unsupported_query" | "authentication_required" | "challenge" | "rate_limited" | "identity_conflict" | "protocol_error" | "timeout" | "unavailable" | "forbidden" | "cancelled" | "error";
  checked_at?: string;
  elapsed_ms: number;
  items: UnifiedSearchItem[];
  error?: string;
}
export interface UnifiedSearchResponse {
  query: string;
  checked_at: string;
  sources: UnifiedSearchSourceResult[];
}
export interface Aria2Instance {
  id: string;
  name: string;
  rpc_url: string;
  enabled: boolean;
  secret_configured: boolean;
}
export interface Aria2InstanceDraft extends Aria2Instance {
  draft_key: string;
  secret: string;
  clear_secret: boolean;
}
export type Aria2InstanceStatus = "disabled" | "connected" | "credential_unavailable" | "authentication_required" | "forbidden" | "timeout" | "unavailable" | "error";
export interface Aria2FileProgress {
  name: string;
  total_bytes: number;
  completed_bytes: number;
  selected: boolean;
}
export interface Aria2Download {
  gid: string;
  status: "active" | "waiting" | "stopped" | "paused" | "complete" | "error" | "removed";
  name: string;
  total_bytes: number;
  completed_bytes: number;
  download_speed: number;
  upload_speed: number;
  error_code?: string;
  files: Aria2FileProgress[];
}
export interface Aria2Statistics {
  download_speed: number;
  upload_speed: number;
  active: number;
  waiting: number;
  stopped: number;
}
export interface Aria2InstanceSnapshot {
  id: string;
  name: string;
  enabled: boolean;
  status: Aria2InstanceStatus;
  checked_at?: string;
  last_success_at?: string;
  stale?: boolean;
  error?: string;
  statistics: Aria2Statistics;
  downloads: Aria2Download[];
}
export interface Aria2InstancesResponse {
  instances: Aria2Instance[];
  credential_persistence: boolean;
}
export interface Aria2SnapshotResponse {
  checked_at: string;
  instances: Aria2InstanceSnapshot[];
}
export interface ExternalRecords {
  checked_at: string;
  media_server?: {
    status: ExternalConnectionStatus;
    records: JellyfinRecord[];
    error?: string;
  };
  jellyfin: {
    status: ExternalConnectionStatus;
    records: JellyfinRecord[];
    error?: string;
  };
  notion: {
    status: ExternalConnectionStatus;
    records: NotionRecord[];
    error?: string;
  };
}
export interface ExternalIntegrationCheck {
  checked_at: string;
  media_server?: { status: ExternalConnectionStatus; error?: string };
  media_servers?: { id: string; name: string; status: ExternalConnectionStatus | "disabled"; error?: string }[];
  jellyfin: { status: ExternalConnectionStatus; error?: string };
  notion: { status: ExternalConnectionStatus; error?: string };
  javlibrary: { status: ExternalConnectionStatus; error?: string };
}
export interface Capabilities { file_mode: string; directory_mode: string; conflict_policy?: "skip" | "overwrite"; import_root_configured?: boolean; import_directories?: { id: string; label: string }[]; library_root_configured?: boolean; uid?: number | null; gid?: number | null }
export interface SubtitleLanguage { code: "zh" | "zh-CN" | "zh-TW"; label: string }
export interface SubtitleCandidate { id: string; title: string; description?: string; source_url: string; languages: SubtitleLanguage[] }
export interface SubtitleSearchResult { items: SubtitleCandidate[]; checked: number; truncated?: boolean; warnings?: string[] }
export interface SubtitleDownloadInput { number: string; root: MediaRoot; video_path: string; candidate_id: string; language: SubtitleLanguage["code"]; work_context_id?: string }
export type JavDBCheckStatus = "not_configured" | "authenticated" | "unauthenticated" | "forbidden" | "rate_limited" | "challenge" | "timeout" | "unavailable" | "network_error" | "cancelled" | "unexpected";
export interface JavDBSessionStatus {
  configured: boolean;
  mode: "" | "app_token";
  status: JavDBCheckStatus;
  last_checked_at?: string;
  closed?: boolean;
  secure_transport: boolean;
  cookie_import_allowed: boolean;
  persistence_available: boolean;
  credential_stored: boolean;
  credential_locked: boolean;
  credential_restore_failed: boolean;
}
export interface JavDBVideoList { id: string; name: string; checked: boolean }
export interface JavDBUserList { id: string; name: string }
export interface JavDBUserListsResponse { status: string; lists: JavDBUserList[] }
export type ExternalCollectionKind = "actors" | "codes";
export interface ExternalCollectionProvider { id: string; name: string; kinds: ExternalCollectionKind[] }
export interface ExternalCollectionEntry {
  id: string;
  name: string;
  url: string;
  target_type: ReleaseTargetType;
  target_value: string;
  imported: boolean;
  target_exists: boolean;
}
export interface JavDBVideoListsResponse {
  video_id: string;
  video_url: string;
  status: string;
  lists: JavDBVideoList[];
}
export class APIError extends Error {
  constructor(message: string, public readonly status: number, public readonly code: string) { super(message); this.name = "APIError"; }
}
export const authToken = () => sessionStorage.getItem("avda_token") || "";
export const isSafeAuthToken = (token: string) => /^[\x21-\x7E]+$/.test(token);
const API_BASE = `${import.meta.env.BASE_URL}api/v1`;

function authorizationHeader(): string | undefined {
  const token = authToken();
  if (!token) return undefined;
  if (!isSafeAuthToken(token)) {
    window.dispatchEvent(new Event("avda:unauthorized"));
    throw new Error("访问令牌含有请求头不支持的字符，请重新输入服务器配置中的原始令牌。令牌不能包含中文、全角符号或换行。");
  }
  return `Bearer ${token}`;
}

function requestHeaders(init: HeadersInit | undefined, contentTypeWhenMissing: boolean): Headers {
  const authorization = authorizationHeader();
  let headers: Headers;
  try {
    headers = new Headers(init);
  } catch (error) {
    if (error instanceof TypeError && /ISO-8859-1|ByteString|header/i.test(error.message)) {
      throw new Error("请求头包含浏览器无法发送的字符，请检查访问令牌或请求配置。");
    }
    throw error;
  }
  if (contentTypeWhenMissing && !headers.has("Content-Type"))
    headers.set("Content-Type", "application/json");
  if (authorization) headers.set("Authorization", authorization);
  return headers;
}

export interface AuthUser {
  id: string;
  username: string;
  display_name: string;
  role: string;
  created_at: string;
  updated_at: string;
  last_login_at?: string;
}

export interface AuthSession {
  id: string;
  user_id: string;
  user_agent: string;
  ip_address: string;
  created_at: string;
  last_seen_at: string;
  expires_at: string;
  current?: boolean;
}

export interface APIKey {
  id: string;
  name: string;
  key_prefix: string;
  user_id?: string;
  scopes: string[];
  created_at: string;
  last_used_at?: string;
  expires_at?: string;
  revoked_at?: string;
}

export interface CreatedAPIKey extends APIKey {
  secret: string;
}

export interface AuthStatusResponse {
  auth_required: boolean;
  setup_required: boolean;
  has_users: boolean;
  legacy_token_configured: boolean;
  authenticated: boolean;
  auth_method: "session" | "api_key" | "admin_token" | "open" | "";
  user?: AuthUser;
  api_key?: APIKey;
}

export async function request<T>(
  path: string,
  options: RequestInit = {},
): Promise<T> {
  const response = await fetch(API_BASE + path, {
    credentials: "same-origin",
    ...options,
    headers: requestHeaders(options.headers, true),
  });
  const data = await response.json().catch(() => null);
  if (response.status === 401)
    window.dispatchEvent(new Event("avda:unauthorized"));
  if (!response.ok)
    throw new APIError(
      data?.error?.message || `请求失败（${response.status}），请稍后重试。`, response.status, data?.error?.code || "request_failed",
    );
  return data as T;
}

export async function requestBlob(path: string, options: RequestInit = {}): Promise<Blob> {
  const headers = requestHeaders(options.headers, !!options.body);
  const response = await fetch(API_BASE + path, {
    credentials: "same-origin",
    ...options,
    headers,
  });
  if (response.status === 401)
    window.dispatchEvent(new Event("avda:unauthorized"));
  if (!response.ok) {
    const data = await response.json().catch(() => null);
    throw new APIError(
      data?.error?.message || `请求失败（${response.status}），请稍后重试。`,
      response.status,
      data?.error?.code || "request_failed",
    );
  }
  return response.blob();
}

export const fetchAuthStatus = () => request<AuthStatusResponse>("/auth/status");

export const setupAdminAccount = (input: {
  username: string;
  display_name?: string;
  password: string;
  admin_token?: string;
}) => request<{ user: AuthUser; session: AuthSession }>("/auth/setup", {
  method: "POST",
  body: JSON.stringify(input),
});

export const loginWithPassword = (input: {
  username: string;
  password: string;
  remember?: boolean;
}) => request<{ user: AuthUser; session: AuthSession }>("/auth/login", {
  method: "POST",
  body: JSON.stringify(input),
});

export const logoutSession = () => request<{ ok: boolean }>("/auth/logout", { method: "POST" });

export const changePassword = (input: {
  current_password: string;
  new_password: string;
  revoke_other_sessions?: boolean;
}) => request<{ ok: boolean }>("/auth/password", {
  method: "POST",
  body: JSON.stringify(input),
});

export const listAuthSessions = () => request<{ sessions: AuthSession[] }>("/auth/sessions");

export const revokeAuthSession = (id: string) =>
  request<{ ok: boolean }>(`/auth/sessions/${encodeURIComponent(id)}`, { method: "DELETE" });

export const listAPIKeys = () => request<{ api_keys: APIKey[] }>("/auth/api-keys");

export const createAPIKey = (input: { name: string; expires_in_days?: number }) =>
  request<{ api_key: CreatedAPIKey }>("/auth/api-keys", {
    method: "POST",
    body: JSON.stringify(input),
  });

export const revokeAPIKey = (id: string) =>
  request<{ ok: boolean }>(`/auth/api-keys/${encodeURIComponent(id)}`, { method: "DELETE" });

export interface Source { adapter: string; upstream?: string; upstream_id?: string; url?: string; manual?: boolean; locked?: boolean }
export interface MetadataResult {
  metadata: Record<string, unknown>;
  identity_only?: boolean;
  provenance: Record<string, Source>;
  differences: Record<string, {value: unknown; source: Source}[]>;
  outcomes: {adapter: string; duration: number; candidates?: unknown[]; error?: {kind: string; message: string; retryable: boolean}}[];
  needs_review: boolean;
  warnings?: string[];
  independent_upstreams?: string[];
}
export interface FilePlan { version: string; transfer_mode?: "move" | "copy" | "direct_move"; source_directory?: string; source_root_path?: string; source_directory_path?: string; target_root_path?: string; target_directory: string; target_directory_path?: string; entries: {source: string; target: string; associated_video?: string; size: number; kind: "video" | "subtitle" | "attachment" | "image" | "generated_nfo"; conflict_action?: "skip" | "overwrite"}[]; images?: { role: string; target_base: string }[]; warnings?: string[]; blockers?: string[] }
export interface RescrapeNFODiff {
  target_path: string;
  target_name: string;
  existing_path?: string;
  existing_name?: string;
  status: "create" | "update" | "unchanged" | "skip";
  before_content?: string;
  after_content?: string;
}
export interface RescrapeImagePlan {
  role: "poster" | "landscape" | string;
  target_base: string;
  planned_name?: string;
  existing_path?: string;
  existing_name?: string;
  existing_size?: number;
  sibling_names?: string[];
  source_url?: string;
  status: "create" | "update" | "unavailable" | "skip";
}
export interface RescrapeMediaFile {
  path: string;
  name: string;
  kind: "video" | "strm" | string;
  size: number;
  fingerprint: string;
}
export interface RescrapePlan {
  version: string;
  target_directory: string;
  identity: string;
  metadata_digest: string;
  nfo_diff: RescrapeNFODiff;
  images: RescrapeImagePlan[];
  preserved_media: RescrapeMediaFile[];
  warnings?: string[];
  blockers?: string[];
  metadata?: Record<string, unknown>;
  metadata_result?: MetadataResult;
}
export interface RescrapeFileResult {
  role: string;
  status: "saved" | "unchanged" | "failed" | "skipped";
  path?: string;
  replaced_path?: string;
  kept_path?: string;
  size?: number;
  sha256?: string;
  reason?: string;
}
export interface RescrapeReceipt {
  task_id: string;
  plan_version: string;
  target_directory: string;
  metadata_digest: string;
  partial?: boolean;
  results: RescrapeFileResult[];
  preserved_media: RescrapeMediaFile[];
  warnings?: string[];
  completed_at: string;
}

export interface RescrapeBatchSummary {
  preview_operation_id?: string;
  total: number;
  pending: number;
  running: number;
  succeeded: number;
  needs_review: number;
  failed: number;
  skipped: number;
  saved?: number;
  unchanged?: number;
}

export interface RescrapeBatchItem {
  id: number;
  operation_id: string;
  item_index: number;
  target_path: string;
  number: string;
  status: "pending" | "running" | "succeeded" | "needs_review" | "failed" | "skipped";
  plan_version?: string;
  error_code?: string;
  error_message?: string;
  warnings?: string[];
  blockers?: string[];
  preview_result?: RescrapePlan;
  apply_status?: string;
  apply_error_code?: string;
  apply_error_message?: string;
  apply_result?: RescrapeReceipt;
  created_at: string;
  updated_at: string;
}

export interface BatchRescrapeSelectionState {
  eligibleCount: number;
  selectablePaths: string[];
}
