import { useEffect, useMemo, useRef, useState } from "react";
import { AppIcon } from "./AppIcon";
import { request, requestBlob, type ActorWorks, type MediaCatalog, type MediaCatalogItem } from "./api";
import { Button, Input } from "./ui";
import type { WorkContext } from "./workContext";

let cachedCatalog: MediaCatalog | null = null;
if (typeof window !== "undefined") {
  window.addEventListener("avda:catalog-invalidate", () => {
    cachedCatalog = null;
  });
}

function useCatalog() {
  const [catalog, setCatalog] = useState<MediaCatalog | null>(cachedCatalog);
  const [loading, setLoading] = useState(cachedCatalog === null);
  const [error, setError] = useState("");
  const [reload, setReload] = useState(0);
  useEffect(() => {
    let active = true;
    if (reload === 0 && cachedCatalog) { setCatalog(cachedCatalog); setLoading(false); return () => { active = false; }; }
    setLoading(true); setError("");
    void request<MediaCatalog>("/media/catalog").then((value) => { cachedCatalog = value; if (active) setCatalog(value); })
      .catch((cause) => { if (active) setError(cause instanceof Error ? cause.message : "读取媒体目录失败"); })
      .finally(() => { if (active) setLoading(false); });
    return () => { active = false; };
  }, [reload]);
  return { catalog, loading, error, refresh: () => setReload((value) => value + 1) };
}

function uniqueWorks(items: MediaCatalogItem[]) {
  const seen = new Set<string>();
  return items.filter((item) => {
    const number = (item.number || "").replace(/[\s-]+/g, "").toUpperCase();
    const key = number ? `${item.root || "source"}:${number}` : item.id;
    if (seen.has(key)) return false;
    seen.add(key); return true;
  });
}

function CatalogCover({ item, compact = false }: { item: MediaCatalogItem; compact?: boolean }) {
  const frame = useRef<HTMLDivElement>(null);
  const [visible, setVisible] = useState(false);
  const [url, setUrl] = useState("");
  useEffect(() => {
    const node = frame.current;
    if (!node || (!item.cover_path && !item.cover_url)) return;
    if (!("IntersectionObserver" in window)) { setVisible(true); return; }
    const observer = new IntersectionObserver((entries) => {
      if (entries.some((entry) => entry.isIntersecting)) { setVisible(true); observer.disconnect(); }
    }, { rootMargin: "160px" });
    observer.observe(node);
    return () => observer.disconnect();
  }, [item.cover_path, item.cover_url]);
  useEffect(() => {
    if (!visible || (!item.cover_path && !item.cover_url)) return;
    let active = true; let objectURL = "";
    const query = item.cover_path && item.root ? new URLSearchParams({ root: item.root, path: item.cover_path }) : null;
    const imagePath = item.source === "jellyfin" && item.source_id ? `/integrations/media-server/items/${encodeURIComponent(item.source_id)}/image` : query ? `/media/image?${query}` : "/media/image-preview";
    const options = item.cover_url && item.source !== "jellyfin" && !query ? { method: "POST", body: JSON.stringify({ url: item.cover_url }) } : {};
    void requestBlob(imagePath, options).then((blob) => {
      if (!active) return;
      objectURL = URL.createObjectURL(blob); setUrl(objectURL);
    }).catch(() => {});
    return () => { active = false; if (objectURL) URL.revokeObjectURL(objectURL); };
  }, [item.cover_path, item.cover_url, item.root, item.source, item.source_id, visible]);
  return <div className={`catalog-cover${compact ? " is-compact" : ""}`} ref={frame}>{url ? <img src={url} alt="" loading="lazy" /> : <span aria-hidden="true"><AppIcon name="film" size={compact ? 17 : 22} /></span>}</div>;
}

function openItem(item: MediaCatalogItem, onOpenWork: (context: WorkContext) => void) {
  onOpenWork({
    identity: item.number || undefined,
    title: item.title,
    coverUrl: item.cover_url,
    releaseDate: item.date,
    sourceURL: item.source_url,
    root: item.root,
    path: item.path,
    pathKind: item.path ? "video" : undefined,
    source: item.is_local && item.root && item.path ? "local" : item.source,
    sourceId: item.source_id,
  });
}

