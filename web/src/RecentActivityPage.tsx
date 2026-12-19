import { useEffect, useState, type KeyboardEvent } from "react";
import { errorMessage } from "./shared";
import {
  request,
  type ActivityItem,
  type ActivityPage,
  type ExternalRecords,
  type Operation,
  type WorkflowListItem,
  type WorkflowRunItem,
} from "./api";
import { Button } from "./ui";
import { AppIcon, type AppIconName } from "./AppIcon";
import { workbenchHref } from "./workContext";
import JellyfinCover from "./JellyfinCover";

type ActivityArea = "operations" | "workflows" | "jellyfin" | "notion";
type ActivityTab = "all" | ActivityArea;

interface RecentActivityItem {
  id: string;
  area: ActivityArea;
  title: string;
  detail: string;
  timestamp: string;
  href?: string;
  secondaryHref?: string;
  externalHref?: string;
  eventLabel?: string;
  coverId?: string;
  operationId?: string;
  running?: boolean;
}

interface ActivityFeed {
  items: RecentActivityItem[];
  errors: Partial<Record<ActivityArea, string>>;
  external: ExternalRecords | null;
  externalLoading: boolean;
  checkedAt: string;
}

const tabs: { id: ActivityTab; label: string; icon: AppIconName }[] = [
  { id: "all", label: "全部", icon: "activity" },
  { id: "operations", label: "作品处理", icon: "film" },
  { id: "workflows", label: "流程任务", icon: "workflow" },
  { id: "jellyfin", label: "Jellyfin", icon: "jellyfin" },
  { id: "notion", label: "Notion", icon: "document" },
];

const areaLabels: Record<ActivityArea, string> = {
  operations: "作品处理",
  workflows: "流程任务",
  jellyfin: "Jellyfin",
  notion: "Notion",
};

const eventLabels: Record<string, string> = {
  created: "已创建",
  started: "开始处理",
  step_started: "开始执行步骤",
  needs_review: "等待核对",
  failed: "处理失败",
  succeeded: "处理完成",
  retry_wait: "等待重试",
  cancelled: "已取消",
  archived: "文件已整理",
  manual_retry: "手动重试",
  workflow_recovery: "工作流恢复",
  javdb_reconciled: "JavDB 核对完成",
  javdb_retry_confirmed: "已确认重试 JavDB 步骤",
  recovered: "服务恢复",
  archive_confirmed: "已确认移动文件",
  overrides_updated: "人工字段已更新",
  javdb_reconciliation_unavailable: "JavDB 状态暂不可核对",
  javdb_reconciliation_checked: "JavDB 状态已核对",
  todo_closed: "待办已关闭",
  todo_reopened: "已重新加入待办",
  workflow_candidate_skipped: "工作流候选已关闭",
  workflow_run_cancelled: "所属整次流程已关闭",
};

const workflowStatusLabels: Record<string, string> = {
  pending: "等待扫描",
  running: "正在运行",
  succeeded: "运行完成",
  failed: "运行失败",
  cancelled: "已取消",
};

function cleanText(value: string | undefined, limit = 180) {
  return (value || "").replace(/[\u0000-\u001f\u007f]/g, " ").replace(/\s+/g, " ").trim().slice(0, limit);
}

function safeNotionURL(value: string) {
  try {
    const url = new URL(value);
    const host = url.hostname.toLowerCase();
    const allowed = ["notion.so", "notion.com", "notion.site"].some((domain) => host === domain || host.endsWith(`.${domain}`));
    return url.protocol === "https:" && allowed && !url.username && !url.password ? url.origin + url.pathname : undefined;
  } catch {
    return undefined;
  }
}

function safeJellyfinURL(value?: string) {
  if (!value) return undefined;
  try {
    const url = new URL(value);
    return (url.protocol === "http:" || url.protocol === "https:") && !url.username && !url.password && url.hash.startsWith("#/details?") ? url.href : undefined;
  } catch {
    return undefined;
  }
}

function formatTime(value?: string) {
  if (!value) return "时间未知";
  const parsed = new Date(value);
  if (Number.isNaN(parsed.getTime())) return "时间未知";
  return parsed.toLocaleString("zh-CN", { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false });
}

function sortTime(value: string) {
  const parsed = new Date(value).getTime();
  return Number.isNaN(parsed) ? 0 : parsed;
}

