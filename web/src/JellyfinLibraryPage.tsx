import { useEffect, useMemo, useState } from "react";
import { request, type JellyfinLibrary, type JellyfinLibraryPage as JellyfinPageResponse, type JellyfinLibraryItem } from "./api";
import { Button } from "./ui";
import { AppIcon } from "./AppIcon";
import JellyfinCover from "./JellyfinCover";
import { identityFromFilename, type WorkContext } from "./workContext";

const pageSize = 48;
type LibraryKind = "Movie" | "Series";

function itemLabel(kind: LibraryKind) { return kind === "Movie" ? "电影" : "剧集"; }

export default function JellyfinLibraryPage({ onOpenWork }: { onOpenWork: (context: WorkContext) => void }) {
  const [libraries, setLibraries] = useState<JellyfinLibrary[]>([]);
  const [selectedLibrary, setSelectedLibrary] = useState("");
  const [kind, setKind] = useState<LibraryKind>("Movie");
  const [items, setItems] = useState<JellyfinLibraryItem[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(0);
  const [librariesLoading, setLibrariesLoading] = useState(true);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [refreshKey, setRefreshKey] = useState(0);

  useEffect(() => {
    let active = true;
    setLibrariesLoading(true);
    setError("");
    void request<{ items: JellyfinLibrary[] }>("/integrations/jellyfin/libraries").then((result) => {
      if (!active) return;
      const next = (Array.isArray(result.items) ? result.items : []).filter((library) =>
        !library.collection_type || ["movies", "tvshows"].includes(library.collection_type.toLowerCase()),
      );
      const chosen = next.find((library) => library.id === selectedLibrary) || next[0];
      setLibraries(next);
      setSelectedLibrary(chosen?.id || "");
      if (chosen?.collection_type?.toLowerCase() === "tvshows") setKind("Series");
      else if (chosen?.collection_type?.toLowerCase() === "movies") setKind("Movie");
    }).catch((cause: unknown) => {
      if (active) setError(cause instanceof Error ? cause.message : "媒体库暂时无法读取，请重试。");
    }).finally(() => { if (active) setLibrariesLoading(false); });
    return () => { active = false; };
  }, [refreshKey]);

  useEffect(() => {
    if (!selectedLibrary) { setItems([]); setTotal(0); return; }
    let active = true;
    const controller = new AbortController();
    setLoading(true);
    setError("");
    const query = new URLSearchParams({ type: kind, start: String(page * pageSize), limit: String(pageSize) });
    void request<JellyfinPageResponse>(`/integrations/jellyfin/libraries/${encodeURIComponent(selectedLibrary)}/items?${query}`, { signal: controller.signal }).then((result) => {
      if (!active) return;
      setItems(Array.isArray(result.items) ? result.items : []);
      setTotal(Number.isFinite(result.total) ? result.total : 0);
    }).catch((cause: unknown) => {
      if (active && !controller.signal.aborted) setError(cause instanceof Error ? cause.message : "媒体条目暂时无法读取，请重试。");
    }).finally(() => { if (active) setLoading(false); });
    return () => { active = false; controller.abort(); };
  }, [kind, page, refreshKey, selectedLibrary]);

  const currentLibrary = libraries.find((library) => library.id === selectedLibrary);
  const pages = Math.max(1, Math.ceil(total / pageSize));
  const range = useMemo(() => total === 0 ? "尚无条目" : `${page * pageSize + 1}–${Math.min((page + 1) * pageSize, total)} / ${total}`, [page, total]);
  const chooseLibrary = (id: string) => {
    setSelectedLibrary(id);
    const selected = libraries.find((library) => library.id === id);
    if (selected?.collection_type?.toLowerCase() === "tvshows") setKind("Series");
    else if (selected?.collection_type?.toLowerCase() === "movies") setKind("Movie");
    setPage(0);
  };
  const chooseKind = (next: LibraryKind) => { setKind(next); setPage(0); };

  return <section className="jellyfin-library-page" aria-labelledby="jellyfin-library-title">
    <header className="page-header jellyfin-library-header">
      <div>
        <h1 id="jellyfin-library-title"><AppIcon className="page-title-icon" name="server" size={27} />媒体服务器库</h1>
        <p>浏览 Jellyfin 或 Emby 中的影片与剧集。服务器文件与 NFO 可在媒体目录中查看。</p>
      </div>
      <Button type="button" className="text-button icon-button-label" disabled={librariesLoading || loading} onClick={() => setRefreshKey((value) => value + 1)}><AppIcon name="refresh" size={16} />{librariesLoading || loading ? "读取中…" : "重新读取"}</Button>
    </header>

    {librariesLoading ? <div className="jellyfin-library-state" role="status" aria-busy="true">正在读取媒体库…</div> : error && !currentLibrary ? <div className="jellyfin-library-state" role="alert"><p>{error}</p><a href="#/settings/integrations">检查媒体服务器设置</a><Button type="button" className="text-button" onClick={() => setRefreshKey((value) => value + 1)}>重试</Button></div> : libraries.length === 0 ? <div className="jellyfin-library-state"><h2>没有可浏览的媒体库</h2><p>媒体服务器可以连接，但当前没有可浏览的媒体库。请检查媒体库筛选是否包含了服务器上的媒体库。</p><a href="#/settings/integrations">检查媒体服务器设置</a></div> : <>
      <nav className="jellyfin-library-collections" aria-label="选择媒体库">
        {libraries.map((library) => <button type="button" className="text-button" key={library.id} aria-current={selectedLibrary === library.id ? "page" : undefined} onClick={() => chooseLibrary(library.id)}><AppIcon name="server" size={16} />{[library.server_name, library.name].filter(Boolean).join(" · ")}</button>)}
      </nav>

      <div className="jellyfin-library-tools">
        <div className="jellyfin-library-types" role="tablist" aria-label="媒体类型">
          {(["Movie", "Series"] as const).map((value) => <button type="button" role="tab" aria-selected={kind === value} key={value} onClick={() => chooseKind(value)}><AppIcon name={value === "Movie" ? "film" : "tv"} size={16} />{itemLabel(value)}</button>)}
        </div>
        <p>{currentLibrary?.name} · {itemLabel(kind)} · {range}</p>
      </div>

      {error && <div className="jellyfin-library-error" role="alert"><span>{error}</span><Button type="button" className="text-button" onClick={() => setRefreshKey((value) => value + 1)}>重试</Button></div>}
      {loading && !items.length ? <div className="jellyfin-library-state" role="status" aria-busy="true">正在读取{itemLabel(kind)}…</div> : items.length ? <>
        <div className="jellyfin-library-gallery" aria-busy={loading}>
          {items.map((item) => <article className="jellyfin-library-item" key={item.id}>
            <JellyfinCover itemId={item.id} title={item.name} className="jellyfin-library-poster" />
            <div className="jellyfin-library-item-copy">
              <h2 title={item.name}>{item.url ? <a className="jellyfin-library-title-link" href={item.url} target="_blank" rel="noopener noreferrer" referrerPolicy="no-referrer">{item.name}</a> : item.name}</h2>
              <span>{[item.production_year, item.type === "Series" ? "剧集" : "电影"].filter(Boolean).join(" · ")}</span>
              <button className="jellyfin-workbench-link" type="button" onClick={() => onOpenWork({ source: "jellyfin", sourceId: item.id, title: item.name, identity: identityFromFilename(item.name) || undefined })}><AppIcon name="wrench" size={15} />在 AVDA 中处理</button>
              {!item.url && <span className="jellyfin-library-link-unavailable">媒体条目跳转链接不可用</span>}
            </div>
          </article>)}
        </div>
        <nav className="jellyfin-library-pagination" aria-label="媒体库分页">
          <Button type="button" className="text-button" disabled={page === 0 || loading} onClick={() => setPage((value) => Math.max(0, value - 1))}>上一页</Button>
          <span>第 {page + 1} / {pages} 页</span>
          <Button type="button" className="text-button" disabled={page + 1 >= pages || loading} onClick={() => setPage((value) => Math.min(pages - 1, value + 1))}>下一页</Button>
        </nav>
      </> : <div className="jellyfin-library-state"><h2>这个媒体库还没有{itemLabel(kind)}</h2><p>尝试切换到{kind === "Movie" ? "剧集" : "电影"}，或在 Jellyfin 中检查媒体库内容。</p></div>}
    </>}
  </section>;
}