function CatalogSources({ sources, onRefresh }: { sources: MediaCatalog["sources"]; onRefresh: () => void }) {
  if (!sources.length) return null;
  const statusLabel: Record<string, string> = { ok: "已读取", partial: "部分读取", limited: "有数量上限", error: "暂不可用", lookup_only: "番号查询" };
  return <section className="catalog-sources" aria-label="目录数据来源"><span className="catalog-sources-title">数据来源</span>{sources.map((source) => <span className={`catalog-source status-${source.status}`} key={source.id} title={source.detail || source.name}><strong>{source.name}</strong><small>{statusLabel[source.status] || source.status}{source.count ? ` · ${source.count}` : ""}</small></span>)}<button className="catalog-refresh" type="button" onClick={onRefresh}>刷新来源</button></section>;
}

function localStatus(item: MediaCatalogItem) { return item.is_local ? "本地" : (item.sources || []).includes("jellyfin") ? "Jellyfin" : item.local_known ? "未收录" : "未确认"; }

function CatalogStatus({ loading, error, count, truncated, onRefresh }: { loading: boolean; error: string; count: number; truncated?: boolean; onRefresh: () => void }) {
  if (loading) return <p className="catalog-state" role="status">正在读取已配置的媒体目录…</p>;
  if (error) return <div className="catalog-state is-error" role="alert"><span>{error}</span><Button type="button" onClick={onRefresh}>重试</Button></div>;
  if (count === 0) return <section className="catalog-empty"><h2>当前来源还没有可浏览的作品</h2><p>连接 Jellyfin、同步 Notion/追更记录，或在没有可分页目录 API 时配置本地媒体目录。</p><a href="#/settings">检查服务与目录设置 <span aria-hidden="true">↗</span></a></section>;
  return truncated ? <p className="catalog-truncated" role="status">目录较大，当前展示前 20,000 部作品。可先用番号前缀或厂商缩小范围。</p> : null;
}