function runDate(run: WorkflowRunItem) {
  return run.updated_at || run.finished_at || run.started_at || run.created_at || "";
}

function triggerLabel(run: WorkflowRunItem) {
  if (run.source === "actor_directory_audit") return "演员目录核对";
  if (run.source === "aria2") return "aria2 下载完成";
  if (run.source === "release_watch") return "追更发现";
  if (run.trigger === "manual") return "手动扫描";
  if (run.trigger === "schedule") return "定时扫描";
  return cleanText(run.trigger, 48) || "工作流触发";
}

async function loadCoreFeed(limit: number): Promise<ActivityFeed> {
  const errors: ActivityFeed["errors"] = {};
  const [activityResult, workflowsResult] = await Promise.allSettled([
    request<ActivityPage>(`/activity?limit=${limit}`),
    (async () => {
      const [workflowResult, runsResult] = await Promise.allSettled([
        request<{ items: WorkflowListItem[] }>("/workflows?include_deleted=1"),
        request<{ items: WorkflowRunItem[] }>(`/workflow-runs?limit=${Math.min(limit, 200)}`),
      ]);
      return {
        workflows: workflowResult.status === "fulfilled" && Array.isArray(workflowResult.value.items) ? workflowResult.value.items : [],
        runs: runsResult.status === "fulfilled" ? runsResult.value.items || [] : [],
        hasWorkflowError: workflowResult.status === "rejected",
        hasRunError: runsResult.status === "rejected",
      };
    })(),
  ]);

  const items: RecentActivityItem[] = [];
  if (activityResult.status === "fulfilled") {
    for (const item of activityResult.value.items || []) {
      items.push(mapOperation(item));
    }
  } else {
    errors.operations = errorMessage(activityResult.reason, "读取作品处理活动失败。");
  }

  if (workflowsResult.status === "fulfilled") {
    const { workflows, runs, hasWorkflowError, hasRunError } = workflowsResult.value;
    const names = new Map(workflows.map((workflow) => [workflow.id, workflow.name]));
    for (const run of runs) {
      const when = runDate(run);
      const specialState = run.source === "actor_directory_audit" ? run.special_status : undefined;
      const state = specialState
        ? ({ ready: "待核对", completed: "已完成", scanning: "扫描中", applying: "正在合并", cancelled: "已取消", interrupted: "服务重启中断" } as Record<string, string>)[specialState] || specialState
        : workflowStatusLabels[run.status] || cleanText(run.status, 48) || "运行状态已更新";
      const title = run.source === "actor_directory_audit" ? "演员目录核对" : names.get(run.workflow_id) || "工作流运行";
      const context = run.source === "actor_directory_audit"
        ? `${run.record_count || 0} 个演员目录 · ${run.preview_count || 0} 个核对预览`
        : `${run.candidate_count} 个候选`;
      items.push({
        id: `workflow:${run.id}`,
        area: "workflows",
        title,
        detail: [triggerLabel(run), context, state, cleanText(run.error, 140)].filter(Boolean).join(" · "),
        timestamp: when,
        href: `#/tasks/${encodeURIComponent(run.workflow_id)}/${encodeURIComponent(run.id)}`,
        eventLabel: state,
        running: run.status === "running" || specialState === "scanning" || specialState === "applying",
      });
    }
    if (hasWorkflowError || hasRunError) errors.workflows = "部分工作流运行记录读取失败，可刷新后重试。";
  } else {
    errors.workflows = errorMessage(workflowsResult.reason, "读取工作流运行记录失败。");
  }

  items.sort((left, right) => sortTime(right.timestamp) - sortTime(left.timestamp) || right.id.localeCompare(left.id));
  return { items, errors, external: null, externalLoading: true, checkedAt: new Date().toISOString() };
}

