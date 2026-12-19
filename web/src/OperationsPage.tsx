import { useEffect, useRef, useState } from "react";
import { Button, Checkbox, Input, Select } from "./ui";
import { AppIcon } from "./AppIcon";
import { request, type Adapter, type Capabilities, type FilePlan, type MediaRoot, type MetadataResult, type Operation, type OperationEvent, type RescrapeBatchItem, type SubtitleDownloadInput, type SubtitleSearchResult } from "./api";
import { operationDetailHref, operationHref, parseMediaFilename, workbenchHref, type WorkContext } from "./workContext";
import { MetadataSourceLink } from "./MetadataSourceLink";
import { FilePlanDiff } from "./FilePlanDiff";
import { LibraryRescrapeDiffView, LibraryRescrapeReceiptView, parseRescrapePlan, parseRescrapeReceipt } from "./LibraryRescrapePanel";
import { LibraryBatchRescrapeResultView } from "./LibraryBatchRescrapePanel";
import { extractMetadataCandidates, rescrapeRecoveryLabel } from "./rescrapeHelpers";

const statusLabel: Record<Operation["status"], string> = {
  pending: "等待处理",
  running: "处理中",
  succeeded: "已完成",
  failed: "失败待处理",
  cancelled: "已中止",
  needs_review: "待确认",
};

const kindLabel: Record<string, string> = {
  "metadata.lookup": "元数据抓取",
  "files.preview": "文件夹整理预览",
  "files.apply": "移动文件到媒体库",
  "library.rescrape_preview": "媒体库重新刮削预览",
  "library.rescrape_apply": "媒体库重新刮削提交",
  "library.rescrape_batch_preview": "批量重新刮削预览",
  "library.rescrape_batch_apply": "批量重新刮削提交",
  "media_server.refresh": "媒体服务器同步核对",
  "notion.upsert": "Notion 录入 / 更新",
  "javdb.remove_from_list": "JavDB 清单移除",
  "javdb.add_to_list": "JavDB 清单加入",
  "release_list.add": "加入 AVDA 清单",
  "release_list.remove": "从 AVDA 清单移除",
  "javlibrary.add_to_wanted": "JavLibrary 加入想看",
  "subtitles.search": "字幕搜索",
  "subtitles.download": "字幕下载",
};

function formatDate(value: string) {
  const parsed = new Date(value);
  return Number.isNaN(parsed.getTime()) ? "-" : parsed.toLocaleString("zh-CN");
}

function filePlan(result: unknown): FilePlan | null {
  if (!result || typeof result !== "object") return null;
  const value = result as Partial<FilePlan>;
  return typeof value.version === "string" && typeof value.target_directory === "string" ? value as FilePlan : null;
}

function progressPhase(value: string) {
  return ({ prepare: "准备目标文件", move: "移动来源文件", copy: "准备目标文件", images: "下载图片", finalizing: "完成目录", complete: "已完成" } as Record<string, string>)[value] || value;
}

function workflowCandidateHref(operation: Operation) {
  if (!operation.workflow_id || !operation.workflow_run_id || !operation.workflow_candidate_id) return "#/tasks";
  return `#/tasks/${encodeURIComponent(operation.workflow_id)}/${encodeURIComponent(operation.workflow_run_id)}?candidate_id=${encodeURIComponent(operation.workflow_candidate_id)}`;
}

function operationWorkbenchHref(operation: Operation) {
  return workbenchHref({
    workId: operation.work_context_id,
    identity: operation.media_key,
    source: operation.workflow_candidate_id ? "workflow" : "operation",
    operationId: operation.id,
    workflowId: operation.workflow_id,
    runId: operation.workflow_run_id,
    candidateId: operation.workflow_candidate_id,
    root: operation.workflow_source_root_id ? `import:${operation.workflow_source_root_id}` : undefined,
    path: operation.workflow_source_path || undefined,
    pathKind: operation.workflow_source_path ? "video" : undefined,
  });
}

function record(value: unknown): Record<string, unknown> | null {
  return value && typeof value === "object" && !Array.isArray(value) ? value as Record<string, unknown> : null;
}

function displayValue(value: unknown): string {
  if (typeof value === "string" || typeof value === "number") return String(value);
  if (Array.isArray(value)) return value.filter((item) => typeof item === "string" || typeof item === "number").map(String).join("、");
  return "";
}

function safeExternalURL(value: string) {
  try {
    const parsed = new URL(value);
    return (parsed.protocol === "https:" || parsed.protocol === "http:") && !parsed.username && !parsed.password ? parsed.href : "";
  } catch {
    return "";
  }
}

function retryableJavDBAdd(operation: Operation) {
  return operation.kind === "javdb.add_to_list"
    && (operation.status === "failed" || operation.status === "needs_review")
    && ["javdb_not_configured", "javdb_search_unavailable", "javdb_exact_match_missing", "javdb_exact_match_ambiguous", "javdb_exact_match_invalid", "javdb_list_not_found", "javdb_add_not_attempted"].includes(operation.error_code || "");
}

