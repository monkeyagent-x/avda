import { useEffect, useMemo, useState } from "react";
import {
  request,
  type Adapter,
  type Operation,
  type RescrapeBatchItem,
  type Settings,
} from "./api";
import { buildBatchApplySelection, isBatchItemApplyEligible, parseBatchSummary } from "./batchRescrape";
import { LibraryRescrapeDiffView, LibraryRescrapeReceiptView, parseRescrapePlan, parseRescrapeReceipt } from "./LibraryRescrapePanel";
import { Button, Checkbox, Input, Select } from "./ui";

const allAdapters: { id: Adapter; label: string }[] = [
  { id: "metatube", label: "MetaTube" },
  { id: "javdb", label: "JavDB" },
  { id: "dmm", label: "DMM/FANZA" },
  { id: "r18dev", label: "R18.dev" },
];

const batchItemStatusLabel: Record<string, string> = {
  pending: "等待处理",
  running: "处理中",
  succeeded: "预览通过",
  needs_review: "待核对",
  failed: "失败",
  skipped: "已跳过",
};

const batchApplyStatusLabel: Record<string, string> = {
  pending: "等待应用",
  running: "正在写入",
  saved: "已更新",
  unchanged: "无变化",
  failed: "应用失败",
  skipped: "已跳过",
};

export interface BatchWorkInput {
  target_path: string;
  number: string;
}