async function loadExternalFeed(limit: number) {
  const items: RecentActivityItem[] = [];
  const errors: ActivityFeed["errors"] = {};
  let external: ExternalRecords | null = null;
  try {
    external = await request<ExternalRecords>(`/records?limit=${Math.min(limit, 50)}`);
    const jellyfin = external.jellyfin;
    if (jellyfin.status === "connected" || jellyfin.status === "user_id_missing") {
      for (const record of jellyfin.records || []) {
        const name = cleanText(record.name) || "未命名媒体";
        const absolutePath = /^(?:\/|[a-z]:[\\/]|\\\\)/i.test(name);
        items.push({
          id: `jellyfin:${record.id || name}`,
          area: "jellyfin",
          title: absolutePath ? "（媒体名称不可用）" : name,
          detail: [cleanText(record.type, 48) || "媒体", record.production_year ? `${record.production_year} 年` : ""].filter(Boolean).join(" · "),
          timestamp: record.date_created || "",
          externalHref: safeJellyfinURL(record.url),
          eventLabel: "最近入库",
          coverId: record.id || undefined,
        });
      }
    }
    if (external.notion.status === "connected") {
      for (const record of external.notion.records || []) {
        const title = cleanText(record.title) || cleanText(record.number, 80) || "未命名条目";
        const extras = [
          cleanText(record.number, 80),
          cleanText(record.download_status, 48) ? `下载状态：${cleanText(record.download_status, 48)}` : "",
          (record.actors || []).map((value) => cleanText(value, 48)).filter(Boolean).slice(0, 3).join("、"),
        ].filter(Boolean);
        items.push({
          id: `notion:${record.id || title}`,
          area: "notion",
          title,
          detail: extras.join(" · ") || "数据库记录最近编辑",
          timestamp: record.last_edited_time || "",
          externalHref: safeNotionURL(record.url),
          eventLabel: "最近编辑",
        });
      }
    }
    if (jellyfin.status === "error") errors.jellyfin = jellyfin.error || "Jellyfin 最近入库记录暂时无法读取。";
    if (external.notion.status === "error") errors.notion = external.notion.error || "Notion 最近编辑记录暂时无法读取。";
  } catch (cause) {
    const message = errorMessage(cause, "读取 Notion 和 Jellyfin 最近记录失败。");
    errors.jellyfin = message;
    errors.notion = message;
  }
  return { items, errors, external, externalLoading: false };
}

function mapOperation(item: ActivityItem): RecentActivityItem {
  const contextHref = workbenchHref({
    workId: item.work_context_id || undefined,
    identity: item.identity || undefined,
    source: "operation",
    operationId: item.record_id,
  });
  return {
    id: `operation:${item.id}`,
    area: "operations",
    title: cleanText(item.identity) || "未关联作品编号",
    detail: cleanText(item.message) || "作品处理状态已更新。",
    timestamp: item.created_at,
    href: contextHref,
    secondaryHref: contextHref,
    operationId: item.record_id,
    eventLabel: eventLabels[item.type] || "记录已更新",
  };
}

function useActivityFeed(limit: number) {
  const [feed, setFeed] = useState<ActivityFeed>({ items: [], errors: {}, external: null, externalLoading: false, checkedAt: "" });
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [refreshKey, setRefreshKey] = useState(0);

  useEffect(() => {
    let active = true;
    setLoading(true);
    setError("");
    loadCoreFeed(limit).then((core) => {
      if (!active) return;
      setFeed(core);
      return loadExternalFeed(limit).then((sourceData) => {
        if (!active) return;
        const nextErrors = { ...core.errors };
        delete nextErrors.jellyfin;
        delete nextErrors.notion;
        Object.assign(nextErrors, sourceData.errors);
        setFeed((current) => ({
          ...current,
          items: [...current.items.filter((item) => item.area !== "jellyfin" && item.area !== "notion"), ...sourceData.items]
            .sort((left, right) => sortTime(right.timestamp) - sortTime(left.timestamp) || right.id.localeCompare(left.id)),
          errors: nextErrors,
          external: sourceData.external,
          externalLoading: false,
          checkedAt: new Date().toISOString(),
        }));
      });
    }).catch((cause: unknown) => {
      if (active) setError(errorMessage(cause, "最近活动暂时无法读取，请重试。"));
    }).finally(() => {
      if (active) setLoading(false);
    });
    return () => { active = false; };
  }, [limit, refreshKey]);

  return { ...feed, loading, error, refresh: () => setRefreshKey((current) => current + 1) };
}

function activityLabelTone(label?: string): string {
  if (!label) return "";
  if (label === "处理完成" || label === "运行完成" || label === "文件已整理" || label === "已确认移动文件" || label === "服务恢复" || label === "JavDB 核对完成" || label === "JavDB 状态已核对") {
    return " is-succeeded";
  }
  if (label === "处理失败" || label === "运行失败") {
    return " is-failed";
  }
  if (label === "等待核对" || label === "等待重试" || label === "已取消" || label === "JavDB 状态暂不可核对") {
    return " is-needs-review";
  }
  if (label === "开始处理" || label === "开始执行步骤" || label === "正在运行" || label === "等待扫描") {
    return " is-running";
  }
  return "";
}

