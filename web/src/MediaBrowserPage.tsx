import { useEffect, useMemo, useRef, useState } from "react";
import { request, requestBlob, type Capabilities, type MediaDirectoryEntry, type MediaDirectoryListing, type MediaRoot, type NFOPreviewResponse, type STRMReferenceResponse } from "./api";
import { Button, Checkbox, Input } from "./ui";
import { AppIcon } from "./AppIcon";
import PreviewDialog from "./PreviewDialog";
import { transitionView } from "./motion";
import { identityFromFilename, type WorkContext } from "./workContext";
import { LibraryBatchRescrapePanel } from "./LibraryBatchRescrapePanel";

const rootLabel = (root: MediaRoot, capabilities: Capabilities | null) => root === "library"
  ? "媒体库文件目录"
  : `导入目录 · ${capabilities?.import_directories?.find((item) => item.id === root)?.label || "默认目录"}`;
const kindLabels: Record<MediaDirectoryEntry["kind"], string> = {
  directory: "目录", image: "图片", nfo: "NFO", video: "视频", subtitle: "字幕", strm: "网盘 STRM 索引", file: "文件",
};

function formatSize(size: number) {
  if (size < 1024) return `${size} B`;
  if (size < 1024 * 1024) return `${(size / 1024).toFixed(0)} KB`;
  return `${(size / (1024 * 1024)).toFixed(1)} MB`;
}

function mediaQuery(root: MediaRoot, path: string) {
  const query = new URLSearchParams({ root, path });
  return `?${query.toString()}`;
}

function MediaImageTile({ entry, root, onOpen, transitioning }: { entry: MediaDirectoryEntry; root: MediaRoot; onOpen: (src: string) => void; transitioning: boolean }) {
  const frameRef = useRef<HTMLDivElement>(null);
  const [visible, setVisible] = useState(false);
  const [src, setSrc] = useState("");
  const [status, setStatus] = useState<"idle" | "loading" | "ready" | "error">("idle");
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const frame = frameRef.current;
    if (!frame) return;
    if (!("IntersectionObserver" in window)) { setVisible(true); return; }
    const observer = new IntersectionObserver((entries) => {
      if (entries.some((item) => item.isIntersecting)) {
        setVisible(true);
        observer.disconnect();
      }
    }, { rootMargin: "180px" });
    observer.observe(frame);
    return () => observer.disconnect();
  }, []);
  useEffect(() => {
    if (!visible || !entry.previewable) return;
    const controller = new AbortController();
    let active = true;
    let objectURL = "";
    setStatus("loading");
    setSrc("");
    void requestBlob(`/media/image${mediaQuery(root, entry.path)}`, { signal: controller.signal }).then((blob) => {
      if (!active) return;
      objectURL = URL.createObjectURL(blob);
      setSrc(objectURL);
      setStatus("ready");
    }).catch(() => {
      if (active && !controller.signal.aborted) setStatus("error");
    });
    return () => {
      active = false;
      controller.abort();
      if (objectURL) URL.revokeObjectURL(objectURL);
    };
  }, [entry.path, entry.previewable, root, visible, attempt]);

  return (
    <article className="media-image-item" ref={frameRef}>
      <button
        type="button"
        className="media-image-frame"
        disabled={!entry.previewable || status === "idle" || status === "loading"}
        aria-label={status === "error" ? `重试读取图片 ${entry.name}` : `预览图片 ${entry.name}`}
        onClick={() => status === "error" ? setAttempt((value) => value + 1) : src && onOpen(src)}
      >
        {src ? <img src={src} loading="lazy" alt={entry.name} style={{ viewTransitionName: transitioning ? "avda-media-image" : "none" }} /> : <span>{!entry.previewable ? "超过图片预览大小限制" : status === "error" ? "图片读取失败 · 点击重试" : "正在读取图片…"}</span>}
      </button>
      <div className="media-image-caption"><strong title={entry.name}>{entry.name}</strong><span>{formatSize(entry.size)}</span></div>
    </article>
  );
}