export function LibraryBatchRescrapeResultView({
  operation,
  batchItems,
  onApplySelected,
  onRetry,
  busy,
}: {
  operation: Operation;
  batchItems: RescrapeBatchItem[];
  onApplySelected?: (items: { target_path: string; plan_version: string }[]) => void;
  onRetry?: (operation: Operation) => void;
  busy?: boolean;
}) {
  const summary = parseBatchSummary(operation.result) || parseBatchSummary(operation.progress);
  const isPreview = operation.kind === "library.rescrape_batch_preview";
  const [expanded, setExpanded] = useState<Record<number, boolean>>({});
  const [selectedPaths, setSelectedPaths] = useState<Record<string, boolean>>({});

  const eligibleItems = useMemo(() => batchItems.filter(isBatchItemApplyEligible), [batchItems]);

  useEffect(() => {
    if (!isPreview) return;
    setSelectedPaths((current) => {
      const next: Record<string, boolean> = {};
      for (const item of eligibleItems) {
        next[item.target_path] = current[item.target_path] ?? true;
      }
      return next;
    });
  }, [eligibleItems, isPreview]);

  const chosenForApply = useMemo(
    () => buildBatchApplySelection(eligibleItems, selectedPaths),
    [eligibleItems, selectedPaths],
  );

  const toggleExpand = (itemIndex: number) => {
    setExpanded((current) => ({ ...current, [itemIndex]: !current[itemIndex] }));
  };

  return (
    <div className="rescrape-batch-result">
      {summary && (
        <div className="rescrape-batch-summary" role="status">
          <span>总计 <strong>{summary.total}</strong></span>
          <span className={summary.succeeded > 0 ? "is-succeeded" : undefined}>成功 <strong>{summary.succeeded}</strong></span>
          <span className={summary.needs_review > 0 ? "is-needs-review" : undefined}>待核对 <strong>{summary.needs_review}</strong></span>
          <span className={summary.failed > 0 ? "is-failed" : undefined}>失败 <strong>{summary.failed}</strong></span>
          <span>跳过 <strong>{summary.skipped}</strong></span>
          {(summary.pending > 0 || summary.running > 0) && (
            <span className="is-running">处理中 <strong>{summary.pending + summary.running}</strong></span>
          )}
          {typeof summary.saved === "number" && summary.saved > 0 && (
            <span className="is-succeeded">已更新 <strong>{summary.saved}</strong></span>
          )}
        </div>
      )}

      <ul className="rescrape-batch-list">
        {batchItems.map((item) => {
          const canSelect = isPreview && isBatchItemApplyEligible(item);
          const plan = parseRescrapePlan(item.preview_result);
          const receipt = parseRescrapeReceipt(item.apply_result);
          const isOpen = Boolean(expanded[item.item_index]);
          const statusBadge = isPreview
            ? (batchItemStatusLabel[item.status] || item.status)
            : (batchApplyStatusLabel[item.apply_status || item.status] || item.status);
          const reason = isPreview ? item.error_message : (item.apply_error_message || item.error_message);
          return (
            <li key={`${item.item_index}-${item.target_path}`} className="rescrape-batch-item">
              <div className="rescrape-batch-item-row">
                {isPreview && (
                  <Checkbox
                    checked={Boolean(canSelect && selectedPaths[item.target_path])}
                    disabled={!canSelect || busy}
                    aria-label={`选择应用 ${item.target_path}`}
                    onCheckedChange={(checked) => setSelectedPaths((current) => ({ ...current, [item.target_path]: checked }))}
                  />
                )}
                <div className="rescrape-batch-item-meta">
                  <strong>{item.number || "未识别番号"}</strong>
                  <code>{item.target_path}</code>
                  {reason && <p className="rescrape-batch-item-error">{reason}</p>}
                  {!!item.blockers?.length && <p className="rescrape-batch-item-error">阻断：{item.blockers.join("；")}</p>}
                </div>
                <div className="rescrape-batch-item-actions">
                  <span className={`rescrape-badge status-${item.status}`}>{statusBadge}</span>
                  {(plan || receipt) && (
                    <Button type="button" onClick={() => toggleExpand(item.item_index)}>
                      {isOpen ? "收起差异" : "查看差异"}
                    </Button>
                  )}
                </div>
              </div>
              {isOpen && (
                <div className="rescrape-batch-item-detail">
                  {receipt ? <LibraryRescrapeReceiptView receipt={receipt} /> : plan ? <LibraryRescrapeDiffView plan={plan} /> : null}
                </div>
              )}
            </li>
          );
        })}
      </ul>

      <div className="rescrape-actions">
        {isPreview && onApplySelected && (operation.status === "succeeded" || operation.status === "needs_review") && (
          <Button
            type="button"
            className="primary"
            disabled={busy || chosenForApply.length === 0}
            onClick={() => onApplySelected(chosenForApply)}
          >
            应用选中作品（{chosenForApply.length} / {eligibleItems.length}）
          </Button>
        )}
        {onRetry && (operation.status === "failed" || operation.status === "needs_review") && (
          <Button type="button" disabled={busy} onClick={() => onRetry(operation)}>
            重试未完成作品
          </Button>
        )}
      </div>
    </div>
  );
}