function OperationResultView({
  operation,
  selectedCandidateKey,
  onSelectCandidateKey,
}: {
  operation: Operation;
  selectedCandidateKey?: string;
  onSelectCandidateKey?: (key: string) => void;
}) {
  const value = record(operation.result);
  if (!value) return null;
  if (operation.kind === "metadata.lookup") {
    const result = value as unknown as MetadataResult;
    const candidates = extractMetadataCandidates(result, operation.media_key || displayValue(record(result.metadata)?.number));
    const selectedCandidate = candidates.find((candidate) => candidate.key === selectedCandidateKey)
      || (candidates.length > 1 ? candidates.find((candidate) => candidate.exactMatch) : undefined);
    const metadata = (selectedCandidate ? selectedCandidate.metadata : record(result.metadata)) || {};
    const fields = ([
      ["番号", metadata.number], ["标题", metadata.title], ["发行日期", metadata.release_date],
      ["片商", metadata.maker], ["导演", metadata.director], ["系列", metadata.series],
      ["演员", metadata.actors], ["类型", metadata.genres],
    ] as [string, unknown][]).filter(([, field]) => displayValue(field));
    const actorLinks = record(metadata.actor_links) || {};
    if (result.identity_only) return <div className="operation-result-card">
      <h3>仅按番号整理</h3>
      <p>本步骤未使用元数据；后续文件名和 NFO 只按标准化番号生成。</p>
      {!!result.warnings?.length && <p className="operation-result-note">{result.warnings.join("；")}</p>}
    </div>;
    return <div className="operation-result-card">
      <h3>{result.needs_review ? "资料已找到，需要核对" : "查询结果"}</h3>
      {fields.length ? <dl className="operation-result-fields">{fields.map(([label, field]) => {
        const fieldKey = ({ "番号": "number", "标题": "title", "发行日期": "release_date", "片商": "maker", "导演": "director", "系列": "series", "演员": "actors", "类型": "genres" } as Record<string, string>)[label];
        const actorNames = Array.isArray(field) && label === "演员" ? field.map((actor, index) => {
          const name = String(actor);
          const raw = typeof actorLinks[name] === "string" ? actorLinks[name] as string : "";
          let href = "";
          try { const url = new URL(raw); if (url.protocol === "https:" && url.hostname === "r18.dev" && url.pathname === "/videos/vod/movies/list/" && url.searchParams.get("type") === "actress" && /^\d+$/.test(url.searchParams.get("id") || "")) href = url.href; } catch { /* invalid performer links remain plain text */ }
          return <span key={`${name}-${index}`}>{index > 0 && "、"}{href ? <a href={href} target="_blank" rel="noopener noreferrer">{name} ↗</a> : name}</span>;
        }) : null;
        return <div key={label}><dt>{label}</dt><dd>{actorNames || displayValue(field)}<small><MetadataSourceLink source={fieldKey ? result.provenance?.[fieldKey] : undefined} /></small></dd></div>;
      })}</dl> : <p>没有返回可展示的作品资料。</p>}
      {!!result.outcomes?.length && <div className="operation-result-sources"><strong>查询来源</strong><ul>{result.outcomes.map((outcome) => {
        const candidate = record(outcome.candidates?.[0]);
        return <li key={outcome.adapter}><MetadataSourceLink source={candidate?.source as { adapter?: string; upstream?: string; url?: string } | undefined} /><span>{outcome.error?.message || (outcome.candidates?.length ? `找到 ${outcome.candidates.length} 条候选` : "未找到候选")}</span></li>;
      })}</ul></div>}
      {candidates.length > 1 && onSelectCandidateKey && (
        <div className="metadata-candidate-picker" role="region" aria-label="选择要应用的候选结果">
          <div className="metadata-candidate-picker-header">
            <strong>共找到 {candidates.length} 条候选结果，请选择要应用的一条：</strong>
          </div>
          <div className="metadata-candidate-list">
            {candidates.map((choice) => {
              const active = selectedCandidate?.key === choice.key;
              return (
                <label key={choice.key} className={`metadata-candidate-row is-selectable${active ? " is-selected" : ""}`}>
                  <input
                    className="metadata-candidate-radio"
                    type="radio"
                    name={`metadata-candidate-${operation.id}`}
                    checked={active}
                    onChange={() => onSelectCandidateKey(choice.key)}
                  />
                  <div className="metadata-candidate-meta">
                    <div className="metadata-candidate-head">
                      <MetadataSourceLink source={{ adapter: choice.adapter, upstream: choice.upstream, url: choice.url }} />
                      <code className="metadata-candidate-number">{choice.number || choice.reportedIdentity || "未知番号"}</code>
                      {!choice.exactMatch && <span className="metadata-candidate-mismatch">番号不完全一致</span>}
                      {active && <span className="metadata-candidate-active">已选择</span>}
                    </div>
                    {choice.title && <div className="metadata-candidate-title">{choice.title}</div>}
                    {(choice.releaseDate || choice.actors.length > 0) && (
                      <div className="metadata-candidate-detail">
                        {[choice.releaseDate, choice.actors.slice(0, 4).join("、")].filter(Boolean).join(" · ")}
                      </div>
                    )}
                  </div>
                </label>
              );
            })}
          </div>
        </div>
      )}
      {!!result.warnings?.length && <p className="operation-result-note">{result.warnings.join("；")}</p>}
    </div>;
  }
  if (operation.kind === "library.rescrape_preview") {
    const rescrapePlan = parseRescrapePlan(operation.result);
    if (!rescrapePlan) return <div className="operation-result-card"><h3>媒体库重新刮削预览</h3><p>预览结果无法识别，请重新生成。</p></div>;
    return <div className="operation-result-card">
      <h3>媒体库重新刮削预览</h3>
      <p>以下为只读差异预览，确认后才会更新 NFO、海报或横版图。</p>
      <LibraryRescrapeDiffView plan={rescrapePlan} />
    </div>;
  }
  if (operation.kind === "library.rescrape_apply") {
    const receipt = parseRescrapeReceipt(operation.result);
    if (!receipt) return null;
    return <div className="operation-result-card">
      <h3>{receipt.partial ? "媒体库重新刮削部分完成" : "媒体库重新刮削已完成"}</h3>
      <LibraryRescrapeReceiptView receipt={receipt} />
    </div>;
  }
  if (operation.kind === "files.preview") {
    const plan = filePlan(operation.result);
    if (!plan) return <div className="operation-result-card"><h3>整理预览</h3><p>预览结果无法识别，请重新生成。</p></div>;
    return <div className="operation-result-card">
      <h3>整理预览</h3>
      <p>以下是只读整理计划。提交时先确保目标完整，再移动已列出的来源文件。</p>
      <FilePlanDiff plan={plan} />
    </div>;
  }
  if (operation.kind === "subtitles.download") {
    const languageNames: Record<string, string> = { "zh-CN": "简体中文", "zh-TW": "繁体中文", zh: "中文" };
    return <div className="operation-result-card"><h3>{value.already_present ? "字幕已存在" : "字幕已下载"}</h3><dl className="operation-result-fields"><div><dt>保存位置</dt><dd>{displayValue(value.subtitle_path)}</dd></div><div><dt>语言</dt><dd>{languageNames[displayValue(value.language)] || displayValue(value.language)}</dd></div><div><dt>文件大小</dt><dd>{Number(value.size || 0).toLocaleString("zh-CN")} 字节</dd></div><div><dt>字幕来源</dt><dd>{displayValue(value.provider) || "字幕服务"}</dd></div></dl></div>;
  }
  if (operation.kind === "subtitles.search") {
    const items = Array.isArray(value.items) ? value.items.map(record).filter((item): item is Record<string, unknown> => item !== null) : [];
    const languageNames: Record<string, string> = { "zh-CN": "简体中文", "zh-TW": "繁体中文", zh: "中文" };
    const skipped = Boolean(value.skipped);
    return <div className="operation-result-card">
      <h3>{skipped ? "按规则跳过字幕搜索" : `字幕搜索结果 · ${items.length} 组`}</h3>
      {skipped ? <p>{displayValue(value.skip_reason) || "符合配置的跳过规则。"}</p> : items.length ? <ul className="operation-subtitle-list">{items.map((item, index) => {
        const languages = Array.isArray(item.languages) ? item.languages.map(record).filter((language): language is Record<string, unknown> => language !== null).map((language) => languageNames[displayValue(language.code)] || displayValue(language.label) || displayValue(language.code)).filter(Boolean) : [];
        return <li key={`${displayValue(item.id)}-${index}`}><strong>{displayValue(item.title) || "字幕候选"}</strong><span>{languages.join("、") || "语言未识别"}</span></li>;
      })}</ul> : <p>没有找到可用字幕。</p>}
      {!!value.checked && <p className="operation-result-note">已检查 {displayValue(value.checked)} 个候选{value.truncated ? "；结果较多，已截取部分展示" : ""}</p>}
      {Array.isArray(value.warnings) && value.warnings.length > 0 && <p className="operation-result-note">{value.warnings.map(displayValue).filter(Boolean).join("；")}</p>}
    </div>;
  }
  if (operation.kind === "files.apply") {
    const files = Array.isArray(value.files) ? value.files.map(record).filter((item): item is Record<string, unknown> => item !== null) : [];
    const images = Array.isArray(value.images) ? value.images.map(record).filter((item): item is Record<string, unknown> => item !== null) : [];
    const kindNames: Record<string, string> = { video: "视频", subtitle: "字幕", attachment: "配套文件", image: "图片", nfo: "NFO" };
    return <div className="operation-result-card">
      <h3>整理已完成 · {files.length} 个文件</h3>
      <p>作品目录：<strong>{displayValue(value.target_directory)}</strong></p>
      {files.length > 0 && <ul className="operation-subtitle-list">{files.map((file, index) => <li key={`${displayValue(file.path)}-${index}`}><strong>{kindNames[displayValue(file.kind)] || "文件"}</strong><span>{displayValue(file.path)} · {Number(file.size || 0).toLocaleString("zh-CN")} 字节</span></li>)}</ul>}
      {images.map((image, index) => <p className="operation-result-note" key={`${displayValue(image.role)}-${index}`}>{displayValue(image.role)}：{displayValue(image.path) || displayValue(image.reason) || displayValue(image.status)}</p>)}
      {Array.isArray(value.warnings) && value.warnings.length > 0 && <ul className="operation-result-note">{value.warnings.map(displayValue).filter(Boolean).map((warning, index) => <li key={index}>{warning}</li>)}</ul>}
    </div>;
  }
  if (operation.kind === "media_server.refresh") {
    return <div className="operation-result-card"><h3>媒体服务器核对完成</h3><p>已完成 <strong>{displayValue(value.verified) || "0"}</strong> 次视频文件入库确认。</p></div>
  }
  if (operation.kind === "javdb.remove_from_list") {
    const outcomes: Record<string, string> = { removed: "已从清单移除", already_absent: "作品原本不在此清单", list_not_found: "清单中未找到该作品", reconciled_absent: "已确认作品不在清单中" };
    return <div className="operation-result-card"><h3>JavDB 清单处理</h3><dl className="operation-result-fields"><div><dt>处理结果</dt><dd>{outcomes[displayValue(value.outcome)] || (value.attempted ? "已发送修改请求，等待核对" : "没有发送修改请求")}</dd></div><div><dt>作品编号</dt><dd>{displayValue(value.number) || operation.media_key || "-"}</dd></div><div><dt>清单编号</dt><dd>{displayValue(value.list_id) || "-"}</dd></div></dl></div>;
  }
  if (operation.kind === "javdb.add_to_list") {
    const outcomes: Record<string, string> = { added: "已加入清单", already_added: "作品原本已在清单中", list_not_found: "找不到指定清单" };
    const videoURL = displayValue(value.video_url);
    return <div className="operation-result-card"><h3>JavDB 清单加入</h3><dl className="operation-result-fields"><div><dt>处理结果</dt><dd>{outcomes[displayValue(value.outcome)] || (value.attempted ? "已发送修改请求，结果待核对" : "没有发送修改请求")}</dd></div><div><dt>作品编号</dt><dd>{displayValue(value.number) || operation.media_key || "-"}</dd></div><div><dt>清单编号</dt><dd>{displayValue(value.list_id) || "-"}</dd></div><div><dt>JavDB 作品</dt><dd>{videoURL && safeExternalURL(videoURL) ? <a href={safeExternalURL(videoURL)} target="_blank" rel="noopener noreferrer">打开源站作品 ↗</a> : "-"}</dd></div></dl></div>;
  }
  if (operation.kind === "javlibrary.mark_owned") {
    return <div className="operation-result-card"><h3>JavLibrary 收藏状态</h3><p>{value.marked ? `已标记“我拥有”：${displayValue(value.number) || operation.media_key || "作品"}` : "未能确认收藏状态。"}</p></div>;
  }
  if (operation.kind === "javlibrary.add_to_wanted") {
    return <div className="operation-result-card"><h3>JavLibrary 想看清单</h3><p>{value.wanted ? `已加入“想看”：${displayValue(value.number) || operation.media_key || "作品"}` : "未能确认加入状态，请先检查 JavLibrary。"}</p></div>;
  }
  if (operation.kind === "notion.upsert") {
    return <div className="operation-result-card"><h3>Notion 更新结果</h3><p>{value.created ? "已创建新记录。" : "已更新现有记录。"}</p>{displayValue(value.page_id) && <p className="operation-result-note">记录编号：{displayValue(value.page_id)}</p>}</div>;
  }
  return null;
}

