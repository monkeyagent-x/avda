import { useEffect, useMemo, useState } from "react";
import { request } from "./api";
import PreviewDialog from "./PreviewDialog";
import { Button } from "./ui";

interface MagnetSourceRef {
  id: string;
  label: string;
}

interface MagnetHit {
  id: string;
  title: string;
  magnet: string;
  info_hash: string;
  size?: string;
  seeders?: number;
  published?: string;
  page_url?: string;
  origin?: string;
  sources: MagnetSourceRef[];
}

interface MagnetSourceStatus {
  id: string;
  label: string;
  status: "ok" | "empty" | "error" | string;
  count: number;
  error?: string;
}

interface MagnetSearchResult {
  query?: string;
  number?: string;
  items: MagnetHit[];
  sources: MagnetSourceStatus[];
}

function safeMagnet(value: string) {
  const magnet = value.trim();
  if (!magnet.startsWith("magnet:?xt=urn:btih:") || /[\s"'<>]/.test(magnet)) return "";
  return magnet;
}

function shortDate(value?: string) {
  if (!value) return "";
  const date = new Date(value);
  return Number.isNaN(date.valueOf()) ? "" : date.toLocaleString("zh-CN", { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit" });
}

function sourceSummary(source: MagnetSourceStatus) {
  if (source.status === "ok") return `${source.count} 条`;
  if (source.status === "empty") return "没有匹配";
  return source.error || "暂时无法读取";
}

export function MagnetSearchResults({
  identity,
  active,
  requestVersion = 0,
  onCountChange,
  compact = false,
}: {
  identity: string;
  active: boolean;
  requestVersion?: number;
  onCountChange?: (count: number | null) => void;
  compact?: boolean;
}) {
  const [result, setResult] = useState<MagnetSearchResult | null>(null);
  const [loadedKey, setLoadedKey] = useState("");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [reload, setReload] = useState(0);
  const [sourceFilter, setSourceFilter] = useState("all");
  const [expanded, setExpanded] = useState(false);
  const [copied, setCopied] = useState("");
  const [copyError, setCopyError] = useState("");
  const cacheKey = `${identity}\n${requestVersion}\n${reload}`;

  useEffect(() => {
    setResult(null);
    setLoadedKey("");
    setError("");
    setCopied("");
    setCopyError("");
    setSourceFilter("all");
    setExpanded(false);
  }, [identity]);

  useEffect(() => setExpanded(false), [identity, sourceFilter, requestVersion, reload]);

  useEffect(() => {
    if (!active || !identity || loadedKey === cacheKey) return;
    const controller = new AbortController();
    setLoading(true);
    setError("");
    setCopied("");
    setCopyError("");
    void request<MagnetSearchResult>("/magnets/search", {
      method: "POST",
      body: JSON.stringify({ query: identity }),
      signal: controller.signal,
    }).then((next) => {
      setResult(next);
      setLoadedKey(cacheKey);
      setSourceFilter("all");
    }).catch((loadError) => {
      if (!controller.signal.aborted) {
        setResult(null);
        setError(loadError instanceof Error ? loadError.message : "磁力搜索没有完成");
      }
    }).finally(() => {
      if (!controller.signal.aborted) setLoading(false);
    });
    return () => controller.abort();
  }, [active, identity, cacheKey, loadedKey]);

  const ready = Boolean(identity) && result !== null && loadedKey === cacheKey;
  const pending = Boolean(active && identity && !ready && !error);
  const items = ready ? result?.items || [] : [];
  const visible = useMemo(() => {
    if (sourceFilter === "all") return items;
    return items.filter((item) => item.sources?.some((source) => source.id === sourceFilter));
  }, [items, sourceFilter]);
  const filters = useMemo(() => {
    const seen = new Map<string, string>();
    for (const item of items) {
      for (const source of item.sources || []) seen.set(source.id, source.label);
    }
    return [...seen];
  }, [items]);
  const shownItems = compact && !expanded ? visible.slice(0, 10) : visible;
  const hiddenCount = Math.max(0, visible.length - shownItems.length);
  const count = ready ? items.length : null;

  useEffect(() => onCountChange?.(count), [count, onCountChange]);

  async function copyMagnet(id: string, magnet: string) {
    try {
      await navigator.clipboard.writeText(magnet);
      setCopied(id);
      setCopyError("");
    } catch {
      setCopied("");
      setCopyError("无法写入剪贴板，可以选中磁力链接复制。");
    }
  }

  return (
    <div className="magnet-search-panel" aria-live="polite" aria-busy={pending || loading}>
      <div className="magnet-dialog-toolbar">
        <p>{pending || loading ? "正在读取…" : error ? "这次没有读到结果。" : count === null ? "尚未读取。" : `${count} 条`}</p>
        <Button type="button" className="text-button" disabled={!active || !identity || loading || pending} onClick={() => { setError(""); setReload((value) => value + 1); }}>重新查询</Button>
      </div>
      {pending || loading ? <p className="work-item-state" role="status" aria-busy="true">正在查询 BT4G 与 Sukebei…</p>
        : error ? <div className="work-item-error" role="alert"><span>{error}</span><Button type="button" onClick={() => { setError(""); setReload((value) => value + 1); }}>重试</Button></div>
          : ready ? <>
            <div className="work-item-magnet-overview">
              <ul className="work-item-magnet-sources">
                {(result?.sources || []).map((source) => (
                  <li key={source.id} data-status={source.status}><strong>{source.label}</strong><span>{sourceSummary(source)}</span></li>
                ))}
              </ul>
              {items.length > 0 && filters.length > 1 && (
                <div className="work-item-magnet-filters" role="group" aria-label="按来源筛选">
                  <button type="button" className="text-button" aria-pressed={sourceFilter === "all"} onClick={() => setSourceFilter("all")}>全部</button>
                  {filters.map(([id, label]) => <button key={id} type="button" className="text-button" aria-pressed={sourceFilter === id} onClick={() => setSourceFilter(id)}>{label}</button>)}
                </div>
              )}
            </div>
            {copyError && <p className="work-item-error" role="alert">{copyError}</p>}
            {visible.length ? <>
              <ul className={`work-item-magnet-list${compact ? " is-compact" : ""}`}>
              {shownItems.map((item) => {
                const magnet = safeMagnet(item.magnet);
                const page = item.page_url?.startsWith("https://") ? item.page_url : "";
                return (
                  <li key={item.id}>
                    <div className="work-item-magnet-main">
                      <strong>{item.title}</strong>
                      <span className="num">{[item.sources?.map((source) => source.label).join(" · "), item.origin, item.size, item.seeders !== undefined ? `做种 ${item.seeders}` : "", shortDate(item.published)].filter(Boolean).join(" · ")}</span>
                    </div>
                    <div className="work-item-magnet-actions">
                      {magnet && <button type="button" className="work-item-inline-action" onClick={() => void copyMagnet(item.id, magnet)}>{copied === item.id ? "已复制" : "复制磁力"}</button>}
                      {magnet && <a className="work-item-inline-action" href={magnet} aria-label={`打开 ${item.title} 的磁力链接`}>打开磁力</a>}
                      {page && <a className="work-item-inline-action" href={page} target="_blank" rel="noreferrer">查看来源</a>}
                    </div>
                  </li>
                );
              })}
              </ul>
              {hiddenCount > 0 && <button type="button" className="work-item-magnet-more" onClick={() => setExpanded(true)}>显示剩余 {hiddenCount} 条</button>}
            </> : <p className="work-item-state">{items.length ? "这个来源没有可显示的磁力。" : "没有找到匹配的磁力。"}</p>}
          </> : <p className="work-item-state">输入番号或关键词后搜索磁力链接。</p>}
    </div>
  );
}

export default function MagnetLinks({ identity, open: controlledOpen, onClose }: {
  identity: string;
  open?: boolean;
  onClose?: () => void;
}) {
  const controlled = controlledOpen !== undefined;
  const [uncontrolledOpen, setUncontrolledOpen] = useState(false);
  const open = controlled ? controlledOpen : uncontrolledOpen;
  const [count, setCount] = useState<number | null>(null);
  const close = () => { if (controlled) onClose?.(); else setUncontrolledOpen(false); };

  useEffect(() => setCount(null), [identity]);

  return (
    <>
      {!controlled && (
        <section className="work-item-context-section work-item-magnet-summary" aria-labelledby="work-item-magnets-title">
          <div className="work-item-section-heading">
            <div>
              <h2 id="work-item-magnets-title">磁力链接</h2>
              <p>{!identity ? "补充作品编号后可以查询。" : count === null ? "来自 BT4G 与 Sukebei。" : `${count} 条。`}</p>
            </div>
            <Button type="button" className="text-button" disabled={!identity} aria-haspopup="dialog" onClick={() => setUncontrolledOpen(true)}>
              {count === null ? "查看磁力" : `查看 ${count} 条`}
            </Button>
          </div>
        </section>
      )}
      <PreviewDialog
        className="magnet-dialog"
        open={open && Boolean(identity)}
        title={identity ? `${identity} 的磁力` : "磁力链接"}
        description="BT4G 与 Sukebei 的公开索引。复制或打开链接即可。"
        onClose={close}
      >
        <MagnetSearchResults identity={identity} active={Boolean(open)} onCountChange={setCount} />
      </PreviewDialog>
    </>
  );
}