export function ActorBrowsePage({ onOpenWork, selectedActor = "" }: { onOpenWork: (context: WorkContext) => void; selectedActor?: string }) {
  const { catalog, loading, error, refresh } = useCatalog();
  const [query, setQuery] = useState("");
  const [javdbWorks, setJavdbWorks] = useState<ActorWorks | null>(null);
  const [javdbLoading, setJavdbLoading] = useState(false);
  const [javdbError, setJavdbError] = useState("");
  const [javdbReload, setJavdbReload] = useState(0);
  const forceJavdbRefresh = useRef("");
  const loadedActor = useRef("");
  const items = useMemo(() => uniqueWorks(catalog?.items || []), [catalog]);
  const byActor = useMemo(() => {
    const map = new Map<string, MediaCatalogItem[]>();
    for (const item of items) for (const raw of item.actors || []) {
      const name = raw.trim(); if (!name) continue;
      const works = map.get(name) || [];
      if (!works.some((work) => work.id === item.id)) works.push(item);
      map.set(name, works);
    }
    return [...map.entries()].map(([name, works]) => ({ name, works: works.sort((a, b) => (b.date || "").localeCompare(a.date || "")) }))
      .sort((a, b) => a.name.localeCompare(b.name, "zh-CN"));
  }, [items]);
  const selected = byActor.find((actor) => actor.name === selectedActor);
  useEffect(() => {
    if (!selectedActor) { setJavdbWorks(null); setJavdbError(""); return; }
    if (loadedActor.current !== selectedActor) { setJavdbWorks(null); loadedActor.current = selectedActor; }
    let active = true;
    setJavdbLoading(true); setJavdbError("");
    const query = new URLSearchParams({ name: selectedActor });
    if (forceJavdbRefresh.current === selectedActor) { query.set("refresh", "1"); forceJavdbRefresh.current = ""; }
    void request<ActorWorks>(`/media/actor-works?${query}`).then((value) => { if (active) setJavdbWorks(value); })
      .catch((error) => { if (active) setJavdbError(error instanceof Error ? error.message : "读取 JavDB 作品失败"); })
      .finally(() => { if (active) setJavdbLoading(false); });
    return () => { active = false; };
  }, [selectedActor, javdbReload]);
  const actorWorks = useMemo(() => {
    if (!selected) return [];
    const byNumber = new Map<string, MediaCatalogItem>();
    for (const item of selected.works) {
      const key = (item.number || "").replace(/[\s-]+/g, "").toUpperCase();
      byNumber.set(key || item.id, item);
    }
    for (const hit of javdbWorks?.items || []) {
      const key = (hit.number || "").replace(/[\s-]+/g, "").toUpperCase();
      const existing = byNumber.get(key);
      if (existing) {
        byNumber.set(key, { ...existing, sources: [...new Set([...(existing.sources || []), "javdb"])] });
        continue;
      }
      byNumber.set(key || `javdb:${hit.video_id}`, {
        id: `javdb:${hit.video_id}`, source: "javdb", source_id: hit.video_id, source_url: hit.url,
        sources: ["javdb"], is_local: false, local_known: catalog?.local_known || false,
        number: hit.number, title: hit.title, actors: hit.actors?.length ? hit.actors : [selected.name],
        date: hit.release_date, cover_url: hit.thumbnail,
      });
    }
    return [...byNumber.values()].sort((a, b) => (b.date || "").localeCompare(a.date || ""));
  }, [selected, javdbWorks, catalog?.local_known]);
  const visible = byActor.filter((actor) => actor.name.toLocaleLowerCase().includes(query.trim().toLocaleLowerCase()));
  const openActor = (name: string) => { window.location.hash = `/actors?actor=${encodeURIComponent(name)}`; };
  return <>
    <header className="page-header catalog-page-header actor-page-header">
      <div><div className="catalog-kicker">AVDA · 作品资料聚合</div><h1><AppIcon className="page-title-icon" name="user" size={27} />演员</h1><p>聚合已接入来源的演员与作品，并标出本地或 Jellyfin 馆藏状态。</p></div>
      <div className="catalog-page-count"><strong>{loading ? "—" : byActor.length}</strong><span>位演员</span></div>
    </header>
    {catalog && <CatalogSources sources={catalog.sources} onRefresh={refresh} />}
    <CatalogStatus loading={loading} error={error} count={items.length} truncated={catalog?.truncated} onRefresh={refresh} />
    {!loading && !error && items.length > 0 && (selected ? <section className="actor-detail-view">
      <button type="button" className="catalog-back-link" onClick={() => { window.location.hash = "/actors"; }}><span aria-hidden="true">←</span> 返回演员列表</button>
      <div className="actor-detail-heading"><span className="actor-monogram">{selected.name.slice(0, 1)}</span><div><h2>{selected.name}</h2><p>{actorWorks.length} 部可用来源作品 · {selected.works.filter((item) => item.is_local).length} 部本地馆藏</p></div></div>
      <div className="catalog-sources actor-source-status"><span className={`catalog-source status-${javdbWorks?.status === "stale" ? "partial" : javdbWorks ? "ok" : javdbError ? "error" : "lookup_only"}`}><strong>JavDB</strong><small>{javdbLoading ? "读取中…" : javdbWorks ? `${javdbWorks.status === "cached" ? "缓存" : javdbWorks.status === "stale" ? "旧缓存" : "已更新"}${javdbWorks.cached_at ? ` · ${new Date(javdbWorks.cached_at).toLocaleString()}` : ""}` : javdbError || "尚未读取"}</small></span><button className="catalog-refresh" type="button" onClick={() => { forceJavdbRefresh.current = selectedActor; setJavdbReload((value) => value + 1); }} disabled={javdbLoading}>刷新 JavDB</button></div>
      {javdbLoading && !javdbWorks && <p className="catalog-state">正在读取 JavDB 演员作品列表…</p>}
      {javdbError && !javdbWorks && <p className="catalog-state is-error" role="alert">{javdbError}</p>}
      {javdbWorks?.error && <p className="catalog-truncated" role="status">{javdbWorks.error}，当前显示缓存内容。</p>}
      <div className="catalog-work-grid">{actorWorks.map((item) => <button type="button" className="catalog-work-card" key={item.id} onClick={() => openItem(item, onOpenWork)}><CatalogCover item={item} /><span className="catalog-work-copy"><strong>{item.number || "番号未识别"}</strong><span>{item.title}</span><small>{item.maker || item.root_label || (item.sources || []).join(" · ")}</small><small className={item.is_local ? "catalog-local-present" : "catalog-local-absent"}>{localStatus(item)}</small></span></button>)}</div>
    </section> : <section className="actor-index" aria-label="演员索引">
      <div className="catalog-toolbar"><label className="catalog-search-field"><span className="sr-only">筛选演员</span><AppIcon name="search" size={17} /><Input value={query} onChange={(event) => setQuery(event.target.value)} placeholder="按演员姓名筛选" /></label><span className="catalog-result-count">{visible.length} 位演员 · {items.length} 部作品</span></div>
      {visible.length ? <div className="actor-index-list">{visible.map(({ name, works }) => <button type="button" className="actor-index-row" key={name} onClick={() => openActor(name)}><span className="actor-monogram">{name.slice(0, 1)}</span><strong>{name}</strong><span className="actor-work-count">{works.length} 部作品</span><span className="actor-work-samples">{works.slice(0, 3).map((work) => work.number || work.title).join("　·　")}</span><span className="actor-row-arrow" aria-hidden="true">↗</span></button>)}</div> : <p className="catalog-state">没有匹配的演员资料。演员名来自本地 NFO。</p>}
    </section>)}
  </>;
}