function eventLabel(event: OperationEvent) {
  const labels: Record<string, string> = { created: "已创建", started: "开始执行", succeeded: "已完成", failed: "执行失败", needs_review: "等待核对", cancelled: "已中止", manual_retry: "手动重试", workflow_run_cancelled: "所属整次流程已关闭" };
  return labels[event.type] || event.message || event.type;
}

export interface OperationDetailPanelProps {
  operation?: Operation;
  events: OperationEvent[];
  loading: boolean;
  error: string;
  busy: boolean;
  items: Operation[];
  onCancel: (id: string) => Promise<Operation>;
  onSetInboxClosed: (id: string, closed: boolean) => Promise<Operation>;
  onRetry: (operation: Operation) => Promise<void>;
  onApply: (previewID: string, planVersion: string) => Promise<void>;
  onContinueWithMetadata: (operation: Operation, selectedMetadata?: Record<string, unknown>) => void;
  modal?: boolean;
  onClose?: () => void;
}

export function OperationDetailPanel({ operation: selectedOperation, events: selectedEvents, loading, error, busy, items, onCancel, onSetInboxClosed, onRetry, onApply, onContinueWithMetadata, modal = false, onClose }: OperationDetailPanelProps) {
  const [cancelling, setCancelling] = useState(false);
  const [cancelError, setCancelError] = useState("");
  const [inboxBusy, setInboxBusy] = useState(false);
  const [inboxError, setInboxError] = useState("");
  const [batchItems, setBatchItems] = useState<RescrapeBatchItem[]>([]);
  const [batchBusy, setBatchBusy] = useState(false);
  const [batchError, setBatchError] = useState("");
  const [recoveryBusy, setRecoveryBusy] = useState(false);
  const [recoveryError, setRecoveryError] = useState<{ operationID: string; message: string }>();
  const [recoveryDetail, setRecoveryDetail] = useState<{ operation: Operation; events: OperationEvent[] }>();
  const [selectedCandidateKey, setSelectedCandidateKey] = useState("");
  useEffect(() => { setSelectedCandidateKey(""); }, [selectedOperation?.id]);
  const selectedPending = selectedOperation?.status === "pending" || selectedOperation?.status === "running";
  const latestRecovery = selectedPending && recoveryDetail?.operation.id === selectedOperation.id ? recoveryDetail : undefined;
  const operation = latestRecovery?.operation ?? selectedOperation;
  const events = latestRecovery?.events ?? selectedEvents;
  const isBatchOp = operation?.kind === "library.rescrape_batch_preview" || operation?.kind === "library.rescrape_batch_apply";

  useEffect(() => {
    if (operation?.kind !== "library.rescrape_preview" || !operation.retry_of ||
      (operation.status !== "pending" && operation.status !== "running")) return;
    const controller = new AbortController();
    const timer = window.setInterval(() => {
      void request<{ operation: Operation; events: OperationEvent[] }>(`/operations/${encodeURIComponent(operation.id)}`, { signal: controller.signal })
        .then((detail) => {
          if (!controller.signal.aborted && detail.operation.status !== "pending" && detail.operation.status !== "running") {
            setRecoveryDetail(detail);
          }
        })
        .catch(() => undefined);
    }, 1000);
    return () => { controller.abort(); window.clearInterval(timer); };
  }, [operation?.id, operation?.kind, operation?.retry_of, operation?.status]);

  useEffect(() => {
    if (!operation || !isBatchOp) {
      setBatchItems([]);
      return;
    }
    let active = true;
    const loadBatch = () => {
      void request<{ operation: Operation; batch_items?: RescrapeBatchItem[] }>(`/operations/${operation.id}`).then((detail) => {
        if (active && Array.isArray(detail.batch_items)) {
          setBatchItems(detail.batch_items);
        }
      }).catch(() => undefined);
    };
    loadBatch();
    if (operation.status === "pending" || operation.status === "running") {
      const timer = window.setInterval(loadBatch, 1200);
      return () => { active = false; window.clearInterval(timer); };
    }
    return () => { active = false; };
  }, [operation?.id, operation?.status, operation?.updated_at, isBatchOp]);

  if (!operation) return <main className={`operation-detail-page${modal ? " is-modal" : ""}`}>{!modal && <a href="#/activity?tab=operations" className="operation-detail-back">← 返回作品处理记录</a>}{modal && <button type="button" className="operation-modal-close" onClick={onClose} aria-label="关闭操作详情">×</button>}<div className="operation-detail-loading" role="status">{error || (loading ? "正在读取操作…" : "找不到这条操作记录。")}</div></main>;
  const active = operation.status === "pending" || operation.status === "running";
  const standaloneAttention = !operation.workflow_candidate_id && (operation.status === "needs_review" || operation.status === "failed");
  const plan = operation.kind === "files.preview" ? filePlan(operation.result) : null;
  const rescrapePlan = operation.kind === "library.rescrape_preview" ? parseRescrapePlan(operation.result) : null;
  const hasApply = items.some((item) => (item.kind === "files.apply" || item.kind === "library.rescrape_apply") && item.group_id === operation.id);
  const singleRescrapeApply = operation.kind === "library.rescrape_apply";
  const recoveryLabel = singleRescrapeApply && !operation.workflow_candidate_id ? rescrapeRecoveryLabel(operation, parseRescrapeReceipt(operation.result)) : "";
  const retryable = !singleRescrapeApply && !operation.workflow_candidate_id && !isBatchOp && (operation.kind === "javdb.add_to_list"
    ? retryableJavDBAdd(operation)
    : operation.status === "failed" || operation.status === "needs_review" && (operation.kind === "files.preview" || operation.kind === "library.rescrape_preview" || operation.error_code === "notion_create_unknown"));
  const metadataResult = record(operation.result);
  const suggestedTitle = displayValue(record(metadataResult?.metadata)?.title);
  const title = kindLabel[operation.kind] || operation.kind;
  const statusBanner = (() => {
    switch (operation.status) {
      case "succeeded":
        return {
          tone: "succeeded",
          headline: "已完成",
          actionTag: "无需介入",
          summary: operation.kind === "library.rescrape_apply"
            ? "所选元数据文件已更新完成，视频与 STRM 保持原字节未修改。"
            : operation.kind === "files.preview" || operation.kind === "library.rescrape_preview"
              ? "预览已生成，核对无误后可在下方确认执行。"
              : operation.kind === "metadata.lookup"
                ? "元数据查询已完成，可选择候选并继续下一步。"
                : "操作已顺利完成，不需要额外处理。",
        };
      case "needs_review":
        return {
          tone: "needs_review",
          headline: "待人工确认",
          actionTag: operation.inbox_closed_at ? "已关闭待办" : "需要介入",
          summary: operation.error_message || "部分结果需要你核对确认后再继续。",
        };
      case "failed":
        return {
          tone: "failed",
          headline: "处理失败",
          actionTag: operation.inbox_closed_at ? "已关闭待办" : "需要介入",
          summary: operation.error_message || "操作未完成，请查看下方原因后重试或调整参数。",
        };
      case "running":
        return {
          tone: "running",
          headline: "正在处理",
          actionTag: "暂无需介入",
          summary: "后台正在执行，状态会自动刷新；如需停止可点击中止操作。",
        };
      case "pending":
        return {
          tone: "pending",
          headline: "等待执行",
          actionTag: "暂无需介入",
          summary: "操作已入队等待执行，状态会自动更新。",
        };
      case "cancelled":
        return {
          tone: "cancelled",
          headline: "已中止",
          actionTag: "建议核对",
          summary: "操作已停止；若涉及文件移动或外部写入，请核对目标目录或对应服务。",
        };
      default:
        return {
          tone: operation.status,
          headline: statusLabel[operation.status] || operation.status,
          actionTag: "请查看详情",
          summary: operation.error_message || "",
        };
    }
  })();
  return <main className={`operation-detail-page${modal ? " is-modal" : ""}`}>
    {!modal && <a href="#/activity?tab=operations" className="operation-detail-back">← 返回作品处理记录</a>}
    <header className="operation-detail-header">
      <div><p className="operation-detail-eyebrow">作品处理 · 操作记录</p><h1>{operation.media_key || operation.id}</h1><p>{title}{operation.workflow_candidate_id ? " · 属于工作流候选" : ""}</p></div>
      <div className="operation-detail-header-actions">
        {operation.workflow_candidate_id && <a className="operation-work-link" href={workflowCandidateHref(operation)}>查看所属流程候选</a>}
        {operation.media_key && <a className="operation-work-link" href={operationWorkbenchHref(operation)}>查看作品工作台</a>}
        {standaloneAttention && <Button type="button" className="text-button" disabled={busy || inboxBusy} onClick={async () => {
          setInboxBusy(true);
          setInboxError("");
          try { await onSetInboxClosed(operation.id, !operation.inbox_closed_at); }
          catch (cause) { setInboxError(cause instanceof Error ? cause.message : "更新待办状态失败，请刷新后重试。"); }
          finally { setInboxBusy(false); }
        }}>{inboxBusy && <AppIcon className="avda-status-spinner" name="refresh" size={14} />}{inboxBusy ? "正在更新…" : operation.inbox_closed_at ? "重新加入待办" : "关闭待办"}</Button>}
        {modal && <button type="button" className="operation-modal-close" onClick={onClose} aria-label="关闭操作详情">×</button>}
      </div>
    </header>
    <section className={`operation-outcome-banner tone-${statusBanner.tone}`} role={operation.status === "failed" || operation.status === "needs_review" ? "alert" : "status"}>
      <div className="operation-outcome-headline">
        <span className={`operation-outcome-pill tone-${statusBanner.tone}`}>
          {operation.status === "running" && <AppIcon className="avda-status-spinner" name="refresh" size={13} />}
          {statusBanner.headline}
        </span>
        <span className={`operation-outcome-tag tone-${statusBanner.tone}`}>{statusBanner.actionTag}</span>
      </div>
      {statusBanner.summary && <p>{statusBanner.summary}</p>}
    </section>
    <div className="operation-detail-layout">
      <section className="operation-detail-main">
        <div className="operation-detail-card">
          <div className="operation-detail-section-heading"><div><h2>{active ? "正在处理" : "处理结果"}</h2><p>{active ? "页面会自动更新进度，你可以在这里中止操作。" : `上次更新于 ${formatDate(operation.updated_at)}`}</p></div>
            {active && <Button className="operation-cancel-button" disabled={busy || cancelling} aria-busy={cancelling} onClick={async () => { setCancelling(true); setCancelError(""); try { await onCancel(operation.id); } catch (value) { setCancelError(value instanceof Error ? value.message : "中止请求失败，请刷新后查看状态。"); } finally { setCancelling(false); } }}>{cancelling && <AppIcon className="avda-status-spinner" name="refresh" size={14} />}{cancelling ? "正在中止…" : "中止操作"}</Button>}
          </div>
          {cancelError && <p className="operation-detail-error" role="alert">{cancelError}</p>}
          {inboxError && <p className="operation-detail-error" role="alert">{inboxError}</p>}
          {standaloneAttention && operation.inbox_closed_at && <p className="operation-detail-caution">此记录已从待办队列关闭，处理结果与操作历史仍保留。</p>}
          {operation.workflow_candidate_id && <p className="operation-detail-caution">此操作属于一次流程运行。要关闭整次运行及旗下全部候选和操作，请到<a href={workflowCandidateHref(operation)}>所属流程任务</a>使用“关闭整次流程”；单独处理候选请在该页面操作。</p>}
          {active && operation.kind === "files.apply" && operation.progress && <div className="operation-detail-progress"><div><strong>{progressPhase(operation.progress.phase)}</strong><span>{operation.progress.current_file || "正在处理文件"}</span><b>{operation.progress.bytes_total > 0 ? `${Math.min(100, Math.round(operation.progress.bytes_done * 100 / operation.progress.bytes_total))}%` : "处理中"}</b></div>{operation.progress.bytes_total > 0 && <progress max={operation.progress.bytes_total} value={Math.min(operation.progress.bytes_done, operation.progress.bytes_total)} />}</div>}
          {active && operation.kind === "notion.upsert" && <p className="operation-detail-caution">停止请求发出时，Notion 可能已经接收写入。中止后请按作品编号核对 Notion 记录。</p>}
          {operation.error_message && <p className="operation-detail-error" role="status">{operation.error_message}</p>}
          {operation.status === "cancelled" && <p className="operation-detail-caution">操作已停止。文件整理或外部写入可能已完成部分步骤，请检查对应目录或服务记录。</p>}
          {loading && active && <p className="muted" role="status">正在刷新进度…</p>}
          {isBatchOp ? (
            <>
              {batchError && <p className="operation-detail-error" role="alert">{batchError}</p>}
              <LibraryBatchRescrapeResultView
                operation={operation}
                batchItems={batchItems}
                busy={busy || batchBusy}
                onApplySelected={operation.kind === "library.rescrape_batch_preview" ? async (selected) => {
                  setBatchBusy(true);
                  setBatchError("");
                  try {
                    const { operation: applyOp } = await request<{ operation: Operation }>(`/operations/${operation.id}/apply`, {
                      method: "POST",
                      body: JSON.stringify({ confirmed: true, items: selected }),
                    });
                    window.location.hash = `#/operations/${encodeURIComponent(applyOp.id)}`;
                  } catch (err) {
                    setBatchError(err instanceof Error ? err.message : "提交批量应用失败");
                  } finally {
                    setBatchBusy(false);
                  }
                } : undefined}
                onRetry={async (op) => {
                  setBatchBusy(true);
                  setBatchError("");
                  try {
                    await onRetry(op);
                  } catch (err) {
                    setBatchError(err instanceof Error ? err.message : "重试未完成作品失败");
                  } finally {
                    setBatchBusy(false);
                  }
                }}
              />
            </>
          ) : (
            <OperationResultView
              operation={operation}
              selectedCandidateKey={selectedCandidateKey}
              onSelectCandidateKey={setSelectedCandidateKey}
            />
          )}
          {operation.status === "succeeded" && !operation.workflow_candidate_id && operation.kind === "files.preview" && plan && !plan.blockers?.length && !hasApply && <div className="operation-detail-next"><p>预览通过。确认后会将列出的来源文件移动到目标目录。</p><Button className="primary" disabled={busy} onClick={() => void onApply(operation.id, plan.version)}>确认并移动文件</Button></div>}
          {operation.status === "succeeded" && !operation.workflow_candidate_id && operation.kind === "library.rescrape_preview" && rescrapePlan && !rescrapePlan.blockers?.length && !hasApply && <div className="operation-detail-next"><p>差异预览通过。确认后只更新选定的 NFO、海报或横版图，视频与 STRM 文件保持原字节不变。</p><Button className="primary" disabled={busy} onClick={() => void onApply(operation.id, rescrapePlan.version)}>确认并更新元数据文件</Button></div>}
          {operation.status === "succeeded" && !operation.workflow_candidate_id && operation.kind === "metadata.lookup" && (() => {
            const lookupResult = record(operation.result) as unknown as MetadataResult | undefined;
            const lookupCandidates = extractMetadataCandidates(lookupResult, operation.media_key || displayValue(record(lookupResult?.metadata)?.number));
            const chosen = lookupCandidates.find((candidate) => candidate.key === selectedCandidateKey)
              || (lookupCandidates.length > 1 ? lookupCandidates.find((candidate) => candidate.exactMatch) : undefined);
            const chosenTitle = chosen?.title || suggestedTitle;
            return <div className="operation-detail-next"><p>{chosenTitle ? `已选择标题“${chosenTitle}”，可以继续检查文件整理计划。` : "可以继续生成文件整理计划。"}</p><Button className="primary" onClick={() => onContinueWithMetadata(operation, chosen?.metadata)}>{lookupCandidates.length > 1 ? "使用所选候选预览文件整理" : "继续预览文件整理"}</Button></div>;
          })()}
          {recoveryLabel && <div className="operation-detail-next">
            <Button disabled={busy || recoveryBusy} onClick={async () => {
              setRecoveryError(undefined);
              setRecoveryBusy(true);
              try {
                const { operation: preview } = await request<{ operation: Operation }>(`/operations/${encodeURIComponent(operation.id)}/retry`, { method: "POST" });
                window.location.hash = operationDetailHref({ workId: preview.work_context_id, identity: preview.media_key }, preview.id);
              } catch (cause) {
                setRecoveryError({ operationID: operation.id, message: cause instanceof Error ? cause.message : "无法生成恢复预览。" });
              } finally {
                setRecoveryBusy(false);
              }
            }}>{recoveryBusy ? "正在生成恢复预览…" : recoveryLabel}</Button>
            {recoveryError?.operationID === operation.id && <p className="work-item-error" role="alert">{recoveryError.message}</p>}
          </div>}
          {retryable && <div className="operation-detail-next"><Button disabled={busy} onClick={() => void onRetry(operation)}>{operation.kind === "metadata.lookup" ? "重新查询" : operation.kind === "files.preview" || operation.kind === "library.rescrape_preview" ? "重新生成预览" : operation.kind === "notion.upsert" ? "核对后恢复 Notion 操作" : operation.kind === "subtitles.download" ? "重试字幕下载" : operation.kind === "javdb.add_to_list" ? "核对后重试加入" : "恢复操作"}</Button></div>}
        </div>
      </section>
      <aside className="operation-detail-side">
        <section className="operation-detail-card"><h2>操作信息</h2><dl className="operation-detail-meta"><div><dt>创建时间</dt><dd>{formatDate(operation.created_at)}</dd></div><div><dt>执行次数</dt><dd>{operation.attempts}/{operation.max_attempts}</dd></div><div><dt>操作编号</dt><dd><code>{operation.id}</code></dd></div></dl></section>
        <section className="operation-detail-card"><h2>处理记录</h2>{events.length ? <ol className="operation-timeline">{events.map((event) => <li key={event.id}><span className="operation-timeline-dot"/><div><strong>{eventLabel(event)}</strong><time dateTime={event.created_at}>{formatDate(event.created_at)}</time>{event.message && event.message !== eventLabel(event) && <p>{event.message}</p>}</div></li>)}</ol> : <p className="muted">尚无详细记录。</p>}</section>
      </aside>
    </div>
  </main>;
}