export function LibraryBatchRescrapePanel({
  initialItems,
  onClose,
  onApplied,
}: {
  initialItems: BatchWorkInput[];
  onClose: () => void;
  onApplied: () => void;
}) {
  const [items, setItems] = useState<BatchWorkInput[]>(initialItems);
  const [adapters, setAdapters] = useState<Adapter[]>(["metatube", "javdb", "dmm", "r18dev"]);
  const [includeNFO, setIncludeNFO] = useState(true);
  const [includePoster, setIncludePoster] = useState(true);
  const [includeCover, setIncludeCover] = useState(true);
  const [concurrency, setConcurrency] = useState("2");
  const [previewOp, setPreviewOp] = useState<Operation | null>(null);
  const [previewItems, setPreviewItems] = useState<RescrapeBatchItem[]>([]);
  const [applyOp, setApplyOp] = useState<Operation | null>(null);
  const [applyItems, setApplyItems] = useState<RescrapeBatchItem[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    setItems(initialItems);
  }, [initialItems]);

  useEffect(() => {
    let active = true;
    void request<Settings>("/settings").then((settings) => {
      if (!active || !settings.enabled_adapters?.length) return;
      setAdapters(settings.enabled_adapters);
    }).catch(() => {});
    return () => { active = false; };
  }, []);

  useEffect(() => {
    const activeOp = applyOp || previewOp;
    if (!activeOp || (activeOp.status !== "pending" && activeOp.status !== "running")) return;
    let cancelled = false;
    const timer = window.setInterval(() => {
      void request<{ operation: Operation; batch_items?: RescrapeBatchItem[] }>(`/operations/${activeOp.id}`).then((detail) => {
        if (cancelled) return;
        if (applyOp && detail.operation.id === applyOp.id) {
          setApplyOp(detail.operation);
          if (detail.batch_items) setApplyItems(detail.batch_items);
          if (detail.operation.status === "succeeded" || detail.operation.status === "needs_review") {
            onApplied();
          }
        } else if (previewOp && detail.operation.id === previewOp.id) {
          setPreviewOp(detail.operation);
          if (detail.batch_items) setPreviewItems(detail.batch_items);
        }
      }).catch(() => {});
    }, 800);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [applyOp, onApplied, previewOp]);

  const toggleAdapter = (id: Adapter, checked: boolean) => {
    setAdapters((current) => checked ? (current.includes(id) ? current : [...current, id]) : current.filter((item) => item !== id));
  };

  const startBatchPreview = async () => {
    setError("");
    if (items.length === 0) {
      setError("请至少选择一部作品。");
      return;
    }
    if (items.length > 500) {
      setError("单次批量重新刮削最多支持 500 部作品。");
      return;
    }
    if (adapters.length === 0) {
      setError("请至少选择一个元数据来源。");
      return;
    }
    if (!includeNFO && !includePoster && !includeCover) {
      setError("请至少选择一项要更新的文件（NFO、竖版海报或横版封面）。");
      return;
    }
    setBusy(true);
    setApplyOp(null);
    setApplyItems([]);
    try {
      const { operation } = await request<{ operation: Operation }>("/operations/library-rescrape-batch-preview", {
        method: "POST",
        body: JSON.stringify({
          root: "library",
          items,
          adapters,
          include_nfo: includeNFO,
          include_poster: includePoster,
          include_cover: includeCover,
          concurrency: Number(concurrency) || 2,
        }),
      });
      setPreviewOp(operation);
      const detail = await request<{ operation: Operation; batch_items?: RescrapeBatchItem[] }>(`/operations/${operation.id}`);
      setPreviewOp(detail.operation);
      setPreviewItems(detail.batch_items || []);
    } catch (err) {
      setError(err instanceof Error ? err.message : "发起批量预览失败");
    } finally {
      setBusy(false);
    }
  };

  const applySelected = async (selected: { target_path: string; plan_version: string }[]) => {
    if (!previewOp || selected.length === 0) return;
    setError("");
    setBusy(true);
    try {
      const { operation } = await request<{ operation: Operation }>(`/operations/${previewOp.id}/apply`, {
        method: "POST",
        body: JSON.stringify({ confirmed: true, items: selected }),
      });
      setApplyOp(operation);
      const detail = await request<{ operation: Operation; batch_items?: RescrapeBatchItem[] }>(`/operations/${operation.id}`);
      setApplyOp(detail.operation);
      setApplyItems(detail.batch_items || []);
      if (detail.operation.status === "succeeded" || detail.operation.status === "needs_review") {
        onApplied();
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "提交批量应用失败");
    } finally {
      setBusy(false);
    }
  };

  const retryOperation = async (operation: Operation) => {
    setError("");
    setBusy(true);
    try {
      const { operation: retried } = await request<{ operation: Operation }>(`/operations/${operation.id}/retry`, {
        method: "POST",
      });
      const detail = await request<{ operation: Operation; batch_items?: RescrapeBatchItem[] }>(`/operations/${retried.id}`);
      if (retried.kind === "library.rescrape_batch_apply") {
        setApplyOp(detail.operation);
        setApplyItems(detail.batch_items || []);
      } else {
        setPreviewOp(detail.operation);
        setPreviewItems(detail.batch_items || []);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "重试未完成作品失败");
    } finally {
      setBusy(false);
    }
  };

  return (
    <section className="rescrape-panel rescrape-batch-panel" aria-labelledby="batch-rescrape-title">
      <header className="rescrape-panel-head">
        <div>
          <h2 id="batch-rescrape-title">批量重新刮削媒体库（{items.length} 部作品）</h2>
          <p>按作品目录批量生成 NFO、海报与横版图差异预览；仅对预览通过且未冲突的作品写入，视频与 STRM 字节保持不变。</p>
        </div>
        <Button type="button" onClick={onClose}>关闭批量面板</Button>
      </header>

      <div className="rescrape-options-grid">
        <fieldset className="rescrape-fieldset">
          <legend>元数据来源</legend>
          <div className="rescrape-checks">
            {allAdapters.map((adapter) => (
              <label key={adapter.id} className="rescrape-check">
                <Checkbox
                  checked={adapters.includes(adapter.id)}
                  disabled={busy}
                  onCheckedChange={(checked) => toggleAdapter(adapter.id, checked)}
                />
                <span>{adapter.label}</span>
              </label>
            ))}
          </div>
        </fieldset>
        <fieldset className="rescrape-fieldset">
          <legend>更新文件与并发</legend>
          <div className="rescrape-checks">
            <label className="rescrape-check"><Checkbox checked={includeNFO} disabled={busy} onCheckedChange={setIncludeNFO} /><span>NFO</span></label>
            <label className="rescrape-check"><Checkbox checked={includePoster} disabled={busy} onCheckedChange={setIncludePoster} /><span>竖版海报</span></label>
            <label className="rescrape-check"><Checkbox checked={includeCover} disabled={busy} onCheckedChange={setIncludeCover} /><span>横版封面</span></label>
            <label className="field">
              并发数
              <Select
                label="并发数"
                value={concurrency}
                disabled={busy}
                onValueChange={setConcurrency}
                options={[
                  { value: "1", label: "1（保守）" },
                  { value: "2", label: "2（默认）" },
                  { value: "3", label: "3（较快）" },
                ]}
              />
            </label>
          </div>
        </fieldset>
      </div>

      {!previewOp && (
        <ul className="rescrape-batch-input-list">
          {items.map((item, index) => (
            <li key={item.target_path}>
              <code>{item.target_path}</code>
              <Input
                value={item.number}
                placeholder="作品编号"
                aria-label={`编号 ${item.target_path}`}
                onChange={(event) => {
                  const value = event.target.value;
                  setItems((current) => current.map((entry, idx) => idx === index ? { ...entry, number: value } : entry));
                }}
              />
            </li>
          ))}
        </ul>
      )}

      {error && <p className="operation-result-alert" role="alert">{error}</p>}

      <div className="rescrape-actions">
        <Button type="button" className="primary" disabled={busy} onClick={() => void startBatchPreview()}>
          {previewOp ? "重新生成批量预览" : "生成批量预览"}
        </Button>
      </div>

      {previewOp && (
        <div className="rescrape-batch-stage">
          <h3>批量预览进度 · {previewOp.status === "running" || previewOp.status === "pending" ? "处理中…" : previewOp.status === "succeeded" ? "全部通过" : "已完成（部分待核对/失败）"}</h3>
          <LibraryBatchRescrapeResultView
            operation={previewOp}
            batchItems={previewItems}
            onApplySelected={(selected) => void applySelected(selected)}
            onRetry={(op) => void retryOperation(op)}
            busy={busy}
          />
        </div>
      )}

      {applyOp && (
        <div className="rescrape-batch-stage">
          <h3>批量应用结果 · {applyOp.status === "running" || applyOp.status === "pending" ? "写入中…" : applyOp.status === "succeeded" ? "已完成" : "部分完成"}</h3>
          <LibraryBatchRescrapeResultView
            operation={applyOp}
            batchItems={applyItems}
            onRetry={(op) => void retryOperation(op)}
            busy={busy}
          />
        </div>
      )}
    </section>
  );
}