export function WorkIndexPage({ onOpenWork }: { onOpenWork: (context: WorkContext) => void }) {
  const { catalog, loading, error, refresh } = useCatalog();
  const [prefix, setPrefix] = useState("");
  const [maker, setMaker] = useState("");
  const [query, setQuery] = useState("");
  const items = useMemo(() => uniqueWorks(catalog?.items || []), [catalog]);
  const makers = useMemo(() => [...new Set(items.map((item) => item.maker?.trim()).filter((value): value is string => Boolean(value)))].sort((a, b) => a.localeCompare(b, "zh-CN")), [items]);
  const filtered = useMemo(() => {
    const p = prefix.trim().replace(/[\s-]+/g, "").toLocaleUpperCase();
    const q = query.trim().toLocaleLowerCase();
    return items.filter((item) => (!p || (item.number || "").replace(/[\s-]+/g, "").toLocaleUpperCase().startsWith(p)) && (!maker || item.maker === maker) && (!q || `${item.number || ""} ${item.title} ${(item.actors || []).join(" ")}`.toLocaleLowerCase().includes(q)));
  }, [items, prefix, maker, query]);
  return <>
    <header className="page-header catalog-page-header work-index-header"><div><div className="catalog-kicker">AVDA · 作品资料聚合</div><h1><AppIcon className="page-title-icon" name="film" size={27} />作品索引</h1><p>汇总可分页读取的来源，按番号前缀或厂商筛选，并查看本地馆藏状态。</p></div><div className="catalog-page-count"><strong>{loading ? "—" : filtered.length}</strong><span>部作品</span></div></header>
    {catalog && <CatalogSources sources={catalog.sources} onRefresh={refresh} />}
    <CatalogStatus loading={loading} error={error} count={items.length} truncated={catalog?.truncated} onRefresh={refresh} />
    {!loading && !error && items.length > 0 && <section className="work-index">
      <div className="work-index-filters"><label className="field">番号前缀<Input value={prefix} onChange={(event) => setPrefix(event.target.value)} placeholder="例如 ABP、FC2-PPV" /></label><label className="field">厂商<select value={maker} onChange={(event) => setMaker(event.target.value)}><option value="">所有厂商</option>{makers.map((value) => <option key={value} value={value}>{value}</option>)}</select></label><label className="field work-index-query">作品或演员<Input value={query} onChange={(event) => setQuery(event.target.value)} placeholder="搜索当前索引" /></label><button type="button" className="catalog-reset" onClick={() => { setPrefix(""); setMaker(""); setQuery(""); }} disabled={!prefix && !maker && !query}>清除筛选</button></div>
      <div className="work-index-summary"><span>筛选结果</span><strong>{filtered.length}</strong><span>部 / {items.length} 部已索引</span></div>
      {filtered.length ? <div className="work-index-list">{filtered.map((item) => <button type="button" key={item.id} className="work-index-row" onClick={() => openItem(item, onOpenWork)}><CatalogCover item={item} compact /><span className="work-index-number">{item.number || "番号未识别"}</span><span className="work-index-title">{item.title}</span><span className="work-index-maker">{item.maker || "—"}</span><span className="work-index-actors">{(item.actors || []).join("、") || "—"}</span><span className={`work-index-local${item.is_local ? " is-present" : ""}`}>{localStatus(item)}</span><span className="work-index-open" aria-hidden="true">↗</span></button>)}</div> : <p className="catalog-state">没有符合条件的作品。</p>}
    </section>}
  </>;
}