export function OperationDetailDialog({ open, onClose, ...panelProps }: OperationDetailPanelProps & { open: boolean }) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) return;
    if (open && !dialog.open) dialog.showModal();
    else if (!open && dialog.open) dialog.close();
  }, [open]);
  return <dialog ref={dialogRef} className="operation-detail-dialog" aria-label="作品操作详情" onClose={onClose} onClick={(event) => { if (event.target === dialogRef.current) onClose?.(); }}>
    {open ? <OperationDetailPanel {...panelProps} modal onClose={onClose} /> : null}
  </dialog>;
}

export default function OperationsPage({
  items,
  selectedOperationId,
  initialFocus,
  initialContext,
  initialPreviewSource,
  onConsumeInitialPreview,
  loading,
  busy,
  onLookup,
  onPreview,
  onApply,
  onRetry,
  onLoadDetail,
  onCancel,
  onSetInboxClosed,
  historyOnly,
  capabilities,
  onSubtitleDownload,
  composerOnly = false,
}: {
  items: Operation[];
  selectedOperationId?: string;
  initialFocus?: { target: string; token: number } | null;
  initialContext?: WorkContext;
  initialPreviewSource?: { sourcePath: string; identity: string; title: string; token: number } | null;
  onConsumeInitialPreview: () => void;
  loading: boolean;
  busy: boolean;
  onLookup: (number: string, adapters: Adapter[], workContextID?: string) => Promise<void>;
  onPreview: (input: { source_root: MediaRoot; source_path: string; identity: string; actors: string[]; actor_directory_candidates?: string[]; actor_directory_name?: string; directory_layout: "actor" | "identity"; include_sidecars: boolean; unknown_variant_action: "preserve" | "drop"; conflict_policy: "skip" | "overwrite"; work_context_id?: string; metadata: Record<string, unknown> }) => Promise<void>;
  onApply: (previewID: string, planVersion: string) => Promise<void>;
  onRetry: (operation: Operation) => Promise<void>;
  onLoadDetail: (id: string) => Promise<{ operation: Operation; events: OperationEvent[] }>;
  onCancel: (id: string) => Promise<Operation>;
  onSetInboxClosed: (id: string, closed: boolean) => Promise<Operation>;
  historyOnly?: boolean;
  capabilities: Capabilities | null;
  onSubtitleDownload: (input: SubtitleDownloadInput) => Promise<void>;
  composerOnly?: boolean;
}) {
  const [workIdentity, setWorkIdentity] = useState(initialContext?.identity || "");
  const [activeAction, setActiveAction] = useState<"metadata" | "folder" | "subtitle">("metadata");
  const [focusAfterSwitch, setFocusAfterSwitch] = useState("");
  const [previewTitle, setPreviewTitle] = useState(initialContext?.title || "");
  const [sourcePath, setSourcePath] = useState(initialContext?.root?.startsWith("import") ? initialContext.path || "" : "");
  const [sourceRoot, setSourceRoot] = useState<MediaRoot>(initialContext?.root?.startsWith("import") ? initialContext.root : (capabilities?.import_directories?.[0]?.id as MediaRoot | undefined) || "import");
  const [actorsText, setActorsText] = useState("");
  const [actorDirectoryCandidatesText, setActorDirectoryCandidatesText] = useState("");
  const [actorDirectoryName, setActorDirectoryName] = useState("");
  const [directoryLayout, setDirectoryLayout] = useState<"actor" | "identity">("actor");
  const [includeSidecars, setIncludeSidecars] = useState(false);
  const [unknownVariantAction, setUnknownVariantAction] = useState<"preserve" | "drop">("preserve");
  const [conflictPolicy, setConflictPolicy] = useState<"skip" | "overwrite">(capabilities?.conflict_policy || "skip");
  const [conflictPolicyOverridden, setConflictPolicyOverridden] = useState(false);
  const [adapters, setAdapters] = useState<Adapter[]>([]);
  const [metadataSourcesReady, setMetadataSourcesReady] = useState(false);
  const [details, setDetails] = useState<Record<string, Operation>>({});
  const [operationEvents, setOperationEvents] = useState<Record<string, OperationEvent[]>>({});
  const [metadataSnapshots, setMetadataSnapshots] = useState<Record<string, Record<string, unknown>>>({});
  const [detailErrors, setDetailErrors] = useState<Record<string, string>>({});
  const [loadingDetail, setLoadingDetail] = useState("");
  const [subtitleVideoPath, setSubtitleVideoPath] = useState(initialContext?.path || "");
  const [subtitleRoot, setSubtitleRoot] = useState<MediaRoot>(initialContext?.root || "import");
  const [subtitleResults, setSubtitleResults] = useState<SubtitleSearchResult | null>(null);
  const [subtitleSearching, setSubtitleSearching] = useState(false);
  const [subtitleSearchError, setSubtitleSearchError] = useState("");
  const [subtitleDownloadError, setSubtitleDownloadError] = useState("");
  const [subtitleDownloading, setSubtitleDownloading] = useState("");
  const [subtitleSubmitted, setSubtitleSubmitted] = useState(false);
  const lastFocusedOperation = useRef("");
  const loadDetailRef = useRef(onLoadDetail);
  loadDetailRef.current = onLoadDetail;
  useEffect(() => {
    if (!conflictPolicyOverridden && capabilities?.conflict_policy) setConflictPolicy(capabilities.conflict_policy);
  }, [capabilities?.conflict_policy, conflictPolicyOverridden]);
  useEffect(() => {
    let active = true;
    void request<{ items: { id: Adapter; configured: boolean }[] }>("/metadata/adapters")
      .then(({ items }) => {
        if (!active) return;
        const preferred: Adapter = (["metatube", "javdb", "dmm", "r18dev"] as Adapter[]).find((id) => items?.some((item) => item.id === id && item.configured)) || "r18dev";
        setAdapters((current) => current.length ? current : [preferred]);
      })
      .catch(() => { if (active) setAdapters((current) => current.length ? current : ["r18dev"]); })
      .finally(() => { if (active) setMetadataSourcesReady(true); });
    return () => { active = false; };
  }, []);
  const selectedOperationStatus = selectedOperationId
    ? details[selectedOperationId]?.status || items.find((item) => item.id === selectedOperationId)?.status
    : undefined;
  const importRoots = capabilities?.import_directories?.length
    ? capabilities.import_directories.map((root) => ({ id: root.id as MediaRoot, label: root.label }))
    : capabilities?.import_root_configured ? [{ id: "import" as MediaRoot, label: "导入目录" }] : [];
  const subtitleRoots = [
    ...importRoots,
    ...(capabilities?.library_root_configured ? [{ id: "library" as const, label: "媒体库" }] : []),
  ];
  useEffect(() => {
    if (initialContext?.identity) setWorkIdentity(initialContext.identity);
    if (initialContext?.title) setPreviewTitle(initialContext.title);
    if (initialContext?.root) setSubtitleRoot(initialContext.root);
    if (initialContext?.root?.startsWith("import")) setSourceRoot(initialContext.root);
    if (initialContext?.path) {
      setSubtitleVideoPath(initialContext.path);
      if (initialContext.root?.startsWith("import")) setSourcePath(initialContext.path);
    }
    if (initialContext?.focus && initialContext.focus !== "overview" && initialContext.focus !== "workflow" && initialContext.focus !== "operations") {
      const target = initialContext.focus === "files" ? "folder" : initialContext.focus;
      setActiveAction(target);
      if (!composerOnly) {
        setFocusAfterSwitch(target === "folder" ? "operation-folder-preview" : target === "subtitle" ? "operation-subtitles" : "operation-metadata");
      }
    }
  }, [composerOnly, initialContext?.identity, initialContext?.title, initialContext?.root, initialContext?.path, initialContext?.focus]);
  useEffect(() => {
    if (!subtitleRoots.some((root) => root.id === subtitleRoot) && subtitleRoots.length) setSubtitleRoot(subtitleRoots[0].id);
  }, [capabilities?.import_directories, capabilities?.import_root_configured, capabilities?.library_root_configured, subtitleRoot]);
  useEffect(() => {
    if (!importRoots.some((root) => root.id === sourceRoot) && importRoots.length) setSourceRoot(importRoots[0].id);
  }, [capabilities?.import_directories, capabilities?.import_root_configured, sourceRoot]);
  useEffect(() => {
    if (!selectedOperationId) return;
    let current = true;
    setLoadingDetail(selectedOperationId);
    setDetailErrors((state) => ({ ...state, [selectedOperationId]: "" }));
    void onLoadDetail(selectedOperationId).then(({ operation, events }) => {
      if (current) {
        setDetails((state) => ({ ...state, [selectedOperationId]: operation }));
        setOperationEvents((state) => ({ ...state, [selectedOperationId]: events }));
      }
    }).catch((error) => {
      if (current) setDetailErrors((state) => ({ ...state, [selectedOperationId]: error instanceof Error ? error.message : "读取操作详情失败" }));
    }).finally(() => {
      if (current) setLoadingDetail("");
    });
    return () => { current = false; };
  }, [selectedOperationId]);
  useEffect(() => {
    if (!selectedOperationId) return;
    if (selectedOperationStatus !== "pending" && selectedOperationStatus !== "running") return;
    let active = true;
    const timer = window.setInterval(() => {
      void loadDetailRef.current(selectedOperationId).then(({ operation, events }) => {
        if (!active) return;
        setDetails((state) => ({ ...state, [selectedOperationId]: operation }));
        setOperationEvents((state) => ({ ...state, [selectedOperationId]: events }));
      }).catch(() => undefined);
    }, 1800);
    return () => { active = false; window.clearInterval(timer); };
  }, [selectedOperationId, selectedOperationStatus]);
  useEffect(() => {
    if (!selectedOperationId || !details[selectedOperationId]) return;
    if (lastFocusedOperation.current === selectedOperationId) return;
    const item = document.querySelector(`[data-operation-id="${CSS.escape(selectedOperationId)}"]`);
    if (item) {
      item.scrollIntoView({ behavior: "smooth", block: "center" });
      lastFocusedOperation.current = selectedOperationId;
    }
  }, [selectedOperationId, items, details]);
  useEffect(() => {
    if (!initialFocus) return;
    const nextAction = initialFocus.target === "operation-folder-preview" ? "folder"
      : initialFocus.target === "operation-subtitles" ? "subtitle" : "metadata";
    setActiveAction(nextAction);
    setFocusAfterSwitch(initialFocus.target);
  }, [initialFocus?.token]);
  useEffect(() => {
    if (!focusAfterSwitch) return;
    document.getElementById(focusAfterSwitch)?.scrollIntoView({ behavior: "smooth", block: "start" });
    setFocusAfterSwitch("");
  }, [activeAction, focusAfterSwitch]);
  useEffect(() => {
    if (!initialPreviewSource) return;
    setSourcePath(initialPreviewSource.sourcePath);
    setWorkIdentity(initialPreviewSource.identity || "");
    setPreviewTitle(initialPreviewSource.title || "");
    setActorsText("");
    setActorDirectoryCandidatesText("");
    setActorDirectoryName("");
    setMetadataSnapshots({});
    setActiveAction("folder");
    setFocusAfterSwitch("operation-folder-preview");
    onConsumeInitialPreview();
  }, [initialPreviewSource?.token]);
  useEffect(() => {
    if (!selectedOperationId || workIdentity) return;
    const selectedOperation = items.find((item) => item.id === selectedOperationId);
    if (selectedOperation?.media_key) setWorkIdentity(selectedOperation.media_key);
  }, [selectedOperationId, items, workIdentity]);
  const changeWorkIdentity = (value: string) => {
    setWorkIdentity(value);
    setSourcePath("");
    setPreviewTitle("");
    setActorsText("");
    setActorDirectoryCandidatesText("");
    setActorDirectoryName("");
    setMetadataSnapshots({});
    setSubtitleVideoPath("");
    setSubtitleResults(null);
    setSubtitleSearchError("");
    setSubtitleSubmitted(false);
  };
  const toggle = (adapter: Adapter, checked: boolean) => {
    setAdapters((current) =>
      checked
        ? current.includes(adapter)
          ? current
          : [...current, adapter]
        : current.filter((value) => value !== adapter),
    );
  };

  if (selectedOperationId) {
    return <OperationDetailPanel
      operation={details[selectedOperationId] || items.find((item) => item.id === selectedOperationId)}
      events={operationEvents[selectedOperationId] || []}
      loading={loadingDetail === selectedOperationId}
      error={detailErrors[selectedOperationId] || ""}
      busy={busy}
      items={items}
      onCancel={async (id) => {
        const cancelled = await onCancel(id);
        setDetails((current) => ({ ...current, [id]: cancelled }));
        void loadDetailRef.current(id).then((detail) => {
          setDetails((current) => ({ ...current, [id]: detail.operation }));
          setOperationEvents((current) => ({ ...current, [id]: detail.events }));
        }).catch(() => undefined);
        return cancelled;
      }}
      onSetInboxClosed={async (id, closed) => {
        const updated = await onSetInboxClosed(id, closed);
        setDetails((current) => ({ ...current, [id]: updated }));
        const latest = await loadDetailRef.current(id);
        setDetails((current) => ({ ...current, [id]: latest.operation }));
        setOperationEvents((current) => ({ ...current, [id]: latest.events }));
        return latest.operation;
      }}
      onRetry={onRetry}
      onApply={onApply}
      onContinueWithMetadata={(operation, selectedMetadata) => {
        const result = record(operation.result) || {};
        const metadata = selectedMetadata || record(result.metadata) || {};
        const identity = displayValue(metadata.number) || operation.media_key || "";
        const title = displayValue(metadata.title);
        const actors = Array.isArray(metadata.actors) ? metadata.actors.filter((actor): actor is string => typeof actor === "string") : [];
        const actorCandidates = [actors[0] || ""];
        const differences = record(result.differences);
        const alternatives = Array.isArray(differences?.actors) ? differences.actors : [];
        for (const alternative of alternatives) {
          const value = record(alternative)?.value;
          const firstActor = Array.isArray(value)
            ? value.find((actor): actor is string => typeof actor === "string" && actor.trim() !== "")
            : typeof value === "string" ? value : "";
          if (firstActor && !actorCandidates.some((candidate) => candidate.toLocaleLowerCase() === firstActor.trim().toLocaleLowerCase())) {
            actorCandidates.push(firstActor.trim());
          }
        }
        setWorkIdentity(identity);
        setPreviewTitle(title);
        setActorsText(actors.join(", "));
        setActorDirectoryCandidatesText(actorCandidates.filter(Boolean).join(", "));
        setActorDirectoryName("");
        setMetadataSnapshots((current) => ({ ...current, selected: metadata }));
        setActiveAction("folder");
        setFocusAfterSwitch("operation-folder-preview");
        window.location.hash = operationHref({ identity, title: title || undefined, root: sourceRoot, path: sourcePath || undefined }, "folder");
      }}
    />;
  }

  return (
    <div className={historyOnly ? "operation-history-only" : ""}>
      <header className="page-header" hidden={historyOnly || composerOnly}>
        <div>
          <h1><AppIcon className="page-title-icon" name="film" size={27} />作品处理</h1>
          <p>从同一部作品出发，按需查询资料、预览文件整理或查找字幕。每项操作都单独记录，批量扫描请使用流程任务。</p>
        </div>
      </header>

      <section className="operation-context" aria-labelledby="operation-context-title" hidden={historyOnly || composerOnly}>
        <div className="operation-context-heading">
          <h2 id="operation-context-title"><AppIcon className="section-title-icon" name="film" size={19} />当前作品</h2>
          <p>编号会带入所选操作；查询得到的标题和演员可以继续用于文件预览。</p>
        </div>
        <label className="field">
          作品编号
          <Input value={workIdentity} maxLength={100} placeholder="例如 IPX-535" onChange={(event) => changeWorkIdentity(event.target.value)} disabled={busy} />
        </label>
        <div className="operation-action-tabs" role="group" aria-label="选择作品操作">
          <button className="operation-action-tab" id="operation-tab-metadata" type="button" aria-pressed={activeAction === "metadata"} onClick={() => setActiveAction("metadata")}><AppIcon name="metadata" size={16} />查询元数据</button>
          <button className="operation-action-tab" id="operation-tab-folder" type="button" aria-pressed={activeAction === "folder"} onClick={() => setActiveAction("folder")}><AppIcon name="folder" size={16} />预览文件整理</button>
          <button className="operation-action-tab" id="operation-tab-subtitle" type="button" aria-pressed={activeAction === "subtitle"} onClick={() => setActiveAction("subtitle")}><AppIcon name="video" size={16} />查找字幕</button>
        </div>
      </section>

      <section className="create-section operation-action" id="operation-metadata" aria-labelledby="operation-tab-metadata" hidden={historyOnly || activeAction !== "metadata"}>
        <div>
          <h2><AppIcon className="section-title-icon" name="metadata" size={19} />查询元数据</h2>
          <p>只查询所选元数据服务，不创建文件计划，也不会写入媒体服务器、Notion 或 JavDB 清单。</p>
        </div>
        <form
          className="operation-lookup-form operation-metadata-form"
          onSubmit={(event) => {
            event.preventDefault();
            void onLookup(workIdentity.trim(), adapters, initialContext?.workId);
          }}
        >
          <fieldset>
            <legend>元数据来源</legend>
            <div className="sources flex flex-wrap gap-5">
              {(["metatube", "javdb", "dmm", "r18dev"] as Adapter[]).map((adapter) => (
                <label className="source-choice flex items-center gap-2" key={adapter}>
                  <Checkbox
                    checked={adapters.includes(adapter)}
                    disabled={busy}
                    onCheckedChange={(checked) => toggle(adapter, checked === true)}
                  />
                  {({ metatube: "MetaTube", javdb: "JavDB", dmm: "DMM/FANZA", r18dev: "R18.dev" })[adapter]}
                </label>
              ))}
            </div>
            <p className="footnote">{metadataSourcesReady ? "可同时查询多个来源；JavDB 使用当前登录态，DMM/FANZA 无需单独配置。" : "正在读取元数据来源配置…"}</p>
          </fieldset>
          <Button type="submit" className="primary" disabled={busy || !workIdentity.trim() || !adapters.length}>
            {busy && <AppIcon className="avda-status-spinner" name="refresh" size={15} />}
            {busy ? "正在提交…" : "查询此作品"}
          </Button>
        </form>
      </section>

      <section className="create-section file-preview-section operation-action" id="operation-folder-preview" aria-labelledby="operation-tab-folder" hidden={historyOnly || activeAction !== "folder"}>
        <div>
          <h2><AppIcon className="section-title-icon" name="folder" size={19} />预览文件整理</h2>
          <p>生成源目录到媒体库目录的只读 diff，不创建、复制、移动或覆盖文件。</p>
        </div>
        <form
          className="operation-lookup-form operation-file-form"
          onSubmit={(event) => {
            event.preventDefault();
            void onPreview({
              source_root: sourceRoot,
              source_path: sourcePath.trim(),
              identity: workIdentity.trim(),
              actors: actorsText.split(",").map((actor) => actor.trim()).filter(Boolean),
              actor_directory_candidates: actorDirectoryCandidatesText.split(/[，、,\n]/).map((actor) => actor.trim()).filter(Boolean),
              ...(actorDirectoryName.trim() ? { actor_directory_name: actorDirectoryName.trim() } : {}),
              directory_layout: directoryLayout,
              include_sidecars: includeSidecars,
              unknown_variant_action: unknownVariantAction,
              conflict_policy: conflictPolicy,
              ...(initialContext?.workId ? { work_context_id: initialContext.workId } : {}),
              metadata: {
                ...(metadataSnapshots["selected"] || {}),
                number: workIdentity.trim(),
                title: previewTitle.trim(),
                actors: actorsText.split(",").map((actor) => actor.trim()).filter(Boolean),
              },
            });
          }}
        >
          <label className="field max-w-[480px]">
            来源导入目录
            <Select label="来源导入目录" value={sourceRoot} onValueChange={(value) => setSourceRoot(value as MediaRoot)} disabled={busy || importRoots.length <= 1} options={importRoots.map((root) => ({ value: root.id, label: root.label }))} />
          </label>
          <label className="field">
            来源相对路径
            <Input value={sourcePath} maxLength={4096} placeholder="例如 downloads/IPX-535" onChange={(event) => { setSourcePath(event.target.value); setUnknownVariantAction("preserve"); }} disabled={busy} required />
            <small className="muted">相对于服务器配置的导入根目录，不接受绝对路径。</small>
          </label>
          <label className="field">
            作品标题（提交整理时必填）
            <Input value={previewTitle} maxLength={1000} placeholder="可从上方元数据查询结果带入" onChange={(event) => setPreviewTitle(event.target.value)} disabled={busy} />
          </label>
          <label className="field">
            演员（按演员目录时可选）
            <Input value={actorsText} maxLength={1000} placeholder="多个演员用逗号分隔" onChange={(event) => setActorsText(event.target.value)} disabled={busy} />
          </label>
          {directoryLayout === "actor" && <>
            <label className="field">
              演员名称候选（可选）
              <Input value={actorDirectoryCandidatesText} maxLength={1000} placeholder="不同来源对同一演员的名字，用逗号分隔" onChange={(event) => setActorDirectoryCandidatesText(event.target.value)} disabled={busy} />
              <small className="muted">从元数据差异带入；如果候选名中只有一个已存在于媒体库，会沿用那个目录名。</small>
            </label>
            <label className="field">
              规范演员目录名（可选）
              <Input value={actorDirectoryName} maxLength={255} placeholder="留空时按别名、已有目录和来源名称自动选择" onChange={(event) => setActorDirectoryName(event.target.value)} disabled={busy} />
              <small className="muted">填写后仅影响目标演员目录名，不会改写元数据、NFO 或演员列表。</small>
            </label>
          </>}
          <label className="field max-w-[320px]">
            目录规则
            <Select label="目录规则" value={directoryLayout} onValueChange={(value) => setDirectoryLayout(value as "actor" | "identity")} disabled={busy} options={[{ value: "actor", label: "演员 / 作品编号" }, { value: "identity", label: "作品编号" }]} />
          </label>
          <label className="field max-w-[320px]">
            目标文件已存在时
            <Select label="目标文件冲突处理方式" value={conflictPolicy} onValueChange={(value) => { setConflictPolicy(value as "skip" | "overwrite"); setConflictPolicyOverridden(true); }} disabled={busy} options={[{ value: "skip", label: "跳过并保留来源" }, { value: "overwrite", label: "覆盖目标同名文件" }]} />
            <small className="muted">默认沿用设置中的“{capabilities?.conflict_policy === "overwrite" ? "覆盖" : "跳过"}”策略；可按本次整理单独选择。</small>
          </label>
          <label className="source-choice">
            <Checkbox checked={includeSidecars} onCheckedChange={(checked) => setIncludeSidecars(checked === true)} disabled={busy} />
            关联同目录字幕、NFO 和封面
          </label>
          <p className="mb-0 -mt-3 text-xs">会纳入按文件名唯一匹配的配套文件，以及你在作品工作台手动确认的同目录文件；预览会逐项列出归属视频和目标路径。</p>
          {parseMediaFilename(sourcePath).variants.some((variant) => variant.startsWith("待核对尾缀 ")) && <fieldset className="operation-variant-choice">
            <legend>文件名待核后缀</legend>
            <p>当前来源文件名含有未识别后缀。整理计划默认保留，避免丢失版本线索；确认无用后才可移除。</p>
            <label><input type="radio" name="unknown-variant-action" value="preserve" checked={unknownVariantAction === "preserve"} onChange={() => setUnknownVariantAction("preserve")} disabled={busy} />保留后缀（推荐）</label>
            <label><input type="radio" name="unknown-variant-action" value="drop" checked={unknownVariantAction === "drop"} onChange={() => setUnknownVariantAction("drop")} disabled={busy} />确认移除后缀</label>
          </fieldset>}
          <Button type="submit" className="primary" disabled={busy || !sourcePath.trim() || !workIdentity.trim()}>
            {busy && <AppIcon className="avda-status-spinner" name="refresh" size={15} />}
            {busy ? "正在生成…" : "生成整理计划"}
          </Button>
        </form>
      </section>

      <section className="create-section subtitle-download-section operation-action" id="operation-subtitles" role="tabpanel" aria-labelledby="operation-tab-subtitle" hidden={historyOnly || activeAction !== "subtitle"}>
        <div>
          <h2 id="subtitle-download-title"><AppIcon className="section-title-icon" name="video" size={19} />搜索并下载中文字幕</h2>
          <p>按番号查找 SubtitleCat 上已有的字幕，选择版本后保存到视频同目录。AVDA 不会覆盖同名字幕。</p>
        </div>
        <form
          className="operation-lookup-form operation-subtitle-form"
          onSubmit={async (event) => {
            event.preventDefault();
            setSubtitleSearchError("");
            setSubtitleDownloadError("");
            setSubtitleSubmitted(false);
            setSubtitleResults(null);
            setSubtitleSearching(true);
            try {
              const result = await request<SubtitleSearchResult>("/subtitles/search", {
                method: "POST",
                body: JSON.stringify({ number: workIdentity.trim() }),
              });
              setSubtitleResults(result);
            } catch (error) {
              setSubtitleSearchError(error instanceof Error ? error.message : "字幕搜索失败，请稍后重试。");
            } finally {
              setSubtitleSearching(false);
            }
          }}
        >
          <label className="field">
            视频所在目录
            <Select label="视频所在目录" value={subtitleRoot} onValueChange={(value) => setSubtitleRoot(value as MediaRoot)} disabled={busy || subtitleSearching || subtitleRoots.length === 0} options={subtitleRoots.length ? subtitleRoots.map((root) => ({ value: root.id, label: root.label })) : [{ value: "import", label: "尚未配置媒体目录" }]} />
          </label>
          <label className="field">
            视频相对路径
            <Input value={subtitleVideoPath} maxLength={4096} placeholder="例如 downloads/IPX-535.mkv" onChange={(event) => { setSubtitleVideoPath(event.target.value); setSubtitleSubmitted(false); setSubtitleDownloadError(""); }} disabled={busy || subtitleSearching} required />
            <small className="muted">相对于所选服务器目录，必须指向一个已存在的视频文件。</small>
          </label>
          {subtitleRoots.length === 0 && <p className="notice mb-0" role="status">服务器尚未配置导入目录或媒体库目录。</p>}
          <Button type="submit" className="primary" disabled={busy || subtitleSearching || !workIdentity.trim() || !subtitleVideoPath.trim() || subtitleRoots.length === 0}>
            {subtitleSearching ? "正在搜索字幕…" : "搜索 SubtitleCat"}
          </Button>
        </form>
        <p className="mb-0 mt-3 text-xs">仅显示番号精确匹配且有中文 SRT 文件的候选。来源字幕可能包含机翻；下载前可打开来源页确认。</p>
        {subtitleSearchError && <p className="error-text mt-3" role="alert">{subtitleSearchError}</p>}
        {subtitleDownloadError && <p className="error-text mt-3" role="alert">{subtitleDownloadError}</p>}
        {subtitleSubmitted && <p className="mt-3 text-sm text-[#55705e]" role="status">字幕下载已进入操作历史。</p>}
        {subtitleResults && (
          <div className="mt-5 border-t border-[#e7e4dd] pt-4" aria-live="polite" aria-busy={subtitleSearching}>
            {subtitleResults.items.length ? (
              <>
                <div className="mb-3 flex flex-wrap items-baseline justify-between gap-2">
                  <h3 className="mb-0 text-base font-semibold">找到 {subtitleResults.items.length} 个可下载候选</h3>
                  {subtitleResults.truncated && <span className="text-xs text-[#68665f]">结果较多，已显示前一部分；可调整番号后再搜索。</span>}
                </div>
                <ul className="m-0 divide-y divide-[#e7e4dd] p-0">
                  {subtitleResults.items.map((candidate) => (
                    <li className="list-none py-4 first:pt-1 last:pb-1" key={candidate.id}>
                      <div className="flex min-w-0 flex-wrap items-start justify-between gap-3">
                        <div className="min-w-0">
                          <a className="break-words font-semibold text-[#71374b] underline-offset-2 hover:underline" href={candidate.source_url} target="_blank" rel="noopener noreferrer">{candidate.title}</a>
                          {candidate.description && <p className="mb-0 mt-1 line-clamp-2 text-xs text-[#68665f]">{candidate.description}</p>}
                        </div>
                        <span className="shrink-0 text-xs text-[#68665f]">SubtitleCat</span>
                      </div>
                      <div className="mt-3 flex flex-wrap gap-2">
                        {candidate.languages.map((language) => {
                          const key = `${candidate.id}:${language.code}`;
                          return (
                            <Button
                              key={language.code}
                              type="button"
                              disabled={busy || subtitleDownloading !== "" || !workIdentity.trim() || !subtitleVideoPath.trim()}
                              onClick={async () => {
                                setSubtitleDownloading(key);
                                setSubtitleDownloadError("");
                                setSubtitleSubmitted(false);
                                try {
                                  await onSubtitleDownload({ number: workIdentity.trim(), root: subtitleRoot, video_path: subtitleVideoPath.trim(), candidate_id: candidate.id, language: language.code, ...(initialContext?.workId ? { work_context_id: initialContext.workId } : {}) });
                                  setSubtitleSubmitted(true);
                                } catch (error) {
                                  setSubtitleDownloadError(error instanceof Error ? error.message : "字幕下载未完成，请检查操作历史后重试。");
                                } finally {
                                  setSubtitleDownloading("");
                                }
                              }}
                            >
                              {subtitleDownloading === key ? "正在提交…" : `下载${language.label}`}
                            </Button>
                          );
                        })}
                      </div>
                    </li>
                  ))}
                </ul>
              </>
            ) : (
              <div className="empty compact" role="status">
                <h3>没有找到可直接下载的中文字幕</h3>
                <p>可以确认番号和文件路径后重新搜索。AVDA 只列出来源页已经提供的中文 SRT，不会在后台生成翻译。</p>
              </div>
            )}
            {subtitleResults.warnings?.map((warning, index) => <p className="mt-2 text-xs text-[#796025]" role="status" key={`${warning}-${index}`}>{warning}</p>)}
          </div>
        )}
      </section>

      <section className="operation-history" aria-labelledby="operation-history-title" hidden={composerOnly}>
        <div className="section-heading">
          <div>
            <h2 id="operation-history-title"><AppIcon className="section-title-icon" name="activity" size={19} />操作历史</h2>
            <p>独立操作在这里保留完整历史；流程步骤归属对应的候选，不会作为独立待办重复出现。</p>
          </div>
          <span className="muted">{items.length} 条</span>
        </div>
        {loading && !items.length ? (
          <div className="empty">正在读取操作记录…</div>
        ) : items.length ? (
          <ul className="operation-list">
            {items.map((operation) => (
              <li className="operation-card" key={operation.id} data-operation-id={operation.id}>
                <div className="operation-card-heading">
                  <div>
                    <strong>{kindLabel[operation.kind] || operation.kind}{operation.workflow_candidate_id ? " · 工作流步骤" : ""}</strong>
                    {operation.media_key && <span className="operation-key">{operation.media_key}</span>}
                  </div>
                  <div className="operation-card-actions">
                    {operation.workflow_candidate_id && <a className="operation-work-link" href={workflowCandidateHref(operation)}>查看所属流程候选</a>}
                    {operation.media_key && <a className="operation-work-link" href={operationWorkbenchHref(operation)}>打开作品工作台</a>}
                    <span key={operation.status} className={`operation-status operation-${operation.status} avda-state-change`}>
                      {operation.status === "running" && <AppIcon className="avda-status-spinner" name="refresh" size={14} />}
                      {statusLabel[operation.status] || operation.status}
                    </span>
                  </div>
                </div>
                <p className="operation-meta">
                  创建于 {formatDate(operation.created_at)} · 尝试 {operation.attempts}/{operation.max_attempts}
                  {operation.retry_of ? " · 手动重试" : ""}
                </p>
                {operation.error_message && (
                  <p className="error-text" role="status">{operation.error_message}</p>
                )}
                {operation.kind === "files.apply" && operation.progress && (
                  <div className="space-y-1 rounded-lg bg-[#fcf8f9] px-3 py-2 text-sm">
                    <div className="flex justify-between gap-3"><span>{progressPhase(operation.progress.phase)}{operation.progress.current_file ? ` · ${operation.progress.current_file}` : ""}</span><span>{operation.progress.bytes_total > 0 ? `${Math.min(100, Math.round(operation.progress.bytes_done * 100 / operation.progress.bytes_total))}%` : "处理中"}</span></div>
                    {operation.progress.bytes_total > 0 && <progress className="h-2 w-full accent-[#a34f68]" max={operation.progress.bytes_total} value={Math.min(operation.progress.bytes_done, operation.progress.bytes_total)} />}
                  </div>
                )}
                {detailErrors[operation.id] && <p className="error-text" role="alert">{detailErrors[operation.id]}</p>}
                <div className="operation-card-footer">
                  {(operation.status === "pending" || operation.status === "running") && <Button className="operation-cancel-button" disabled={busy} aria-busy={busy} onClick={() => void onCancel(operation.id).catch((error) => setDetailErrors((current) => ({ ...current, [operation.id]: error instanceof Error ? error.message : "中止请求失败，请刷新后查看状态。" })))}>{busy && <AppIcon className="avda-status-spinner" name="refresh" size={14} />}{busy ? "正在中止…" : "中止操作"}</Button>}
                  <a className="operation-detail-inline-link" href={operationWorkbenchHref(operation)}>查看处理详情与结果 →</a>
                  {operation.status !== "pending" && operation.status !== "running" && !operation.workflow_candidate_id && (operation.status === "needs_review" || operation.status === "failed") && <Button className="text-button" disabled={busy} onClick={() => void onSetInboxClosed(operation.id, !operation.inbox_closed_at).catch((cause) => setDetailErrors((current) => ({ ...current, [operation.id]: cause instanceof Error ? cause.message : "更新待办状态失败。" })))}>{operation.inbox_closed_at ? "重新加入待办" : "关闭待办"}</Button>}
                  {operation.inbox_closed_at && <span className="operation-inbox-closed-label">已关闭待办</span>}
                </div>
              </li>
            ))}
          </ul>
        ) : (
          <div className="empty">
            <h3>还没有作品操作记录</h3>
            <p>查询资料、生成整理预览或查找字幕后，结果和进度会显示在这里。</p>
          </div>
        )}
      </section>
    </div>
  );
}