function ActivityRow({ item, operation, onCancel, onSetInboxClosed }: {
  item: RecentActivityItem;
  operation?: Operation;
  onCancel?: (id: string) => Promise<Operation>;
  onSetInboxClosed?: (id: string, closed: boolean) => Promise<Operation>;
}) {
  const [busy, setBusy] = useState(false);
  const [actionFeedback, setActionFeedback] = useState(false);
  const [actionError, setActionError] = useState("");
  useEffect(() => {
    if (!actionFeedback) return;
    const timer = window.setTimeout(() => setActionFeedback(false), 900);
    return () => window.clearTimeout(timer);
  }, [actionFeedback]);
  const content = (
    <>
      {item.coverId && <JellyfinCover itemId={item.coverId} title={item.title} className="activity-row-cover" />}
      <span key={item.eventLabel || areaLabels[item.area]} className={`activity-row-label${activityLabelTone(item.eventLabel)} avda-state-change`}>{item.running && <AppIcon className="avda-status-spinner" name="refresh" size={14} />}{item.eventLabel || areaLabels[item.area]}</span>
      <span className="activity-row-content">
        <strong>{item.secondaryHref && item.href ? <a className="activity-row-primary-link" href={item.href}>{item.title}</a> : item.title}</strong>
        <span>{item.detail}</span>
      </span>
      <span className="activity-row-area">{areaLabels[item.area]}</span>
      <time dateTime={item.timestamp || undefined}>{formatTime(item.timestamp)}</time>
      {(item.href || item.externalHref) && <span className="activity-row-arrow" aria-hidden="true"><svg viewBox="0 0 16 16"><path d="M4 12 12 4M5 4h7v7" /></svg></span>}
    </>
  );
  const className = `activity-row${item.coverId ? " has-cover" : ""}${item.secondaryHref ? " has-secondary" : ""}${actionFeedback ? " is-action-confirmed" : ""}`;
  const activeOperation = operation && (operation.status === "pending" || operation.status === "running");
  const needsAttention = operation && !operation.workflow_candidate_id && (operation.status === "needs_review" || operation.status === "failed");
  const runAction = async (action: () => Promise<Operation>) => {
    setBusy(true);
    setActionError("");
    try { await action(); setActionFeedback(true); }
    catch (cause) { setActionError(cause instanceof Error ? cause.message : "操作失败，请刷新后重试。"); }
    finally { setBusy(false); }
  };
  const actions = item.operationId && operation && (activeOperation || needsAttention) ? <span className="activity-row-actions" onClick={(event) => event.stopPropagation()}>
    {activeOperation && onCancel && <button type="button" disabled={busy} aria-busy={busy} onClick={() => void runAction(() => onCancel(item.operationId!))}>{busy && <AppIcon className="avda-status-spinner" name="refresh" size={13} />}{busy ? "处理中…" : "中止"}</button>}
    {needsAttention && onSetInboxClosed && <button type="button" disabled={busy} aria-busy={busy} onClick={() => void runAction(() => onSetInboxClosed(item.operationId!, !operation.inbox_closed_at))}>{busy && <AppIcon className="avda-status-spinner" name="refresh" size={13} />}{busy ? "处理中…" : operation.inbox_closed_at ? "重新加入待办" : "关闭待办"}</button>}
    {operation.inbox_closed_at && <span className="activity-row-closed">已关闭待办</span>}
    {actionError && <span className="activity-row-action-error" role="alert">{actionError}</span>}
  </span> : null;
  const rowFooter = item.secondaryHref ? <span className="activity-row-footer">
    {actions}
    <a className="activity-row-secondary-link" href={item.secondaryHref}>查看作品工作台</a>
  </span> : actions;
  if (item.secondaryHref) return <article className={className}>
    {content}
    {rowFooter}
  </article>;
  if (item.href) return <a className={className} href={item.href}>{content}</a>;
  if (item.externalHref) return <a className={className} href={item.externalHref} target="_blank" rel="noopener noreferrer">{content}</a>;
  return <article className={className}>{content}</article>;
}

