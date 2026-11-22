import { useState } from "react";
import { type WorkbenchItem, type WorkbenchSnapshot } from "./api";
import { Button } from "./ui";
import { AppIcon, type AppIconName } from "./AppIcon";
import CachedExternalImage from "./CachedExternalImage";
import { RecentActivityPreview } from "./RecentActivityPage";
import { operationDetailHref } from "./workContext";

const statusLabels: Record<string, string> = {
  needs_review: "待确认",
  failed: "失败待处理",
  running: "处理中",
  pending: "等待处理",
};

const kindLabels: Record<string, string> = {
  "metadata.lookup": "元数据查询",
  "files.preview": "文件整理预览",
  "files.apply": "移动文件到媒体库",
  "media_server.refresh": "媒体服务器同步核对",
  "notion.upsert": "Notion 录入",
  "javdb.remove_from_list": "JavDB 清单移除",
  "javdb.add_to_list": "JavDB 清单加入",
  "javlibrary.add_to_wanted": "JavLibrary 加入想看",
  "release_list.add": "加入 AVDA 清单",
  "release_list.remove": "从 AVDA 清单移除",
  "subtitles.search": "字幕搜索",
  "subtitles.download": "字幕下载",
};

const stepLabels: Record<string, string> = {
  metadata_lookup: "元数据查询",
  file_plan: "生成文件预览",
  archive_commit: "文件整理",
  media_server_notify: "通知媒体服务器",
  media_server_verify: "核对入库结果",
  notion_upsert: "写入 Notion",
  javdb_remove: "JavDB 清单移除",
  prepare: "准备目标文件",
  move: "移动来源文件",
  copy: "准备目标文件",
  images: "下载封面等图片",
  finalizing: "完成目录",
  complete: "已完成",
};

function shortTime(value?: string) {
  if (!value) return "时间未知";
  const parsed = new Date(value);
  if (Number.isNaN(parsed.getTime())) return "时间未知";
  return parsed.toLocaleString("zh-CN", { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false });
}

function detailHref(item: WorkbenchItem) {
  return operationDetailHref({ identity: item.identity, source: "operation" }, item.id);
}

function ItemType({ item }: { item: WorkbenchItem }) {
  return <span>{kindLabels[item.kind] || item.kind}</span>;
}

function ArrowIcon({ diagonal = true }: { diagonal?: boolean }) {
  return (
    <svg className="workbench-arrow-icon" viewBox="0 0 16 16" aria-hidden="true">
      {diagonal ? <><path d="M4 12 12 4" /><path d="M5 4h7v7" /></> : <><path d="M3 8h9" /><path d="m8 4 4 4-4 4" /></>}
    </svg>
  );
}

function safeCoverURL(value?: string) {
  if (!value) return "";
  try {
    const url = new URL(value);
    return url.protocol === "https:" && !url.username && !url.password ? url.href : "";
  } catch {
    return "";
  }
}

function ItemStep({ item }: { item: WorkbenchItem }) {
  const label = item.step ? stepLabels[item.step] || item.step : "阶段信息待核对";
  return <span>{label}</span>;
}

function StatusLabel({ status }: { status: string }) {
  return <span className={`workbench-status status-${status}`}>{statusLabels[status] || status}</span>;
}

function canCloseTodo(item: WorkbenchItem) {
  return item.status === "needs_review" || item.status === "failed";
}

function InboxCloseAction({ item, onCloseTodo }: { item: WorkbenchItem; onCloseTodo: (item: WorkbenchItem) => Promise<void> }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [closed, setClosed] = useState(false);
  if (!canCloseTodo(item)) return null;
  return <span className="workbench-inbox-action">
    <Button type="button" className="text-button" disabled={busy || closed} onClick={async () => {
      setBusy(true);
      setError("");
      try {
        await onCloseTodo(item);
        setClosed(true);
      } catch (cause) {
        setError(cause instanceof Error ? cause.message : "关闭待办失败，请刷新后重试。");
      } finally {
        setBusy(false);
      }
    }}>{busy ? "正在关闭…" : closed ? "已关闭" : "关闭待办"}</Button>
    {error && <span className="workbench-inbox-action-error" role="alert">{error}</span>}
  </span>;
}

