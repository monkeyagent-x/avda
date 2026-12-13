import { Button, Input, Checkbox, Radio, RadioGroup, Select } from "./ui";
import { formatBytes } from "./shared";
import { AppIcon } from "./AppIcon";
import { hasUnsavedDomWork, isChunkLoadError, tryRecoverStaleChunk } from "./chunkRecovery";
import React, { lazy, Suspense, useEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import {
  request,
  fetchAuthStatus,
  logoutSession,
  type AuthStatusResponse,
  type Capabilities,
  authToken,
  type Adapter,
  type Settings,
  type DatabaseMaintenanceSettings,
  type DatabaseMaintenanceStatus,
  type HistoryCleanupPreview,
  type HistoryCleanupResult,
  type DatabaseCompactionResult,
  type ImageCacheStatus,
  type ImageCacheGCResult,
  type ProcessingSettings,
  type DirectoryConfig,
  type MediaRoot,
  type IntegrationConfig,
  type Aria2InstancesResponse,
  type Operation,
  type WorkbenchSnapshot,
  type ExternalIntegrationCheck,
  type ExternalConnectionStatus,
  type MetadataConnectionCheck,
  type JavDBSessionStatus,
  type JavDBCheckStatus,
  type SubtitleDownloadInput,
  type JavDBUserListsResponse,
} from "./api";
import "./style.css";
import { Toaster, toast } from "sonner";
import { AuthGate } from "./AuthGate";
import { isAuthGateRequired, shouldShowAuthGate } from "./authGateState";
import { MediaServerSettingsPanel } from "./MediaServerSettingsPanel";
import { SecurityAccountPanel } from "./SecurityAccountPanel";
import { readWorkContext, workbenchHref, type WorkContext } from "./workContext";

class RouteErrorBoundary extends React.Component<
  { resetKey: string; onRetry: () => void; children: React.ReactNode },
  { error: Error | null }
> {
  state: { error: Error | null } = { error: null };

  static getDerivedStateFromError(error: Error) {
    return { error };
  }

  componentDidUpdate(prevProps: { resetKey: string }) {
    if (prevProps.resetKey !== this.props.resetKey && this.state.error !== null) {
      this.setState({ error: null });
    }
  }

  componentDidCatch(error: Error) {
    if (!isChunkLoadError(error)) return;
    try {
      tryRecoverStaleChunk({
        target: window.location.hash,
        storage: window.sessionStorage,
        reload: () => window.location.reload(),
        hasUnsavedWork: hasUnsavedDomWork(document),
      });
    } catch {
      // Fall back to the in-shell reload action when sessionStorage access throws.
    }
  }

  render() {
    if (this.state.error) {
      const chunkError = isChunkLoadError(this.state.error);
      return (
        <section className="page-not-found" role="alert">
          <h1>{chunkError ? "页面资源已更新或暂时无法加载" : "页面加载失败"}</h1>
          <p>
            {chunkError
              ? "当前标签页引用了旧版本前端资源，请刷新页面以载入最新版本。"
              : "当前页面渲染时发生异常，其余页面与本地记录仍可正常访问。"}
          </p>
          <div className="flex flex-wrap gap-3">
            {chunkError ? (
              <Button type="button" className="primary" onClick={() => window.location.reload()}>
                刷新页面
              </Button>
            ) : (
              <>
                <Button
                  type="button"
                  className="primary"
                  onClick={() => {
                    this.setState({ error: null });
                    this.props.onRetry();
                  }}
                >
                  重试
                </Button>
                <Button type="button" onClick={() => window.location.reload()}>
                  刷新页面
                </Button>
              </>
            )}
          </div>
        </section>
      );
    }
    return this.props.children;
  }
}

const NotionPage = lazy(() => import("./NotionPage"));
const SearchPage = lazy(() => import("./SearchPage"));
const DownloadsPage = lazy(() => import("./DownloadsPage"));
const Aria2SettingsPanel = lazy(() => import("./DownloadsPage").then((module) => ({ default: module.Aria2SettingsPanel })));
const WorkflowPage = lazy(() => import("./WorkflowPage"));
const WorkflowTaskListPage = lazy(() => import("./WorkflowTaskListPage"));
const OperationsPage = lazy(() => import("./OperationsPage"));
const WorkbenchPage = lazy(() => import("./WorkbenchPage"));
const MediaBrowserPage = lazy(() => import("./MediaBrowserPage"));
const RecentActivityPage = lazy(() => import("./RecentActivityPage"));
const JellyfinLibraryPage = lazy(() => import("./JellyfinLibraryPage"));
const ReleaseWatchPage = lazy(() => import("./ReleaseWatchPage"));
const WorkItemWorkbenchPage = lazy(() => import("./WorkItemWorkbenchPage"));
const ActorDirectoryAuditPage = lazy(() => import("./ActorDirectoryAuditPage"));
const ActorBrowsePage = lazy(() => import("./CatalogPages").then((module) => ({ default: module.ActorBrowsePage })));
const WorkIndexPage = lazy(() => import("./CatalogPages").then((module) => ({ default: module.WorkIndexPage })));
const actorDirectoryAuditWorkflowID = "actor-directory-audit";

const connectionStatusLabels: Record<string, string> = {
  connected: "已连接",
  not_configured: "未配置",
  user_id_missing: "已连接，缺少用户 ID",
  error: "连接失败",
};
const adapterLabels: Record<Adapter, string> = {
  metatube: "MetaTube",
  r18dev: "R18.dev",
  javdb: "JavDB",
  dmm: "DMM/FANZA",
};
function date(value?: string) {
  if (!value) return "-";
  const parsed = new Date(value);
  return Number.isNaN(parsed.getTime())
    ? "-"
    : parsed.toLocaleString("zh-CN", {
        month: "2-digit",
        day: "2-digit",
        hour: "2-digit",
        minute: "2-digit",
        second: "2-digit",
        hour12: false,
      });
}
function normalizeRoute(value: string) {
  const queryAt = value.indexOf("?");
  const path = queryAt >= 0 ? value.slice(0, queryAt) : value;
  const params = new URLSearchParams(queryAt >= 0 ? value.slice(queryAt + 1) : "");
  if (path === "/operations" || path.startsWith("/operations/")) {
    const encodedID = path.startsWith("/operations/") ? path.slice("/operations/".length).split("/")[0] : "";
    let operationID = params.get("operation_id") || "";
    try { if (encodedID) operationID = decodeURIComponent(encodedID); } catch { operationID = ""; }
    if (operationID) {
      params.set("operation_id", operationID);
      params.set("focus", "operations");
      params.delete("view");
      return `/workbench?${params.toString()}`;
    }
    const focus = params.get("focus");
    if (["metadata", "files", "subtitle"].includes(focus || "")) {
      params.delete("view");
      return `/workbench?${params.toString()}`;
    }
    if (params.get("view") === "history") params.set("tab", "operations");
    else params.set("tab", "operations");
    return `/activity?${new URLSearchParams({ tab: params.get("tab") || "operations" }).toString()}`;
  }
  if (path === "/directory-audit") return `/tasks?workflow_id=${actorDirectoryAuditWorkflowID}`;
  if (path.startsWith("/directory-audit/")) {
    const encodedID = path.slice("/directory-audit/".length).split("/")[0];
    try { return `/tasks/${actorDirectoryAuditWorkflowID}/${encodeURIComponent(decodeURIComponent(encodedID))}`; } catch { return `/tasks?workflow_id=${actorDirectoryAuditWorkflowID}`; }
  }
  const query = params.toString() ? `?${params.toString()}` : "";
  const normalized = path === "/settings/notion" ? "/notion"
    : path === "/settings/workflows" ? "/workflows"
      : path === "/records" ? "/activity" : path;
  return `${normalized}${query}`;
}
function normalizeSettings(value: Settings): Settings {
  const processing = value.processing;
  const normalization = processing.normalization;
  return {
    ...value,
    enabled_adapters: value.enabled_adapters || [],
    runtime: {
      ...value.runtime,
      uid: value.runtime?.uid ?? null,
      gid: value.runtime?.gid ?? null,
    },
    release_watch: {
      ...(value.release_watch || { default_add_action: "avda", default_avda_list_id: "watch-later", default_javdb_list_id: "" }),
      blacklist_keywords: value.release_watch?.blacklist_keywords || [],
      blacklist_numbers: value.release_watch?.blacklist_numbers || [],
      blacklist_actresses: value.release_watch?.blacklist_actresses || [],
    },
    database_maintenance: value.database_maintenance || { automatic_cleanup_enabled: true, automatic_compaction_enabled: true, retention_days: 180 },
    image_cache: value.image_cache || { memory_enabled: true, disk_enabled: true, memory_max_mib: 256, disk_max_gib: 2, refresh_minutes: 1440, memory_idle_minutes: 60, disk_idle_days: 30, concurrent_fetches: 8, stale_on_error: true },
    processing: {
      ...processing,
      conflict_policy: processing.conflict_policy || "skip",
      sidecar_extensions: processing.sidecar_extensions || [],
      favorite_genres: processing.favorite_genres || [],
      actor_directory_aliases: processing.actor_directory_aliases || [],
      normalization: {
        word_replacements: normalization?.word_replacements || [],
        genre_replacements: normalization?.genre_replacements || [],
        ignored_genres: normalization?.ignored_genres || [],
        favorite_genres: normalization?.favorite_genres || [],
      },
    },
  };
}
function SourcePicker({ value, onChange, disabled = false }: { value: Adapter[]; onChange: (value: Adapter[]) => void; disabled?: boolean }) {
  return (
    <div className="sources flex flex-wrap items-center gap-x-[22px] gap-y-3">
      {(["metatube", "javdb", "dmm", "r18dev"] as Adapter[]).map((adapter) => (
        <label className="source-choice flex items-center gap-[7px]" key={adapter}>
          <Checkbox checked={value.includes(adapter)} disabled={disabled} onCheckedChange={(checked) => onChange(checked ? [...value, adapter] : value.filter((item) => item !== adapter))} />
          <span>{adapterLabels[adapter]}</span>
          {value.includes(adapter) && <span className="muted">{adapter === "metatube" ? "自动优先" : "按需备用"}</span>}
        </label>
      ))}
      {value.length > 0 && <small className="muted">自动流程按已启用来源优先选择一个；需要比较多个来源时，在具体流程步骤中勾选。</small>}
    </div>
  );
}
const javdbStatusLabels: Record<JavDBCheckStatus, string> = {
  not_configured: "未配置",
  authenticated: "已登录",
  unauthenticated: "登录已失效",
  forbidden: "访问被拒绝",
  rate_limited: "请求频率受限",
  challenge: "站点验证拦截",
  timeout: "检查超时",
  unavailable: "JavDB 暂不可用",
  network_error: "网络错误",
  cancelled: "检查已取消",
  unexpected: "无法识别响应",
};
function JavDBSettings({
  session,
  onCheck,
  onClear,
  onAppCaptcha,
  onAppLogin,
}: {
  session: JavDBSessionStatus | null;
  onCheck: () => Promise<JavDBSessionStatus>;
  onClear: () => Promise<JavDBSessionStatus>;
  onAppCaptcha: () => Promise<{ captcha_key: string; image_data_url: string; expires_in_seconds: number }>;
  onAppLogin: (input: { username?: string; password?: string; captcha_key?: string; captcha_answer?: string; token?: string }) => Promise<{ status: JavDBCheckStatus; session: JavDBSessionStatus }>;
}) {
  const [appUsername, setAppUsername] = useState("");
  const [appPassword, setAppPassword] = useState("");
  const [appCaptchaKey, setAppCaptchaKey] = useState("");
  const [appCaptchaImg, setAppCaptchaImg] = useState("");
  const [appCaptchaAnswer, setAppCaptchaAnswer] = useState("");
  const [appToken, setAppToken] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [result, setResult] = useState<JavDBSessionStatus | null>(null);
  const [attemptStatus, setAttemptStatus] = useState<JavDBCheckStatus | null>(null);
  useEffect(() => setResult(session), [session]);
  const current = result || session;
  const hasSecureTransport = current?.secure_transport ?? false;
  const loginAllowed = current?.cookie_import_allowed ?? hasSecureTransport;
  const run = async (operation: () => Promise<JavDBSessionStatus>) => {
    setBusy(true);
    setError("");
    try {
      const next = await operation();
      setResult(next);
      setAttemptStatus(null);
      return next;
    } catch (err) {
      setError(err instanceof Error ? err.message : "操作失败，请重试。");
      return null;
    } finally {
      setBusy(false);
    }
  };
  const status = current?.status || "not_configured";
  const statusClass = status === "authenticated" ? "status-succeeded" : status === "not_configured" ? "status-skipped" : "status-failed";
  return (
    <section className="setting-section javdb-settings" aria-labelledby="javdb-settings-title">
      <h2 id="javdb-settings-title">JavDB 登录</h2>
      <p>使用 JavDB App API 账号密码或 JWT Token 登录。App Token 会使用 AES-256-GCM 加密后保存在 AVDA SQLite 中；独立密钥文件需要妥善备份。</p>
      <div className="javdb-session-row" aria-live="polite">
        <span className={`badge ${statusClass}`}>{javdbStatusLabels[status]}</span>
        {current?.mode === "app_token" && <span className="muted">App API 模式</span>}
        {attemptStatus && attemptStatus !== "authenticated" && <span className="badge status-failed">本次登录：{javdbStatusLabels[attemptStatus]}</span>}
        {current?.last_checked_at && <span className="muted">最近检查 {date(current.last_checked_at)}</span>}
      </div>
      {current?.credential_stored && !current.configured && !current.credential_locked && !current.credential_restore_failed && <p className="secure-transport-note" role="status">已保存的 JavDB App Token 尚未载入，最近检查结果为“{javdbStatusLabels[status]}”。点击“重新检查”会重试恢复，不需要重新登录。</p>}
      <form className="javdb-cookie-form"
        onSubmit={async (event) => {
          event.preventDefault();
          if (busy || !loginAllowed || !current?.persistence_available) return;
          if (!appToken.trim() && (!appUsername.trim() || !appPassword)) return;
          setBusy(true);
          setError("");
          setAttemptStatus(null);
          try {
            const res = await onAppLogin(appToken.trim()
              ? { token: appToken.trim() }
              : { username: appUsername.trim(), password: appPassword, captcha_key: appCaptchaKey, captcha_answer: appCaptchaAnswer.trim() });
            setResult(res.session);
            setAttemptStatus(res.status);
            if (res.status === "authenticated") {
              setAppPassword("");
              setAppCaptchaAnswer("");
              setAppCaptchaKey("");
              setAppCaptchaImg("");
              setAppToken("");
            } else {
              setError(javdbStatusLabels[res.status] + "。请检查 JavDB App 账号、密码或验证码。");
            }
          } catch (err) {
            setError(err instanceof Error ? err.message : "App 登录失败，请重试。");
          } finally {
            setBusy(false);
          }
        }}
      >
        <div className="grid-2">
          <label className="field">用户名 / 邮箱<Input value={appUsername} onChange={(e) => setAppUsername(e.target.value)} disabled={busy || !loginAllowed || !current?.persistence_available} /></label>
          <label className="field">密码<Input type="password" value={appPassword} onChange={(e) => setAppPassword(e.target.value)} disabled={busy || !loginAllowed || !current?.persistence_available} /></label>
        </div>
        <div className="row-actions" style={{ marginTop: "0.5rem", alignItems: "center", gap: "0.75rem" }}>
          <Button type="button" disabled={busy || !loginAllowed} onClick={async () => {
            setBusy(true);
            setError("");
            try {
              const cap = await onAppCaptcha();
              setAppCaptchaKey(cap.captcha_key);
              setAppCaptchaImg(cap.image_data_url);
            } catch (err) {
              setError(err instanceof Error ? err.message : "获取验证码失败。");
            } finally {
              setBusy(false);
            }
          }}>获取验证码</Button>
          {appCaptchaImg && <img src={appCaptchaImg} alt="JavDB 验证码" style={{ height: "36px", borderRadius: "4px" }} />}
          {appCaptchaKey && <Input placeholder="输入验证码" value={appCaptchaAnswer} onChange={(e) => setAppCaptchaAnswer(e.target.value)} disabled={busy} style={{ maxWidth: "140px" }} />}
        </div>
        <label className="field" style={{ marginTop: "0.5rem" }}>或直接粘贴 App JWT Token<Input type="password" value={appToken} onChange={(e) => setAppToken(e.target.value)} disabled={busy || !loginAllowed || !current?.persistence_available} placeholder="留空则使用上方账号密码登录" /></label>
        {!loginAllowed && <p className="secure-transport-note" role="status">JavDB App 登录需要 HTTPS、在 AVDA 所在机器上通过 localhost 访问，或由管理员明确启用的可信局域网 HTTP。</p>}
        {loginAllowed && !hasSecureTransport && <p className="secure-transport-note" role="status">当前通过可信局域网 HTTP 登录，凭据会在局域网内明文传输。请仅在可信网络中使用。</p>}
        {!current?.persistence_available && <p className="secure-transport-note" role="status">凭据加密存储当前不可用，登录已禁用。请检查服务端独立密钥文件及其权限。</p>}
        {current?.credential_locked && <p className="secure-transport-note" role="status">数据库中有加密会话，但当前没有可用密钥；配置原密钥文件后可恢复，或清除这条加密会话。</p>}
        {current?.credential_restore_failed && <p className="secure-transport-note" role="status">已保存的加密会话无法解密，可能是密钥不匹配或数据损坏。请检查服务端密钥文件，或重新登录覆盖当前记录。</p>}
        {error && <p className="javdb-error" role="alert">{error}</p>}
        <div className="javdb-actions" style={{ marginTop: "0.5rem" }}>
          <Button type="submit" className="primary" disabled={busy || !loginAllowed || !current?.persistence_available || (!appToken.trim() && (!appUsername.trim() || !appPassword))}>
            {busy ? "登录中…" : "登录 / 保存 App Token"}
          </Button>
          <Button type="button" disabled={busy || !(current?.configured || (current?.credential_stored && !current?.credential_locked && !current?.credential_restore_failed))} onClick={() => void run(onCheck)}>
            重新检查
          </Button>
          <Button type="button" disabled={busy || !(current?.credential_stored || current?.configured)} onClick={() => void run(onClear)}>
            清除会话
          </Button>
        </div>
      </form>
    </section>
  );
}
function SettingsPage({
  initialView,
  initialIntegrationDetail,
  settings,
  authStatus,
  onAuthChanged,
  onLogout,
  javdbSession,
  onSave,
  onCheckJavDB,
  onClearJavDB,
  onJavDBAppCaptcha,
  onJavDBAppLogin,
  busy,
}: {
  initialView: "media" | "security" | "maintenance" | "integrations";
  initialIntegrationDetail: "overview" | "media_server" | "metatube" | "javlibrary" | "downloads" | "javdb";
  settings: Settings | null;
  authStatus: AuthStatusResponse | null;
  onAuthChanged: () => void;
  onLogout: () => Promise<void>;
  javdbSession: JavDBSessionStatus | null;
  onSave: (value: Settings) => Promise<void>;
  onCheckJavDB: () => Promise<JavDBSessionStatus>;
  onClearJavDB: () => Promise<JavDBSessionStatus>;
  onJavDBAppCaptcha: () => Promise<{ captcha_key: string; image_data_url: string; expires_in_seconds: number }>;
  onJavDBAppLogin: (input: { username?: string; password?: string; captcha_key?: string; captcha_answer?: string; token?: string }) => Promise<{ status: JavDBCheckStatus; session: JavDBSessionStatus }>;
  busy: boolean;
}) {
  const [settingsView, setSettingsView] = useState<"media" | "security" | "maintenance" | "integrations">(initialView);
  const [integrationDetail, setIntegrationDetail] = useState(initialIntegrationDetail);
  useEffect(() => setSettingsView(initialView), [initialView]);
  useEffect(() => setIntegrationDetail(initialIntegrationDetail), [initialIntegrationDetail]);
  const moveSettingsView = (event: React.KeyboardEvent<HTMLDivElement>) => {
    const views = ["media", "security", "maintenance", "integrations"] as const;
    const current = views.indexOf(settingsView);
    const next = event.key === "ArrowRight" ? views[(current + 1) % views.length]
      : event.key === "ArrowLeft" ? views[(current + views.length - 1) % views.length]
      : event.key === "Home" ? views[0]
      : event.key === "End" ? views[views.length - 1]
      : undefined;
    if (!next) return;
    event.preventDefault();
    setSettingsView(next);
    if (next === "integrations") setIntegrationDetail("overview");
    document.getElementById(`settings-tab-${next}`)?.focus();
  };
  const [draft, setDraft] = useState<Settings | null>(settings);
  const [releaseAVDALists, setReleaseAVDALists] = useState<{ id: string; name: string }[]>([]);
  const [releaseJavDBLists, setReleaseJavDBLists] = useState<{ id: string; name: string }[]>([]);
  const [releaseJavDBListsLoading, setReleaseJavDBListsLoading] = useState(false);
  const [releaseJavDBListsMessage, setReleaseJavDBListsMessage] = useState("");
  const [directories, setDirectories] = useState<DirectoryConfig | null>(null);
  const [directoryDraft, setDirectoryDraft] = useState<DirectoryConfig | null>(null);
  const [directorySaving, setDirectorySaving] = useState(false);
  const [directoryMessage, setDirectoryMessage] = useState("");
  const [directoryError, setDirectoryError] = useState("");
  const [saved, setSaved] = useState(false);
  const [databaseStatus, setDatabaseStatus] = useState<DatabaseMaintenanceStatus | null>(null);
  const [imageCacheStatus, setImageCacheStatus] = useState<ImageCacheStatus | null>(null);
  const [cleanupPreview, setCleanupPreview] = useState<HistoryCleanupPreview | null>(null);
  const [cleanupResult, setCleanupResult] = useState<HistoryCleanupResult | null>(null);
  const [compactionResult, setCompactionResult] = useState<DatabaseCompactionResult | null>(null);
  const [maintenanceLoading, setMaintenanceLoading] = useState(false);
  const [maintenanceBusy, setMaintenanceBusy] = useState(false);
  const [maintenanceError, setMaintenanceError] = useState("");
  const [maintenanceNotice, setMaintenanceNotice] = useState("");
  const [connectionCheck, setConnectionCheck] = useState<{
    metadata: MetadataConnectionCheck;
    jellyfin: { status: ExternalConnectionStatus; error?: string };
    media_server: { status: ExternalConnectionStatus; error?: string };
    media_servers?: ExternalIntegrationCheck["media_servers"];
    notion: { status: ExternalConnectionStatus; error?: string };
    javlibrary: { status: ExternalConnectionStatus; error?: string };
    externalCheckedAt: string;
  } | null>(null);
  const [checkingConnections, setCheckingConnections] = useState(false);
  const [connectionCheckError, setConnectionCheckError] = useState("");
  const [integrationConfig, setIntegrationConfig] = useState<IntegrationConfig | null>(null);
  const [savedIntegrationConfig, setSavedIntegrationConfig] = useState<IntegrationConfig | null>(null);
  const mediaServers = integrationConfig?.media_servers ?? [];
  const enabledMediaServers = mediaServers.filter((instance) => instance.enabled).length;
  const [integrationLoading, setIntegrationLoading] = useState(true);
  const [integrationSaving, setIntegrationSaving] = useState(false);
  const [integrationNotice, setIntegrationNotice] = useState("");
  const [integrationError, setIntegrationError] = useState("");
  const [integrationSecrets, setIntegrationSecrets] = useState({ metatube: "", javlibrary: "" });
  const [clearIntegrationSecrets, setClearIntegrationSecrets] = useState({ metatube: false, javlibrary: false });
  const resetIntegrationDraft = () => {
    if (savedIntegrationConfig) setIntegrationConfig(savedIntegrationConfig);
    setIntegrationSecrets({ metatube: "", javlibrary: "" });
    setClearIntegrationSecrets({ metatube: false, javlibrary: false });
    setIntegrationError("");
    setIntegrationNotice("");
  };
  const openIntegrationDetail = (detail: "media_server" | "metatube" | "javlibrary" | "downloads" | "javdb") => {
    resetIntegrationDraft();
    setIntegrationDetail(detail);
  };
  const backToIntegrationOverview = () => {
    resetIntegrationDraft();
    setIntegrationDetail("overview");
  };
  const [aria2Overview, setAria2Overview] = useState<{ total: number; enabled: number } | null>(null);
  const [aria2OverviewLoading, setAria2OverviewLoading] = useState(false);
  const [aria2OverviewError, setAria2OverviewError] = useState(false);
  useEffect(() => {
    let active = true;
    request<IntegrationConfig>("/integrations/config").then((value) => {
      if (active) { setIntegrationConfig(value); setSavedIntegrationConfig(value); }
    }).catch((error) => {
      if (active) setIntegrationError(error instanceof Error ? error.message : "无法读取集成设置。");
    }).finally(() => { if (active) setIntegrationLoading(false); });
    return () => { active = false; };
  }, []);
  useEffect(() => {
    if (settingsView !== "integrations" || integrationDetail !== "overview") return;
    let active = true;
    setAria2OverviewLoading(true);
    setAria2OverviewError(false);
    request<Aria2InstancesResponse>("/downloads/instances").then((value) => {
      if (active) setAria2Overview({ total: value.instances.length, enabled: value.instances.filter((instance) => instance.enabled).length });
    }).catch(() => {
      if (active) setAria2OverviewError(true);
    }).finally(() => { if (active) setAria2OverviewLoading(false); });
    return () => { active = false; };
  }, [settingsView, integrationDetail]);
  useEffect(() => {
    let active = true;
    request<DirectoryConfig>("/directories").then((value) => {
      if (active) {
        setDirectories(value); setDirectoryDraft(value);
      }
    }).catch((error) => {
      if (active) setDirectoryError(error instanceof Error ? error.message : "无法读取媒体目录配置。");
    });
    return () => { active = false; };
  }, []);
  useEffect(() => setDraft(settings), [settings]);
  const loadReleaseJavDBLists = async (mayUpdate: () => boolean = () => true) => {
    if (mayUpdate()) {
      setReleaseJavDBListsLoading(true);
      setReleaseJavDBListsMessage("");
    }
    try {
      const value = await request<JavDBUserListsResponse>("/integrations/javdb/lists");
      if (!mayUpdate()) return;
      const lists = value.lists || [];
      setReleaseJavDBLists(lists);
      const messages: Record<string, string> = {
        not_configured: "请先在服务与账号中登录 JavDB。",
        unauthenticated: "JavDB 登录已过期，请重新登录后刷新清单。",
        forbidden: "JavDB 拒绝了清单读取请求。",
        rate_limited: "JavDB 请求过于频繁，请稍后再刷新。",
        challenge: "JavDB 要求额外验证，暂时无法读取清单。",
        timeout: "读取 JavDB 清单超时，请稍后重试。",
        unavailable: "JavDB 暂时不可用，请稍后重试。",
        network_error: "无法连接 JavDB，请检查 AVDA 服务器网络。",
        cancelled: "读取清单已取消。",
      };
      setReleaseJavDBListsMessage(value.status === "authenticated"
        ? lists.length ? `已读取 ${lists.length} 个 JavDB 用户清单。` : "JavDB 登录有效，但账号中没有可用的自定义清单。"
        : messages[value.status] || "JavDB 暂未返回可用清单。可手动填写清单 ID。");
    } catch (error) {
      if (!mayUpdate()) return;
      setReleaseJavDBLists([]);
      setReleaseJavDBListsMessage(error instanceof Error ? `${error.message}；也可以手动填写清单 ID。` : "读取 JavDB 清单失败；也可以手动填写清单 ID。");
    } finally {
      if (mayUpdate()) setReleaseJavDBListsLoading(false);
    }
  };
  useEffect(() => {
    let active = true;
    request<{ lists: { id: string; name: string }[] }>("/release/lists").then((value) => {
      if (active) setReleaseAVDALists(value.lists || []);
    }).catch(() => undefined);
    void loadReleaseJavDBLists(() => active);
    return () => { active = false; };
  }, []);
  const updateProcessing = <K extends keyof ProcessingSettings>(key: K, value: ProcessingSettings[K]) => {
    setDraft((current) => current ? { ...current, processing: { ...current.processing, [key]: value } } : current);
    setSaved(false);
  };
  const updateNormalization = (patch: Partial<ProcessingSettings["normalization"]>) => {
    setDraft((current) => current ? { ...current, processing: { ...current.processing, normalization: { ...current.processing.normalization, ...patch } } } : current);
    setSaved(false);
  };
  const updateRuntime = (patch: Partial<Settings["runtime"]>) => {
    setDraft((current) => current ? { ...current, runtime: { ...current.runtime, ...patch, configured: true } } : current);
    setSaved(false);
  };
  const updateReleaseWatch = (patch: Partial<Settings["release_watch"]>) => {
    setDraft((current) => current ? { ...current, release_watch: { ...current.release_watch, ...patch } } : current);
    setSaved(false);
  };
  const updateDatabaseMaintenance = (patch: Partial<DatabaseMaintenanceSettings>) => {
    setDraft((current) => current ? { ...current, database_maintenance: { ...current.database_maintenance, ...patch } } : current);
    setSaved(false);
    setCleanupPreview(null);
  };
  const updateImageCache = (patch: Partial<Settings["image_cache"]>) => {
    setDraft((current) => current ? { ...current, image_cache: { ...current.image_cache, ...patch } } : current);
    setSaved(false);
  };
  const saveImageCacheSettings = async () => {
    if (!draft) throw new Error("设置尚未加载");
    setMaintenanceBusy(true);
    setMaintenanceError("");
    setMaintenanceNotice("");
    try {
      const next = { ...draft, image_cache: { ...draft.image_cache } };
      await onSave({ ...next, runtime: { ...next.runtime, configured: true } });
      setDraft(next);
      setSaved(true);
      setMaintenanceNotice("图片缓存策略已保存并立即生效。");
      await refreshDatabaseStatus();
    } catch (error) {
      setMaintenanceError(error instanceof Error ? error.message : "保存图片缓存策略失败。");
    } finally {
      setMaintenanceBusy(false);
    }
  };
  const refreshDatabaseStatus = async () => {
    setMaintenanceLoading(true);
    setMaintenanceError("");
    try {
      const [database, images] = await Promise.all([
        request<DatabaseMaintenanceStatus>("/maintenance/database"),
        request<ImageCacheStatus>("/maintenance/image-cache"),
      ]);
      setDatabaseStatus(database);
      setImageCacheStatus(images);
    } catch (error) {
      setMaintenanceError(error instanceof Error ? error.message : "读取数据库状态失败。");
    } finally {
      setMaintenanceLoading(false);
    }
  };
  const clearImageCache = async () => {
    setMaintenanceBusy(true);
    setMaintenanceError("");
    setMaintenanceNotice("");
    try {
      const response = await request<{ result: ImageCacheGCResult; status: ImageCacheStatus }>("/maintenance/image-cache", { method: "DELETE" });
      setImageCacheStatus(response.status);
      setMaintenanceNotice(`已清空 ${response.result.removed} 个缓存副本（磁盘 ${response.result.disk_removed} 个）；共回收 ${formatBytes(response.result.removed_bytes)}。`);
    } catch (error) {
      setMaintenanceError(error instanceof Error ? error.message : "清空图片缓存失败。");
    } finally {
      setMaintenanceBusy(false);
    }
  };
  const saveDatabaseMaintenanceSettings = async () => {
    if (!draft) throw new Error("设置尚未加载")
    const next: Settings = { ...draft, database_maintenance: { ...draft.database_maintenance } };
    await onSave({ ...next, runtime: { ...next.runtime, configured: true } });
    setDraft(next);
    setSaved(true);
    return next;
  };
  const previewDatabaseCleanup = async () => {
    setMaintenanceBusy(true);
    setMaintenanceError("");
    setMaintenanceNotice("");
    try {
      const next = await saveDatabaseMaintenanceSettings();
      const preview = await request<HistoryCleanupPreview>(`/maintenance/database/cleanup-preview?retention_days=${next.database_maintenance.retention_days}`);
      setCleanupPreview(preview);
    } catch (error) {
      setMaintenanceError(error instanceof Error ? error.message : "生成清理预览失败。");
    } finally {
      setMaintenanceBusy(false);
    }
  };
  const runDatabaseCleanup = async () => {
    if (!cleanupPreview) return;
    if (!window.confirm(`将清理超过 ${cleanupPreview.retention_days} 天的已结束历史记录。待办、待确认和待复核记录不会删除。继续吗？`)) return;
    setMaintenanceBusy(true);
    setMaintenanceError("");
    setMaintenanceNotice("");
    try {
      const next = await saveDatabaseMaintenanceSettings();
      const response = await request<{ result: HistoryCleanupResult; status: DatabaseMaintenanceStatus }>("/maintenance/database/cleanup", {
        method: "POST",
        body: JSON.stringify({ retention_days: next.database_maintenance.retention_days }),
      });
      setCleanupResult(response.result);
      setCleanupPreview(null);
      setDatabaseStatus(response.status);
      setMaintenanceNotice(`清理完成：操作 ${response.result.operations} 条，工作流运行 ${response.result.workflow_runs} 次。`);
    } catch (error) {
      setMaintenanceError(error instanceof Error ? error.message : "清理历史记录失败。");
    } finally {
      setMaintenanceBusy(false);
    }
  };
  const compactDatabase = async () => {
    if (!window.confirm("AVDA 会先保存一份滚动备份，再压缩 SQLite 数据库。压缩期间数据库写入可能短暂等待。继续吗？")) return;
    setMaintenanceBusy(true);
    setMaintenanceError("");
    setMaintenanceNotice("");
    try {
      const response = await request<{ result: DatabaseCompactionResult; status: DatabaseMaintenanceStatus }>("/maintenance/database/compact", { method: "POST" });
      setCompactionResult(response.result);
      setDatabaseStatus(response.status);
      setMaintenanceNotice(`数据库压缩完成，SQLite 总占用减少 ${formatBytes(response.result.freed_bytes)}；备份保存在 ${response.result.backup_file}。`);
    } catch (error) {
      setMaintenanceError(error instanceof Error ? error.message : "数据库压缩失败。");
      void refreshDatabaseStatus();
    } finally {
      setMaintenanceBusy(false);
    }
  };
  useEffect(() => {
    if (settingsView === "maintenance") void refreshDatabaseStatus();
  }, [settingsView]);
  const runtimeSettingsValid = draft !== null && /^0[0-7]{3}$/.test(draft.runtime.file_mode) &&
    /^0[0-7]{3}$/.test(draft.runtime.directory_mode) &&
    (draft.runtime.uid === null || Number.isInteger(draft.runtime.uid) && draft.runtime.uid >= 0 && draft.runtime.uid <= 4294967294) &&
    (draft.runtime.gid === null || Number.isInteger(draft.runtime.gid) && draft.runtime.gid >= 0 && draft.runtime.gid <= 4294967294);
  const checkConnections = async () => {
    setCheckingConnections(true);
    setConnectionCheck(null);
    setConnectionCheckError("");
    try {
      const [metadata, external] = await Promise.all([
        request<MetadataConnectionCheck>("/metadata/check", {
          method: "POST",
          body: JSON.stringify({ adapters: ["metatube", "javdb", "dmm", "r18dev"] }),
        }),
        request<ExternalIntegrationCheck>("/integrations/check", { method: "POST" }),
      ]);
      setConnectionCheck({
        metadata,
        jellyfin: { status: external.jellyfin.status, error: external.jellyfin.error },
        media_server: external.media_server ?? external.jellyfin,
        media_servers: external.media_servers,
        notion: { status: external.notion.status, error: external.notion.error },
        javlibrary: { status: external.javlibrary.status, error: external.javlibrary.error },
        externalCheckedAt: external.checked_at,
      });
    } catch (error) {
      setConnectionCheckError(error instanceof Error ? error.message : "连接检查失败，请稍后重试。");
    } finally {
      setCheckingConnections(false);
    }
  };
  const metatubeCheck = connectionCheck?.metadata.items.find((item) => item.id === "metatube");
  if (!draft)
    return (
      <div className="loading" aria-busy="true">
        正在读取设置…
      </div>
    );
  const settingsUnsaved = settings !== null && JSON.stringify(draft) !== JSON.stringify(settings);
  return (
    <section className="settings-content" data-unsaved={settingsUnsaved ? "true" : undefined}>
      <header className="page-header flex items-start justify-between gap-6 max-[720px]:flex-col max-[720px]:gap-4">
        <div>
          <h1><AppIcon className="page-title-icon" name="settings" size={27} />设置</h1>
          <p>设置保存后立即生效，无需重启服务。媒体规则随新操作保存；账号登录、API Key 与文件权限在「安全与账号」中管理。</p>
        </div>
      </header>
      <div className="settings-nav" role="tablist" aria-label="设置分类" onKeyDown={moveSettingsView}>
        <button id="settings-tab-media" type="button" role="tab" aria-selected={settingsView === "media"} tabIndex={settingsView === "media" ? 0 : -1} aria-controls="settings-media" onClick={() => setSettingsView("media")}>
          <AppIcon name="folder" size={19} /><span><strong>媒体与规则</strong><small>来源、目录和重试</small></span>
        </button>
        <button id="settings-tab-security" type="button" role="tab" aria-selected={settingsView === "security"} tabIndex={settingsView === "security" ? 0 : -1} aria-controls="settings-security" onClick={() => setSettingsView("security")}>
          <AppIcon name="shield" size={19} /><span><strong>安全与账号</strong><small>登录会话、API Key 与权限</small></span>
        </button>
        <button id="settings-tab-maintenance" type="button" role="tab" aria-selected={settingsView === "maintenance"} tabIndex={settingsView === "maintenance" ? 0 : -1} aria-controls="settings-maintenance" onClick={() => setSettingsView("maintenance")}>
          <AppIcon name="database" size={19} /><span><strong>数据维护</strong><small>历史保留与数据库压缩</small></span>
        </button>
        <button id="settings-tab-integrations" type="button" role="tab" aria-selected={settingsView === "integrations"} tabIndex={settingsView === "integrations" ? 0 : -1} aria-controls="settings-integrations" onClick={() => { setIntegrationDetail("overview"); setSettingsView("integrations"); }}>
          <AppIcon name="server" size={19} /><span><strong>服务与账号</strong><small>连接状态与认证管理</small></span>
        </button>
      </div>
      <div id="settings-media" className="settings-view" role="tabpanel" aria-labelledby="settings-tab-media" tabIndex={0} hidden={settingsView !== "media"}>
      <form className="settings-form"
        onSubmit={async (e) => {
          e.preventDefault();
          setSaved(false);
          try {
            await onSave({ ...draft, runtime: { ...draft.runtime, configured: true } });
            setSaved(true);
          } catch {
            setSaved(false);
          }
        }}
        onChange={() => setSaved(false)}
      >
        <section className="setting-section setting-sources">
          <h2><AppIcon className="section-title-icon" name="metadata" size={19} />元数据来源</h2>
          <p>可启用元数据来源。自动流程会优先选一个已配置来源；需要并行比较时，在具体流程步骤中选择多个来源。</p>
          <SourcePicker
            value={draft.enabled_adapters}
            onChange={(enabled_adapters) => {
              setSaved(false);
              setDraft({ ...draft, enabled_adapters });
            }}
            disabled={busy}
          />
          <p className="footnote">
            工作流未指定来源时会按此顺序选首个已配置来源；在工作流中勾选多个来源时，会按顺序合并并补充缺失字段。
          </p>
        </section>
        <section className="setting-section setting-release-watch">
          <h2><AppIcon className="section-title-icon" name="watch" size={19} />追更中心的默认加入行为</h2>
          <p>新发现作品上的“加入”按钮会直接执行这里设定的动作；菜单里的 AVDA 与 JavDB 清单操作仍可逐次选择目标。</p>
          <div className="settings-rule-grid">
            <label className="field">默认加入行为
              <Select label="追更中心默认加入行为" value={draft.release_watch.default_add_action} disabled={busy} onValueChange={(value) => updateReleaseWatch({ default_add_action: value as Settings["release_watch"]["default_add_action"] })} options={[{ value: "avda", label: "加入 AVDA 清单" }, { value: "javdb", label: "加入 JavDB 清单" }, { value: "javlibrary", label: "加入 JavLibrary 想看" }]} />
            </label>
            <label className="field">默认 AVDA 清单
              <Select label="追更中心默认 AVDA 清单" value={draft.release_watch.default_avda_list_id} disabled={busy} onValueChange={(value) => updateReleaseWatch({ default_avda_list_id: value })} options={[
                ...releaseAVDALists.map((item) => ({ value: item.id, label: item.name })),
                ...(draft.release_watch.default_avda_list_id && !releaseAVDALists.some((item) => item.id === draft.release_watch.default_avda_list_id) ? [{ value: draft.release_watch.default_avda_list_id, label: `当前清单（${draft.release_watch.default_avda_list_id}）` }] : []),
              ]} />
            </label>
            <label className="field">默认 JavDB 清单
              <div className="settings-javdb-list-picker">
              <Select label="追更中心默认 JavDB 清单" value={draft.release_watch.default_javdb_list_id} disabled={busy || releaseJavDBListsLoading} onValueChange={(value) => updateReleaseWatch({ default_javdb_list_id: value })} options={[
                { value: "", label: "不设置默认清单" },
                ...releaseJavDBLists.map((item) => ({ value: item.id, label: `${item.name || "未命名清单"}（${item.id}）` })),
                ...(draft.release_watch.default_javdb_list_id && !releaseJavDBLists.some((item) => item.id === draft.release_watch.default_javdb_list_id) ? [{ value: draft.release_watch.default_javdb_list_id, label: `当前 ID（${draft.release_watch.default_javdb_list_id}）` }] : []),
              ]} />
              <Button type="button" disabled={releaseJavDBListsLoading} onClick={() => void loadReleaseJavDBLists()}>{releaseJavDBListsLoading ? "读取中…" : "刷新清单"}</Button>
              </div>
              <small className="settings-javdb-list-status" role="status">{releaseJavDBListsMessage || "读取 JavDB 登录账号中的自定义清单。"}</small>
            </label>
            <label className="field">或手动填写 JavDB 清单 ID<Input value={draft.release_watch.default_javdb_list_id} maxLength={128} placeholder="用于无法读取清单时的默认目标" disabled={busy} onChange={(event) => updateReleaseWatch({ default_javdb_list_id: event.target.value })} /></label>
          </div>
        </section>
        <section className="setting-section setting-directories">
          <h2><AppIcon className="section-title-icon" name="folder" size={19} />整理目录</h2>
          <RadioGroup value={draft.directory_layout} onValueChange={(value) => { setSaved(false); setDraft({...draft,directory_layout:value as "actor"|"identity"}); }} disabled={busy} aria-label="整理目录">
            <label className="radio-line"><Radio value="actor"/><span>按演员 / 作品编号<small>演员名 / IPX-535 / 媒体文件</small></span></label>
            <label className="radio-line"><Radio value="identity"/><span>按作品编号<small>IPX-535 / 媒体文件</small></span></label>
          </RadioGroup>
          <div className="mt-5 border-t border-[#e7e4dd] pt-4">
            <h3>输出命名</h3>
            <p className="footnote">模板保存后立即用于新预览和新任务；已创建任务保留设置快照。文件夹和媒体文件名可用 &lt;ID&gt;、&lt;TITLE&gt;、&lt;STUDIO&gt;、&lt;YEAR&gt;、&lt;ACTRESS&gt;、&lt;ACTRESSES&gt;、&lt;ACTORNAME&gt;、&lt;RELEASEDATE&gt;、&lt;RELEASEDATE:YYYY-MM-DD&gt;、&lt;PART&gt;、&lt;PART:2&gt;；多盘文件可用 &lt;IF:MULTIPART&gt;…&lt;/IF&gt;。NFO 文件名使用 &lt;ID&gt; 模板，默认生成 MIDA-686.nfo 这样的标准化番号文件名；截图模板可用 &lt;INDEX&gt; 或 &lt;INDEX:2&gt;。</p>
            <div className="mt-3">
              <Button type="button" disabled={busy} onClick={() => {
                setDraft((current) => current ? {
                  ...current,
                  processing: { ...current.processing, nfo_filename: "movie.nfo", poster_filename: "poster", cover_filename: "fanart" },
                } : current);
                setSaved(false);
              }}>套用 Emby 单作品目录预设</Button>
              <p className="footnote">适用于每部作品独占一个目录。保存后，新任务输出 movie.nfo、poster.jpg 和 fanart.jpg。</p>
            </div>
            <div className="settings-actor-aliases">
              <div><strong>演员目录别名</strong><p className="footnote">目录核对中确认的名称会用于后续整理路径，不会改写作品元数据或 NFO。</p></div>
              {draft.processing.actor_directory_aliases.length === 0 ? <span className="muted">尚未保存别名规则</span> : draft.processing.actor_directory_aliases.map((rule, index) => <div className="settings-actor-alias-row" key={`${rule.canonical}-${index}`}><span><strong>{rule.canonical}</strong><small>{rule.aliases.join("、")}</small></span><Button type="button" className="text-button" disabled={busy} onClick={() => updateProcessing("actor_directory_aliases", draft.processing.actor_directory_aliases.filter((_, i) => i !== index))}>删除规则</Button></div>)}
            </div>
            <div className="settings-rule-grid">
              <label className="field">作品文件夹模板<Input value={draft.processing.folder_template} maxLength={512} onChange={(event) => updateProcessing("folder_template", event.target.value)} disabled={busy} /></label>
              <label className="field">媒体文件名模板<Input value={draft.processing.file_template} maxLength={512} onChange={(event) => updateProcessing("file_template", event.target.value)} disabled={busy} /></label>
              <label className="field">NFO 文件名模板<Input value={draft.processing.nfo_filename} maxLength={128} onChange={(event) => updateProcessing("nfo_filename", event.target.value)} disabled={busy} /></label>
              <label className="field">横图文件名<Input value={draft.processing.cover_filename} maxLength={128} onChange={(event) => updateProcessing("cover_filename", event.target.value)} disabled={busy} /><small className="muted">默认 &lt;ID&gt;-landscape；从元数据来源的封面地址下载。</small></label>
              <label className="field">海报文件名<Input value={draft.processing.poster_filename} maxLength={128} onChange={(event) => updateProcessing("poster_filename", event.target.value)} disabled={busy} /><small className="muted">默认 &lt;ID&gt;-poster。</small></label>
              <label className="field">剧照 / 背板图片模板<Input value={draft.processing.screenshot_format} maxLength={512} onChange={(event) => updateProcessing("screenshot_format", event.target.value)} disabled={busy} /><small className="muted">默认 &lt;ID&gt;-backdrop；后续图片自动加序号，也可用 &lt;INDEX&gt; 明确指定序号。</small></label>
              <label className="field">标题最多字符数<Input type="number" min="20" max="300" value={draft.processing.max_title_length} onChange={(event) => updateProcessing("max_title_length", Number(event.target.value))} disabled={busy} /></label>
              <label className="field">完整目标路径上限<Input type="number" min="80" max="512" value={draft.processing.max_path_length} onChange={(event) => updateProcessing("max_path_length", Number(event.target.value))} disabled={busy} /></label>
            </div>
            <div className="mt-4">
              <span className="field-label">多演员目录策略</span>
              <RadioGroup className="mt-2" value={draft.processing.multi_actor_policy} onValueChange={(value) => updateProcessing("multi_actor_policy", value as ProcessingSettings["multi_actor_policy"])} disabled={busy} aria-label="多演员目录策略">
                <label className="radio-line"><Radio value="separate"/><span>归入“多人”目录</span></label>
                <label className="radio-line"><Radio value="first"/><span>使用第一位演员</span></label>
                <label className="radio-line"><Radio value="group"/><span>组合所有演员名称</span></label>
              </RadioGroup>
              <label className="field short mt-3">演员名称分隔符<Input value={draft.processing.actor_separator} maxLength={20} onChange={(event) => updateProcessing("actor_separator", event.target.value)} disabled={busy} /></label>
            </div>
            <div className="mt-4 border-t border-[#e7e4dd] pt-4">
              <span className="field-label">目标文件已存在时</span>
              <RadioGroup className="mt-2" value={draft.processing.conflict_policy} onValueChange={(value) => updateProcessing("conflict_policy", value as ProcessingSettings["conflict_policy"])} disabled={busy} aria-label="目标文件冲突处理方式">
                <label className="radio-line"><Radio value="skip"/><span>跳过已存在的文件，来源文件保留</span></label>
                <label className="radio-line"><Radio value="overwrite"/><span>覆盖目标中的同名文件</span></label>
              </RadioGroup>
              <p className="footnote">此项作为流程整理的默认规则；单次作品处理可以在预览前单独选择。已有目标目录中的其他文件不会被删除。</p>
            </div>
          </div>
          <div className="mt-5 border-t border-[#e7e4dd] pt-4">
            <h3>字幕与配套文件</h3>
            <label className="aria2-toggle"><Checkbox checked={draft.processing.include_sidecars} disabled={busy} onCheckedChange={(checked) => updateProcessing("include_sidecars", Boolean(checked))} />整理时关联同目录字幕和配套文件</label>
            <label className="field mt-3">允许关联的配套文件扩展名（每行一个）<textarea className="ui-input settings-textarea" value={draft.processing.sidecar_extensions.join("\n")} disabled={busy} onChange={(event) => updateProcessing("sidecar_extensions", event.target.value.split(/[\n,]+/).map((item) => item.trim()).filter(Boolean))} /></label>
            <div className="settings-toggle-grid mt-4">
              <label className="aria2-toggle"><Checkbox checked={draft.processing.write_nfo} disabled={busy} onCheckedChange={(checked) => updateProcessing("write_nfo", Boolean(checked))} />整理时生成 NFO</label>
              <label className="aria2-toggle"><Checkbox checked={draft.processing.download_cover} disabled={busy} onCheckedChange={(checked) => updateProcessing("download_cover", Boolean(checked))} />下载封面</label>
              <label className="aria2-toggle"><Checkbox checked={draft.processing.download_poster} disabled={busy} onCheckedChange={(checked) => updateProcessing("download_poster", Boolean(checked))} />下载海报</label>
              <label className="aria2-toggle"><Checkbox checked={draft.processing.download_screenshots} disabled={busy} onCheckedChange={(checked) => updateProcessing("download_screenshots", Boolean(checked))} />下载截图</label>
            </div>
            <label className="field short mt-3">单张媒体图片下载超时（秒）<Input type="number" min="1" max="300" value={draft.processing.download_timeout_seconds} onChange={(event) => updateProcessing("download_timeout_seconds", Number(event.target.value))} disabled={busy} /></label>
          </div>
          <div className="mt-5 border-t border-[#e7e4dd] pt-4">
            <h3>词语替换</h3>
            <p className="footnote">按列表顺序处理标题、简介、制作商、厂牌、系列和演员名称。通配规则中的 ? 匹配一个字符。</p>
            <div className="settings-dynamic-rules">
              {draft.processing.normalization.word_replacements.map((rule, index) => <div className="settings-rule-row" key={`word-${index}`}>
                <Input aria-label={`原词 ${index + 1}`} value={rule.from} placeholder="原词" disabled={busy} onChange={(event) => updateNormalization({ word_replacements: draft.processing.normalization.word_replacements.map((item, i) => i === index ? { ...item, from: event.target.value } : item) })} />
                <Input aria-label={`替换为 ${index + 1}`} value={rule.to} placeholder="替换为" disabled={busy} onChange={(event) => updateNormalization({ word_replacements: draft.processing.normalization.word_replacements.map((item, i) => i === index ? { ...item, to: event.target.value } : item) })} />
                <Select label={`词语匹配方式 ${index + 1}`} value={rule.match_mode} disabled={busy} onValueChange={(value) => updateNormalization({ word_replacements: draft.processing.normalization.word_replacements.map((item, i) => i === index ? { ...item, match_mode: value as "exact" | "wildcard" } : item) })} options={[{ value: "exact", label: "包含匹配" }, { value: "wildcard", label: "通配匹配" }]} />
                <Button type="button" className="text-button" disabled={busy} onClick={() => updateNormalization({ word_replacements: draft.processing.normalization.word_replacements.filter((_, i) => i !== index) })}>删除</Button>
              </div>)}
              <Button type="button" disabled={busy} onClick={() => updateNormalization({ word_replacements: [...draft.processing.normalization.word_replacements, { from: "", to: "", match_mode: "exact" }] })}>添加词语规则</Button>
            </div>
          </div>
          <div className="mt-5 border-t border-[#e7e4dd] pt-4">
            <h3>类型替换与筛选</h3>
            <div className="settings-dynamic-rules">
              {draft.processing.normalization.genre_replacements.map((rule, index) => <div className="settings-rule-row" key={`genre-${index}`}>
                <Input aria-label={`原类型 ${index + 1}`} value={rule.from} placeholder="来源类型" disabled={busy} onChange={(event) => updateNormalization({ genre_replacements: draft.processing.normalization.genre_replacements.map((item, i) => i === index ? { ...item, from: event.target.value } : item) })} />
                <Input aria-label={`目标类型 ${index + 1}`} value={rule.to} placeholder="规范类型" disabled={busy} onChange={(event) => updateNormalization({ genre_replacements: draft.processing.normalization.genre_replacements.map((item, i) => i === index ? { ...item, to: event.target.value } : item) })} />
                <Button type="button" className="text-button" disabled={busy} onClick={() => updateNormalization({ genre_replacements: draft.processing.normalization.genre_replacements.filter((_, i) => i !== index) })}>删除</Button>
              </div>)}
              <Button type="button" disabled={busy} onClick={() => updateNormalization({ genre_replacements: [...draft.processing.normalization.genre_replacements, { from: "", to: "" }] })}>添加类型替换</Button>
            </div>
            <div className="settings-rule-grid mt-4">
              <label className="field">忽略类型（逗号分隔）<Input value={draft.processing.normalization.ignored_genres.join(", ")} disabled={busy} onChange={(event) => updateNormalization({ ignored_genres: event.target.value.split(",").map((item) => item.trim()).filter(Boolean) })} /></label>
              <label className="field">优先类型（逗号分隔）<Input value={draft.processing.favorite_genres.join(", ")} disabled={busy} onChange={(event) => updateProcessing("favorite_genres", event.target.value.split(",").map((item) => item.trim()).filter(Boolean))} /></label>
            </div>
            <p className="footnote mt-2">忽略类型会从整理结果中移除；优先类型会排在整理结果前面，不会改变刮削来源顺序。</p>
          </div>
          <div className="setting-directory-separator mt-5 border-t border-[#e7e4dd] pt-4">
            <h3>服务器目录</h3>
            <p>填写 AVDA 本机可访问的绝对路径。保存后立即用于新任务、扫描、搜索、字幕操作和预览；不会自动创建目录，也不会移动文件。</p>
            {directoryDraft ? <div className="setting-directory-fields grid grid-cols-1 gap-4">
              <div className="grid gap-3">
                <div className="flex flex-wrap items-center justify-between gap-3"><h3>导入目录</h3><Button type="button" disabled={directorySaving || (directoryDraft.import_roots?.length || 0) >= 32} onClick={() => { setDirectoryDraft({ ...directoryDraft, import_roots: [...(directoryDraft.import_roots || []), ""] }); setDirectoryMessage(""); }}>添加目录</Button></div>
                {(directoryDraft.import_roots || (directoryDraft.import_root ? [directoryDraft.import_root] : [])).map((root, index) => <div className="flex items-end gap-3" key={`import-root-${index}`}>
                  <label className="field flex-1">{`导入目录 ${index + 1}`}<Input value={root} disabled={directorySaving} placeholder="例如 /mnt/disk/download/porn" onKeyDown={(event) => { if (event.key === "Enter") event.preventDefault(); }} onChange={(event) => { const roots = [...(directoryDraft.import_roots || [directoryDraft.import_root || ""])]; roots[index] = event.target.value; setDirectoryDraft({ ...directoryDraft, import_root: roots[0] || "", import_roots: roots }); setDirectoryMessage(""); }} /></label>
                  <Button type="button" className="text-button" disabled={directorySaving || (directoryDraft.import_roots?.length || 0) <= 1} onClick={() => { const roots = [...(directoryDraft.import_roots || [directoryDraft.import_root || ""])]; roots.splice(index, 1); setDirectoryDraft({ ...directoryDraft, import_root: roots[0] || "", import_roots: roots }); setDirectoryMessage(""); }}>删除</Button>
                </div>)}
                <p className="footnote">工作流扫描、下载完成触发、本地搜索和媒体浏览会覆盖全部导入目录。多个目录不能相互嵌套，也不能与媒体库目录重叠。</p>
              </div>
              <label className="field">媒体库目标目录<Input value={directoryDraft.library_root} disabled={directorySaving} placeholder="例如 /mnt/disk/porn" onKeyDown={(event) => { if (event.key === "Enter") event.preventDefault(); }} onChange={(event) => { setDirectoryDraft({ ...directoryDraft, library_root: event.target.value }); setDirectoryMessage(""); }} /></label>
              <p className="footnote">导入目录用于扫描下载完成的媒体；目标目录用于整理预览和入库。AVDA 会检查目录存在并可由服务进程读取。</p>
              {directoryError && <p className="connection-check-error" role="alert">{directoryError}</p>}
              {directoryMessage && <p className="footnote" role="status">{directoryMessage}</p>}
              <div className="flex flex-wrap items-center gap-3">
                <Button type="button" className="primary" disabled={directorySaving || !(directoryDraft.import_roots || []).length || (directoryDraft.import_roots || []).some((root) => !root.trim()) || !directoryDraft.library_root.trim() || (JSON.stringify(directoryDraft.import_roots) === JSON.stringify(directories?.import_roots) && directoryDraft.library_root.trim() === directories?.library_root)} onClick={async () => {
                  setDirectorySaving(true); setDirectoryError(""); setDirectoryMessage("");
                  try {
                    const import_roots = (directoryDraft.import_roots || []).map((root) => root.trim());
                    const result = await request<DirectoryConfig>("/directories", { method: "PUT", body: JSON.stringify({ import_roots, import_root: import_roots[0] || "", library_root: directoryDraft.library_root.trim() }) });
                    setDirectories(result); setDirectoryDraft(result); setDirectoryMessage("目录配置已保存并立即生效。已创建的任务继续使用创建时的目录快照。");
                  } catch (error) { setDirectoryError(error instanceof Error ? error.message : "保存目录配置失败。"); }
                  finally { setDirectorySaving(false); }
                }}>{directorySaving ? "正在保存…" : "保存目录"}</Button>
              {directories && !directories.configured && <span className="footnote">尚未保存目录时，沿用服务初始化时的目录设置。</span>}
              </div>
            </div> : <p role="status">正在读取目录配置…</p>}
          </div>
        </section>
        <section className="setting-section setting-retries">
          <h2><AppIcon className="section-title-icon" name="refresh" size={19} />失败与重试</h2>
          <label className="field short">
            单阶段最多自动尝试次数
            <Input
              type="number"
              min="1"
              max="10"
              value={draft.max_attempts}
              disabled={busy}
              onChange={(e) =>
                setDraft({ ...draft, max_attempts: Number(e.target.value) })
              }
              required
            />
          </label>
          <p className="footnote">
            包含首次执行。永久错误立即停止，失败和未完成记录均保留。
          </p>
        </section>
        <div className="form-footer">
          <Button
            type="submit"
            className="primary"
            disabled={
              busy ||
              !draft.enabled_adapters.length ||
              !Number.isInteger(draft.max_attempts) ||
              draft.max_attempts < 1 ||
              draft.max_attempts > 10 ||
              !runtimeSettingsValid
            }
          >
            {busy ? "保存中…" : "保存设置"}
          </Button>
          {saved && <span role="status">设置已保存</span>}
        </div>
      </form>
      </div>
      <div id="settings-security" className="settings-view" role="tabpanel" aria-labelledby="settings-tab-security" tabIndex={0} hidden={settingsView !== "security"}>
        <SecurityAccountPanel authStatus={authStatus} onAuthChanged={onAuthChanged} onLogout={onLogout} />
        <form className="settings-form mt-6" onSubmit={async (event) => {
          event.preventDefault();
          setSaved(false);
          try {
            await onSave({ ...draft, runtime: { ...draft.runtime, configured: true } });
            setSaved(true);
          } catch {
            setSaved(false);
          }
        }} onChange={() => setSaved(false)}>
          <section className="setting-section setting-security-permissions">
            <h2><AppIcon className="section-title-icon" name="shield" size={19} />新建媒体文件的权限</h2>
            <p>这些权限只应用于之后创建的文件和目录，不会修改媒体库中已有项目。</p>
            <div className="settings-rule-grid">
              <label className="field">文件权限<Input value={draft.runtime.file_mode} maxLength={4} inputMode="numeric" placeholder="0644" onChange={(event) => updateRuntime({ file_mode: event.target.value })} disabled={busy} /><small>八进制，例如 0644；必须保留所有者读取权限。</small></label>
              <label className="field">目录权限<Input value={draft.runtime.directory_mode} maxLength={4} inputMode="numeric" placeholder="0755" onChange={(event) => updateRuntime({ directory_mode: event.target.value })} disabled={busy} /><small>八进制，例如 0755；必须保留所有者读、写和执行权限。</small></label>
              <label className="field">文件所有者 UID（可选）<Input type="number" min="0" max="4294967294" value={draft.runtime.uid ?? ""} onChange={(event) => updateRuntime({ uid: event.target.value === "" ? null : Number(event.target.value) })} disabled={busy} placeholder="保持 AVDA 服务用户" /></label>
              <label className="field">文件所有者 GID（可选）<Input type="number" min="0" max="4294967294" value={draft.runtime.gid ?? ""} onChange={(event) => updateRuntime({ gid: event.target.value === "" ? null : Number(event.target.value) })} disabled={busy} placeholder="保持 AVDA 服务用户" /></label>
            </div>
          </section>
          <div className="form-footer">
            <Button type="submit" className="primary" disabled={busy || !runtimeSettingsValid}>{busy ? "保存中…" : "保存设置"}</Button>
            {saved && <span role="status">设置已保存</span>}
          </div>
        </form>
      </div>
      <div id="settings-maintenance" className="settings-view" role="tabpanel" aria-labelledby="settings-tab-maintenance" tabIndex={0} hidden={settingsView !== "maintenance"}>
        <form className="settings-form database-maintenance-form" onSubmit={async (event) => {
          event.preventDefault();
          setSaved(false);
          setMaintenanceError("");
          try { await saveDatabaseMaintenanceSettings(); }
          catch (error) { setMaintenanceError(error instanceof Error ? error.message : "保存数据维护设置失败。"); }
        }} onChange={() => setSaved(false)}>
          <section className="setting-section database-retention-section">
            <div className="database-maintenance-layout">
              <div className="database-maintenance-label">
                <h2><AppIcon className="section-title-icon" name="clock" size={19} />历史记录保留</h2>
                <p>自动回收已结束的操作和工作流历史，减少长期积累。</p>
              </div>
              <div className="database-maintenance-panel">
                <label className="settings-policy-card database-cleanup-toggle">
                  <Checkbox checked={draft.database_maintenance.automatic_cleanup_enabled} disabled={busy || maintenanceBusy} onCheckedChange={(checked) => updateDatabaseMaintenance({ automatic_cleanup_enabled: Boolean(checked) })} />
                  <span><strong>启用每日自动清理</strong><small>设置变更无需重启，后台会在下一轮检查时应用。</small></span>
                </label>
                <label className="settings-policy-card database-cleanup-toggle">
                  <Checkbox checked={draft.database_maintenance.automatic_compaction_enabled} disabled={busy || maintenanceBusy} onCheckedChange={(checked) => updateDatabaseMaintenance({ automatic_compaction_enabled: Boolean(checked) })} />
                  <span><strong>空间较多时自动压缩</strong><small>可回收空间达到 128 MB 且占数据库至少 25% 时，自动创建滚动备份并压缩。</small></span>
                </label>
                <label className="field database-retention-days">历史保留天数
                  <Input type="number" min="30" max="3650" step="1" value={draft.database_maintenance.retention_days} disabled={busy || maintenanceBusy} onChange={(event) => updateDatabaseMaintenance({ retention_days: Number(event.target.value) })} />
                  <small>默认 180 天，可设为 30 至 3650 天。只清理已经结束且不再待处理的历史。</small>
                </label>
                <div className="database-maintenance-actions">
                  <Button type="submit" className="primary" disabled={busy || maintenanceBusy || !Number.isInteger(draft.database_maintenance.retention_days) || draft.database_maintenance.retention_days < 30 || draft.database_maintenance.retention_days > 3650}>{busy ? "保存中…" : "保存保留策略"}</Button>
                  {saved && <span role="status">设置已保存</span>}
                  <Button type="button" disabled={busy || maintenanceBusy || !Number.isInteger(draft.database_maintenance.retention_days) || draft.database_maintenance.retention_days < 30 || draft.database_maintenance.retention_days > 3650} onClick={() => void previewDatabaseCleanup()}>{maintenanceBusy ? "处理中…" : "预览清理范围"}</Button>
                </div>
              </div>
            </div>
            <p className="footnote">运行中、待确认、待复核和未关闭待办会一直保留。追更发现、AVDA 清单和订阅不会自动删除；工作流会留下轻量指纹，防止旧文件或 aria2 回调被重复处理。</p>
          </section>

          {cleanupPreview && <section className="setting-section database-cleanup-preview" aria-live="polite">
            <h2>本次清理预览</h2>
            <p>清理截止时间：{date(cleanupPreview.cutoff)}；只影响在此日期之前结束的记录。</p>
            <dl className="database-maintenance-counts">
              <div><dt>操作及事件</dt><dd>{cleanupPreview.operations} 条操作 · {cleanupPreview.operation_events} 条事件</dd></div>
              <div><dt>工作流历史</dt><dd>{cleanupPreview.workflow_runs} 次运行 · {cleanupPreview.workflow_candidates} 个候选 · {cleanupPreview.workflow_versions} 个旧版本 · {cleanupPreview.workflow_scan_observations} 条过期扫描观察 · {cleanupPreview.workflow_aria2_events} 条 aria2 事件</dd></div>
            </dl>
            <div className="database-maintenance-actions">
              <Button type="button" className="primary" disabled={maintenanceBusy || !(cleanupPreview.operations + cleanupPreview.workflow_runs + cleanupPreview.workflow_versions + cleanupPreview.workflow_scan_observations > 0)} onClick={() => void runDatabaseCleanup()}>{maintenanceBusy ? "正在清理…" : "立即清理以上历史"}</Button>
              <Button type="button" disabled={maintenanceBusy} onClick={() => setCleanupPreview(null)}>取消预览</Button>
            </div>
          </section>}

          <section className="setting-section database-file-section">
            <div className="database-maintenance-layout">
              <div className="database-maintenance-label">
                <h2><AppIcon className="section-title-icon" name="image" size={19} />全站图片缓存</h2>
                <p>封面、剧照、图库和集成图片共用 AVDA 服务端缓存。内存命中最快，磁盘缓存可跨重启保留。</p>
              </div>
              <div className="database-maintenance-panel">
                {maintenanceLoading ? <p role="status">正在读取图片缓存状态…</p> : imageCacheStatus ? <dl className="database-maintenance-facts">
                  <div><dt>内存缓存</dt><dd>{imageCacheStatus.memory_enabled ? "开启" : "关闭"} · {imageCacheStatus.memory_entries.toLocaleString("zh-CN")} 张 · {formatBytes(imageCacheStatus.memory_bytes)} / {formatBytes(imageCacheStatus.memory_max_bytes)}</dd></div>
                  <div><dt>磁盘缓存</dt><dd>{imageCacheStatus.disk_enabled ? "开启" : "关闭"} · {imageCacheStatus.disk_entries.toLocaleString("zh-CN")} 张 · {formatBytes(imageCacheStatus.disk_bytes)} / {formatBytes(imageCacheStatus.disk_max_bytes)}</dd></div>
                  <div><dt>缓存策略</dt><dd>刷新间隔 {imageCacheStatus.fresh_for} · 内存闲置 {imageCacheStatus.memory_retention} · 磁盘闲置 {imageCacheStatus.disk_retention}</dd></div>
                  <div><dt>命中 / 未命中</dt><dd>{imageCacheStatus.hits.toLocaleString("zh-CN")} / {imageCacheStatus.misses.toLocaleString("zh-CN")}</dd></div>
                  <div><dt>并发与失败策略</dt><dd>最多 {imageCacheStatus.concurrent_fetches} 个远端请求 · 外站失败时{imageCacheStatus.stale_on_error ? "继续显示已有图片" : "不使用旧图片"}</dd></div>
                  <div><dt>最近清理</dt><dd>{imageCacheStatus.last_gc_at ? date(imageCacheStatus.last_gc_at) : "尚未运行"} · 已回收 {imageCacheStatus.evicted.toLocaleString("zh-CN")} 项</dd></div>
                </dl> : <p>图片缓存状态暂不可用。</p>}
                {draft && <div className="settings-rule-grid image-cache-controls">
                  <label className="aria2-toggle"><Checkbox checked={draft.image_cache.memory_enabled} disabled={busy || maintenanceBusy} onCheckedChange={(checked) => updateImageCache({ memory_enabled: Boolean(checked) })} />启用内存缓存</label>
                  <label className="aria2-toggle"><Checkbox checked={draft.image_cache.disk_enabled} disabled={busy || maintenanceBusy} onCheckedChange={(checked) => updateImageCache({ disk_enabled: Boolean(checked) })} />启用磁盘缓存</label>
                  <label className="field">内存上限（MiB）<Input type="number" min="32" max="4096" value={draft.image_cache.memory_max_mib} disabled={busy || maintenanceBusy} onChange={(event) => updateImageCache({ memory_max_mib: Number(event.target.value) })} /></label>
                  <label className="field">磁盘上限（GiB）<Input type="number" min="1" max="100" value={draft.image_cache.disk_max_gib} disabled={busy || maintenanceBusy} onChange={(event) => updateImageCache({ disk_max_gib: Number(event.target.value) })} /></label>
                  <label className="field">图片刷新间隔（分钟）<Input type="number" min="5" max="10080" value={draft.image_cache.refresh_minutes} disabled={busy || maintenanceBusy} onChange={(event) => updateImageCache({ refresh_minutes: Number(event.target.value) })} /></label>
                  <label className="field">内存闲置回收（分钟）<Input type="number" min="5" max="10080" value={draft.image_cache.memory_idle_minutes} disabled={busy || maintenanceBusy} onChange={(event) => updateImageCache({ memory_idle_minutes: Number(event.target.value) })} /></label>
                  <label className="field">磁盘闲置回收（天）<Input type="number" min="1" max="3650" value={draft.image_cache.disk_idle_days} disabled={busy || maintenanceBusy} onChange={(event) => updateImageCache({ disk_idle_days: Number(event.target.value) })} /></label>
                  <label className="field">远端并发请求数（1–32）<Input type="number" min="1" max="32" value={draft.image_cache.concurrent_fetches} disabled={busy || maintenanceBusy} onChange={(event) => updateImageCache({ concurrent_fetches: Number(event.target.value) })} /></label>
                  <label className="aria2-toggle"><Checkbox checked={draft.image_cache.stale_on_error} disabled={busy || maintenanceBusy} onCheckedChange={(checked) => updateImageCache({ stale_on_error: Boolean(checked) })} />外站失效时继续使用缓存图片</label>
                </div>}
                <div className="database-maintenance-actions">
                  <Button type="button" className="primary" disabled={busy || maintenanceBusy || maintenanceLoading} onClick={() => void saveImageCacheSettings()}>{maintenanceBusy ? "正在保存…" : "保存缓存设置"}</Button>
                  <Button type="button" disabled={maintenanceBusy || maintenanceLoading || !(imageCacheStatus?.entries || imageCacheStatus?.disk_entries)} onClick={() => void clearImageCache()}>{maintenanceBusy ? "处理中…" : "清空服务端缓存"}</Button>
                </div>
                <p className="footnote">磁盘缓存保存在数据库旁的独立图片目录，服务重启后仍可使用；超出容量时先清理最久未访问的图片。关闭某一级缓存会清除该级现有内容。设置保存后立即生效。</p>
              </div>
            </div>
          </section>

          <section className="setting-section database-file-section">
            <div className="database-maintenance-layout">
              <div className="database-maintenance-label">
                <h2><AppIcon className="section-title-icon" name="database" size={19} />SQLite 数据库</h2>
                <p>查看数据库占用和可回收空间。清理记录后，SQLite 会复用空页；压缩可把空页归还给磁盘。</p>
              </div>
              <div className="database-maintenance-panel">
                {maintenanceLoading ? <p role="status">正在读取数据库状态…</p> : databaseStatus ? <dl className="database-maintenance-facts">
                  <div><dt>数据库文件</dt><dd>{databaseStatus.database_file} · {formatBytes(databaseStatus.database_bytes)}</dd></div>
                  <div><dt>WAL 日志</dt><dd>{formatBytes(databaseStatus.wal_bytes)}</dd></div>
                  <div><dt>可回收空间估算</dt><dd>{formatBytes(databaseStatus.estimated_reclaimable_bytes)}（{databaseStatus.free_pages.toLocaleString("zh-CN")} 页）</dd></div>
                  <div><dt>上次自动或手动清理</dt><dd>{databaseStatus.last_cleanup_at ? `${date(databaseStatus.last_cleanup_at)} · ${databaseStatus.last_cleanup_source === "automatic" ? "自动" : "手动"}` : "尚未运行"}</dd></div>
                  <div><dt>上次压缩（数据库 + WAL）</dt><dd>{databaseStatus.last_compaction_at ? `${date(databaseStatus.last_compaction_at)} · ${formatBytes(databaseStatus.last_compaction_before_bytes)} → ${formatBytes(databaseStatus.last_compaction_after_bytes)}` : "尚未压缩"}</dd></div>
                  {databaseStatus.last_compaction_attempt_at && databaseStatus.last_compaction_error && <div><dt>最近压缩尝试</dt><dd>{date(databaseStatus.last_compaction_attempt_at)} · 未成功</dd></div>}
                  {databaseStatus.last_compaction_backup && <div><dt>滚动备份</dt><dd>{databaseStatus.last_compaction_backup}</dd></div>}
                </dl> : <p>数据库状态暂不可用。</p>}
                {databaseStatus?.last_cleanup_error && <p className="connection-check-error" role="alert">最近清理失败：{databaseStatus.last_cleanup_error}</p>}
                {databaseStatus?.last_compaction_error && <p className="connection-check-error" role="alert">最近压缩失败：{databaseStatus.last_compaction_error}</p>}
                <div className="database-maintenance-actions">
                  <Button type="button" disabled={maintenanceLoading || maintenanceBusy} onClick={() => void refreshDatabaseStatus()}>刷新状态</Button>
                  <Button type="button" className="primary" disabled={maintenanceBusy || maintenanceLoading} onClick={() => void compactDatabase()}>{maintenanceBusy ? "处理中…" : "备份并压缩数据库"}</Button>
                </div>
                <p className="footnote">压缩前会创建一份可覆盖更新的备份文件；压缩需要额外磁盘空间，期间数据库写入可能短暂等待。关闭自动压缩后，仍可手动执行。</p>
              </div>
            </div>
          </section>
          {maintenanceError && <p className="connection-check-error" role="alert">{maintenanceError}</p>}
          {maintenanceNotice && <p className="database-maintenance-notice" role="status">{maintenanceNotice}</p>}
          {cleanupResult && <p className="footnote">最近一次人工清理：{date(cleanupResult.completed_at)}；保留 {cleanupResult.retention_days} 天。</p>}
          {compactionResult && <p className="footnote">最近一次压缩：{date(compactionResult.completed_at)}。</p>}
        </form>
      </div>
      <div id="settings-integrations" className="settings-view" role="tabpanel" aria-labelledby="settings-tab-integrations" tabIndex={0} hidden={settingsView !== "integrations"}>
      {integrationDetail === "overview" ? <section className="integration-hub" aria-labelledby="integration-hub-title">
        <div className="integration-hub-heading">
          <div>
            <h2 id="integration-hub-title">服务与账号</h2>
            <p>管理媒体来源、服务连接和站点账号。Notion 记录与数据库结构在独立的 Notion 集成页管理。</p>
          </div>
          <div className="integration-hub-check-control">
            <Button type="button" className="integration-hub-check" onClick={() => void checkConnections()} disabled={checkingConnections}>
              <AppIcon name="refresh" size={16} className={checkingConnections ? "is-spinning" : undefined} />
              {checkingConnections ? "正在检查…" : "检查服务连接"}
            </Button>
            <small>只读核对连接与近期记录</small>
          </div>
        </div>
        {connectionCheckError && <p className="connection-check-error" role="alert">{connectionCheckError}</p>}
        {connectionCheck && <div className="connection-results integration-hub-results" role="status" aria-live="polite">
          <p className="footnote">元数据检查于 {date(connectionCheck.metadata.checked_at)}；近期记录读取于 {date(connectionCheck.externalCheckedAt)}。</p>
          <ul>
            {connectionCheck.metadata.items.map((item) => <li key={item.id}>
              <span><strong>{adapterLabels[item.id]}</strong>{item.upstreams.length ? ` · ${item.upstreams.join(", ")}` : ""}</span>
              <span className={`connection-status connection-${item.status}`}>{connectionStatusLabels[item.status] || item.status}</span>
              {item.error && <small>{item.error}</small>}
            </li>)}
            {connectionCheck.media_servers?.map((instance) => <li key={instance.id}>
              <strong>{instance.name}</strong>
              <span className={`connection-status connection-${instance.status}`}>{instance.status === "disabled" ? "已停用" : connectionStatusLabels[instance.status] || instance.status}</span>
              {instance.error && <small>{instance.error}</small>}
            </li>)}
            {(["media_server", "notion", "javlibrary"] as const).map((service) => {
              const result = connectionCheck[service];
              if (service === "media_server" && connectionCheck.media_servers?.length) return null;
              return <li key={service}>
                <strong>{service === "media_server" ? "媒体服务器" : service === "notion" ? "Notion" : "JavLibrary"}</strong>
                <span className={`connection-status connection-${result.status}`}>{connectionStatusLabels[result.status] || result.status}</span>
                {result.error && <small>{result.error}</small>}
              </li>;
            })}
          </ul>
          <p className="footnote">此检查只确认连接或读取权限，不会执行 Notion 写入、媒体服务器入库或 JavLibrary 收藏操作。</p>
        </div>}
        <section className="integration-hub-group" aria-labelledby="integration-hub-metadata">
          <h3 id="integration-hub-metadata">元数据与媒体库</h3>
          <div className="integration-hub-list">
            <button type="button" className="integration-hub-entry" onClick={() => setSettingsView("media")}>
              <span className="integration-hub-description"><strong>元数据来源</strong><small>管理 MetaTube、JavDB、DMM/FANZA 与 R18.dev 的启用状态</small></span>
              <span className="integration-hub-state">{draft.enabled_adapters.length ? `已启用：${draft.enabled_adapters.map((adapter) => adapterLabels[adapter]).join("、")}` : "尚未启用来源"}</span>
              <span className="integration-hub-action">管理来源</span>
            </button>
            <button type="button" className="integration-hub-entry" onClick={() => openIntegrationDetail("metatube")}>
              <span className="integration-hub-description"><strong>MetaTube</strong><small>元数据服务地址和 Token；上游在各工作流中选择</small></span>
              <span className="integration-hub-state">{metatubeCheck ? connectionStatusLabels[metatubeCheck.status] : integrationConfig?.metatube.url ? "服务地址已填写，尚未检查" : "尚未配置"}</span>
              <span className="integration-hub-action">管理连接</span>
            </button>
            <button type="button" className="integration-hub-entry" onClick={() => openIntegrationDetail("media_server")}>
              <span className="integration-hub-description"><strong>媒体服务器</strong><small>Jellyfin、Emby 与各实例的启停和路径映射</small></span>
              <span className="integration-hub-state">{mediaServers.length ? `${enabledMediaServers} / ${mediaServers.length} 台已启用` : "尚未配置实例"}</span>
              <span className="integration-hub-action">管理连接</span>
            </button>
          </div>
        </section>
        <section className="integration-hub-group" aria-labelledby="integration-hub-accounts">
          <h3 id="integration-hub-accounts">外部站点账号</h3>
          <div className="integration-hub-list">
            <button type="button" className="integration-hub-entry" onClick={() => openIntegrationDetail("javdb")}>
              <span className="integration-hub-description"><strong>JavDB</strong><small>清单状态核对与移除；支持专用浏览器登录和 Cookie 会话</small></span>
              <span className="integration-hub-state">{javdbStatusLabels[javdbSession?.status || "not_configured"]}</span>
              <span className="integration-hub-action">管理账号</span>
            </button>
            <button type="button" className="integration-hub-entry" onClick={() => openIntegrationDetail("javlibrary")}>
              <span className="integration-hub-description"><strong>JavLibrary</strong><small>工作流中的“标记为已拥有”；使用加密保存的 Cookie</small></span>
              <span className="integration-hub-state">{connectionCheck?.javlibrary ? connectionStatusLabels[connectionCheck.javlibrary.status] : integrationConfig?.javlibrary.cookie_set ? "Cookie 已保存，尚未检查" : "尚未配置"}</span>
              <span className="integration-hub-action">管理账号</span>
            </button>
          </div>
        </section>
        <section className="integration-hub-group" aria-labelledby="integration-hub-records">
          <h3 id="integration-hub-records">记录与下载</h3>
          <div className="integration-hub-list">
            <a className="integration-hub-entry" href="#/notion">
              <span className="integration-hub-description"><strong>Notion</strong><small>工作区连接、记录查询与数据库结构</small></span>
              <span className="integration-hub-state">{connectionCheck?.notion ? connectionStatusLabels[connectionCheck.notion.status] : integrationConfig?.notion.token_set && integrationConfig.notion.data_source_id ? "凭据和数据库已配置，尚未检查" : "尚未完成配置"}</span>
              <span className="integration-hub-action">管理连接</span>
            </a>
            <button type="button" className="integration-hub-entry" onClick={() => openIntegrationDetail("downloads")}>
              <span className="integration-hub-description"><strong>aria2</strong><small>多个 RPC 实例、凭据和下载完成监听</small></span>
              <span className="integration-hub-state">{aria2OverviewLoading ? "读取实例…" : aria2OverviewError ? "状态暂不可读取" : !aria2Overview?.total ? "尚未配置实例" : `${aria2Overview.enabled} / ${aria2Overview.total} 台已启用`}</span>
              <span className="integration-hub-action">管理连接</span>
            </button>
          </div>
        </section>
      </section> : <>
      <Button type="button" className="text-button integration-hub-back" onClick={backToIntegrationOverview}>← 返回服务与账号</Button>
      {integrationDetail === "media_server" && (integrationLoading ? <p role="status">正在读取媒体服务器设置…</p> : integrationConfig ? (
        <MediaServerSettingsPanel config={integrationConfig} libraryRoot={directories?.library_root} onSaved={(next) => {
          setIntegrationConfig(next);
          setSavedIntegrationConfig(next);
          setConnectionCheck(null);
        }} />
      ) : <p role="alert">{integrationError || "无法读取媒体服务器设置。"}</p>)}
      {["metatube", "javlibrary"].includes(integrationDetail) && <>
      <section className="setting-section service-config" aria-labelledby="integration-config-title">
        <h2 id="integration-config-title">{integrationDetail === "metatube" ? "MetaTube" : "JavLibrary"}</h2>
        <p>{integrationDetail === "metatube"
          ? "配置 MetaTube 元数据服务。具体上游在工作流的元数据步骤中选择；这里仅管理服务地址和访问 Token。"
          : "配置 JavLibrary 登录会话。Cookie 用于工作流中的“标记为已拥有”；保存后会立即切换会话。"}
          {" 凭据在服务器本地加密保存；已保存的密钥不会回显，留空会保留原值。若当前使用 HTTP，请仅在可信局域网内提交凭据。"}</p>
        {integrationLoading ? <p role="status">正在读取连接配置…</p> : integrationConfig && <form onSubmit={async (event) => {
          event.preventDefault(); setIntegrationSaving(true); setIntegrationError(""); setIntegrationNotice("");
          try {
            const savedNotionConfig = await request<IntegrationConfig>("/integrations/config");
            const result = await request<{ config: IntegrationConfig; applied_immediately: boolean; javlibrary_applied_immediately?: boolean }>("/integrations/config", {
              method: "PUT",
              body: JSON.stringify({
                notion: { data_source_id: savedNotionConfig.notion.data_source_id, api_version: savedNotionConfig.notion.api_version, token: "", clear_token: false },
                metatube: { url: integrationConfig.metatube.url, token: integrationSecrets.metatube, clear_token: clearIntegrationSecrets.metatube },
                javlibrary: { cookie: integrationSecrets.javlibrary, clear_cookie: clearIntegrationSecrets.javlibrary },
              }),
            });
            setIntegrationConfig(result.config);
            setSavedIntegrationConfig(result.config);
            setIntegrationSecrets({ metatube: "", javlibrary: "" });
            setClearIntegrationSecrets({ metatube: false, javlibrary: false });
            setIntegrationNotice(result.javlibrary_applied_immediately ? "JavLibrary 会话已加密保存并切换。" : `${integrationDetail === "metatube" ? "MetaTube" : "JavLibrary"} 配置已加密保存并立即生效。`);
          } catch (error) { setIntegrationError(error instanceof Error ? error.message : "保存集成设置失败。"); }
          finally { setIntegrationSaving(false); }
        }}>
          <fieldset disabled={!integrationConfig.can_save || integrationSaving} className="integration-service-grid integration-service-form grid grid-cols-1 gap-5 border-0 p-0">
            {integrationDetail === "javlibrary" && <div className="integration-service-card">
              <h3 className="mb-3">登录会话</h3>
              <label className="field">登录 Cookie<Input type="password" autoComplete="new-password" value={integrationSecrets.javlibrary} placeholder={integrationConfig.javlibrary.cookie_set ? "已保存；留空保留" : "粘贴 JavLibrary Cookie"} onChange={(e) => { setIntegrationSecrets({ ...integrationSecrets, javlibrary: e.target.value }); setClearIntegrationSecrets({ ...clearIntegrationSecrets, javlibrary: false }); }} /></label>
              <p className="footnote mt-2">用于工作流中的“标记为已拥有”。Cookie 加密保存在本机，保存后立即切换会话。经局域网 HTTP 提交会以明文传输。</p>
              {integrationConfig.javlibrary.cookie_set && <Button type="button" onClick={() => { setIntegrationSecrets({ ...integrationSecrets, javlibrary: "" }); setClearIntegrationSecrets({ ...clearIntegrationSecrets, javlibrary: true }); }}>清除已保存 Cookie</Button>}
            </div>}
            {integrationDetail === "metatube" && ( ["metatube"] as const).map((service) => {
              const title = "MetaTube";
              const value = integrationConfig[service];
              return <div key={service} className="integration-service-card">
                <h3 className="mb-3">{title}</h3>
                <label className="field">服务地址<Input type="url" value={value.url} onChange={(e) => setIntegrationConfig({ ...integrationConfig, [service]: { ...value, url: e.target.value } })} placeholder="http://metatube:8080" /></label>
                <label className="field mt-3">访问 Token<Input type="password" autoComplete="new-password" value={integrationSecrets[service]} placeholder={value.token_set ? "已保存；留空保留" : "服务 Token（若需要）"} onChange={(e) => { setIntegrationSecrets({ ...integrationSecrets, [service]: e.target.value }); setClearIntegrationSecrets({ ...clearIntegrationSecrets, [service]: false }); }} /></label>
                {value.token_set && <Button type="button" onClick={() => { setIntegrationSecrets({ ...integrationSecrets, [service]: "" }); setClearIntegrationSecrets({ ...clearIntegrationSecrets, [service]: true }); }}>清除已保存 Token</Button>}
                <p className="footnote mt-3">上游选择属于具体工作流，可在“流程编排 → 查询元数据”中配置；此处只管理 MetaTube 服务连接。</p>
              </div>;
            })}
          </fieldset>
          {!integrationConfig.can_save && <p className="notice" role="status">服务端凭据加密存储不可用，当前不能从页面保存服务密钥；请检查密钥文件及权限。</p>}
          {integrationError && <p className="connection-check-error" role="alert">{integrationError}</p>}
          {integrationNotice && <p role="status" className="footnote">{integrationNotice}</p>}
          <Button type="submit" className="primary mt-4" disabled={!integrationConfig.can_save || integrationSaving}>{integrationSaving ? "正在加密保存…" : `保存${integrationDetail === "metatube" ? "MetaTube" : "JavLibrary"}配置`}</Button>
        </form>}
      </section>
      </>}
      {integrationDetail === "downloads" && <Aria2SettingsPanel />}
      {integrationDetail === "javdb" && <>
      <JavDBSettings
        session={javdbSession}
        onCheck={onCheckJavDB}
        onClear={onClearJavDB}
        onAppCaptcha={onJavDBAppCaptcha}
        onAppLogin={onJavDBAppLogin}
      />
      </>}
      </>}
      </div>
    </section>
  );
}
function App() {
  const [authStatus, setAuthStatus] = useState<AuthStatusResponse | null>(null);
  const [authChecked, setAuthChecked] = useState(false);
  const [authRequired, setAuthRequired] = useState(false);
  const [authInputError, setAuthInputError] = useState("");
  const [authVersion, setAuthVersion] = useState(0);
  const [route, setRoute] = useState(() => {
    const incoming = location.hash.slice(1) || "/home";
    const normalized = normalizeRoute(incoming);
    if (incoming !== normalized) history.replaceState(null, "", `${location.pathname}${location.search}#${normalized}`);
    return normalized;
  });
  const routePath = route.split("?")[0];
  const routeParams = new URLSearchParams(route.includes("?") ? route.slice(route.indexOf("?") + 1) : "");
  const searchKeyword = routePath === "/search"
    ? routeParams.get("keyword") || routeParams.get("query") || new URLSearchParams(location.search).get("keyword") || new URLSearchParams(location.search).get("query") || ""
    : "";
  const searchMagnets = routePath === "/search" && (routeParams.get("magnets") === "1" || new URLSearchParams(location.search).get("magnets") === "1");
  const taskPathParts = routePath.startsWith("/tasks/") ? routePath.slice(7).split("/").map((part) => {
    try { return decodeURIComponent(part); } catch { return ""; }
  }) : [];
  const taskWorkflowID = taskPathParts.length === 2 ? taskPathParts[0] : routeParams.get("workflow_id") || undefined;
  const taskRunID = taskPathParts.length === 2 ? taskPathParts[1] : routeParams.get("run_id") || undefined;
  const workContext = readWorkContext(route);
  const activeNavigationPath = routePath === "/workbench"
    ? workContext.workflowId ? "/tasks"
      : workContext.source === "aria2" ? "/downloads"
        : workContext.source === "local" ? "/media"
          : workContext.source === "javdb" || workContext.source === "r18dev" || workContext.source === "jellyfin" || workContext.source === "notion" ? "/search"
            : workContext.source === "release_watch" ? "/watch"
            : workContext.identity ? "/search" : ""
    : routePath;
  const [operations, setOperations] = useState<Operation[]>([]);
  const [workbench, setWorkbench] = useState<WorkbenchSnapshot | null>(null);
  const [workbenchError, setWorkbenchError] = useState("");
  const [capabilities, setCapabilities] = useState<Capabilities | null>(null);
  const [notionConfigured, setNotionConfigured] = useState(false);
  const actionBusy = useRef(false);
  const [settings, setSettings] = useState<Settings | null>(null);
  const [javdbSession, setJavdbSession] = useState<JavDBSessionStatus | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [lastUpdate, setLastUpdate] = useState("");
  const [refreshKey, setRefreshKey] = useState(0);
  const [globalConfigKey, setGlobalConfigKey] = useState(0);
  const [routeRetry, setRouteRetry] = useState(0);
  const [streamLive, setStreamLive] = useState(false);
  const [mobileNavOpen, setMobileNavOpen] = useState(false);
  const refreshRef = useRef<() => void>(() => {});
  const timerRefreshRef = useRef<() => void>(() => {});
  const workbenchActiveRef = useRef(false);
  const mobileSidebarRef = useRef<HTMLElement>(null);
  const mobileNavToggleRef = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    let active = true;
    fetchAuthStatus()
      .then((status) => {
        if (!active) return;
        setAuthStatus(status);
        setAuthRequired(isAuthGateRequired(status));
        if (status.authenticated && !status.setup_required) setAuthInputError("");
      })
      .catch(() => {
        if (!active) return;
        setAuthRequired(true);
      })
      .finally(() => {
        if (active) setAuthChecked(true);
      });
    return () => { active = false; };
  }, [authVersion]);
  useEffect(() => {
    const handler = () => setAuthRequired(true);
    window.addEventListener("avda:unauthorized", handler);
    return () => window.removeEventListener("avda:unauthorized", handler);
  }, []);
  useEffect(() => {
    if (!mobileNavOpen) return;
    const previousOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    const sidebar = mobileSidebarRef.current;
    const focusableItems = () => Array.from(sidebar?.querySelectorAll<HTMLElement>(
      'a[href], button:not([disabled]), input:not([disabled]), [tabindex]:not([tabindex="-1"])',
    ) || []).filter((element) => element.getClientRects().length > 0);
    const initialFocus = sidebar?.querySelector<HTMLElement>("#primary-navigation a[href]");
    const focusFrame = requestAnimationFrame(() => initialFocus?.focus());
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        setMobileNavOpen(false);
        requestAnimationFrame(() => mobileNavToggleRef.current?.focus());
        return;
      }
      if (event.key !== "Tab") return;
      const items = focusableItems();
      if (!items.length) return;
      const first = items[0];
      const last = items[items.length - 1];
      if (!sidebar?.contains(document.activeElement)) {
        event.preventDefault();
        (event.shiftKey ? last : first).focus();
      } else if (event.shiftKey && document.activeElement === first) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault();
        first.focus();
      }
    };
    document.addEventListener("keydown", handleKeyDown);
    return () => {
      cancelAnimationFrame(focusFrame);
      document.body.style.overflow = previousOverflow;
      document.removeEventListener("keydown", handleKeyDown);
    };
  }, [mobileNavOpen]);
  useEffect(() => {
    const previousScrollRestoration = history.scrollRestoration;
    history.scrollRestoration = "manual";
    const handler = () => {
      const nextRoute = normalizeRoute(location.hash.slice(1) || "/home");
      if (location.hash.slice(1) !== nextRoute) history.replaceState(null, "", `${location.pathname}${location.search}#${nextRoute}`);
      window.scrollTo({ top: 0, left: 0, behavior: "instant" });
      setRoute(nextRoute);
      setMobileNavOpen(false);
      setError("");
    };
    window.addEventListener("hashchange", handler);
    return () => {
      window.removeEventListener("hashchange", handler);
      history.scrollRestoration = previousScrollRestoration;
    };
  }, []);
  // Load global shell metadata (capabilities & Notion sidebar visibility) once per session
  // or on explicit manual refresh / config change — never on route switch or background ticks.
  useEffect(() => {
    if (!authChecked || authRequired) return;
    const controller = new AbortController();
    let active = true;
    void Promise.all([
      request<Capabilities>("/capabilities", { signal: controller.signal }).catch(() => null),
      request<IntegrationConfig>("/integrations/config", { signal: controller.signal }).catch(() => null),
    ]).then(([capabilityData, integrationData]) => {
      if (!active) return;
      if (capabilityData) setCapabilities(capabilityData);
      if (integrationData) {
        setNotionConfigured(!!integrationData.notion.token_set && !!integrationData.notion.data_source_id);
      }
    });
    return () => {
      active = false;
      controller.abort();
    };
  }, [authChecked, authRequired, authVersion, globalConfigKey]);
  useEffect(() => {
    if (!authChecked || authRequired) return;
    const controller = new AbortController();
    let active = true;
    let inFlight = false;
    let pendingRefresh = false;
    const isHome = routePath === "/home";
    const isActivity = routePath === "/activity";
    const isSettings = routePath === "/settings" || routePath.startsWith("/settings/");
    const needsRouteData = isHome || isActivity || isSettings;

    const refresh = async () => {
      if (!active) return;
      if (!needsRouteData) {
        setLoading(false);
        return;
      }
      if (inFlight) {
        pendingRefresh = true;
        return;
      }
      inFlight = true;
      try {
        const operationPromise = isActivity
          ? request<{ items: Operation[]; total: number }>("/operations?limit=50", { signal: controller.signal })
          : Promise.resolve(null);
        const settingPromise = isSettings
          ? request<Settings>("/settings", { signal: controller.signal })
          : Promise.resolve(null);
        const javdbPromise = isSettings
          ? request<JavDBSessionStatus>("/integrations/javdb", { signal: controller.signal })
          : Promise.resolve(null);
        const workbenchPromise: Promise<{ data: WorkbenchSnapshot; error?: never } | { data?: never; error: unknown } | null> = isHome
          ? request<WorkbenchSnapshot>("/workbench", { signal: controller.signal }).then((data) => ({ data }), (error: unknown) => ({ error }))
          : Promise.resolve(null);

        const [operationData, settingData, javdbData, workbenchResult] = await Promise.all([
          operationPromise,
          settingPromise,
          javdbPromise,
          workbenchPromise,
        ]);
        if (!active) return;
        setAuthRequired(false);
        if (operationData) {
          setOperations(operationData.items || []);
        }
        if (workbenchResult) {
          if (workbenchResult.data) {
            setWorkbench(workbenchResult.data);
            setWorkbenchError("");
            const counts = workbenchResult.data.operation_counts || {};
            workbenchActiveRef.current = (counts.running || 0) > 0 || (counts.pending || 0) > 0;
          } else if (!controller.signal.aborted) {
            setWorkbenchError(workbenchResult.error instanceof Error ? workbenchResult.error.message : "读取工作台失败，请重试。");
          }
        }
        if (javdbData) {
          setJavdbSession(javdbData);
        }
        if (settingData) {
          const normalizedSettingData = normalizeSettings(settingData);
          setSettings((previous) =>
            JSON.stringify(previous) === JSON.stringify(normalizedSettingData)
              ? previous
              : normalizedSettingData,
          );
        }
        if (active) {
          setError("");
          setLastUpdate(new Date().toISOString());
        }
      } catch (err) {
        if (active && !controller.signal.aborted) {
          const status = typeof err === "object" && err !== null && "status" in err
            ? Number((err as { status?: unknown }).status)
            : undefined;
          if (status === 401) {
            const suppliedToken = authToken();
            sessionStorage.removeItem("avda_token");
            setAuthInputError(suppliedToken ? "访问令牌无效或已过期，请检查后重新输入。" : "");
            setAuthRequired(true);
          }
          setError(err instanceof Error ? err.message : "读取失败，请重试。");
        }
      } finally {
        inFlight = false;
        if (active) {
          setLoading(false);
          if (pendingRefresh) {
            pendingRefresh = false;
            void refresh();
          }
        }
      }
    };
    setLoading(needsRouteData);
    refreshRef.current = () => void refresh();
    timerRefreshRef.current = () => void refresh();
    return () => {
      active = false;
      refreshRef.current = () => {};
      timerRefreshRef.current = () => {};
      controller.abort();
    };
  }, [route, authVersion, authChecked, authRequired]);
  useEffect(() => {
    if (authChecked && !authRequired) refreshRef.current();
  }, [route, authVersion, authChecked, authRequired, refreshKey]);
  useEffect(() => {
    if (!authChecked || authRequired || streamLive) return;
    const isHome = routePath === "/home";
    const isActivity = routePath === "/activity";
    if (!isHome && !isActivity) return;
    const interval = window.setInterval(() => {
      if (document.visibilityState === "hidden") return;
      timerRefreshRef.current();
    }, isActivity ? 30000 : 15000);
    return () => window.clearInterval(interval);
  }, [routePath, authChecked, authRequired, streamLive]);
  // Only subscribe to /api/v1/events on routes that display live task/workbench state,
  // and throttle ticks so idle pages don't hammer the server every 2 seconds.
  useEffect(() => {
    const isHome = routePath === "/home";
    const isActivity = routePath === "/activity";
    const isWorkbench = routePath === "/workbench";
    if (!authChecked || authRequired || authToken() || (!isHome && !isActivity && !isWorkbench)) {
      setStreamLive(false);
      return;
    }
    const stream = new EventSource(`${import.meta.env.BASE_URL}api/v1/events`);
    let lastTriggeredAt = Date.now();
    const invalidate = () => {
      setStreamLive(true);
      if (document.visibilityState === "hidden") return;
      const now = Date.now();
      const minIntervalMs = isHome
        ? (workbenchActiveRef.current ? 4000 : 15000)
        : isActivity ? 15000 : 8000;
      if (now - lastTriggeredAt < minIntervalMs) return;
      lastTriggeredAt = now;
      if (isWorkbench) {
        setRefreshKey((key) => key + 1);
      } else {
        timerRefreshRef.current();
      }
    };
    stream.onopen = () => setStreamLive(true);
    stream.onmessage = invalidate;
    stream.addEventListener("task", invalidate);
    stream.addEventListener("update", invalidate);
    stream.addEventListener("invalidate", invalidate);
    stream.onerror = () => setStreamLive(false);
    return () => {
      stream.close();
      setStreamLive(false);
    };
  }, [routePath, authVersion, authChecked, authRequired]);
  const handleLogout = async () => {
    try { await logoutSession(); } catch { /* ignore */ }
    sessionStorage.removeItem("avda_token");
    setAuthInputError("");
    setAuthVersion((value) => value + 1);
  };
  const performAction = async (operation: () => Promise<void>, successMessage = "操作已完成") => {
    if (actionBusy.current) return false;
    actionBusy.current = true;
    setBusy(true);
    setError("");
    try {
      await operation();
      toast.success(successMessage);
      setRefreshKey((key) => key + 1);
      return true;
    } catch (err) {
      const message = err instanceof Error ? err.message : "操作失败，请重试。";
      setError(message);
      toast.error(message);
      return false;
    } finally {
      actionBusy.current = false;
      setBusy(false);
    }
  };
  const action = async (operation: () => Promise<void>, successMessage = "操作已完成") => {
    await performAction(operation, successMessage);
  };
  const startOperation = (target: "metadata" | "folder" | "subtitle") => {
    location.hash = workbenchHref({ focus: target === "folder" ? "files" : target });
  };
  const openWork = (context: WorkContext) => { location.hash = workbenchHref(context).slice(1); };
  const actionComposer = <OperationsPage
    items={[]}
    initialContext={workContext}
    onConsumeInitialPreview={() => {}}
    loading={loading}
    busy={busy}
    capabilities={capabilities}
    composerOnly
    onSubtitleDownload={async (input: SubtitleDownloadInput) => {
      await request<{ operation: Operation }>("/operations/subtitle-download", { method: "POST", body: JSON.stringify(input) });
      toast.success("字幕下载已进入作品操作记录");
      setRefreshKey((key) => key + 1);
    }}
    onLookup={async (number, selectedAdapters, workContextID) => action(async () => {
      await request<{ operation: Operation }>("/operations/metadata-lookup", {
        method: "POST",
        body: JSON.stringify({ number, adapters: selectedAdapters, ...(workContextID ? { work_context_id: workContextID } : {}) }),
      });
    }, "元数据查询已进入作品操作记录")}
    onPreview={async (input) => action(async () => {
      await request<{ operation: Operation }>("/operations/folder-preview", { method: "POST", body: JSON.stringify(input) });
    }, "文件整理预览已进入作品操作记录")}
    onApply={async (previewID, planVersion) => action(async () => {
      await request<{ operation: Operation }>(`/operations/${encodeURIComponent(previewID)}/apply`, { method: "POST", body: JSON.stringify({ plan_version: planVersion, confirmed: true }) });
    }, "文件整理提交已进入作品操作记录")}
    onRetry={async (operation) => {
      if (operation.error_code === "notion_create_unknown" && !window.confirm("请先在 Notion 按作品编号核对。AVDA 也会再做一次精确查询；只有仍未找到记录时才会继续创建。确认已经核对并允许恢复吗？")) return;
      await action(async () => {
        await request<{ operation: Operation }>(`/operations/${encodeURIComponent(operation.id)}/retry`, {
          method: "POST",
          ...(operation.error_code === "notion_create_unknown" ? { body: JSON.stringify({ confirm_notion_create_absent: true }) } : {}),
        });
      }, operation.kind === "files.apply" ? "已提交文件整理恢复" : operation.kind === "files.preview" ? "已重新生成整理预览" : operation.kind === "library.rescrape_preview" ? "已重新生成媒体库重新刮削预览" : operation.kind === "library.rescrape_apply" ? "已重新提交媒体库重新刮削" : operation.kind === "library.rescrape_batch_preview" ? "已重新发起批量重新刮削预览" : operation.kind === "library.rescrape_batch_apply" ? "已重新发起批量重新刮削应用" : operation.kind === "notion.upsert" ? "已重新提交 Notion 录入" : operation.kind === "subtitles.download" ? "已重新提交字幕下载" : operation.kind === "javdb.add_to_list" ? "已重新提交 JavDB 加入清单" : "已重新提交元数据查询");
    }}
    onLoadDetail={(id) => request<{ operation: Operation; events: import("./api").OperationEvent[] }>(`/operations/${encodeURIComponent(id)}`)}
    onCancel={async (id) => {
      const result = await request<{ operation: Operation }>(`/operations/${encodeURIComponent(id)}/cancel`, { method: "POST" });
      setRefreshKey((key) => key + 1);
      return result.operation;
    }}
    onSetInboxClosed={async (id, closed) => {
      const action = closed ? "close-inbox" : "reopen-inbox";
      const result = await request<{ operation: Operation }>(`/operations/${encodeURIComponent(id)}/${action}`, { method: "POST" });
      setRefreshKey((key) => key + 1);
      return result.operation;
    }}
  />;
  if (!authChecked) {
    return <main className="auth-gate"><section className="loading page-loading" role="status" aria-live="polite">正在检查登录状态…</section></main>;
  }
  if (shouldShowAuthGate(authStatus, authRequired)) {
    return (
      <AuthGate
        status={authStatus}
        initialError={authInputError}
        onAuthenticated={() => {
          setAuthInputError("");
          setAuthStatus((current) => current ? { ...current, setup_required: false, has_users: true, authenticated: true } : current);
          setAuthRequired(false);
          setAuthVersion((value) => value + 1);
        }}
        onTokenSubmitted={(token) => {
          sessionStorage.setItem("avda_token", token);
          setAuthInputError("");
          setAuthVersion((value) => value + 1);
        }}
      />
    );
  }
  return (
    <div className="app-shell flex min-h-screen max-[720px]:block">
      <Toaster position="bottom-right" containerAriaLabel="通知" closeButton richColors toastOptions={{className:"avda-toast",closeButtonAriaLabel:"关闭通知"}} />
      <aside
        ref={mobileSidebarRef}
        className={`sidebar${mobileNavOpen ? " is-open" : ""}`}
        role={mobileNavOpen ? "dialog" : undefined}
        aria-modal={mobileNavOpen ? true : undefined}
        aria-label={mobileNavOpen ? "主导航菜单" : undefined}
      >
        <div className="sidebar-top">
          <a className="brand" href="#/home" aria-label="AVDA 工作台">
            <img className="brand-mark" src="/avda-cine-logo.png" alt="" aria-hidden="true" />
            <span className="brand-word">AVDA<span>媒体工作台</span></span>
          </a>
          <button
            ref={mobileNavToggleRef}
            className="mobile-nav-toggle"
            type="button"
            aria-controls="primary-navigation"
            aria-expanded={mobileNavOpen}
            onClick={() => setMobileNavOpen((open) => !open)}
          >
            {mobileNavOpen ? "关闭" : "菜单"}
          </button>
        </div>
        <nav className="main-nav" id="primary-navigation" aria-label="主导航" onClick={(event) => {
          const link = (event.target as HTMLElement).closest<HTMLAnchorElement>('a[href^="#/"]');
          if (!link) return;
          event.preventDefault();
          const nextRoute = normalizeRoute(link.hash.slice(1) || "/home");
          if (location.hash.slice(1) !== nextRoute) history.pushState(null, "", `${location.pathname}${location.search}#${nextRoute}`);
          window.scrollTo({ top: 0, left: 0, behavior: "instant" });
          setRoute(nextRoute);
          setMobileNavOpen(false);
          setError("");
          requestAnimationFrame(() => {
            window.scrollTo({ top: 0, left: 0, behavior: "instant" });
            mobileNavToggleRef.current?.focus();
          });
        }}>
          <div className="nav-group">
            <h2>工作台</h2>
            <a href="#/home" aria-current={activeNavigationPath === "/home" ? "page" : undefined}><AppIcon className="main-nav-icon" name="home" />总览</a>
            <a href="#/activity" aria-current={activeNavigationPath === "/activity" ? "page" : undefined}><AppIcon className="main-nav-icon" name="activity" />操作记录</a>
          </div>
          <div className="nav-group">
            <h2>媒体与发现</h2>
            <a href="#/downloads" aria-current={activeNavigationPath === "/downloads" ? "page" : undefined}><AppIcon className="main-nav-icon" name="download" />下载与入库</a>
            <a href="#/watch" aria-current={activeNavigationPath === "/watch" ? "page" : undefined}><AppIcon className="main-nav-icon" name="watch" />追更中心</a>
            <a href="#/jellyfin" aria-current={activeNavigationPath === "/jellyfin" ? "page" : undefined}><AppIcon className="main-nav-icon" name="server" />媒体服务器库</a>
            <a href="#/media" aria-current={activeNavigationPath === "/media" ? "page" : undefined}><AppIcon className="main-nav-icon" name="folder" />媒体目录</a>
            <a href="#/search" aria-current={activeNavigationPath === "/search" ? "page" : undefined}><AppIcon className="main-nav-icon" name="search" />统一搜索</a>
            <a href="#/actors" aria-current={activeNavigationPath === "/actors" ? "page" : undefined}><AppIcon className="main-nav-icon" name="user" />演员</a>
            <a href="#/work-index" aria-current={activeNavigationPath === "/work-index" ? "page" : undefined}><AppIcon className="main-nav-icon" name="film" />作品索引</a>
            {notionConfigured && <a href="#/notion" aria-current={activeNavigationPath === "/notion" ? "page" : undefined}><AppIcon className="main-nav-icon" name="notion" />Notion 记录</a>}
          </div>
          <div className="nav-group">
            <h2>自动化</h2>
            <a href="#/tasks" aria-current={activeNavigationPath === "/tasks" || activeNavigationPath.startsWith("/tasks/") ? "page" : undefined}><AppIcon className="main-nav-icon" name="tasks" />流程任务</a>
            <a href="#/workflows" aria-current={activeNavigationPath === "/workflows" ? "page" : undefined}><AppIcon className="main-nav-icon" name="workflow" />流程编排</a>
          </div>
          <div className="nav-group nav-group-utility">
            <h2>设置</h2>
            <a href="#/settings" aria-current={activeNavigationPath === "/settings" || activeNavigationPath.startsWith("/settings/") ? "page" : undefined}><AppIcon className="main-nav-icon" name="settings" />服务与设置</a>
          </div>
        </nav>
        <div className="sidebar-footer">
          <div className="sidebar-scope flex items-center justify-between gap-2">
            <div>
              {authStatus?.user ? (authStatus.user.display_name || authStatus.user.username) : "个人媒体库"}
              <span>{authStatus?.auth_method === "session" ? `@${authStatus.user?.username}` : authStatus?.auth_method === "open" ? "本机免登录" : "令牌连接"}</span>
            </div>
            {authStatus?.auth_required ? (
              <Button type="button" className="text-button" onClick={() => void handleLogout()}>退出</Button>
            ) : (
              <a className="text-xs text-[#713b4f] underline underline-offset-2" href="#/settings/security">设置账号</a>
            )}
          </div>
          <div className="sidebar-live-row">
            <span className="connection-status" role="status" aria-live="polite">
              <span className={`connection-dot${error ? " offline" : ""}`} />
              {error ? "连接异常" : streamLive ? "实时更新" : "自动刷新"}
            </span>
            <Button type="button" className="text-button" onClick={() => { setRefreshKey((key) => key + 1); setGlobalConfigKey((key) => key + 1); }} disabled={loading}>刷新</Button>
          </div>
          <span className="sidebar-last-read">最近读取 {date(lastUpdate)}</span>
        </div>
      </aside>
      <div className="workspace min-w-0 flex-1" inert={mobileNavOpen}>
        <main id="main-content" className="main-content">
          {error && routePath !== "/home" && (
            <div className="global-error" role="alert">
              <strong>操作未完成</strong>
              <span>{error} 已有记录仍会保留。</span>
              <Button
                type="button"
                onClick={() => setRefreshKey((key) => key + 1)}
              >
                重新读取
              </Button>
            </div>
          )}
          <RouteErrorBoundary resetKey={`${route}:${routeRetry}`} onRetry={() => setRouteRetry((value) => value + 1)}>
          <Suspense fallback={<section className="loading page-loading" role="status" aria-live="polite">正在打开页面…</section>}>
          {routePath === "/home" ? (
            <WorkbenchPage snapshot={workbench} loading={loading} error={workbenchError || (error && !workbench ? error : "")} onRefresh={() => setRefreshKey((key) => key + 1)} onStart={startOperation} onCloseTodo={async (item) => {
              await request(`/operations/${encodeURIComponent(item.id)}/close-inbox`, { method: "POST" });
              setRefreshKey((key) => key + 1);
            }} />
          ) : routePath === "/workbench" ? (
            <WorkItemWorkbenchPage context={workContext} loading={loading} refreshToken={refreshKey} onRefresh={() => setRefreshKey((key) => key + 1)} operationBusy={busy}
              onLoadOperationDetail={async (id) => request<{ operation: Operation; events: import("./api").OperationEvent[] }>(`/operations/${encodeURIComponent(id)}`)}
              onCancelOperation={async (id) => {
                const result = await request<{ operation: Operation }>(`/operations/${encodeURIComponent(id)}/cancel`, { method: "POST" });
                setRefreshKey((key) => key + 1);
                return result.operation;
              }}
              onSetInboxClosed={async (id, closed) => {
                const action = closed ? "close-inbox" : "reopen-inbox";
                const result = await request<{ operation: Operation }>(`/operations/${encodeURIComponent(id)}/${action}`, { method: "POST" });
                setRefreshKey((key) => key + 1);
                return result.operation;
              }}
              onRetryOperation={async (operation) => {
                if (operation.error_code === "notion_create_unknown" && !window.confirm("请先在 Notion 按作品编号核对。AVDA 也会再做一次精确查询；只有仍未找到记录时才会继续创建。确认已经核对并允许恢复吗？")) return;
                await request<{ operation: Operation }>(`/operations/${encodeURIComponent(operation.id)}/retry`, {
                  method: "POST",
                  ...(operation.error_code === "notion_create_unknown" ? { body: JSON.stringify({ confirm_notion_create_absent: true }) } : {}),
                });
                setRefreshKey((key) => key + 1);
                toast.success("已重新提交操作");
              }}
              onApplyPreview={async (previewID, planVersion) => {
                await request<{ operation: Operation }>(`/operations/${encodeURIComponent(previewID)}/apply`, { method: "POST", body: JSON.stringify({ plan_version: planVersion, confirmed: true }) });
                setRefreshKey((key) => key + 1);
                toast.success("文件整理提交已进入操作记录");
              }}
              actionComposer={actionComposer} />
          ) : routePath === "/notion" ? (
            <NotionPage busy={busy} onUpsert={async (input) => performAction(async () => {
              await request<{ operation: Operation }>("/operations/notion-upsert", {
                method: "POST",
                body: JSON.stringify(input),
              });
            }, "Notion 录入或更新已进入操作记录")} />
          ) : routePath === "/settings" || routePath.startsWith("/settings/") ? (
            <SettingsPage
              initialView={routePath === "/settings/security" ? "security" : routePath === "/settings/maintenance" ? "maintenance" : ["/settings/integrations", "/settings/services", "/settings/downloads", "/settings/javdb", "/settings/media-servers"].includes(routePath) ? "integrations" : "media"}
              initialIntegrationDetail={routePath === "/settings/downloads" ? "downloads" : routePath === "/settings/javdb" ? "javdb" : routePath === "/settings/media-servers" ? "media_server" : "overview"}
              settings={settings}
              authStatus={authStatus}
              onAuthChanged={() => setAuthVersion((value) => value + 1)}
              onLogout={handleLogout}
              javdbSession={javdbSession}
              busy={busy}
              onSave={async (value) => {
                let failed = false;
                await action(async () => {
                  try {
                    await request<Settings>("/settings", {
                      method: "PATCH",
                      body: JSON.stringify(value),
                    });
                  } catch (e) {
                    failed = true;
                    throw e;
                  }
                }, "设置已保存");
                if (failed) throw new Error("保存失败");
              }}
              onCheckJavDB={async () => {
                await request<{ status: JavDBCheckStatus }>("/integrations/javdb/check", { method: "POST" });
                const state = await request<JavDBSessionStatus>("/integrations/javdb");
                setJavdbSession(state);
                return state;
              }}
              onClearJavDB={async () => {
                try {
                  const state = await request<JavDBSessionStatus>("/integrations/javdb", { method: "DELETE" });
                  setJavdbSession(state);
                  return state;
                } catch (error) {
                  try {
                    const state = await request<JavDBSessionStatus>("/integrations/javdb");
                    setJavdbSession(state);
                  } catch {
                    // Keep the original DELETE error as the user-visible result.
                  }
                  throw error;
                }
              }}
              onJavDBAppCaptcha={() => request<{ captcha_key: string; image_data_url: string; expires_in_seconds: number }>("/integrations/javdb/app/captcha")}
              onJavDBAppLogin={async (input) => {
                const res = await request<{ status: JavDBCheckStatus; session: JavDBSessionStatus }>("/integrations/javdb/app/login", {
                  method: "POST",
                  body: JSON.stringify(input),
                });
                setJavdbSession(res.session);
                return res;
              }}
            />
          ) : routePath === "/media" ? (
            <MediaBrowserPage capabilities={capabilities} onOpenWork={openWork} initialRoot={routeParams.get("root") === "library" || routeParams.get("root") === "import" || routeParams.get("root")?.startsWith("import:") ? routeParams.get("root") as MediaRoot : undefined} initialPath={routeParams.get("path") || ""} />
          ) : routePath === "/jellyfin" ? (
            <JellyfinLibraryPage onOpenWork={openWork} />
          ) : routePath === "/search" ? (
            <SearchPage onOpenWork={openWork} initialQuery={searchKeyword} initialMagnetSearch={searchMagnets} />
          ) : routePath === "/actors" ? (
            <ActorBrowsePage onOpenWork={openWork} selectedActor={routeParams.get("actor") || ""} />
          ) : routePath === "/work-index" ? (
            <WorkIndexPage onOpenWork={openWork} />
          ) : routePath === "/downloads" ? (
            <DownloadsPage />
          ) : routePath === "/watch" ? (
            <ReleaseWatchPage />
          ) : routePath === "/tasks" ? (
            taskWorkflowID && taskRunID
              ? taskWorkflowID === actorDirectoryAuditWorkflowID
                ? <ActorDirectoryAuditPage taskID={taskRunID} view={routeParams.get("view") || "selection"} groupID={routeParams.get("group_id") || undefined} />
                : <WorkflowPage mode="tasks" initialWorkflowID={taskWorkflowID} initialRunID={taskRunID} initialCandidateID={routeParams.get("candidate_id") || undefined} initialReturnWorkflowFilter={routeParams.get("return_workflow_id") || undefined} />
              : <WorkflowTaskListPage />
          ) : routePath.startsWith("/tasks/") && taskWorkflowID && taskRunID ? (
            taskWorkflowID === actorDirectoryAuditWorkflowID
              ? <ActorDirectoryAuditPage taskID={taskRunID} view={routeParams.get("view") || "selection"} groupID={routeParams.get("group_id") || undefined} />
              : <WorkflowPage mode="tasks" initialWorkflowID={taskWorkflowID} initialRunID={taskRunID} initialCandidateID={routeParams.get("candidate_id") || undefined} initialReturnWorkflowFilter={routeParams.get("return_workflow_id") || undefined} />
          ) : routePath === "/workflows" ? (
            <WorkflowPage mode="settings" />
          ) : routePath === "/activity" ? (
            <RecentActivityPage operations={operations} onCancel={async (id) => {
              const result = await request<{ operation: Operation }>(`/operations/${encodeURIComponent(id)}/cancel`, { method: "POST" });
              setRefreshKey((key) => key + 1);
              toast.success("已中止操作");
              return result.operation;
            }} onSetInboxClosed={async (id, closed) => {
              const action = closed ? "close-inbox" : "reopen-inbox";
              const result = await request<{ operation: Operation }>(`/operations/${encodeURIComponent(id)}/${action}`, { method: "POST" });
              setRefreshKey((key) => key + 1);
              toast.success(closed ? "待办已关闭" : "已重新加入待办");
              return result.operation;
            }} initialTab={routeParams.get("tab") === "operations" ? "operations" : "all"} />
          ) : (
            <section className="page-not-found" role="status">
              <h1>页面不存在</h1>
              <p>这个页面已移除或地址有误。</p>
              <a href="#/home">返回工作台</a>
            </section>
          )}
          </Suspense>
          </RouteErrorBoundary>
        </main>
        <footer>
          AVDA · 媒体处理与工作流记录保存在本地服务器 <span>元数据、整理与同步记录</span>
        </footer>
      </div>
    </div>
  );
}
createRoot(document.getElementById("root")!).render(
  <React.StrictMode>
    <App />
  </React.StrictMode>,
);