export default function MediaBrowserPage({ capabilities, onOpenWork, initialRoot, initialPath }: { capabilities: Capabilities | null; onOpenWork: (context: WorkContext) => void; initialRoot?: MediaRoot; initialPath?: string }) {
  const roots = useMemo(() => [
    ...(capabilities?.import_root_configured ? capabilities.import_directories?.map((item) => item.id as MediaRoot) || ["import" as const] : []),
    ...(capabilities?.library_root_configured ? ["library" as const] : []),
  ], [capabilities?.import_directories, capabilities?.import_root_configured, capabilities?.library_root_configured]);
  const [rootChoice, setRootChoice] = useState<MediaRoot>(initialRoot || "import");
  const root = roots.includes(rootChoice) ? rootChoice : roots[0] || null;
  const [relativePath, setRelativePath] = useState(initialPath || "");
  const [directoryQuery, setDirectoryQuery] = useState("");
  const [listing, setListing] = useState<MediaDirectoryListing | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [refresh, setRefresh] = useState(0);
  const [selected, setSelected] = useState<{ entry: MediaDirectoryEntry; root: MediaRoot; imageSrc?: string } | null>(null);
  const [transitioningPath, setTransitioningPath] = useState("");
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewError, setPreviewError] = useState("");
  const [nfoContent, setNfoContent] = useState("");
  const [nfoEvidence, setNfoEvidence] = useState<NFOPreviewResponse["evidence"]>();
  const [strmReference, setStrmReference] = useState<STRMReferenceResponse | null>(null);
  const [previewAttempt, setPreviewAttempt] = useState(0);
  const [selectedDirs, setSelectedDirs] = useState<Record<string, boolean>>({});
  const [batchPanelOpen, setBatchPanelOpen] = useState(false);

  useEffect(() => {
    setRootChoice(initialRoot || "import");
    setRelativePath(initialPath || "");
    setDirectoryQuery("");
    setSelectedDirs({});
    setBatchPanelOpen(false);
  }, [initialRoot, initialPath]);

  useEffect(() => {
    setDirectoryQuery("");
    setSelectedDirs({});
    setBatchPanelOpen(false);
  }, [root, relativePath]);

  const openPath = (name: string, path: string, pathKind: MediaDirectoryEntry["kind"], focus?: WorkContext["focus"]) => {
    const parentParts = path.split("/").filter(Boolean).slice(0, -1);
    const identity = identityFromFilename(name) || identityFromFilename(parentParts[parentParts.length - 1] || "");
    onOpenWork({ identity: identity || undefined, title: name, root: root || undefined, path, pathKind, source: "local", ...(focus ? { focus } : {}) });
  };
  const openEntry = (entry: MediaDirectoryEntry) => openPath(entry.name, entry.path, entry.kind);
  const openCurrentDirectory = () => {
    const parts = relativePath.split("/").filter(Boolean);
    const name = parts[parts.length - 1];
    if (!root || !name) return;
    openPath(name, relativePath, "directory", root === "library" ? "metadata" : undefined);
  };

  useEffect(() => {
    if (!roots.includes(rootChoice) && roots.length) {
      setRootChoice(roots[0]);
      setRelativePath("");
    }
  }, [roots, rootChoice]);

  useEffect(() => {
    if (!root) { setListing(null); setLoading(false); return; }
    const controller = new AbortController();
    let active = true;
    setListing(null);
    setLoading(true);
    setError("");
    void request<MediaDirectoryListing>(`/media/directory${mediaQuery(root, relativePath)}`, { signal: controller.signal }).then((value) => {
      if (active) setListing(value);
    }).catch((loadError) => {
      if (active && !controller.signal.aborted) setError(loadError instanceof Error ? loadError.message : "媒体目录暂时无法读取，请重试。" );
    }).finally(() => { if (active) setLoading(false); });
    return () => { active = false; controller.abort(); };
  }, [root, relativePath, refresh]);

  useEffect(() => {
    if (!selected) { setNfoContent(""); setPreviewError(""); setPreviewLoading(false); return; }
    if (selected.entry.kind === "image") {
      setNfoContent("");
      setNfoEvidence(undefined);
      setStrmReference(null);
      setPreviewError("");
      setPreviewLoading(false);
      return;
    }
    const controller = new AbortController();
    let active = true;
    setPreviewLoading(true);
    setPreviewError("");
    setNfoContent("");
    setNfoEvidence(undefined);
    setStrmReference(null);
    const load = selected.entry.kind === "strm"
      ? request<STRMReferenceResponse>(`/media/strm${mediaQuery(selected.root, selected.entry.path)}`, { signal: controller.signal }).then((result) => {
        if (active) setStrmReference(result);
      })
      : request<NFOPreviewResponse>(`/media/nfo${mediaQuery(selected.root, selected.entry.path)}`, { signal: controller.signal }).then((result) => {
        if (active) { setNfoContent(result.content); setNfoEvidence(result.evidence); }
      });
    void load.catch((loadError) => {
      if (active && !controller.signal.aborted) setPreviewError(loadError instanceof Error ? loadError.message : "文件预览失败，请重试。" );
    }).finally(() => { if (active) setPreviewLoading(false); });
    return () => {
      active = false;
      controller.abort();
    };
  }, [selected, previewAttempt]);

  const normalizedDirectoryQuery = directoryQuery.trim().toLocaleLowerCase();
  const visibleEntries = normalizedDirectoryQuery
    ? (listing?.entries || []).filter((entry) => entry.name.toLocaleLowerCase().includes(normalizedDirectoryQuery))
    : listing?.entries || [];
  const visibleDirectories = visibleEntries.filter((entry) => entry.kind === "directory");
  const visibleImages = visibleEntries.filter((entry) => entry.kind === "image");
  const visibleNfos = visibleEntries.filter((entry) => entry.kind === "nfo");
  const visibleOtherFiles = visibleEntries.filter((entry) => !["directory", "image", "nfo"].includes(entry.kind));
  const selectedDirectoryEntries = root === "library" ? visibleDirectories.filter((entry) => selectedDirs[entry.path]) : [];
  const selectedBatchItems = selectedDirectoryEntries.map((entry) => ({
    target_path: entry.path,
    number: entry.identity?.number || identityFromFilename(entry.name) || "",
  }));
  const emptyDirectory = !!listing && listing.entries.length === 0;
  const noDirectoryMatches = !!listing && listing.entries.length > 0 && normalizedDirectoryQuery && visibleEntries.length === 0;
  const pathParts = relativePath.split("/").filter(Boolean);
  const goToParts = (depth: number) => setRelativePath(pathParts.slice(0, depth).join("/"));
  const openImagePreview = (entry: MediaDirectoryEntry, imageRoot: MediaRoot, imageSrc: string) => transitionView({
    scope: "media-image",
    before: () => setTransitioningPath(entry.path),
    update: () => setSelected({ entry, root: imageRoot, imageSrc }),
    fallback: () => { setSelected({ entry, root: imageRoot, imageSrc }); setTransitioningPath(""); },
    after: () => setTransitioningPath(""),
  });
  const closePreview = () => {
    if (!selected) return;
    if (selected.entry.kind !== "image") { setSelected(null); return; }
    const path = selected.entry.path;
    transitionView({
      scope: "media-image",
      before: () => setTransitioningPath(path),
      update: () => setSelected(null),
      fallback: () => { setSelected(null); setTransitioningPath(""); },
      after: () => setTransitioningPath(""),
    });
  };

  return (
    <section className="media-browser" aria-labelledby="media-browser-title">
      <header className="page-header media-browser-header">
        <div>
          <h1 id="media-browser-title"><AppIcon className="page-title-icon" name="folder" size={27} />媒体目录</h1>
          <p>浏览已配置目录中的封面、截图和 NFO 正文。只读查看，不会修改媒体文件。</p>
        </div>
        {capabilities?.library_root_configured && <a className="media-directory-audit-link" href="#/tasks?workflow_id=actor-directory-audit"><AppIcon name="user" size={16} />演员目录核对任务</a>}
      </header>

      {!capabilities ? (
        <div className="media-browser-state" role="status" aria-busy="true">正在读取服务器目录配置…</div>
      ) : roots.length === 0 ? (
        <div className="media-browser-state">
          <h2>尚未配置可浏览的媒体目录</h2>
          <p>在设置中配置导入目录或媒体库目录后，这里会显示目录图片和 NFO。</p>
          <a href="#/settings">前往目录设置</a>
        </div>
      ) : <>
        <div className="media-browser-toolbar">
          <fieldset className="media-root-picker">
            <legend>浏览范围</legend>
            <div role="group" aria-label="选择媒体根目录">
              {roots.map((option) => <Button key={option} type="button" aria-pressed={root === option} className={root === option ? "is-selected" : ""} onClick={() => { setRootChoice(option); setRelativePath(""); setSelected(null); }}>{rootLabel(option, capabilities)}</Button>)}
            </div>
          </fieldset>
          <label className="media-directory-filter field" htmlFor="media-directory-query">
            当前目录查找
            <span className="media-directory-filter-control">
              <AppIcon name="search" size={16} />
              <Input id="media-directory-query" type="search" value={directoryQuery} maxLength={200} onChange={(event) => setDirectoryQuery(event.target.value)} placeholder="文件名或子目录" />
              {directoryQuery && <Button className="text-button media-directory-filter-clear" type="button" aria-label="清除查找内容" onClick={() => setDirectoryQuery("")}>清除</Button>}
            </span>
          </label>
          <p>目录内容由 AVDA 服务器只读返回；符号链接不会展开。</p>
        </div>

        <nav className="media-breadcrumbs" aria-label="当前目录">
          <Button type="button" onClick={() => goToParts(0)}>{root ? rootLabel(root, capabilities) : "媒体目录"}</Button>
          {pathParts.map((part, index) => <span className="media-breadcrumb-part" key={`${part}-${index}`}>
            <span aria-hidden="true">/</span>
            {index === pathParts.length - 1 ? <strong aria-current="location">{part}</strong> : <Button type="button" onClick={() => goToParts(index + 1)}>{part}</Button>}
          </span>)}
          <Button type="button" className="media-refresh" disabled={loading} onClick={() => setRefresh((value) => value + 1)}><AppIcon name="refresh" size={16} />{loading ? "读取中…" : "重新读取"}</Button>
        </nav>

        {loading && <div className="media-browser-state" role="status" aria-busy="true">正在读取 {root ? rootLabel(root, capabilities) : "媒体目录"}…</div>}
        {error && <div className="media-browser-error" role="alert"><span>{error}</span><Button type="button" onClick={() => setRefresh((value) => value + 1)}>重试</Button></div>}
        {listing && <>
          {listing.truncated && <p className="media-truncated" role="status">此目录条目较多，当前显示前 500 项。进入子目录可继续浏览。</p>}
          {normalizedDirectoryQuery && <p className="media-directory-result-count" role="status">找到 {visibleEntries.length} / {listing.entries.length} 个条目</p>}
          {noDirectoryMatches ? <div className="media-browser-state media-directory-no-matches"><strong>没有匹配的目录或文件</strong><p>试试其他名称，或清除查找内容查看全部条目。</p></div> : <>
          <div className="media-browser-layout">
            {pathParts.length > 0 && <div className="media-current-directory-tools">
              <div><span><AppIcon name="folder" size={15} />当前目录</span><strong title={pathParts[pathParts.length - 1]}>{pathParts[pathParts.length - 1]}</strong></div>
              <button type="button" className="media-context-link media-current-directory-process text-button" aria-label={root === "library" ? `重新刮削目录：${pathParts[pathParts.length - 1]}` : `处理目录：${pathParts[pathParts.length - 1]}`} onClick={openCurrentDirectory}><AppIcon name={root === "library" ? "refresh" : "wrench"} size={15} />{root === "library" ? "重新刮削此作品" : "处理目录"}</button>
            </div>}
            <section className="media-folder-index" aria-labelledby="media-folders-title">
              <header>
                <h2 id="media-folders-title"><AppIcon className="section-title-icon" name="folder" size={18} />子目录</h2>
                <span>{visibleDirectories.length}</span>
              </header>
              {root === "library" && visibleDirectories.length > 0 && (
                <div className="media-batch-toolbar">
                  <Button
                    type="button"
                    onClick={() => {
                      const allSelected = visibleDirectories.every((entry) => selectedDirs[entry.path]);
                      if (allSelected) {
                        setSelectedDirs({});
                      } else {
                        const next: Record<string, boolean> = {};
                        for (const entry of visibleDirectories) next[entry.path] = true;
                        setSelectedDirs(next);
                      }
                    }}
                  >
                    {visibleDirectories.every((entry) => selectedDirs[entry.path]) ? "取消全选" : "全选本页目录"}
                  </Button>
                  <Button
                    type="button"
                    className="primary"
                    disabled={selectedDirectoryEntries.length === 0}
                    onClick={() => setBatchPanelOpen(true)}
                  >
                    批量重新刮削（{selectedDirectoryEntries.length}）
                  </Button>
                </div>
              )}
              {visibleDirectories.length ? <ul>{visibleDirectories.map((entry) => <li key={entry.path}>
                <div className="media-folder-row">
                  {root === "library" && (
                    <Checkbox
                      checked={Boolean(selectedDirs[entry.path])}
                      aria-label={`选择目录：${entry.name}`}
                      onCheckedChange={(checked) => setSelectedDirs((current) => ({ ...current, [entry.path]: checked }))}
                    />
                  )}
                  <button type="button" className="media-folder-open text-button" aria-label={`打开目录：${entry.name}`} onClick={() => setRelativePath(entry.path)}><span>{entry.name}</span><svg viewBox="0 0 12 12" aria-hidden="true"><path d="m4.25 2.5 3.5 3.5-3.5 3.5"/></svg></button>
                </div>
              </li>)}</ul> : !emptyDirectory && <p>{normalizedDirectoryQuery ? "没有匹配的子目录。" : "此处没有子目录。"}</p>}
            </section>

            <div className="media-browser-content">
              <section className="media-gallery-section" aria-labelledby="media-images-title">
                <header><h2 id="media-images-title"><AppIcon className="section-title-icon" name="image" size={18} />图片</h2><span>{visibleImages.length} 张</span></header>
                {visibleImages.length ? <div className="media-image-grid">{visibleImages.map((entry) => <MediaImageTile key={entry.path} entry={entry} root={root!} transitioning={!selected && transitioningPath === entry.path} onOpen={(src) => openImagePreview(entry, root!, src)}/>)}</div> : !emptyDirectory && <p className="media-section-empty">{normalizedDirectoryQuery ? "没有匹配的图片。" : "此目录没有封面或预览图。"}</p>}
              </section>

              <section className="media-nfo-section" aria-labelledby="media-nfo-title">
                <header><h2 id="media-nfo-title"><AppIcon className="section-title-icon" name="document" size={18} />NFO 文件</h2><span>{visibleNfos.length} 个</span></header>
                {visibleNfos.length ? <ul>{visibleNfos.map((entry) => <li key={entry.path}>
                  <div><strong>{entry.name}</strong><small>{formatSize(entry.size)} · {rootLabel(root!, capabilities)} / {entry.path}</small></div>
                  <div className="media-entry-actions"><Button type="button" disabled={!entry.previewable} onClick={() => { setSelected({ entry, root: root! }); setPreviewAttempt((value) => value + 1); }}>{entry.previewable ? "预览正文" : "文件过大"}</Button><button type="button" className="media-context-link" onClick={() => openEntry(entry)}>处理作品</button></div>
                </li>)}</ul> : !emptyDirectory && <p className="media-section-empty">{normalizedDirectoryQuery ? "没有匹配的 NFO 文件。" : "此目录没有 NFO 文件。"}</p>}
              </section>

              {!!visibleOtherFiles.length && <section className="media-other-files" aria-labelledby="media-files-title">
                <header><h2 id="media-files-title"><AppIcon className="section-title-icon" name="document" size={18} />其他文件</h2><span>{visibleOtherFiles.length} 个</span></header>
                <ul>{visibleOtherFiles.map((entry) => <li key={entry.path}><span>{entry.name}</span><span>{kindLabels[entry.kind]} · {formatSize(entry.size)}</span><div className="media-entry-actions">{entry.kind === "strm" && <Button type="button" disabled={!entry.previewable} onClick={() => { setSelected({ entry, root: root! }); setPreviewAttempt((value) => value + 1); }}>{entry.previewable ? "查看引用内容" : "文件过大"}</Button>}<button type="button" className="media-context-link" onClick={() => openEntry(entry)}>处理作品</button></div></li>)}</ul>
              </section>}
              {emptyDirectory && <p className="media-browser-state">当前目录没有子目录、图片、NFO 或其他文件。</p>}
            </div>
          </div>
          {batchPanelOpen && selectedBatchItems.length > 0 && (
            <LibraryBatchRescrapePanel
              initialItems={selectedBatchItems}
              onClose={() => setBatchPanelOpen(false)}
              onApplied={() => setRefresh((value) => value + 1)}
            />
          )}
          </>}
        </>}
      </>}

      <PreviewDialog
        open={!!selected}
        title={selected?.entry.name || "媒体预览"}
        description={selected && root ? `${rootLabel(selected.root, capabilities)} / ${selected.entry.path}${selected.entry.kind === "strm" ? " · 只读验证，不访问远端地址" : ""}` : undefined}
        className={selected?.entry.kind === "image" ? "image-preview-dialog" : "nfo-preview-dialog"}
        onClose={closePreview}
      >
        {selected?.entry.kind === "image" ? <img className="media-image-full" src={selected.imageSrc} alt={selected.entry.name} style={{ viewTransitionName: "avda-media-image" }} />
          : previewError ? <div className="preview-state" role="alert"><p>{previewError}</p><Button type="button" onClick={() => setPreviewAttempt((value) => value + 1)}>重试</Button></div>
            : previewLoading ? <p className="preview-state" role="status" aria-busy="true">正在读取预览…</p>
              : selected?.entry.kind === "strm" && strmReference ? <div className="media-text-preview">
                <p>整理时只处理本地索引和关联文件，视频本体仍保留在网盘。</p>
                <p className="preview-state" role={strmReference.valid ? "status" : "alert"}>{strmReference.valid ? "引用格式有效。AVDA 只读取本地文件，没有访问远端地址。" : strmReference.warning || "引用格式无效；请检查本地文件内容。"}</p>
                {strmReference.target && <p><strong>引用目标</strong><code className="media-strm-target">{strmReference.target}</code></p>}
                <pre className="nfo-source">{strmReference.content}</pre>
              </div> : selected?.entry.kind === "nfo" ? <div className="media-text-preview">
                {nfoEvidence?.warning && <p className="preview-state" role="alert">{nfoEvidence.warning}{selected.entry.identity?.number ? ` 文件名识别到 ${selected.entry.identity.number}。` : ""}原文仍可查看；可进入作品工作台人工核对编号。</p>}
                {nfoEvidence?.valid && <div className="media-nfo-evidence"><strong>只读识别</strong><span>{nfoEvidence.number ? `NFO 番号：${nfoEvidence.number}` : selected.entry.identity?.number ? `NFO 未提供番号 · 文件名识别到 ${selected.entry.identity.number}` : "NFO 未提供可识别番号"}</span>{nfoEvidence.title && <span>标题：{nfoEvidence.title}</span>}
                  {nfoEvidence.number && selected.entry.identity?.number && nfoEvidence.number.toUpperCase() !== selected.entry.identity.number.toUpperCase() && <p role="alert">NFO 番号与文件名识别结果冲突；请在工作台确认正确编号。</p>}
                </div>}
                <pre className="nfo-source">{nfoContent}</pre>
                <div className="media-entry-actions"><Button type="button" onClick={() => { openEntry(selected.entry); setSelected(null); }}>在作品工作台核对</Button></div>
              </div> : null}
      </PreviewDialog>
    </section>
  );
}