function FeatureItem({ item, onCloseTodo }: { item: WorkbenchItem; onCloseTodo: (item: WorkbenchItem) => Promise<void> }) {
  const [coverFailed, setCoverFailed] = useState(false);
  const title = item.title?.trim() || item.identity || "未关联作品编号";
  const cover = safeCoverURL(item.cover_url);
  return (
    <article className={`workbench-feature workbench-feature-${item.status}`}>
      {cover && !coverFailed ? (
        <figure className="workbench-feature-cover">
          <CachedExternalImage src={cover} alt={`${title}封面`} onError={() => setCoverFailed(true)} />
          <figcaption>{item.identity || "媒体封面"}</figcaption>
        </figure>
      ) : (
        <div className="workbench-feature-plate" aria-label={`作品编号 ${item.identity || "尚未关联"}`}>
          <span className="workbench-feature-plate-label">当前焦点</span>
          <strong>{item.identity || "未关联编号"}</strong>
          <span className="workbench-feature-plate-kind"><ItemType item={item} /></span>
          <i aria-hidden="true" />
        </div>
      )}
      <div className="workbench-feature-content">
        <div className="workbench-feature-meta">
          <StatusLabel status={item.status} />
          <ItemType item={item} />
          <span className="workbench-dot-separator" aria-hidden="true">·</span>
          <ItemStep item={item} />
        </div>
        <h3>{title}</h3>
        {item.title && item.identity && item.title !== item.identity && <p className="workbench-feature-identity">作品编号 {item.identity}</p>}
        <p className="workbench-feature-message">{item.message || "打开记录查看当前阶段和下一步。"}</p>
        <p className="workbench-feature-updated">最近更新 {shortTime(item.updated_at)}</p>
      </div>
      <div className="workbench-feature-actions">
        <a className="workbench-open-link" href={detailHref(item)}>
          查看操作详情 <ArrowIcon />
        </a>
        <InboxCloseAction item={item} onCloseTodo={onCloseTodo} />
      </div>
    </article>
  );
}

function QueueRow({ item, index, onCloseTodo }: { item: WorkbenchItem; index: number; onCloseTodo: (item: WorkbenchItem) => Promise<void> }) {
  return (
    <li className="workbench-queue-item">
      <a className="workbench-queue-row" href={detailHref(item)}>
          <span className="workbench-queue-index">{String(index).padStart(2, "0")}{/* taste-skill-ignore: DESIGN.md requires two-digit editorial queue indices. */}</span>
        <span className="workbench-queue-main">
          <strong>{item.title?.trim() || item.identity || "未关联作品编号"}</strong>
          {item.title && item.identity && item.title !== item.identity && <span className="workbench-queue-identity">{item.identity}</span>}
          <span><ItemType item={item} /><span aria-hidden="true"> · </span><ItemStep item={item} /></span>
        </span>
        <StatusLabel status={item.status} />
        <time dateTime={item.updated_at}>{shortTime(item.updated_at)}</time>
        <span className="workbench-row-arrow"><ArrowIcon /></span>
      </a>
      <InboxCloseAction item={item} onCloseTodo={onCloseTodo} />
    </li>
  );
}

function QuickAction({
  icon,
  title,
  detail,
  onClick,
}: {
  icon: AppIconName;
  title: string;
  detail: string;
  onClick: () => void;
}) {
  return (
    <button type="button" className="workbench-quick-action text-button" onClick={onClick}>
      <AppIcon className="workbench-quick-icon" name={icon} size={21} />
      <span className="workbench-quick-copy"><strong>{title}</strong><small>{detail}</small></span>
      <span className="workbench-row-arrow"><ArrowIcon diagonal={false} /></span>
    </button>
  );
}