function sourceStatusMessage(area: ActivityArea, external: ExternalRecords | null, errors: ActivityFeed["errors"]) {
  if (errors[area]) return errors[area];
  if (area === "notion" && external?.notion.status === "not_configured") return "Notion 尚未配置；连接并选择数据库后，这里会显示最近编辑的条目。";
  if (area === "jellyfin" && external?.jellyfin.status === "not_configured") return "Jellyfin 尚未配置连接信息。";
  if (area === "jellyfin" && external?.jellyfin.status === "user_id_missing") return "Jellyfin 已连接；指定用户后即可读取最近入库记录。";
  return "";
}

function tabCount(tab: ActivityTab, items: RecentActivityItem[]) {
  return tab === "all" ? items.length : items.filter((item) => item.area === tab).length;
}

function emptyActivityCopy(tab: ActivityTab, errors: ActivityFeed["errors"], external: ExternalRecords | null) {
  if (tab === "all") {
    return Object.keys(errors).length
      ? "目前没有可显示的活动；部分来源读取失败，连接恢复后会继续汇总。"
      : "作品处理、流程运行和已连接服务的更新会按时间汇总在这里。";
  }
  if (tab === "operations") return "完成元数据查询、整理预览或字幕操作后，记录会显示在这里。";
  if (tab === "workflows") return "运行工作流后，扫描进度和候选处理记录会显示在这里。";
  if (tab === "jellyfin") {
    return external?.jellyfin.status === "not_configured"
      ? "配置 Jellyfin 连接后，这里会显示最近入库的媒体。"
      : "Jellyfin 最近入库的媒体会显示在这里。";
  }
  return external?.notion.status === "not_configured"
    ? "连接 Notion 并选择数据库后，这里会显示最近编辑的条目。"
    : "Notion 最近编辑的条目会显示在这里。";
}

function ActivityTabs({ active, items, onChange }: { active: ActivityTab; items: RecentActivityItem[]; onChange: (value: ActivityTab) => void }) {
  const handleKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const current = tabs.findIndex((tab) => tab.id === active);
    let next = current;
    if (event.key === "ArrowRight") next = (current + 1) % tabs.length;
    else if (event.key === "ArrowLeft") next = (current - 1 + tabs.length) % tabs.length;
    else if (event.key === "Home") next = 0;
    else if (event.key === "End") next = tabs.length - 1;
    else return;
    event.preventDefault();
    onChange(tabs[next].id);
    document.getElementById(`activity-tab-${tabs[next].id}`)?.focus();
  };

  return (
    <div className="activity-tabs" role="tablist" aria-label="按功能区域筛选最近活动" onKeyDown={handleKeyDown}>
      {tabs.map((tab) => (
        <button id={`activity-tab-${tab.id}`} key={tab.id} type="button" role="tab" aria-selected={active === tab.id} aria-controls="activity-panel" tabIndex={active === tab.id ? 0 : -1} onClick={() => onChange(tab.id)}>
          <AppIcon name={tab.icon} size={17} />{tab.label}<span>{tabCount(tab.id, items)}</span>
        </button>
      ))}
    </div>
  );
}

export function RecentActivityPreview() {
  const { items, loading, error, errors, refresh } = useActivityFeed(5);
  const preview = items.slice(0, 5);

  return (
    <section className="workbench-activity" aria-labelledby="workbench-activity-title">
      <div className="workbench-section-heading">
        <div>
          <h2 id="workbench-activity-title"><AppIcon className="section-title-icon" name="activity" size={18} />最近活动</h2>
          <p>作品处理、流程运行和集成记录的近期变化。</p>
        </div>
        <div className="workbench-activity-actions">
          <Button type="button" className="text-button icon-button-label" onClick={refresh} disabled={loading}><AppIcon name="refresh" size={16} />刷新</Button>
          <a href="#/activity">查看全部 <span aria-hidden="true"><svg viewBox="0 0 16 16"><path d="M3 8h9M8 4l4 4-4 4" /></svg></span></a>
        </div>
      </div>
      {loading && !preview.length ? (
        <div className="workbench-activity-empty" aria-busy="true">正在读取最近活动…</div>
      ) : error ? (
        <div className="workbench-activity-empty" role="alert"><span>{error}</span><Button type="button" className="text-button" onClick={refresh}>重试</Button></div>
      ) : preview.length ? (
        <ol className="activity-feed activity-feed-preview">
          {preview.map((item) => <li key={item.id}><ActivityRow item={item} /></li>)}
        </ol>
      ) : (
        <div className="workbench-activity-empty">
          {Object.keys(errors).length ? "目前没有可显示的活动；部分来源读取失败。" : "作品处理、流程运行和已连接服务的更新会在这里汇总。"}
        </div>
      )}
      {Object.keys(errors).length > 0 && !error && <p className="workbench-activity-error" role="status">部分区域暂时无法读取；打开最近活动查看详细状态。</p>}
    </section>
  );
}

