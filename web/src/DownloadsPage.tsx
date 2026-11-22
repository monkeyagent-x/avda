import { useCallback, useEffect, useRef, useState } from "react";
import { request, type Aria2Download, type Aria2InstanceDraft, type Aria2InstanceSnapshot, type Aria2InstancesResponse, type Aria2SnapshotResponse } from "./api";
import { Button, Checkbox, Input } from "./ui";
import { AppIcon } from "./AppIcon";

const emptyStatistics = { download_speed: 0, upload_speed: 0, active: 0, waiting: 0, stopped: 0 };
const statusLabels: Record<Aria2InstanceSnapshot["status"], string> = {
  disabled: "已停用",
  connected: "已连接",
  credential_unavailable: "密钥不可用",
  authentication_required: "Token 被拒绝",
  forbidden: "访问被拒绝",
  timeout: "连接超时",
  unavailable: "无法连接",
  error: "读取失败",
};
const downloadStatusLabels: Record<Aria2Download["status"], string> = {
  active: "下载中",
  waiting: "等待中",
  stopped: "已停止",
  paused: "已暂停",
  complete: "已完成",
  error: "失败",
  removed: "已移除",
};

function formatBytes(value: number) {
  if (!Number.isFinite(value) || value <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let amount = value;
  let unit = 0;
  while (amount >= 1024 && unit < units.length - 1) {
    amount /= 1024;
    unit += 1;
  }
  return `${amount >= 100 || unit === 0 ? amount.toFixed(0) : amount.toFixed(1)} ${units[unit]}`;
}

function formatSpeed(value: number) {
  return `${formatBytes(value)}/s`;
}

function formatETA(download: Aria2Download) {
  if (download.status !== "active" || download.download_speed <= 0 || download.total_bytes <= download.completed_bytes) return "";
  const seconds = Math.ceil((download.total_bytes - download.completed_bytes) / download.download_speed);
  if (seconds >= 86400) return `${Math.floor(seconds / 86400)} 天`;
  if (seconds >= 3600) return `${Math.floor(seconds / 3600)} 小时 ${Math.floor((seconds % 3600) / 60)} 分`;
  if (seconds >= 60) return `${Math.floor(seconds / 60)} 分 ${seconds % 60} 秒`;
  return `${seconds} 秒`;
}

function progressPercent(download: Aria2Download) {
  if (download.total_bytes <= 0) return 0;
  return Math.max(0, Math.min(100, (download.completed_bytes / download.total_bytes) * 100));
}

function timeLabel(value?: string) {
  if (!value) return "尚未读取";
  const date = new Date(value);
  return Number.isNaN(date.valueOf()) ? "尚未读取" : date.toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

function makeDraft(instance?: Partial<Aria2InstanceDraft>): Aria2InstanceDraft {
  return {
    id: instance?.id || "",
    draft_key: instance?.draft_key || instance?.id || `new-${Date.now()}-${Math.random().toString(36).slice(2)}`,
    name: instance?.name || "",
    rpc_url: instance?.rpc_url || "",
    enabled: instance?.enabled ?? true,
    secret_configured: instance?.secret_configured ?? false,
    secret: "",
    clear_secret: false,
  };
}

function DownloadCard({ download, instanceID }: { download: Aria2Download; instanceID: string }) {
  const percent = progressPercent(download);
  const eta = formatETA(download);
  const [enqueueState, setEnqueueState] = useState<"idle" | "sending" | "accepted">("idle");
  const [enqueueError, setEnqueueError] = useState("");
  const [acceptedRuns, setAcceptedRuns] = useState<{ workflowID: string; runID: string }[]>([]);
  const enqueue = async () => {
    if (enqueueState === "sending") return;
    setEnqueueState("sending");
    setEnqueueError("");
    try {
      const result = await request<{ accepted: boolean; runs?: { workflow_id: string; run: { id: string } }[] }>("/workflows/aria2-complete", {
        method: "POST",
        body: JSON.stringify({ instance_id: instanceID, gid: download.gid }),
      });
      setAcceptedRuns((result.runs || []).flatMap((item) => item.workflow_id && item.run?.id ? [{ workflowID: item.workflow_id, runID: item.run.id }] : []));
      setEnqueueState("accepted");
    } catch (err) {
      setEnqueueState("idle");
      setEnqueueError(err instanceof Error ? err.message : "无法加入工作流，请检查触发设置后重试。");
    }
  };
  return (
    <article className="aria2-download" aria-label={`${download.name}，${downloadStatusLabels[download.status]}`}>
      <div className="aria2-download-topline">
        <strong title={download.name}>{download.name}</strong>
        <span className={`aria2-download-status aria2-download-${download.status}`}>{downloadStatusLabels[download.status]}</span>
      </div>
      <div className="aria2-progress" role="progressbar" aria-label={`${download.name} 进度`} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(percent)}>
        <span style={{ width: `${percent}%` }} />
      </div>
      <div className="aria2-download-stats">
        <span>{formatBytes(download.completed_bytes)} / {formatBytes(download.total_bytes)} · {percent.toFixed(1)}%</span>
        <span>{download.status === "active" ? formatSpeed(download.download_speed) : download.error_code ? `aria2 错误码 ${download.error_code}` : downloadStatusLabels[download.status]}{eta ? ` · 剩余约 ${eta}` : ""}</span>
      </div>
      {download.files.length > 1 && (
        <details className="aria2-files">
          <summary>{download.files.length} 个文件</summary>
          <ul>{download.files.map((file, index) => <li key={`${file.name}-${index}`}><span>{file.name}</span><small>{formatBytes(file.completed_bytes)} / {formatBytes(file.total_bytes)}</small></li>)}</ul>
        </details>
      )}
      {download.status === "complete" && (
        <div className="mt-3 flex flex-wrap items-center gap-2">
          <Button className="!min-h-8 !px-3 !py-1 text-xs" onClick={() => void enqueue()} disabled={enqueueState === "sending" || enqueueState === "accepted"}>
            {enqueueState === "sending" ? "正在核验…" : enqueueState === "accepted" ? "已加入工作流" : "送入整理工作流"}
          </Button>
          {enqueueState === "accepted" && <span className="text-xs text-[#55705e]" role="status">AVDA 已核验完成状态并去重。</span>}
          {enqueueState === "accepted" && acceptedRuns.map(({ workflowID, runID }) => (
            <a className="text-xs text-[#713b4f] underline underline-offset-2" key={`${workflowID}:${runID}`} href={`#/tasks/${encodeURIComponent(workflowID)}/${encodeURIComponent(runID)}`}>查看流程任务</a>
          ))}
          {enqueueError && <span className="text-xs text-[#943e2d]" role="alert">{enqueueError}</span>}
        </div>
      )}
    </article>
  );
}

function InstancePanel({ snapshot }: { snapshot: Aria2InstanceSnapshot }) {
  const downloads = snapshot.downloads || [];
  const active = downloads.filter((item) => item.status === "active");
  const waiting = downloads.filter((item) => item.status === "waiting" || item.status === "paused");
  const stopped = downloads.filter((item) => item.status === "stopped" || item.status === "complete" || item.status === "error" || item.status === "removed");
  return (
    <section className="aria2-instance-panel" aria-labelledby={`aria2-instance-${snapshot.id}`}>
      <header className="aria2-instance-heading">
        <div className="aria2-instance-title">
          <span className={`aria2-state-dot aria2-state-${snapshot.status}`} aria-hidden="true" />
          <div>
            <h2 id={`aria2-instance-${snapshot.id}`}><AppIcon className="section-title-icon" name="server" size={18} />{snapshot.name}</h2>
            <p>{statusLabels[snapshot.status]} · {snapshot.stale ? "上次成功" : snapshot.status === "connected" ? "最近成功读取" : "最近检查"} {timeLabel(snapshot.last_success_at || snapshot.checked_at)}</p>
          </div>
        </div>
        {(snapshot.status === "connected" || snapshot.stale) && <div className="aria2-speed-summary"><strong>↓ {formatSpeed(snapshot.statistics.download_speed)}</strong><span>↑ {formatSpeed(snapshot.statistics.upload_speed)}</span></div>}
      </header>
      {snapshot.error && <p className="aria2-instance-error" role="status">{snapshot.error}{snapshot.stale && " · 下方进度为上次成功读取的缓存"}</p>}
      {snapshot.status === "connected" || snapshot.stale ? (
        <>
          <div className="aria2-queue-counts">
            <span><strong>{snapshot.statistics.active}</strong> 下载中</span>
            <span><strong>{snapshot.statistics.waiting}</strong> 等待</span>
            <span><strong>{snapshot.statistics.stopped}</strong> 已停止</span>
          </div>
          {downloads.length === 0 ? <div className="aria2-empty">此实例目前没有下载任务。</div> : (
            <div className="aria2-download-list">
              {active.length > 0 && <h3><AppIcon className="section-title-icon" name="download" size={17} />正在下载 <span>{active.length}</span></h3>}
              {active.map((download) => <DownloadCard key={download.gid} download={download} instanceID={snapshot.id} />)}
              {waiting.length > 0 && <h3><AppIcon className="section-title-icon" name="clock" size={17} />等待与暂停 <span>{waiting.length}</span></h3>}
              {waiting.map((download) => <DownloadCard key={download.gid} download={download} instanceID={snapshot.id} />)}
              {stopped.length > 0 && <details className="aria2-stopped"><summary>已停止和已完成 <span>{stopped.length}</span></summary>{stopped.map((download) => <DownloadCard key={download.gid} download={download} instanceID={snapshot.id} />)}</details>}
            </div>
          )}
        </>
      ) : snapshot.status === "disabled" ? <div className="aria2-empty">此实例未启用。可在下方设置中启用。</div> : <div className="aria2-empty">AVDA 保留该实例状态；其他实例仍会独立更新。</div>}
    </section>
  );
}

export function Aria2SettingsPanel() {
  const [drafts, setDrafts] = useState<Aria2InstanceDraft[]>([]);
  const [credentialPersistence, setCredentialPersistence] = useState(false);
  const [loadingSettings, setLoadingSettings] = useState(true);
  const [saving, setSaving] = useState(false);
  const [settingsError, setSettingsError] = useState("");
  const [settingsNotice, setSettingsNotice] = useState("");

  useEffect(() => {
    let mounted = true;
    void request<Aria2InstancesResponse>("/downloads/instances").then((result) => {
      if (!mounted) return;
      setCredentialPersistence(result.credential_persistence);
      setDrafts((result.instances || []).map((item) => makeDraft(item)));
      setSettingsError("");
    }).catch((err) => {
      if (mounted) setSettingsError(err instanceof Error ? err.message : "无法读取 aria2 实例配置。");
    }).finally(() => { if (mounted) setLoadingSettings(false); });
    return () => { mounted = false; };
  }, []);

  const patchDraft = (draftKey: string, patch: Partial<Aria2InstanceDraft>) => {
    setDrafts((current) => current.map((item) => item.draft_key === draftKey ? { ...item, ...patch } : item));
  };

  const save = async () => {
    if (saving) return;
    setSaving(true);
    setSettingsError("");
    setSettingsNotice("");
    try {
      const result = await request<Aria2InstancesResponse>("/downloads/instances", {
        method: "PUT",
        body: JSON.stringify({ instances: drafts.map(({ id, name, rpc_url, enabled, secret, clear_secret }) => ({ ...(id ? { id } : {}), name, rpc_url, enabled, ...(secret ? { secret } : {}), ...(clear_secret ? { clear_secret: true } : {}) })) }),
      });
      setCredentialPersistence(result.credential_persistence);
      setDrafts((result.instances || []).map((item) => makeDraft(item)));
      setSettingsNotice("aria2 实例配置已保存。");
    } catch (err) {
      setSettingsError(err instanceof Error ? err.message : "保存 aria2 配置失败。");
    } finally {
      setSaving(false);
    }
  };

  const removeDraft = (item: Aria2InstanceDraft) => {
    const description = item.name.trim() || item.rpc_url.trim() || "未命名实例";
    if (!window.confirm(`移除 aria2 实例“${description}”？这会一并清除 AVDA 中保存的 RPC Token。`)) return;
    setDrafts((current) => current.filter((candidate) => candidate.draft_key !== item.draft_key));
    setSettingsNotice("已从本次配置草稿中移除实例；点击保存后才会应用。");
  };

  return (
    <section className="aria2-settings" aria-labelledby="aria2-settings-title">
      <header className="aria2-settings-heading">
        <div><h2 id="aria2-settings-title"><AppIcon className="section-title-icon" name="server" size={19} />aria2 实例</h2></div>
        <Button type="button" onClick={() => setDrafts((current) => [...current, makeDraft()])} disabled={saving || drafts.length >= 16}><AppIcon name="plus" size={16} />添加实例</Button>
      </header>
      <p className="aria2-settings-description">RPC URL 只接受 HTTP/HTTPS 和标准 JSON-RPC 路径。保存 Token 需要 HTTPS，或在 AVDA 运行主机本机通过 localhost 打开页面。aria2 的 HTTP RPC 会明文传输 Token，请将 HTTP 实例限制在可信内网或 VPN。</p>
      {!credentialPersistence && <p className="aria2-key-warning" role="status">Token 加密存储当前不可用；无 Token 实例仍可使用。请检查服务端密钥文件及其权限。</p>}
      {loadingSettings ? <div className="loading" aria-busy="true">正在读取实例配置…</div> : drafts.length === 0 ? <div className="aria2-settings-empty">没有保存的实例。你可以一次添加多台 aria2 服务。</div> : (
        <div className="aria2-config-list">
          {drafts.map((item, index) => (
            <article className="aria2-config-card" key={item.draft_key}>
              <div className="aria2-config-topline"><h3>实例 {index + 1}</h3><Button type="button" className="text-button aria2-remove-button" onClick={() => removeDraft(item)} disabled={saving}>移除</Button></div>
              <div className="aria2-config-fields">
                <label className="field">显示名称<Input value={item.name} maxLength={64} placeholder="例如：远端 Debian" onChange={(event) => patchDraft(item.draft_key, { name: event.target.value })} disabled={saving} /></label>
                <label className="field aria2-url-field">JSON-RPC URL<Input value={item.rpc_url} maxLength={2048} type="url" placeholder="http://192.168.1.10:6800/jsonrpc" onChange={(event) => patchDraft(item.draft_key, { rpc_url: event.target.value })} disabled={saving} /></label>
                <label className="field">RPC Token<Input value={item.secret} maxLength={4096} type="password" autoComplete="new-password" placeholder={item.secret_configured ? "已保存；留空则保持原值" : "没有 Token 可留空"} onChange={(event) => patchDraft(item.draft_key, { secret: event.target.value, clear_secret: false })} disabled={saving || !credentialPersistence} /></label>
              </div>
              <div className="aria2-config-options">
                <label className="aria2-toggle"><Checkbox checked={item.enabled} disabled={saving} onCheckedChange={(checked) => patchDraft(item.draft_key, { enabled: Boolean(checked) })} />启用监控</label>
                {item.secret_configured && <label className="aria2-toggle aria2-clear-secret"><Checkbox checked={item.clear_secret} disabled={saving} onCheckedChange={(checked) => patchDraft(item.draft_key, { clear_secret: Boolean(checked), secret: "" })} />清除已保存 Token</label>}
                {item.secret_configured && <span className="aria2-secret-saved">Token 已加密保存，API 不会回传</span>}
              </div>
            </article>
          ))}
        </div>
      )}
      {settingsError && <p className="aria2-settings-error" role="alert">{settingsError}</p>}
      {settingsNotice && <p className="aria2-settings-notice" role="status">{settingsNotice}</p>}
      <div className="aria2-save-row"><span>最多 16 个实例 · RPC Token 使用 AES-256-GCM 加密存入本机 SQLite</span><Button className="primary" type="button" onClick={() => void save()} disabled={saving || loadingSettings}>{saving ? "正在保存…" : "保存实例配置"}</Button></div>
    </section>
  );
}

export default function DownloadsPage() {
  const [snapshots, setSnapshots] = useState<Aria2InstanceSnapshot[]>([]);
  const [lastRead, setLastRead] = useState("");
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState("");
  const inFlight = useRef(false);

  const refresh = useCallback(async (background = false) => {
    if (inFlight.current) return;
    inFlight.current = true;
    if (!background) setRefreshing(true);
    try {
      const result = await request<Aria2SnapshotResponse>("/downloads");
      setSnapshots((previous) => {
        const previousByID = new Map(previous.map((instance) => [instance.id, instance]));
        return (result.instances || []).map((instance) => {
          if (instance.status === "connected") return { ...instance, last_success_at: instance.checked_at, stale: false };
          const previousInstance = previousByID.get(instance.id);
          if (previousInstance?.status === "connected" || previousInstance?.last_success_at) {
            return {
              ...instance,
              statistics: previousInstance.statistics,
              downloads: previousInstance.downloads,
              last_success_at: previousInstance.last_success_at || previousInstance.checked_at,
              stale: true,
            };
          }
          return instance;
        });
      });
      setLastRead(result.checked_at || "");
      setError("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "读取下载状态失败。可稍后重试。" );
      setSnapshots((current) => current.map((instance) => instance.enabled ? { ...instance, status: "unavailable", stale: true, error: instance.error || "本次读取下载状态失败" } : instance));
    } finally {
      inFlight.current = false;
      if (!background) setRefreshing(false);
    }
  }, []);

  useEffect(() => {
    void refresh();
    const timer = window.setInterval(() => void refresh(true), 10000);
    return () => window.clearInterval(timer);
  }, [refresh]);

  return (
    <>
      <header className="page-header aria2-page-header">
        <div>
          <h1><AppIcon className="page-title-icon" name="download" size={27} />下载与入库</h1>
          <p>监控 aria2 下载；完成后可核验文件并送入整理流程。<a href="#/settings/downloads">管理下载服务</a></p>
        </div>
        <div className="aria2-header-actions">
          <span className="muted">最近刷新 {timeLabel(lastRead)}</span>
          <Button type="button" onClick={() => void refresh()} disabled={refreshing}><AppIcon name="refresh" size={17} />{refreshing ? "正在刷新…" : "立即刷新"}</Button>
        </div>
      </header>

      <section className="aria2-ingest-path" aria-label="下载后整理流程">
        <ol>
          <li><span>1</span><strong>下载完成</strong><small>确认文件已落盘</small></li>
          <li><span>2</span><strong>核对作品</strong><small>元数据与文件预览</small></li>
          <li><span>3</span><strong>整理入库</strong><small>按目录规则移动或复制</small></li>
        </ol>
        <div><a href="#/tasks">查看入库任务 <span aria-hidden="true">→</span></a><a href="#/workflows">配置整理流程</a></div>
      </section>

      {error && <div className="aria2-page-error" role="alert"><span>{error}</span><Button type="button" onClick={() => void refresh()} disabled={refreshing}>重试</Button></div>}
      {snapshots.length === 0 ? (
        <section className="aria2-empty aria2-no-instances" aria-labelledby="aria2-empty-title">
          <div className="aria2-empty-intro">
            <h2 id="aria2-empty-title"><AppIcon className="section-title-icon" name="server" size={20} />还没有下载服务</h2>
            <p>添加一台启用的 aria2 实例后，AVDA 会每 10 秒读取下载状态，并保留最近一次成功读取的进度。</p>
            <a className="aria2-config-link" href="#/settings/downloads">配置 aria2 服务</a>
          </div>
          <dl className="aria2-empty-guide" aria-label="下载页显示内容">
            <div><dt>队列进度</dt><dd>当前速度、已完成大小和预计剩余时间</dd></div>
            <div><dt>任务状态</dt><dd>下载中、等待、暂停、完成和失败项目分开展示</dd></div>
            <div><dt>接续整理</dt><dd>核验完成状态后，可将任务提交到启用的工作流</dd></div>
          </dl>
        </section>
      ) : (
        <div className="aria2-instance-grid">
          {snapshots.map((snapshot) => <InstancePanel key={snapshot.id} snapshot={snapshot} />)}
        </div>
      )}

    </>
  );
}