export default function WorkbenchPage({
  snapshot,
  loading,
  error,
  onRefresh,
  onStart,
  onCloseTodo,
}: {
  snapshot: WorkbenchSnapshot | null;
  loading: boolean;
  error: string;
  onRefresh: () => void;
  onStart: (target: "metadata" | "folder" | "subtitle") => void;
  onCloseTodo: (item: WorkbenchItem) => Promise<void>;
}) {
  const items = snapshot?.items || [];
  const attention = items.filter((item) => item.status === "needs_review" || item.status === "failed");
  const active = items.filter((item) => item.status === "running" || item.status === "pending");
  const attentionCount = attention.length;
  const running = active.filter((item) => item.status === "running").length;
  const waiting = active.filter((item) => item.status === "pending").length;
  const featured = attention[0];
  const followups = attention.slice(1, 5);
  const updatedAt = snapshot?.checked_at ? shortTime(snapshot.checked_at) : "尚无读取时间";
  const unknownValue = error ? "不可用" : "读取中";

  return (
    <div className="workbench-page">
      <header className="workbench-header">
        <div>
          <h1><AppIcon className="page-title-icon" name="inbox" size={27} />待处理操作</h1>
          <p className="workbench-subtitle">
            {snapshot
              ? attentionCount
                ? `有 ${attentionCount} 项需要核对，先处理待确认与失败记录。`
                : active.length
                ? `目前没有待确认或失败记录；${running + waiting} 项独立操作仍在等待或执行。`
                  : "队列已清空。可以开始处理一部作品，或运行工作流扫描。"
              : loading
                ? "正在读取作品操作…"
                : "作品操作的当前状态。"}
          </p>
        </div>
        <div className="workbench-header-actions">
          <span className="workbench-freshness"><span>最近读取</span>{updatedAt}</span>
          <Button type="button" className="primary" onClick={() => onStart("metadata")}><AppIcon name="metadata" size={17} />查询元数据</Button>
        </div>
      </header>

      {error && (
        <div className="workbench-inline-error" role="alert">
          <span>{error}</span>
          <Button type="button" className="text-button" onClick={onRefresh}>重新读取</Button>
        </div>
      )}

      <div className="workbench-layout">
        <div className="workbench-main-column">
          <section className="workbench-section" aria-labelledby="workbench-attention-title">
            <div className="workbench-section-heading">
              <div>
                <h2 id="workbench-attention-title"><AppIcon className="section-title-icon" name="inbox" size={19} />需要你处理</h2>
                <p>这里只显示不属于工作流的独立操作；关闭待办只会从队列移除，不会改写处理结果。</p>
              </div>
            <a href="#/activity?tab=operations">查看作品操作记录 <ArrowIcon diagonal={false} /></a>
            </div>

            {!snapshot && loading ? (
              <div className="workbench-loading" aria-busy="true"><span /><span /><span /></div>
            ) : featured ? (
              <FeatureItem item={featured} onCloseTodo={onCloseTodo} />
            ) : (
              <div className="workbench-empty-state">
                <div className="workbench-empty-plate" aria-hidden="true">
                  <span>{snapshot ? "空" : "!"}</span>
                  <small>{snapshot ? "队列已清空" : "读取失败"}</small>
                  <i />
                </div>
                <div className="workbench-empty-copy">
                  <strong>{snapshot ? "目前没有需要核对的记录" : "工作台暂时无法读取"}</strong>
                  <p>{snapshot ? "独立操作的待确认和失败记录会出现在这里；流程运行及其候选统一在流程任务中管理。" : "确认管理服务可用后重新读取；已有记录不会受影响。"}</p>
                  {snapshot
                    ? <Button type="button" className="primary" onClick={() => onStart("metadata")}>查询元数据</Button>
                    : <Button type="button" onClick={onRefresh}>重新读取</Button>}
                </div>
              </div>
            )}

            {followups.length > 0 && (
              <ol className="workbench-queue-list" aria-label="其他待处理记录">
                {followups.map((item, index) => <QueueRow item={item} index={index + 2} onCloseTodo={onCloseTodo} key={`${item.source}:${item.id}`} />)}
              </ol>
            )}
          </section>

          <section className="workbench-section workbench-active-section" aria-labelledby="workbench-active-title">
            <div className="workbench-section-heading">
              <div>
                <h2 id="workbench-active-title"><AppIcon className="section-title-icon" name="activity" size={19} />正在进行</h2>
                <p>运行中、排队中和等待重试。</p>
              </div>
              <span className="workbench-section-count">{snapshot ? `共 ${running + waiting} 项` : unknownValue}</span>
            </div>
            {active.length ? (
              <ol className="workbench-queue-list">
                {active.slice(0, 4).map((item, index) => <QueueRow item={item} index={index + 1} onCloseTodo={onCloseTodo} key={`${item.source}:${item.id}`} />)}
              </ol>
            ) : (
              <div className="workbench-quiet-empty">{snapshot ? "当前没有正在运行或排队的操作。" : loading ? "正在读取…" : error ? "无法读取运行状态。" : "暂无可显示的运行记录。"}</div>
            )}
          </section>
        </div>

        <aside className="workbench-side-column" aria-label="快捷入口">
          <section className="workbench-side-section" aria-labelledby="workbench-quick-title">
            <div className="workbench-side-heading">
              <h2 id="workbench-quick-title"><AppIcon className="section-title-icon" name="sparkle" size={19} />快速开始</h2>
            </div>
            <div className="workbench-quick-list">
              <QuickAction icon="folder" title="预览文件整理" detail="先检查文件计划与冲突，再决定是否提交" onClick={() => onStart("folder")} />
              <QuickAction icon="video" title="查找中文字幕" detail="按作品编号查找可用字幕来源" onClick={() => onStart("subtitle")} />
            </div>
          </section>

          <section className="workbench-side-section workbench-scope-note" aria-labelledby="workbench-scope-title">
            <div className="workbench-side-heading">
              <h2 id="workbench-scope-title"><AppIcon className="section-title-icon" name="filter" size={19} />队列范围</h2>
              <span>当前视图</span>
            </div>
            <p>单部作品的查询、整理预览和字幕操作保留各自记录；目录扫描运行及其候选统一在流程任务中管理。</p>
            <a className="workbench-text-link" href="#/tasks">查看流程任务 <ArrowIcon diagonal={false} /></a>
          </section>
        </aside>
      </div>
      <RecentActivityPreview />
    </div>
  );
}