export default function RecentActivityPage({ operations = [], onCancel, onSetInboxClosed, initialTab = "all" }: {
  operations?: Operation[];
  onCancel?: (id: string) => Promise<Operation>;
  onSetInboxClosed?: (id: string, closed: boolean) => Promise<Operation>;
  initialTab?: ActivityTab;
} = {}) {
  const { items, loading, error, errors, external, externalLoading: feedExternalLoading, checkedAt, refresh } = useActivityFeed(50);
  const [activeTab, setActiveTab] = useState<ActivityTab>(initialTab);
  const [displayLimit, setDisplayLimit] = useState(40);
  useEffect(() => { setActiveTab(initialTab); }, [initialTab]);
  useEffect(() => { setDisplayLimit(40); }, [activeTab]);
  const visible = activeTab === "all" ? items : items.filter((item) => item.area === activeTab);
  const displayed = visible.slice(0, displayLimit);
  const statusMessage = activeTab === "all" ? "" : sourceStatusMessage(activeTab, external, errors);

  return (
    <section className="activity-page" aria-labelledby="activity-page-title">
      <header className="page-header activity-page-header">
        <div>
          <h1 id="activity-page-title"><AppIcon className="page-title-icon" name="activity" size={27} />最近活动</h1>
          <p>沿时间查看作品处理、流程运行、Jellyfin 入库和 Notion 编辑记录。</p>
        </div>
        <div className="activity-page-tools">
          <span>{checkedAt ? `更新于 ${formatTime(checkedAt)}` : "汇总近期记录"}</span>
          <Button type="button" onClick={refresh} disabled={loading}><AppIcon name="refresh" size={17} />{loading ? "读取中…" : "刷新活动"}</Button>
        </div>
      </header>

      {error && <div className="activity-error" role="alert"><span>{error}</span><Button type="button" onClick={refresh}>重试</Button></div>}

      <ActivityTabs active={activeTab} items={items} onChange={setActiveTab} />

      {activeTab === "all" && Object.entries(errors).length > 0 && (
        <div className="activity-partial-note" role="status">部分区域暂时无法读取。可在对应标签中查看错误并重试。</div>
      )}
      {activeTab === "all" && items.length > 0 && feedExternalLoading && (
        <p className="activity-source-loading" role="status">正在读取 Notion 和 Jellyfin 最近记录…</p>
      )}

      <div id="activity-panel" className="activity-panel" role="tabpanel" aria-labelledby={`activity-tab-${activeTab}`} tabIndex={0}>
        <div key={activeTab} className="activity-panel-content">
        {statusMessage && <p className="activity-source-status" role="status">{statusMessage}</p>}
        {loading && !items.length ? (
          <div className="activity-loading" aria-busy="true" aria-label="正在汇总近期活动">
            <span aria-hidden="true" /><span aria-hidden="true" /><span aria-hidden="true" />
          </div>
        ) : visible.length ? (
          <>
            <ol className={`activity-feed${activeTab === "operations" ? " is-operations" : ""}`}>
              {displayed.map((item) => {
                const latestEvent = item.operationId && items.find((candidate) => candidate.operationId === item.operationId)?.id === item.id;
                return <li key={item.id}><ActivityRow item={item} operation={latestEvent ? operations.find((operation) => operation.id === item.operationId) : undefined} onCancel={onCancel} onSetInboxClosed={onSetInboxClosed} /></li>;
              })}
            </ol>
            {visible.length > displayed.length && <Button type="button" className="text-button activity-load-more" onClick={() => setDisplayLimit((count) => count + 40)}>加载更早记录（剩余 {visible.length - displayed.length} 条）</Button>}
          </>
        ) : (
          <div className="activity-empty">
            {errors[activeTab as ActivityArea]
              ? <><span>{errors[activeTab as ActivityArea]}</span><Button type="button" onClick={refresh}>重新读取</Button></>
              : emptyActivityCopy(activeTab, errors, external)}
          </div>
        )}
        </div>
      </div>
    </section>
  );
}
