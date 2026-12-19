import { useEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from "react";
import { formatBytes, safeCoverURL } from "./shared";
import { request, requestBlob, type MediaDirectoryEntry, type MediaDirectoryListing, type MediaRoot, type NFOPreviewResponse, type Operation, type OperationEvent, type STRMReferenceResponse, type UnifiedSearchResponse } from "./api";
import { operationHref, parseMediaFilename, workbenchHref, type WorkContext } from "./workContext";
import { isStrmMedia, normalizeWorkbenchTab, resolveWorkStage, stripLeadingIdentity, summarizeLocalEntries, type WorkbenchTab } from "./workbenchHelpers";
import { WorkflowCandidateRepair, type WorkflowCandidate } from "./WorkflowPage";
import { Button, Input } from "./ui";
import { AppIcon } from "./AppIcon";
import { transitionView } from "./motion";
import { OperationDetailDialog } from "./OperationsPage";
import MagnetLinks from "./MagnetLinks";
import { MetadataSourceLink } from "./MetadataSourceLink";
import PreviewDialog from "./PreviewDialog";
import CachedExternalImage from "./CachedExternalImage";
import JellyfinCover from "./JellyfinCover";
import { AddToReleaseListButton } from "./AddToReleaseListButton";
import { ActorExternalSearchLinks, ExternalSearchLinks, workNumberSearchTerm } from "./ExternalSearchLinks";
import { LibraryRescrapePanel } from "./LibraryRescrapePanel";
import { LibraryRelocatePanel } from "./LibraryRelocatePanel";

const statusLabels: Record<string, string> = {
  pending: "等待处理", running: "处理中", succeeded: "已完成", failed: "失败待处理", cancelled: "已中止", needs_review: "待确认",
};
const kindLabels: Record<string, string> = {
  "metadata.lookup": "元数据查询", "files.preview": "文件整理预览", "files.apply": "文件整理提交",
  "library.rescrape_preview": "媒体库重新刮削预览", "library.rescrape_apply": "媒体库重新刮削提交",
  "library.rescrape_batch_preview": "批量重新刮削预览", "library.rescrape_batch_apply": "批量重新刮削提交",
  "subtitles.search": "字幕搜索", "subtitles.download": "字幕下载", "notion.upsert": "Notion 录入", "media_server.refresh": "媒体服务器核对",
  "javdb.remove_from_list": "JavDB 清单操作", "javdb.add_to_list": "JavDB 加入清单", "release_list.add": "加入 AVDA 清单", "release_list.remove": "从 AVDA 清单移除", "javlibrary.mark_owned": "JavLibrary 收藏操作", "javlibrary.add_to_wanted": "JavLibrary 加入想看",
};
const metadataFieldLabels: Record<string, string> = {
  number: "作品编号", title: "标题", release_date: "发行日期", runtime: "时长", director: "导演",
  maker: "制作商", label: "发行商", series: "系列", actors: "演员", genres: "类型", description: "简介",
};
const artRoles = new Set(["poster", "cover", "fanart", "backdrop", "background", "folder", "landscape", "thumb"]);

function isArtworkRole(value: string) {
  const normalized = value.toLowerCase().replace(/[_-]?\d+$/, "");
  return artRoles.has(normalized) || /^screenshot(?:[_-]?\d+)?$/i.test(value);
}

function safeMediaServerItemURL(value?: string) {
  if (!value) return "";
  try {
    const url = new URL(value);
    return (url.protocol === "http:" || url.protocol === "https:") && !!url.hostname && !url.username && !url.password ? url.href : "";
  } catch { return ""; }
}

interface PersistedWorkContext {
  work_id: string;
  identity: string;
  identity_origin: "source" | "manual" | "none";
  title: string;
  source: string;
  source_id: string;
  root: WorkContext["root"] | "";
  path: string;
  path_kind: WorkContext["pathKind"] | "";
}

interface MetadataSourceView { adapter?: string; upstream?: string; url?: string; manual?: boolean; locked?: boolean }
interface MetadataAlternativeView { value: unknown; source?: MetadataSourceView }
interface MetadataResultView {
  metadata?: Record<string, unknown>;
  provenance?: Record<string, MetadataSourceView>;
  differences?: Record<string, MetadataAlternativeView[]>;
  outcomes?: { adapter?: string; error?: { kind?: string; message?: string } }[];
  warnings?: string[];
  needs_review?: boolean;
}

function shortDate(value: string) {
  const date = new Date(value);
  return Number.isNaN(date.valueOf()) ? "时间未知" : date.toLocaleString("zh-CN", { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit" });
}

function sourceLabel(context: WorkContext) {
  if (context.source === "local") return context.root === "library" ? "媒体库" : "导入目录";
  return ({ javdb: "JavDB", r18dev: "R18.dev", jellyfin: "Jellyfin", notion: "Notion", aria2: "aria2 下载", workflow: "工作流候选", release_watch: "追更中心", operation: "操作记录" } as Record<string, string>)[context.source || ""] || "手动处理";
}

function workflowHref(context: WorkContext) {
  if (!context.workflowId) return "#/workflows";
  if (!context.runId) return "#/tasks";
  const candidateQuery = context.candidateId ? `?candidate_id=${encodeURIComponent(context.candidateId)}` : "";
  return `#/tasks/${encodeURIComponent(context.workflowId)}/${encodeURIComponent(context.runId)}${candidateQuery}`;
}

function parentPath(path: string) {
  return path.replace(/\\/g, "/").split("/").filter(Boolean).slice(0, -1).join("/");
}

function fileStem(name: string) {
  return name.replace(/\.[^.]+$/, "");
}

function normalizeWorkIdentity(value: string | undefined) {
  return (value || "").replace(/[^a-z0-9]/gi, "").toUpperCase();
}

function parsedEntryIdentity(entry: MediaDirectoryEntry) {
  return entry.identity?.number || parseMediaFilename(entry.name).number || "";
}

function isPrimaryMedia(kind?: string) {
  return kind === "video" || kind === "strm";
}

function entryKindBadge(entry: MediaDirectoryEntry): { label: string; tone: string } {
  if (entry.kind === "strm" || (entry.kind === "video" && /\.strm$/i.test(entry.name))) return { label: "STRM 索引", tone: "media" };
  if (entry.kind === "video") return { label: "视频", tone: "media" };
  if (entry.kind === "subtitle") return { label: "字幕", tone: "subtitle" };
  if (entry.kind === "nfo") return { label: "NFO", tone: "nfo" };
  if (entry.kind === "image") return { label: "图片", tone: "image" };
  if (entry.kind === "directory") return { label: "目录", tone: "dir" };
  return { label: "其他", tone: "other" };
}

function workDirectoryPath(context: WorkContext) {
  if (!context.path) return "";
  return context.pathKind === "directory" ? context.path : parentPath(context.path);
}

interface LocalWorkMetadata {
  nfoPath?: string;
  nfo?: NFOPreviewResponse;
  videoPath?: string;
  posterPath?: string;
  images: { role: string; path: string }[];
  workEntries: MediaDirectoryEntry[];
  directoryLoaded: boolean;
}

function useLocalWorkMetadata(context: WorkContext, refresh: number) {
  const [local, setLocal] = useState<LocalWorkMetadata>({ images: [], workEntries: [], directoryLoaded: false });

  useEffect(() => {
    if (!context.root || !context.path) {
      setLocal({ images: [], workEntries: [], directoryLoaded: false });
      return;
    }
    const controller = new AbortController();
    let active = true;
    setLocal({ images: [], workEntries: [], directoryLoaded: false });
    const directory = workDirectoryPath(context);
    const query = new URLSearchParams({ root: context.root, path: directory });
    void request<MediaDirectoryListing>(`/media/directory?${query}`, { signal: controller.signal }).then(async (listing) => {
      const entries = listing.entries || [];
      const currentIsDirectory = context.pathKind === "directory";
      const identity = normalizeWorkIdentity(context.identity || parseMediaFilename(context.path || "").number);
      const currentStem = fileStem((context.path || "").split("/").pop() || "").toLowerCase();
      const videos = entries.filter((entry) => isPrimaryMedia(entry.kind));
      const matchingVideos = currentIsDirectory ? videos : videos.filter((entry) => {
        const entryIdentity = normalizeWorkIdentity(parsedEntryIdentity(entry));
        return identity ? entryIdentity === identity : fileStem(entry.name).toLowerCase() === currentStem;
      });
      const videoPath = isPrimaryMedia(context.pathKind) ? context.path : matchingVideos.length === 1 ? matchingVideos[0].path : undefined;

      const nfos = entries.filter((entry) => entry.kind === "nfo");
      let nfoPath = context.pathKind === "nfo" ? context.path : undefined;
      if (!nfoPath) {
        const exactStem = currentStem ? nfos.filter((entry) => fileStem(entry.name).toLowerCase() === currentStem) : [];
        const identityMatches = identity ? nfos.filter((entry) => normalizeWorkIdentity(parsedEntryIdentity(entry)) === identity) : [];
        if (exactStem?.length === 1) nfoPath = exactStem[0].path;
        else if (identityMatches.length === 1) nfoPath = identityMatches[0].path;
        else if (nfos.length === 1 && matchingVideos.length === 1) nfoPath = nfos[0].path;
      }

      const workEntries = currentIsDirectory ? entries : entries.filter((entry) => {
        if (entry.path === context.path) return true;
        if (isPrimaryMedia(entry.kind)) return matchingVideos.some((video) => video.path === entry.path);
        const entryIdentity = normalizeWorkIdentity(parsedEntryIdentity(entry));
        if (identity && entryIdentity === identity) return true;
        if (sidecarOwner(entry, matchingVideos)) return true;
        if (entry.kind === "nfo" && matchingVideos.length === 1 && nfos.length === 1) return true;
        if (entry.kind === "image" && matchingVideos.length === 1 && !entryIdentity) return true;
        return false;
      });

      let nfo: NFOPreviewResponse | undefined;
      let imageRefs: { role: string; path: string }[] = [];
      if (nfoPath) {
        const nfoQuery = new URLSearchParams({ root: context.root!, path: nfoPath });
        try {
          nfo = await request<NFOPreviewResponse>(`/media/nfo?${nfoQuery}`, { signal: controller.signal });
          const parent = parentPath(nfoPath);
          imageRefs = (nfo.evidence?.images || []).map((image) => ({
            role: image.role,
            path: parent ? `${parent}/${image.path}` : image.path,
          }));
        } catch {
          // A malformed or stale NFO should not hide the rest of the workbench.
        }
      }

      const imageEntries = entries.filter((entry) => entry.kind === "image");
      const listedImagePaths = new Set(imageEntries.map((entry) => entry.path));
      imageRefs = imageRefs.filter((image) => listedImagePaths.has(image.path));
      const workImages = imageEntries.filter((entry) => {
        const entryIdentity = normalizeWorkIdentity(parsedEntryIdentity(entry));
        if (identity && entryIdentity === identity) return true;
        return matchingVideos.length === 1 && !entryIdentity;
      });
      for (const entry of workImages) {
        if (!imageRefs.some((image) => image.path === entry.path)) {
          const lowerName = entry.name.toLowerCase();
          const role = /poster|cover|folder/.test(lowerName) ? "poster" : /landscape/.test(lowerName) ? "landscape" : /backdrop|fanart/.test(lowerName) ? "backdrop" : "preview";
          imageRefs.push({ role, path: entry.path });
        }
      }
      if (context.pathKind === "image" && !imageRefs.some((image) => image.path === context.path)) {
        imageRefs.unshift({ role: "poster", path: context.path! });
      }
      const uniqueImages = imageRefs.filter((image, index, all) => all.findIndex((candidate) => candidate.path === image.path) === index).slice(0, 12);
      const poster = uniqueImages.find((image) => /poster|cover|folder/i.test(image.role))
        || uniqueImages.find((image) => /poster|cover|folder/i.test(image.path))
        || uniqueImages[0];
      if (active) setLocal({ nfoPath, nfo, videoPath, posterPath: poster?.path, images: uniqueImages, workEntries, directoryLoaded: true });
    }).catch(() => {
      if (active) setLocal({ images: [], workEntries: [], directoryLoaded: true });
    });
    return () => { active = false; controller.abort(); };
  }, [context.identity, context.path, context.pathKind, context.root, refresh]);

  return local;
}

function useLocalImageURL(root: MediaRoot | undefined, path: string | undefined) {
  const [src, setSrc] = useState("");
  useEffect(() => {
    if (!root || !path) { setSrc(""); return; }
    const controller = new AbortController();
    let active = true;
    let objectURL = "";
    const query = new URLSearchParams({ root, path });
    void requestBlob(`/media/image?${query}`, { signal: controller.signal }).then((blob) => {
      if (!active) return;
      objectURL = URL.createObjectURL(blob);
      setSrc(objectURL);
    }).catch(() => { if (active) setSrc(""); });
    return () => { active = false; controller.abort(); if (objectURL) URL.revokeObjectURL(objectURL); };
  }, [path, root]);
  return src;
}

function LocalArtworkTile({ root, image }: { root: MediaRoot; image: { role: string; path: string } }) {
  const src = useLocalImageURL(root, image.path);
  const [open, setOpen] = useState(false);
  const [transitioning, setTransitioning] = useState(false);
  const role = image.role === "poster" || image.role === "cover" ? "封面" : image.role === "landscape" ? "横幅" : image.role === "backdrop" ? "背景图" : "预览图";
  const openPreview = () => transitionView({
    scope: "media-image",
    before: () => setTransitioning(true),
    update: () => setOpen(true),
    fallback: () => { setOpen(true); setTransitioning(false); },
    after: () => setTransitioning(false),
  });
  const closePreview = () => transitionView({
    scope: "media-image",
    before: () => setTransitioning(true),
    update: () => setOpen(false),
    fallback: () => { setOpen(false); setTransitioning(false); },
    after: () => setTransitioning(false),
  });
  if (!src) return null;
  return <>
    <button type="button" className="work-item-gallery-tile" data-role={image.role} onClick={openPreview} aria-label={`预览${role}`} style={{ viewTransitionName: transitioning && !open ? "avda-media-image" : "none" }}>
      <img src={src} alt={`${role} · ${image.path.split("/").pop() || image.path}`} loading="lazy" />
      <span>{role}</span>
    </button>
    <PreviewDialog open={open} title={role} description={image.path} className="image-preview-dialog" onClose={closePreview}>
      <img className="media-image-full" src={src} alt={`${role} · ${image.path.split("/").pop() || image.path}`} style={{ viewTransitionName: transitioning && open ? "avda-media-image" : "none" }} />
    </PreviewDialog>
  </>;
}

function sidecarOwner(entry: MediaDirectoryEntry, videos: MediaDirectoryEntry[]) {
  if (!["nfo", "subtitle", "image"].includes(entry.kind)) return undefined;
  const stem = fileStem(entry.name).toLowerCase();
  const exact = videos.filter((video) => {
    const videoStem = fileStem(video.name).toLowerCase();
    if (entry.kind === "subtitle") return stem === videoStem || stem.startsWith(`${videoStem}.`);
    if (entry.kind === "nfo") return stem === videoStem;
    if (stem === videoStem) return true;
    if (stem.startsWith(`${videoStem}.`)) return isArtworkRole(stem.slice(videoStem.length + 1));
    if (stem.startsWith(`${videoStem}-`)) return isArtworkRole(stem.slice(videoStem.length + 1));
    return false;
  });
  if (exact.length === 1) return exact[0];
  if (exact.length > 1) return undefined;
  if (entry.kind === "image" && videos.length === 1 && isArtworkRole(stem)) return videos[0];
  const parsedEntry = entry.identity || parseMediaFilename(entry.name);
  const fileIdentity = parsedEntry.confidence === "recognized" ? parsedEntry.number : "";
  if (!fileIdentity) return undefined;
  const identityMatches = videos.filter((video) => {
    const parsedVideo = video.identity || parseMediaFilename(video.name);
    return parsedVideo.confidence === "recognized" && parsedVideo.number === fileIdentity;
  });
  return identityMatches.length === 1 ? identityMatches[0] : undefined;
}

function valueLabel(value: unknown) {
  if (Array.isArray(value)) return value.map((item) => String(item)).join("、");
  if (value && typeof value === "object") return JSON.stringify(value);
  return value === undefined || value === null || value === "" ? "—" : String(value);
}

function actorLink(value: unknown, links: Record<string, string>) {
  if (typeof value !== "string") return "";
  const raw = links[value];
  if (!raw) return "";
  try {
    const url = new URL(raw);
    if (url.protocol === "https:" && url.hostname === "r18.dev" && url.pathname === "/videos/vod/movies/list/" && url.searchParams.get("type") === "actress" && /^\d+$/.test(url.searchParams.get("id") || "")) return url.href;
  } catch { /* ignore malformed upstream identity links */ }
  return "";
}

function MetadataValue({ field, value, actorLinks }: { field: string; value: unknown; actorLinks: Record<string, string> }) {
  if (field === "actors" && Array.isArray(value)) return <span className="metadata-actor-links">{value.map((item, index) => {
    const name = String(item);
    const href = actorLink(name, actorLinks);
    return <span className="metadata-actor-link-item" key={`${name}-${index}`}>{index > 0 && "、"}{href ? <a href={href} target="_blank" rel="noopener noreferrer">{name}<span aria-hidden="true"> ↗</span></a> : name}<ActorExternalSearchLinks query={name} className="actor-external-search-links" ariaLabel={`搜索演员 ${name}`} /></span>;
  })}</span>;
  return <>{valueLabel(value)}</>;
}

function LocalImagePreview({ entry, root }: { entry: MediaDirectoryEntry; root: MediaRoot }) {
  const [open, setOpen] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [preview, setPreview] = useState<{ src: string; loading: boolean; error: string }>({ src: "", loading: false, error: "" });

  useEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    let active = true;
    let objectURL = "";
    const query = new URLSearchParams({ root, path: entry.path });
    setPreview({ src: "", loading: true, error: "" });
    void requestBlob(`/media/image?${query.toString()}`, { signal: controller.signal }).then((blob) => {
      if (!active) return;
      objectURL = URL.createObjectURL(blob);
      setPreview({ src: objectURL, loading: false, error: "" });
    }).catch((error) => {
      if (active && !controller.signal.aborted) setPreview({ src: "", loading: false, error: error instanceof Error ? error.message : "图片读取失败，请重试。" });
    });
    return () => {
      active = false;
      controller.abort();
      if (objectURL) URL.revokeObjectURL(objectURL);
    };
  }, [entry.path, open, root, attempt]);

  return <>
    <button type="button" className="work-item-file-btn" disabled={!entry.previewable} onClick={() => setOpen(true)}>
      {entry.previewable ? "预览图片" : "不可预览"}
    </button>
    <PreviewDialog
      open={open}
      title={entry.name}
      description={`${root === "library" ? "媒体库" : "导入目录"} / ${entry.path}`}
      className="image-preview-dialog"
      onClose={() => { setOpen(false); setPreview({ src: "", loading: false, error: "" }); }}
    >
      {preview.loading ? <p className="preview-state" role="status" aria-busy="true">正在读取本地图片…</p>
        : preview.error ? <div className="preview-state" role="alert"><p>{preview.error}</p><Button type="button" onClick={() => setAttempt((value) => value + 1)}>重试</Button></div>
          : preview.src ? <img className="media-image-full" src={preview.src} alt={entry.name} /> : null}
    </PreviewDialog>
  </>;
}

function MediaContextFiles({ context, onReviewIdentity, resolvedVideoPath, fileRefresh, onFileRefresh }: { context: WorkContext; onReviewIdentity: (identity: string) => void; resolvedVideoPath?: string; fileRefresh: number; onFileRefresh: () => void }) {
  const [relatedFiles, setRelatedFiles] = useState<{ root: string; path: string; path_kind?: string }[]>([]);
  const [sidecarAssociations, setSidecarAssociations] = useState<{ root: string; path: string; video_path: string }[]>([]);
  const [associationBusy, setAssociationBusy] = useState("");
  const [associationError, setAssociationError] = useState("");
  const [listing, setListing] = useState<MediaDirectoryListing | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [selectedNFO, setSelectedNFO] = useState("");
  const [nfoContent, setNFOContent] = useState("");
  const [nfoLoading, setNFOLoading] = useState(false);
  const [nfoError, setNFOError] = useState("");
  const [nfoEvidence, setNFOEvidence] = useState<NFOPreviewResponse["evidence"]>();
  const [selectedSTRM, setSelectedSTRM] = useState("");
  const [strmReference, setSTRMReference] = useState<STRMReferenceResponse | null>(null);
  const [strmLoading, setSTRMLoading] = useState(false);
  const [strmError, setSTRMError] = useState("");

  useEffect(() => {
    if (!context.workId) { setRelatedFiles([]); return; }
    const controller = new AbortController();
    void request<{ files: { root: string; path: string; path_kind?: string }[]; sidecars?: { root: string; path: string; video_path: string }[] }>(`/work-contexts/${encodeURIComponent(context.workId)}/references`, { signal: controller.signal }).then((result) => {
      setRelatedFiles(Array.isArray(result.files) ? result.files : []);
      setSidecarAssociations(Array.isArray(result.sidecars) ? result.sidecars : []);
    }).catch(() => { if (!controller.signal.aborted) { setRelatedFiles([]); setSidecarAssociations([]); } });
    return () => controller.abort();
  }, [context.workId]);

  const directoryPath = useMemo(() => {
    if (!context.path) return "";
    return context.pathKind === "directory" ? context.path : parentPath(context.path);
  }, [context.path, context.pathKind]);

  useEffect(() => {
    if (!context.root || !context.path) {
      setListing(null);
      setError("");
      setLoading(false);
      return;
    }
    const controller = new AbortController();
    let active = true;
    const query = new URLSearchParams({ root: context.root, path: directoryPath });
    setLoading(true);
    setError("");
    void request<MediaDirectoryListing>(`/media/directory?${query}`, { signal: controller.signal }).then((result) => {
      if (active) setListing(result);
    }).catch((loadError) => {
      if (active && !controller.signal.aborted) setError(loadError instanceof Error ? loadError.message : "无法读取当前目录。");
    }).finally(() => { if (active) setLoading(false); });
    return () => { active = false; controller.abort(); };
  }, [context.root, context.path, directoryPath, fileRefresh]);

  const allEntries = listing?.entries || [];
  const currentIsDirectory = context.pathKind === "directory";
  const workIdentity = normalizeWorkIdentity(context.identity || parseMediaFilename(context.path || "").number);
  const allVideos = allEntries.filter((entry) => isPrimaryMedia(entry.kind));
  const videos = currentIsDirectory ? allVideos : allVideos.filter((entry) => {
    const parsedIdentity = normalizeWorkIdentity(parsedEntryIdentity(entry));
    const currentStem = fileStem((context.path || "").split("/").pop() || "").toLowerCase();
    return workIdentity ? parsedIdentity === workIdentity : fileStem(entry.name).toLowerCase() === currentStem;
  });
  const associationVideoPath = isPrimaryMedia(context.pathKind) ? context.path : resolvedVideoPath;
  const directoryNFOS = allEntries.filter((entry) => entry.kind === "nfo");
  const entries = currentIsDirectory ? allEntries : allEntries.filter((entry) => {
    if (entry.path === context.path) return true;
    if (isPrimaryMedia(entry.kind)) return videos.some((video) => video.path === entry.path);
    if (sidecarAssociations.some((file) => file.root === context.root && file.path === entry.path && (file.video_path === associationVideoPath || videos.some((video) => video.path === file.video_path)))) return true;
    const entryIdentity = normalizeWorkIdentity(parsedEntryIdentity(entry));
    if (workIdentity && entryIdentity === workIdentity) return true;
    if (sidecarOwner(entry, videos)) return true;
    if (entry.kind === "nfo" && videos.length === 1 && directoryNFOS.length === 1) return true;
    if (entry.kind === "image" && videos.length === 1 && !entryIdentity) return true;
    return false;
  });
  const setManualAssociation = async (entry: MediaDirectoryEntry, associated: boolean) => {
    if (!context.workId || !context.identity || !context.root || !associationVideoPath) return;
    setAssociationBusy(entry.path);
    setAssociationError("");
    try {
      if (associated) {
        const query = new URLSearchParams({ root: context.root, path: entry.path, video_path: associationVideoPath });
        await request<void>(`/work-contexts/${encodeURIComponent(context.workId)}/references?${query}`, { method: "DELETE" });
        setSidecarAssociations((items) => items.filter((item) => item.root !== context.root || item.path !== entry.path || item.video_path !== associationVideoPath));
      } else {
        await request<void>(`/work-contexts/${encodeURIComponent(context.workId)}/references`, { method: "POST", body: JSON.stringify({ root: context.root, path: entry.path, path_kind: entry.kind, video_path: associationVideoPath }) });
        setRelatedFiles((items) => items.some((item) => item.root === context.root && item.path === entry.path) ? items : [...items, { root: context.root!, path: entry.path, path_kind: entry.kind }]);
        setSidecarAssociations((items) => [...items.filter((item) => item.root !== context.root || item.path !== entry.path), { root: context.root!, path: entry.path, video_path: associationVideoPath }]);
      }
    } catch (error) {
      setAssociationError(error instanceof Error ? error.message : "文件关联更新失败。");
    } finally {
      setAssociationBusy("");
    }
  };
  const loadNFO = async (path: string) => {
    if (selectedNFO === path) { setSelectedNFO(""); setNFOContent(""); setNFOEvidence(undefined); return; }
    if (!context.root) return;
    setSelectedNFO(path);
    setNFOContent("");
    setNFOEvidence(undefined);
    setNFOError("");
    setNFOLoading(true);
    try {
      const query = new URLSearchParams({ root: context.root, path });
      const result = await request<NFOPreviewResponse>(`/media/nfo?${query}`);
      setNFOContent(result.content);
      setNFOEvidence(result.evidence);
    } catch (loadError) {
      setNFOError(loadError instanceof Error ? loadError.message : "NFO 读取失败。");
    } finally {
      setNFOLoading(false);
    }
  };

  const loadSTRM = async (path: string) => {
    if (selectedSTRM === path) { setSelectedSTRM(""); setSTRMReference(null); return; }
    if (!context.root) return;
    setSelectedSTRM(path);
    setSTRMReference(null);
    setSTRMError("");
    setSTRMLoading(true);
    try {
      const query = new URLSearchParams({ root: context.root, path });
      setSTRMReference(await request<STRMReferenceResponse>(`/media/strm?${query}`));
    } catch (loadError) {
      setSTRMError(loadError instanceof Error ? loadError.message : "STRM 引用读取失败。");
    } finally {
      setSTRMLoading(false);
    }
  };

  return (
    <section className="work-item-context-section" aria-labelledby="work-item-files-title">
      <div className="work-item-section-heading">
        <div>
          <h2 id="work-item-files-title"><AppIcon className="section-title-icon" name="folder" size={19} />同目录文件</h2>
          <p>{context.path ? `${currentIsDirectory ? "当前目录内的全部条目" : "仅列出与本作品关联的主媒体、NFO、图片和字幕"}。` : "当前来源还没有关联本地文件。"}</p>
        </div>
        {context.root && context.path && <a href={`#/media?root=${encodeURIComponent(context.root)}&path=${encodeURIComponent(directoryPath)}`}>在媒体目录打开 ↗</a>}
      </div>
      {relatedFiles.length > 1 && <nav className="work-item-related-locations" aria-label="此作品的关联文件位置"><strong>其他已记录位置</strong><ul>{relatedFiles.map((file) => <li key={`${file.root}:${file.path}`}><a aria-current={file.root === context.root && file.path === context.path ? "location" : undefined} href={workbenchHref({ ...context, root: file.root as MediaRoot, path: file.path, pathKind: (file.path_kind || "video") as MediaDirectoryEntry["kind"], focus: "files" })}>{file.root === "library" ? "媒体库" : file.root.startsWith("import:") ? "导入目录" : "目录"} · {file.path}</a></li>)}</ul></nav>}
      {!context.path || !context.root ? <p className="work-item-state">当前来源没有本地路径上下文。</p>
        : loading ? <p className="work-item-state" role="status" aria-busy="true">正在读取目录内容…</p>
          : error ? <div className="work-item-error" role="alert"><span>{error}</span><Button type="button" onClick={onFileRefresh}>重新读取</Button></div>
            : entries.length ? <>
              {associationError && <p className="work-item-error" role="alert">{associationError}</p>}
              {listing?.truncated && <p className="work-item-file-note" role="status">目录项目较多，列表已截断显示。</p>}
              <ul className="work-item-file-list">
                {entries.map((entry) => {
                  const owner = sidecarOwner(entry, videos);
                  const isContextFile = entry.path === context.path;
                  const badge = entryKindBadge(entry);
                  const isStrm = entry.kind === "strm" || (entry.kind === "video" && /\.strm$/i.test(entry.name));
                  const manualOwners = sidecarAssociations.filter((file) => file.root === context.root && file.path === entry.path);
                  const manualOwner = manualOwners.find((file) => file.video_path === associationVideoPath) || manualOwners[0];
                  const conflictingManualOwners = new Set(manualOwners.map((file) => file.video_path)).size > 1;
                  const manuallyAssociated = manualOwners.some((file) => file.video_path === associationVideoPath);

                  let relationLabel = "";
                  let relationTone = "muted";
                  if (isContextFile) {
                    relationLabel = "当前主文件";
                    relationTone = "primary";
                  } else if (conflictingManualOwners) {
                    relationLabel = "人工归属冲突，需重设";
                    relationTone = "warn";
                  } else if (manuallyAssociated) {
                    relationLabel = "已人工关联";
                    relationTone = "ok";
                  } else if (manualOwner) {
                    relationLabel = `已关联至 ${manualOwner.video_path.split("/").pop()}`;
                    relationTone = "muted";
                  } else if (owner) {
                    relationLabel = "自动匹配本作品";
                    relationTone = "ok";
                  } else if (["subtitle", "nfo", "image"].includes(entry.kind)) {
                    relationLabel = "归属待确认";
                    relationTone = "warn";
                  }

                  return (
                    <li key={entry.path} className={isContextFile ? "is-context-file" : undefined}>
                      <div className="work-item-file-main">
                        <div className="work-item-file-title-row">
                          <span className={`work-item-kind-pill tone-${badge.tone}`}>{badge.label}</span>
                          <strong title={entry.name}>{entry.name}</strong>
                        </div>
                        <div className="work-item-file-meta">
                          <span>{formatBytes(entry.size)}</span>
                          {relationLabel && <span className={`work-item-file-status tone-${relationTone}`}>{relationLabel}</span>}
                          {isStrm && <span>仅本地索引，视频保留在网盘</span>}
                          {entry.identity?.number && <span>{entry.identity.confidence === "needs_review" ? "待核番号" : "番号"} {entry.identity.number}{entry.identity.variants?.length ? ` · ${entry.identity.variants.join(" · ")}` : ""}</span>}
                        </div>
                      </div>
                      <div className="work-item-file-actions">
                        {entry.kind === "image" && context.root && <LocalImagePreview entry={entry} root={context.root} />}
                        {entry.kind === "nfo" && <button type="button" className="work-item-file-btn" onClick={() => void loadNFO(entry.path)}>{selectedNFO === entry.path ? "收起 NFO" : "查看 NFO"}</button>}
                        {isStrm && <button type="button" className="work-item-file-btn" onClick={() => void loadSTRM(entry.path)}>{selectedSTRM === entry.path ? "收起引用" : "查看 STRM 引用"}</button>}
                        {!isContextFile && context.workId && context.identity && context.root && associationVideoPath && ["subtitle", "nfo", "image"].includes(entry.kind) && (!owner || manuallyAssociated || !!manualOwner || conflictingManualOwners) && (
                          <button type="button" className="work-item-file-btn" disabled={associationBusy === entry.path} onClick={() => void setManualAssociation(entry, manuallyAssociated && !conflictingManualOwners)}>
                            {associationBusy === entry.path ? "保存中…" : conflictingManualOwners ? "重设归属" : manuallyAssociated ? "撤销关联" : manualOwner ? "改关联此视频" : "关联此视频"}
                          </button>
                        )}
                        {isPrimaryMedia(entry.kind) && entry.identity?.confidence === "needs_review" && entry.identity.number && (
                          <button type="button" className="work-item-file-btn" onClick={() => onReviewIdentity(entry.identity!.number!)}>核对番号</button>
                        )}
                        {!isContextFile && isPrimaryMedia(entry.kind) && (
                          <a className="work-item-file-btn" href={workbenchHref({ ...context, identity: entry.identity?.confidence === "recognized" ? entry.identity.number || context.identity : context.identity, path: entry.path, pathKind: entry.kind, focus: "files" })}>设为当前文件</a>
                        )}
                      </div>
                      {selectedNFO === entry.path && <div className="work-item-nfo-preview">{nfoLoading ? <p role="status">正在读取 NFO…</p> : nfoError ? <p role="alert">{nfoError}</p> : <>
                        {nfoEvidence?.warning && <p role="status">{nfoEvidence.warning}</p>}
                        {nfoEvidence?.valid && <div className="work-item-nfo-evidence"><strong>只读解析</strong><span>{nfoEvidence.number ? `NFO 番号：${nfoEvidence.number}` : "NFO 未提供可识别番号"}</span>{nfoEvidence.title && <span>标题：{nfoEvidence.title}</span>}
                          {nfoEvidence.number && entry.identity?.number && nfoEvidence.number.toUpperCase() !== entry.identity.number.toUpperCase() && <p role="alert">NFO 番号与文件名识别结果冲突；两者都保留，请人工核对。</p>}
                          {nfoEvidence.number && context.identity && nfoEvidence.number.toUpperCase() !== context.identity.toUpperCase() && <p role="alert">NFO 番号与当前作品身份冲突；没有自动更改作品身份。</p>}
                          {nfoEvidence.number && nfoEvidence.number.length <= 80 && context.workId && nfoEvidence.number.toUpperCase() !== context.identity?.toUpperCase() && <button type="button" className="work-item-inline-action" onClick={() => onReviewIdentity(nfoEvidence.number!)}>核对并编辑本次编号</button>}
                        </div>}
                        <pre>{nfoContent}</pre>
                      </>}</div>}
                      {selectedSTRM === entry.path && <div className="work-item-nfo-preview">{strmLoading ? <p role="status">正在读取本地 STRM 文件…</p> : strmError ? <p role="alert">{strmError}</p> : strmReference && <>
                        <p role={strmReference.valid ? "status" : "alert"}>{strmReference.valid ? "引用格式有效；AVDA 未访问远端地址。" : strmReference.warning}</p>
                        {strmReference.target && <p className="work-item-strm-target">目标地址：{strmReference.target}</p>}
                        <pre>{strmReference.content}</pre>
                      </>}</div>}
                    </li>
                  );
                })}
              </ul>
            </> : <p className="work-item-state">当前目录没有可显示的文件。</p>}
    </section>
  );
}

export default function WorkItemWorkbenchPage({ context: routeContext, loading, refreshToken, onRefresh, operationBusy = false, onLoadOperationDetail, onCancelOperation, onSetInboxClosed, onRetryOperation, onApplyPreview, actionComposer }: {
  context: WorkContext;
  loading: boolean;
  refreshToken: number;
  onRefresh: () => void;
  operationBusy?: boolean;
  onLoadOperationDetail?: (id: string) => Promise<{ operation: Operation; events: OperationEvent[] }>;
  onCancelOperation?: (id: string) => Promise<Operation>;
  onSetInboxClosed?: (id: string, closed: boolean) => Promise<Operation>;
  onRetryOperation?: (operation: Operation) => Promise<void>;
  onApplyPreview?: (previewID: string, planVersion: string) => Promise<void>;
  actionComposer?: ReactNode;
}) {
  const [persistedWork, setPersistedWork] = useState<PersistedWorkContext | null>(null);
  const [resolvedWork, setResolvedWork] = useState<{ routeKey: string; workId: string } | null>(null);
  const [contextResolutionError, setContextResolutionError] = useState("");
  const [identitySaveError, setIdentitySaveError] = useState("");
  const [identitySaving, setIdentitySaving] = useState(false);
  const routeKey = JSON.stringify([routeContext.identity, routeContext.title, routeContext.source, routeContext.sourceId, routeContext.root, routeContext.path, routeContext.pathKind, routeContext.candidateId]);
  const workId = routeContext.workId || (resolvedWork?.routeKey === routeKey ? resolvedWork.workId : undefined);
  const storedContext = persistedWork?.work_id === workId ? persistedWork : null;
  const context: WorkContext = storedContext ? {
    ...routeContext,
    workId,
    identity: storedContext.identity || routeContext.identity,
    title: storedContext.title || routeContext.title,
    source: storedContext.source || routeContext.source,
    sourceId: storedContext.source_id || routeContext.sourceId,
    root: routeContext.root || storedContext.root || undefined,
    path: routeContext.path || storedContext.path,
    pathKind: routeContext.pathKind || storedContext.path_kind || undefined,
  } : { ...routeContext, workId };
  const [operations, setOperations] = useState<Operation[]>([]);
  const [selectedOperation, setSelectedOperation] = useState<Operation>();
  const [selectedOperationEvents, setSelectedOperationEvents] = useState<OperationEvent[]>([]);
  const [selectedOperationLoading, setSelectedOperationLoading] = useState(false);
  const [selectedOperationError, setSelectedOperationError] = useState("");
  const loadOperationDetailRef = useRef(onLoadOperationDetail);
  loadOperationDetailRef.current = onLoadOperationDetail;
  const [itemsLoading, setItemsLoading] = useState(false);
  const loadedOperationsKeyRef = useRef("");
  const [error, setError] = useState("");
  const [metadataResult, setMetadataResult] = useState<MetadataResultView | null>(null);
  const [metadataLoading, setMetadataLoading] = useState(false);
  const [metadataError, setMetadataError] = useState("");
  const [workflowCandidate, setWorkflowCandidate] = useState<WorkflowCandidate | null>(null);
  const [candidateLoading, setCandidateLoading] = useState(false);
  const [candidateError, setCandidateError] = useState("");
  const [candidateRefresh, setCandidateRefresh] = useState(0);
  const [repairOpen, setRepairOpen] = useState(false);
  const [identityEditing, setIdentityEditing] = useState(false);
  const [heroCoverFailed, setHeroCoverFailed] = useState(false);
  const [mediaServerItemURL, setMediaServerItemURL] = useState("");
  const [identityDraft, setIdentityDraft] = useState(context.identity || "");
  const [fileRefresh, setFileRefresh] = useState(0);
  const [relocateRefresh, setRelocateRefresh] = useState(0);
  const [magnetOpen, setMagnetOpen] = useState(false);

  const identity = context.identity?.trim() || "";
  const title = context.title?.trim() || "";
  const stage = resolveWorkStage(context);
  const isStrm = isStrmMedia(context.path, context.pathKind);
  const localWork = useLocalWorkMetadata(context, fileRefresh);
  const localSummary = useMemo(() => summarizeLocalEntries(localWork.workEntries), [localWork.workEntries]);
  const localNFO = localWork.nfo?.evidence;
  const nfoMetadata: Record<string, unknown> = localNFO?.valid ? {
    number: localNFO.number,
    title: localNFO.title,
    description: localNFO.description,
    release_date: localNFO.release_date,
    runtime: localNFO.runtime,
    director: localNFO.director,
    maker: localNFO.maker,
    series: localNFO.series,
    actors: localNFO.actors,
    genres: localNFO.genres,
  } : {};
  const displayMetadata = { ...nfoMetadata, ...(metadataResult?.metadata || {}) };
  const sourceTitleIsFilename = /\.nfo$/i.test(title);
  const rawDisplayTitle = String(displayMetadata.title || (sourceTitleIsFilename ? "" : title)).trim();
  const displayTitle = identity ? stripLeadingIdentity(rawDisplayTitle, identity) : rawDisplayTitle;
  const localCover = useLocalImageURL(context.root, localWork.posterPath);
  const activeTab: WorkbenchTab = normalizeWorkbenchTab(context.focus, context.operationId);

  useEffect(() => {
    const controller = new AbortController();
    let active = true;
    setContextResolutionError("");
    if (routeContext.workId) {
      void request<{ work: PersistedWorkContext }>(`/work-contexts/${encodeURIComponent(routeContext.workId)}`, { signal: controller.signal }).then(({ work }) => {
        if (active) setPersistedWork(work);
      }).catch(() => {
        if (active && !controller.signal.aborted) setContextResolutionError("作品上下文读取失败，当前链接中的信息仍可继续查看。");
      });
      return () => { active = false; controller.abort(); };
    }
    if (!routeContext.identity && !routeContext.sourceId && !routeContext.path && !routeContext.candidateId) return () => { active = false; controller.abort(); };
    const body = JSON.stringify({ identity: routeContext.identity || "", title: routeContext.title || "", source: routeContext.source || "", source_id: routeContext.sourceId || "", root: routeContext.root || "", path: routeContext.path || "", path_kind: routeContext.pathKind || "", candidate_id: routeContext.candidateId || "" });
    void request<{ work: PersistedWorkContext }>("/work-contexts/resolve", { method: "POST", body, signal: controller.signal }).then(({ work }) => {
      if (!active) return;
      setPersistedWork(work);
      setResolvedWork({ routeKey, workId: work.work_id });
      setContextResolutionError("");
      window.history.replaceState(null, "", workbenchHref({ ...routeContext, workId: work.work_id }));
    }).catch(() => {
      if (active && !controller.signal.aborted) setContextResolutionError("作品上下文暂未保存；此链接仍可使用，连接恢复后可重新读取。");
    });
    return () => { active = false; controller.abort(); };
  }, [routeContext.workId, routeContext.identity, routeContext.title, routeContext.source, routeContext.sourceId, routeContext.root, routeContext.path, routeContext.pathKind, routeContext.candidateId]);

  useEffect(() => {
    setIdentityDraft(identity);
    setIdentityEditing(false);
  }, [identity]);

  const saveIdentity = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const nextIdentity = identityDraft.trim();
    if (!nextIdentity || identitySaving) return;
    setIdentitySaving(true);
    setIdentitySaveError("");
    try {
      let workID = context.workId;
      if (!workID) {
        const resolved = await request<{ work: PersistedWorkContext }>("/work-contexts/resolve", {
          method: "POST",
          body: JSON.stringify({ identity, title, source: context.source || "", source_id: context.sourceId || "", root: context.root || "", path: context.path || "", path_kind: context.pathKind || "", candidate_id: context.candidateId || "" }),
        });
        workID = resolved.work.work_id;
      }
      const updated = await request<{ work: PersistedWorkContext }>(`/work-contexts/${encodeURIComponent(workID)}/identity`, { method: "PATCH", body: JSON.stringify({ identity: nextIdentity }) });
      setPersistedWork(updated.work);
      setResolvedWork({ routeKey, workId: workID });
      setContextResolutionError("");
      window.location.hash = workbenchHref({ ...context, workId: workID, identity: updated.work.identity });
    } catch (error) {
      setIdentitySaveError(error instanceof Error ? error.message : "无法保存作品编号，请检查连接后重试。");
    } finally {
      setIdentitySaving(false);
    }
  };

  useEffect(() => {
    if (!context.operationId && !context.workId) {
      loadedOperationsKeyRef.current = "";
      setOperations([]);
      setError("");
      return;
    }
    const operationsKey = `${context.workId || ""}:${context.operationId || ""}`;
    const controller = new AbortController();
    let active = true;
    if (loadedOperationsKeyRef.current !== operationsKey) {
      setItemsLoading(true);
    }
    setError("");
    const byWorkContext = context.workId
      ? request<{ items: Operation[] }>(`/work-contexts/${encodeURIComponent(context.workId)}/operations`, { signal: controller.signal }).then((result) => result.items || []).catch(() => [] as Operation[])
      : Promise.resolve([] as Operation[]);
    const byOperation = context.operationId
      ? (loadOperationDetailRef.current ? loadOperationDetailRef.current(context.operationId) : request<{ operation: Operation; events: OperationEvent[] }>(`/operations/${encodeURIComponent(context.operationId)}`, { signal: controller.signal })).then((result) => { setSelectedOperationEvents(result.events || []); setSelectedOperation(result.operation); return result.operation; })
      : Promise.resolve(null);
    void Promise.all([byWorkContext, byOperation]).then(([linked, selected]) => {
      if (!active) return;
      loadedOperationsKeyRef.current = operationsKey;
      const combined = new Map(linked.map((item) => [item.id, item]));
      if (selected && !selected.workflow_candidate_id && (context.workId ? selected.work_context_id === context.workId : !selected.work_context_id)) {
        combined.set(selected.id, selected);
      }
      const items = [...combined.values()].sort((a, b) => b.updated_at.localeCompare(a.updated_at));
      setOperations(items);
    }).catch((loadError) => {
      if (active && !controller.signal.aborted) setError(loadError instanceof Error ? loadError.message : "读取作品操作失败，请重试。");
    }).finally(() => { if (active) setItemsLoading(false); });
    return () => { active = false; controller.abort(); };
  }, [context.workId, context.operationId, refreshToken]);

  const closeOperationDialog = () => {
    setSelectedOperation(undefined);
    setSelectedOperationError("");
    window.location.hash = workbenchHref({ ...context, operationId: undefined, focus: activeTab });
  };
  const openOperationDialog = (id: string) => {
    window.location.hash = workbenchHref({ ...context, operationId: id, focus: activeTab });
  };
  const reloadSelectedOperation = async (id: string) => {
    if (!loadOperationDetailRef.current) return;
    setSelectedOperationLoading(true);
    setSelectedOperationError("");
    try {
      const detail = await loadOperationDetailRef.current(id);
      setSelectedOperation(detail.operation);
      setSelectedOperationEvents(detail.events || []);
      setOperations((current) => current.map((item) => item.id === id ? detail.operation : item));
    } catch (cause) {
      setSelectedOperationError(cause instanceof Error ? cause.message : "读取操作详情失败，请重试。");
    } finally { setSelectedOperationLoading(false); }
  };

  const latestMetadataOperation = operations.find((item) => item.kind === "metadata.lookup" && item.status === "succeeded");
  useEffect(() => {
    if (!latestMetadataOperation) {
      setMetadataResult(null);
      setMetadataError("");
      setMetadataLoading(false);
      return;
    }
    const controller = new AbortController();
    let active = true;
    setMetadataLoading(true);
    setMetadataError("");
    void request<{ operation: Operation }>(`/operations/${encodeURIComponent(latestMetadataOperation.id)}`, { signal: controller.signal }).then(({ operation }) => {
      if (active && operation.result && typeof operation.result === "object") setMetadataResult(operation.result as MetadataResultView);
    }).catch((loadError) => {
      if (active && !controller.signal.aborted) setMetadataError(loadError instanceof Error ? loadError.message : "无法读取元数据结果。");
    }).finally(() => { if (active) setMetadataLoading(false); });
    return () => { active = false; controller.abort(); };
  }, [latestMetadataOperation?.id]);

  useEffect(() => {
    if (!context.workflowId || !context.runId || !context.candidateId) {
      setWorkflowCandidate(null);
      setCandidateError("");
      setCandidateLoading(false);
      return;
    }
    const controller = new AbortController();
    let active = true;
    setCandidateLoading(true);
    setCandidateError("");
    const query = `/workflows/${encodeURIComponent(context.workflowId)}/runs/${encodeURIComponent(context.runId)}/candidates`;
    void request<{ items: WorkflowCandidate[] }>(query, { signal: controller.signal }).then((result) => {
      if (!active) return;
      const found = (result.items || []).find((item) => item.id === context.candidateId);
      setWorkflowCandidate(found || null);
      if (!found) setCandidateError("此流程运行中没有找到对应候选。");
      if (context.focus === "metadata" && found?.can_repair) setRepairOpen(true);
    }).catch((loadError) => {
      if (active && !controller.signal.aborted) setCandidateError(loadError instanceof Error ? loadError.message : "无法读取流程候选。");
    }).finally(() => { if (active) setCandidateLoading(false); });
    return () => { active = false; controller.abort(); };
  }, [context.workflowId, context.runId, context.candidateId, context.focus, candidateRefresh]);

  const effectiveVideoPath = isPrimaryMedia(context.pathKind) ? context.path : localWork.videoPath;
  const directoryPath = workDirectoryPath(context);
  const mediaBrowserHref = context.root && context.path
    ? `#/media?root=${encodeURIComponent(context.root)}&path=${encodeURIComponent(directoryPath)}`
    : "";
  const actionContext: WorkContext = {
    ...context,
    title: rawDisplayTitle || title || undefined,
    path: effectiveVideoPath || context.path,
    pathKind: effectiveVideoPath ? (isStrm ? "strm" : "video") : context.pathKind,
  };
  const tabHref = (tab: WorkbenchTab) => workbenchHref({ ...context, operationId: undefined, focus: tab });
  const returnHref = context.workflowId
    ? workflowHref(context)
    : mediaBrowserHref
      ? mediaBrowserHref
      : context.source === "aria2"
        ? "#/downloads"
        : context.source === "release_watch"
          ? "#/watch"
          : context.identity
            ? `#/search?keyword=${encodeURIComponent(context.identity)}`
            : "#/home";
  const returnLabel = context.workflowId ? "返回流程任务"
    : context.root && context.path ? "返回媒体目录"
      : context.source === "aria2" ? "返回下载与入库"
        : context.source === "release_watch" ? "返回追更中心"
          : context.identity ? "返回统一搜索" : "返回总览";
  const supportsMediaActions = !context.pathKind || context.pathKind === "directory" || !!effectiveVideoPath;
  const supportsSubtitleSearch = !!identity && !!context.root && !!effectiveVideoPath;
  const metadata = displayMetadata;
  const metadataEntries = Object.entries(metadata).filter(([key, value]) => Boolean(metadataFieldLabels[key]) && value !== "" && value !== null && value !== undefined && (!Array.isArray(value) || value.length > 0));
  const heroCover = safeCoverURL(context.coverUrl) || safeCoverURL(metadata.cover_url) || safeCoverURL(metadata.poster_url);
  useEffect(() => { setHeroCoverFailed(false); }, [heroCover, context.sourceId]);
  useEffect(() => {
    setMediaServerItemURL("");
    const controller = new AbortController();
    if (context.source === "jellyfin" && context.sourceId) {
      void request<{ url?: string }>(`/integrations/media-server/items/${encodeURIComponent(context.sourceId)}/link`, { signal: controller.signal })
        .then((result) => { if (!controller.signal.aborted) setMediaServerItemURL(safeMediaServerItemURL(result.url)); })
        .catch(() => {});
      return () => controller.abort();
    }
    const number = workNumberSearchTerm(identity);
    const query = number || rawDisplayTitle || title;
    if (!query.trim()) return () => controller.abort();
    void request<UnifiedSearchResponse>("/search", {
      method: "POST",
      body: JSON.stringify({ query, sources: ["jellyfin"] }),
      signal: controller.signal,
    }).then((result) => {
      if (controller.signal.aborted) return;
      const source = result.sources.find((item) => item.source === "jellyfin");
      const expectedTitle = query.trim().toLocaleLowerCase();
      const match = source?.status === "ok" ? source.items.find((item) => {
        if (number) {
          const itemNum = workNumberSearchTerm(item.number);
          if (itemNum === number) return true;
          if (!itemNum) {
            const normalizedTitle = workNumberSearchTerm(item.title);
            return normalizedTitle === number || normalizedTitle.startsWith(`${number} `) || normalizedTitle.includes(` ${number} `);
          }
          return false;
        }
        return item.title.trim().toLocaleLowerCase() === expectedTitle;
      }) : undefined;
      const directURL = safeMediaServerItemURL(match?.url);
      if (directURL) {
        setMediaServerItemURL(directURL);
        return;
      }
      if (match?.id) {
        void request<{ url?: string }>(`/integrations/media-server/items/${encodeURIComponent(match.id)}/link`, { signal: controller.signal })
          .then((linkResult) => { if (!controller.signal.aborted) setMediaServerItemURL(safeMediaServerItemURL(linkResult.url)); })
          .catch(() => { if (!controller.signal.aborted) setMediaServerItemURL(""); });
        return;
      }
      setMediaServerItemURL("");
    }).catch(() => {
      if (!controller.signal.aborted) setMediaServerItemURL("");
    });
    return () => controller.abort();
  }, [context.source, context.sourceId, identity, title, rawDisplayTitle]);

  const contextTabs: { id: WorkbenchTab; label: string; icon: "home" | "folder" | "metadata" | "document" | "activity"; count?: number }[] = [
    { id: "overview", label: "概览", icon: "home" },
    { id: "files", label: stage === "library" ? "目录文件" : stage === "import" ? "文件与整理" : "文件", icon: "folder", count: localSummary.total || undefined },
    { id: "metadata", label: stage === "library" ? "元信息与刮削" : "元信息", icon: "metadata" },
    { id: "subtitle", label: "字幕", icon: "document", count: localSummary.subtitleCount || undefined },
    { id: "operations", label: "操作记录", icon: "activity", count: operations.length || undefined },
  ];

  const stageBadge = stage === "library"
    ? { label: "已入库 · 媒体库", tone: "library" }
    : stage === "import"
      ? { label: "待整理 · 导入目录", tone: "import" }
      : { label: "未入库 · 外部来源", tone: "external" };

  const metadataSection = <section className="work-item-context-section" aria-labelledby="work-item-metadata-title">
    <div className="work-item-section-heading">
      <div>
        <h2 id="work-item-metadata-title"><AppIcon className="section-title-icon" name="metadata" size={19} />当前作品资料</h2>
        <p>{latestMetadataOperation ? `最近一次在线查询：${shortDate(latestMetadataOperation.updated_at)}，字段来源已保留。` : localWork.nfoPath ? `读取自本地 NFO：${localWork.nfoPath.split("/").pop()}` : "暂无本地 NFO 或在线查询记录。"}</p>
      </div>
      <div className="work-item-heading-links">
        {latestMetadataOperation && <button type="button" className="work-item-inline-action" onClick={() => openOperationDialog(latestMetadataOperation.id)}>查看查询记录</button>}
        {activeTab === "overview" && <a href={tabHref("metadata")}>{stage === "library" ? "去重新刮削 →" : "去查询元信息 →"}</a>}
      </div>
    </div>
    {metadataLoading ? <p className="work-item-state" role="status" aria-busy="true">正在读取元信息…</p>
      : metadataError ? <p className="work-item-error" role="alert">{metadataError}</p>
        : metadataEntries.length || localWork.images.length ? <>
          {metadataResult?.needs_review && <p className="work-item-file-note" role="status">来源结果存在待核对字段。核对后可从操作记录或关联流程继续处理。</p>}
          {localNFO?.warning && <p className="work-item-file-note" role="status">{localNFO.warning}</p>}
          {!!metadataEntries.length && <dl className="work-item-metadata-list">
            {metadataEntries.map(([key, value]) => <div key={key} className={key === "description" || key === "title" ? "is-wide" : undefined}><dt>{metadataFieldLabels[key]}</dt><dd><MetadataValue field={key} value={value} actorLinks={(metadata?.actor_links || {}) as Record<string, string>} /><small>{metadataResult?.provenance?.[key] ? <MetadataSourceLink source={metadataResult.provenance[key]} /> : nfoMetadata[key] !== undefined ? `本地 NFO · ${localWork.nfoPath?.split("/").pop() || ""}` : null}</small></dd></div>)}
          </dl>}
          {!!localWork.images.length && context.root && <div className="work-item-gallery-section" aria-label="本地作品预览图">
            <h3>本地图片（{localWork.images.length} 张）</h3>
            <div className="work-item-gallery">{localWork.images.map((image) => <LocalArtworkTile key={`${image.role}:${image.path}`} root={context.root!} image={image} />)}</div>
          </div>}
          {Object.entries(metadataResult?.differences || {}).length > 0 && <details className="work-item-differences"><summary>查看来源差异（{Object.keys(metadataResult?.differences || {}).length} 项）</summary>
            {Object.entries(metadataResult?.differences || {}).map(([key, alternatives]) => <div key={key}><strong>{metadataFieldLabels[key] || key}</strong><ul>{alternatives.map((alternative, index) => <li key={`${key}-${index}`}><MetadataValue field={key} value={alternative.value} actorLinks={(metadata?.actor_links || {}) as Record<string, string>} /> · <MetadataSourceLink source={alternative.source} /></li>)}</ul></div>)}
          </details>}
          {metadataResult?.warnings?.map((warning, index) => <p className="work-item-file-note" key={`${warning}-${index}`}>{warning}</p>)}
          {metadataResult?.outcomes?.some((outcome) => outcome.error) && <p className="work-item-file-note" role="status">部分元数据来源没有返回结果；已返回的字段仍保留。</p>}
        </> : workflowCandidate?.suggestions?.length ? <div className="work-item-workflow-suggestions" aria-label="当前流程的元信息候选">
          <p>当前流程检索到的候选资料。请在右侧关联流程中核对并修订后继续。</p>
          {workflowCandidate.suggestions.map((suggestion, index) => <article key={`${suggestion.adapter || "source"}-${index}`}>
            <strong>{suggestion.number || workflowCandidate.identity || "未识别番号"}</strong>
            {suggestion.title && <span>{suggestion.title}</span>}
            {suggestion.actors?.length ? <small>演员 · {suggestion.actors.join("、")}</small> : null}
            <small>{suggestion.adapter || suggestion.upstream || "当前流程来源"}</small>
          </article>)}
        </div> : latestMetadataOperation ? <p className="work-item-state">最近一次查询没有可展示的字段。</p>
          : <div className="work-item-empty-action"><p>还没有本地 NFO 或在线元信息记录。</p><a href={tabHref("metadata")} aria-disabled={!identity} onClick={(event) => { if (!identity) event.preventDefault(); }}>{stage === "library" ? "去重新刮削" : "去查询元信息"} <span aria-hidden="true">→</span></a></div>}
  </section>;

  const workflowSection = (context.workflowId || context.runId || context.candidateId) ? <section className="work-item-context-section" aria-labelledby="work-item-flow-title">
    <div className="work-item-section-heading"><div><h2 id="work-item-flow-title"><AppIcon className="section-title-icon" name="workflow" size={19} />关联流程</h2><p>只展示当前作品所属的运行。</p></div><a href={workflowHref(context)}>查看流程任务</a></div>
    {candidateLoading ? <p className="work-item-state" role="status" aria-busy="true">正在读取候选状态…</p>
      : candidateError ? <p className="work-item-error" role="alert">{candidateError}</p>
        : workflowCandidate ? <div className="work-item-candidate">
          <p><strong>{statusLabels[workflowCandidate.status] || workflowCandidate.status}</strong>{workflowCandidate.current_step ? ` · 当前步骤：${workflowCandidate.current_step}` : ""}</p>
          <p>候选编号 {workflowCandidate.identity || "未识别"}{workflowCandidate.suggested_title ? ` · ${workflowCandidate.suggested_title}` : ""}</p>
          {workflowCandidate.error && <p className="work-item-error" role="status">{workflowCandidate.error}</p>}
          {workflowCandidate.can_repair && !repairOpen && <Button type="button" onClick={() => setRepairOpen(true)}>修订元信息并续跑</Button>}
          {workflowCandidate.can_repair && repairOpen && <WorkflowCandidateRepair workflowID={context.workflowId!} runID={context.runId!} candidate={workflowCandidate} onCancel={() => setRepairOpen(false)} onSaved={async () => { setRepairOpen(false); setCandidateRefresh((value) => value + 1); onRefresh(); }} />}
          {!workflowCandidate.can_repair && workflowCandidate.can_retry && <a className="work-item-inline-action" href={workflowHref(context)}>此步骤可重试；打开流程任务继续。</a>}
        </div> : <p className="work-item-state">此链接没有关联具体候选记录。</p>}
    <dl className="work-item-reference-list">
      {context.workflowId && <div><dt>流程</dt><dd><code>{context.workflowId}</code></dd></div>}
      {context.runId && <div><dt>运行</dt><dd><code>{context.runId}</code></dd></div>}
      {context.candidateId && <div><dt>候选</dt><dd><code>{context.candidateId}</code></dd></div>}
    </dl>
  </section> : null;

  const renderOperationsSection = (limit?: number) => {
    const visibleOperations = limit ? operations.slice(0, limit) : operations;
    const hasMore = Boolean(limit && operations.length > limit);
    return <section className="work-item-context-section" aria-labelledby="work-item-history-title">
      <div className="work-item-section-heading">
        <div>
          <h2 id="work-item-history-title"><AppIcon className="section-title-icon" name="activity" size={19} />{limit ? "最近操作" : "操作记录"}</h2>
          <p>{identity ? `${identity} 的独立操作记录，点击可查看详情与日志。` : "补充作品编号后可汇总相关记录。"}</p>
        </div>
        <Button type="button" className="text-button" onClick={onRefresh} disabled={loading || itemsLoading}>刷新</Button>
      </div>
      {itemsLoading ? <p className="work-item-state" role="status" aria-busy="true">正在读取操作记录…</p>
        : error ? <div className="work-item-error" role="alert"><span>{error}</span><Button type="button" onClick={onRefresh}>重试</Button></div>
          : visibleOperations.length ? <>
            <ul className="work-item-operation-list">{visibleOperations.map((item) => <li key={item.id}>
              <button type="button" className="work-item-operation-open" onClick={() => openOperationDialog(item.id)}>
                <span><strong>{kindLabels[item.kind] || item.kind}</strong><small>{item.error_message || item.error_code || shortDate(item.updated_at)}</small></span>
                <span key={item.status} className={`work-item-operation-status status-${item.status} avda-state-change`}>{item.status === "running" && <AppIcon className="avda-status-spinner" name="refresh" size={13} />}{statusLabels[item.status] || item.status}</span><span aria-hidden="true">›</span>
              </button>
            </li>)}</ul>
            {hasMore && <a className="work-item-more-link" href={tabHref("operations")}>查看全部 {operations.length} 条记录 →</a>}
          </> : <p className="work-item-state">{identity ? "还没有独立操作记录。" : "补充作品编号后即可开始操作。"}</p>}
    </section>;
  };

  const jumpToRescrape = () => {
    window.location.hash = tabHref("metadata");
    window.setTimeout(() => document.getElementById("work-item-library-rescrape")?.scrollIntoView({ behavior: "smooth", block: "start" }), 50);
  };

  const jumpToFolderOrganize = () => {
    window.location.hash = tabHref("files");
    window.setTimeout(() => document.getElementById("operation-folder-preview")?.scrollIntoView({ behavior: "smooth", block: "start" }), 50);
  };

  return (
    <section className="work-item-page" aria-labelledby="work-item-title">
      <nav className="work-item-breadcrumb" aria-label="面包屑导航">
        <a href={returnHref}>{returnLabel}</a><span aria-hidden="true">/</span><strong>作品工作台</strong>
      </nav>

      <header className="work-item-hero">
        <div className="work-item-cover-frame">
          {localCover ? <img className="work-item-hero-cover" src={localCover} alt={`${identity || displayTitle || "作品"}本地封面`} />
            : heroCover && !heroCoverFailed ? <CachedExternalImage src={heroCover} alt={`${identity || displayTitle || "作品"}封面`} className="work-item-hero-cover" onError={() => setHeroCoverFailed(true)} />
            : context.source === "jellyfin" && context.sourceId ? <JellyfinCover itemId={context.sourceId} title={title || identity || "作品"} className="work-item-hero-cover" />
              : <div className="work-item-cover-placeholder"><AppIcon name="film" size={31} /><span>作品封面</span><strong>{identity || "待识别"}</strong></div>}
        </div>
        <div className="work-item-hero-content">
          <div className="work-item-eyebrow">
            <span className={`work-item-stage-pill tone-${stageBadge.tone}`}>{stageBadge.label}</span>
            <span>来源 · {sourceLabel(context)}</span>
            {isStrm && <span className="work-item-stage-pill tone-strm">STRM 索引</span>}
          </div>
          <h1 id="work-item-title">{identity || displayTitle || "未识别作品"}</h1>
          {identity && displayTitle && displayTitle !== identity && <p className="work-item-title-line">{displayTitle}</p>}
          <div className="work-item-identity-row">
            {storedContext?.identity_origin === "manual" && <span className="work-item-identity-origin">番号已人工修正</span>}
            <ExternalSearchLinks query={workNumberSearchTerm(identity)} className="work-item-external-search-links" ariaLabel={`${identity} 外部站点搜索`} />
            {mediaServerItemURL && <a className="work-item-jellyfin-shortcut" href={mediaServerItemURL} target="_blank" rel="noopener noreferrer" referrerPolicy="no-referrer"><AppIcon name="server" size={14} />打开媒体条目</a>}
            {!context.workflowId && !context.candidateId && !context.operationId && <button className="work-item-inline-action" type="button" onClick={() => setIdentityEditing((value) => !value)} aria-expanded={identityEditing}>{identity ? "修正番号" : "补充番号"}</button>}
          </div>
          {identityEditing && <form className="work-item-identity-editor" onSubmit={(event) => void saveIdentity(event)}>
            <label className="field" htmlFor="work-item-identity-input">本次处理使用的作品编号<Input id="work-item-identity-input" value={identityDraft} maxLength={80} onChange={(event) => setIdentityDraft(event.target.value)} placeholder="例如 SNOS-315" required autoComplete="off" /></label>
            <p>新查询和操作会使用修正后的编号。媒体文件、来源记录和已有操作保持不变。</p>
            {identitySaveError && <p className="work-item-identity-error" role="alert">{identitySaveError}</p>}
            <div><Button className="primary" type="submit" disabled={!identityDraft.trim() || identitySaving}>{identitySaving ? "正在保存…" : "保存并应用"}</Button><Button type="button" disabled={identitySaving} onClick={() => { setIdentityDraft(identity); setIdentityEditing(false); setIdentitySaveError(""); }}>取消</Button></div>
          </form>}
          {contextResolutionError && <p className="work-item-context-note" role="status">{contextResolutionError}</p>}
          {context.path && <p className="work-item-path">
            <span>{context.root === "library" ? "媒体库" : "导入目录"}</span>
            <code>{context.path}</code>
            {mediaBrowserHref && <a href={mediaBrowserHref}>打开目录 ↗</a>}
          </p>}
        </div>

        <nav className="work-item-hero-actions" aria-label="快捷操作">
          {stage === "library" ? (
            <button type="button" className="work-item-action-primary" onClick={jumpToRescrape}>
              <AppIcon name="refresh" size={17} />
              <span><strong>重新刮削元数据</strong><small>更新 NFO、海报与横版图</small></span>
            </button>
          ) : stage === "import" ? (
            <button type="button" className="work-item-action-primary" disabled={!identity || !supportsMediaActions} onClick={jumpToFolderOrganize}>
              <AppIcon name="folder" size={17} />
              <span><strong>预览文件整理</strong><small>{identity && supportsMediaActions ? "规划入库路径与配套文件" : "先确认番号与主媒体文件"}</small></span>
            </button>
          ) : (
            <a className="work-item-action-primary" href={tabHref("metadata")} aria-disabled={!identity} onClick={(event) => { if (!identity) event.preventDefault(); }}>
              <AppIcon name="metadata" size={17} />
              <span><strong>查询元信息</strong><small>{identity ? "拉取封面、演员与简介" : "先补充作品编号"}</small></span>
            </a>
          )}
          {stage === "library" && mediaServerItemURL && (
            <a
              className="work-item-action-compact work-item-action-mediaserver"
              href={mediaServerItemURL}
              target="_blank"
              rel="noopener noreferrer"
              referrerPolicy="no-referrer"
            >
              <AppIcon name="server" size={15} />
              <span>在媒体库播放 / 查看 ↗</span>
            </a>
          )}
          <div className="work-item-hero-secondary-grid">
            <a className="work-item-action-compact" href={tabHref("subtitle")} aria-disabled={!supportsSubtitleSearch} onClick={(event) => { if (!supportsSubtitleSearch) event.preventDefault(); }}>
              <AppIcon name="document" size={15} />
              <span>查找字幕</span>
            </a>
            <button type="button" className="work-item-action-compact" disabled={!identity} aria-haspopup="dialog" onClick={() => setMagnetOpen(true)}>
              <AppIcon name="search" size={15} />
              <span>查看磁力</span>
            </button>
          </div>
          <AddToReleaseListButton compact className="work-item-add-list-action" work={{ number: identity || undefined, title: rawDisplayTitle || context.title || identity || "未命名作品", date: context.releaseDate, cover_url: context.coverUrl, source: context.source, source_id: context.sourceId, source_url: context.sourceURL, source_path: context.path }} />
        </nav>
      </header>

      <nav className="work-item-tabs" aria-label="作品工作台分区">
        {contextTabs.map((tab) => (
          <a key={tab.id} href={tabHref(tab.id)} aria-current={activeTab === tab.id ? "page" : undefined}>
            <AppIcon name={tab.icon} size={16} />
            <span>{tab.label}</span>
            {tab.count !== undefined && <span className="work-item-tab-count">{tab.count}</span>}
          </a>
        ))}
      </nav>

      <div className="work-item-layout">
        <div className="work-item-main-column">
          {activeTab === "overview" && <>
            {metadataSection}
            {context.root && context.path ? (
              <section className="work-item-context-section" aria-labelledby="work-item-overview-files-title">
                <div className="work-item-section-heading">
                  <div>
                    <h2 id="work-item-overview-files-title"><AppIcon className="section-title-icon" name="folder" size={19} />目录文件速览</h2>
                    <p>{localWork.directoryLoaded ? `共发现 ${localSummary.total} 个关联文件。` : "正在扫描同目录文件…"}</p>
                  </div>
                  <a href={tabHref("files")}>管理全部文件 →</a>
                </div>
                {localWork.directoryLoaded && localSummary.total > 0 ? <>
                  <div className="work-item-overview-chips">
                    <span>{localSummary.strmCount ? `STRM 索引 ${localSummary.strmCount}` : `视频 ${localSummary.mediaCount}`}</span>
                    <span>NFO {localSummary.nfoCount}</span>
                    <span>图片 {localSummary.imageCount}</span>
                    <span>字幕 {localSummary.subtitleCount}</span>
                  </div>
                  <ul className="work-item-compact-file-list">
                    {localWork.workEntries.slice(0, 5).map((entry) => {
                      const badge = entryKindBadge(entry);
                      return (
                        <li key={entry.path}>
                          <span className={`work-item-kind-pill tone-${badge.tone}`}>{badge.label}</span>
                          <strong title={entry.name}>{entry.name}</strong>
                          <span>{formatBytes(entry.size)}</span>
                        </li>
                      );
                    })}
                  </ul>
                  {localWork.workEntries.length > 5 && <a className="work-item-more-link" href={tabHref("files")}>还有 {localWork.workEntries.length - 5} 个文件，查看完整列表 →</a>}
                </> : localWork.directoryLoaded ? <p className="work-item-state">当前目录暂无可关联的同作品文件。</p> : null}
              </section>
            ) : (
              <section className="work-item-context-section work-item-stage-callout">
                <div>
                  <h2>尚未关联本地文件</h2>
                  <p>当前条目来自外部来源（{sourceLabel(context)}），尚未在媒体库或导入目录中定位到本地文件。你可以先查询元信息、检索磁力或加入清单。</p>
                </div>
                <div className="work-item-stage-callout-actions">
                  <Button type="button" onClick={() => setMagnetOpen(true)} disabled={!identity}>查看磁力链接</Button>
                  <a className="work-item-inline-action" href="#/media">前往媒体目录</a>
                </div>
              </section>
            )}
          </>}

          {activeTab === "files" && <>
            <MediaContextFiles
              context={context}
              resolvedVideoPath={localWork.videoPath}
              fileRefresh={fileRefresh}
              onFileRefresh={() => setFileRefresh((value) => value + 1)}
              onReviewIdentity={(candidate) => { setIdentityDraft(candidate); setIdentityEditing(true); setIdentitySaveError(""); }}
            />
            {stage === "library" && directoryPath && (
              <LibraryRelocatePanel
                sourcePath={directoryPath}
                identity={identity}
                refreshSignal={relocateRefresh}
                onRelocated={(newTargetDir) => {
                  window.location.hash = workbenchHref({ ...context, root: "library", path: newTargetDir, pathKind: "directory", focus: activeTab });
                  setFileRefresh((value) => value + 1);
                  onRefresh();
                }}
              />
            )}
            {stage === "import" && actionComposer}
            {stage === "library" && (
              <section className="work-item-context-section work-item-stage-callout" aria-label="媒体库文件提示">
                <div>
                  <h2>此作品已位于媒体库，无需重复导入整理</h2>
                  <p>文件整理功能仅用于将「导入目录」中的待处理文件规划并移动到媒体库。如需刷新本作品的 NFO、海报或横版图，请直接执行重新刮削。</p>
                </div>
                <div className="work-item-stage-callout-actions">
                  <Button type="button" className="primary" onClick={jumpToRescrape}>前往重新刮削</Button>
                  {mediaBrowserHref && <a className="work-item-inline-action" href={mediaBrowserHref}>在媒体目录查看 ↗</a>}
                </div>
              </section>
            )}
          </>}

          {activeTab === "metadata" && <>
            {stage === "library" && directoryPath && (
              <>
                <LibraryRescrapePanel
                  targetPath={directoryPath}
                  initialIdentity={identity}
                  workContextID={context.workId}
                  onCompleted={() => { setFileRefresh((value) => value + 1); setRelocateRefresh((value) => value + 1); onRefresh(); }}
                />
                <LibraryRelocatePanel
                  sourcePath={directoryPath}
                  identity={identity}
                  refreshSignal={relocateRefresh}
                  onRelocated={(newTargetDir) => {
                    window.location.hash = workbenchHref({ ...context, root: "library", path: newTargetDir, pathKind: "directory", focus: activeTab });
                    setFileRefresh((value) => value + 1);
                    onRefresh();
                  }}
                />
              </>
            )}
            {metadataSection}
            {stage === "library" ? (
              <details className="work-item-secondary-disclosure">
                <summary>仅在线查询元数据（只读预览，不修改本地 NFO 或图片）</summary>
                <div className="work-item-secondary-disclosure-body">{actionComposer}</div>
              </details>
            ) : (
              actionComposer
            )}
          </>}

          {activeTab === "subtitle" && <>
            <section className="work-item-context-section" aria-labelledby="work-item-local-subtitles-title">
              <div className="work-item-section-heading">
                <div>
                  <h2 id="work-item-local-subtitles-title"><AppIcon className="section-title-icon" name="document" size={19} />当前目录本地字幕</h2>
                  <p>{!context.root || !context.path ? "未关联本地文件，无法检查目录内已有字幕。" : localWork.directoryLoaded ? (localSummary.subtitleCount ? `已发现 ${localSummary.subtitleCount} 个字幕文件。` : "当前目录还没有本地字幕文件，可在下方搜索下载。") : "正在检查目录字幕…"}</p>
                </div>
                {context.root && context.path && <a href={tabHref("files")}>查看全部目录文件 →</a>}
              </div>
              {localSummary.subtitleEntries.length > 0 && (
                <ul className="work-item-compact-file-list">
                  {localSummary.subtitleEntries.map((entry) => (
                    <li key={entry.path}>
                      <span className="work-item-kind-pill tone-subtitle">字幕</span>
                      <strong title={entry.name}>{entry.name}</strong>
                      <span>{formatBytes(entry.size)}</span>
                    </li>
                  ))}
                </ul>
              )}
            </section>
            {actionComposer}
          </>}

          {activeTab === "operations" && renderOperationsSection()}
        </div>

        <aside className="work-item-side-column" aria-label="作品状态与流程">
          <section className="work-item-context-section work-item-status-card" aria-labelledby="work-item-status-title">
            <div className="work-item-section-heading">
              <div><h2 id="work-item-status-title">作品资产状态</h2><p>本地配套与媒体服务核对</p></div>
            </div>
            <dl className="work-item-checklist">
              <div>
                <dt>位置</dt>
                <dd>{stage === "library" ? "媒体库（已入库）" : stage === "import" ? "导入目录（待整理）" : "仅外部来源"}</dd>
              </div>
              <div>
                <dt>主媒体</dt>
                <dd>{effectiveVideoPath ? (isStrm ? "STRM 索引文件" : "本地视频文件") : "未定位"}</dd>
              </div>
              <div>
                <dt>NFO 资料</dt>
                <dd>
                  {localWork.nfoPath ? <span className="is-ok">已就绪</span> : <span className="is-missing">缺失</span>}
                  {!localWork.nfoPath && stage === "library" && <button type="button" className="work-item-inline-action" onClick={jumpToRescrape}>去刮削</button>}
                </dd>
              </div>
              <div>
                <dt>封面与图片</dt>
                <dd>{localWork.images.length ? <span className="is-ok">{localWork.images.length} 张</span> : <span className="is-missing">暂无本地图</span>}</dd>
              </div>
              <div>
                <dt>本地字幕</dt>
                <dd>
                  {localSummary.subtitleCount ? <span className="is-ok">{localSummary.subtitleCount} 个</span> : <span className="is-missing">暂无</span>}
                  {supportsSubtitleSearch && activeTab !== "subtitle" && <a className="work-item-inline-action" href={tabHref("subtitle")}>查找</a>}
                </dd>
              </div>
              {mediaServerItemURL && (
                <div>
                  <dt>媒体服务器</dt>
                  <dd><a className="work-item-inline-action" href={mediaServerItemURL} target="_blank" rel="noopener noreferrer" referrerPolicy="no-referrer">打开条目 ↗</a></dd>
                </div>
              )}
            </dl>
            {(context.workId || context.sourceId || context.path) && (
              <details className="work-item-tech-details">
                <summary>技术标识与完整路径</summary>
                <dl>
                  <div><dt>来源</dt><dd>{sourceLabel(context)}</dd></div>
                  {context.sourceId && <div><dt>来源记录</dt><dd><code>{context.sourceId}</code></dd></div>}
                  {context.workId && <div><dt>工作台 ID</dt><dd><code>{context.workId}</code></dd></div>}
                  {context.path && <div><dt>相对路径</dt><dd><code>{context.path}</code></dd></div>}
                </dl>
              </details>
            )}
          </section>
          {workflowSection}
          {activeTab === "overview" && renderOperationsSection(5)}
        </aside>
      </div>

      <footer className="work-item-footer"><span>此作品链接可复制并在刷新后恢复；路径只包含已配置根目录内的相对路径。</span></footer>

      <MagnetLinks identity={identity} open={magnetOpen} onClose={() => setMagnetOpen(false)} />

      <OperationDetailDialog
        open={Boolean(context.operationId)}
        operation={selectedOperation || operations.find((item) => item.id === context.operationId)}
        events={selectedOperationEvents}
        loading={selectedOperationLoading || itemsLoading}
        error={selectedOperationError || error}
        busy={operationBusy}
        items={operations}
        onClose={closeOperationDialog}
        onCancel={async (id) => {
          if (!onCancelOperation) throw new Error("当前无法中止操作。");
          const updated = await onCancelOperation(id);
          setSelectedOperation(updated);
          await reloadSelectedOperation(id);
          return updated;
        }}
        onSetInboxClosed={async (id, closed) => {
          if (!onSetInboxClosed) throw new Error("当前无法更新待办状态。");
          const updated = await onSetInboxClosed(id, closed);
          setSelectedOperation(updated);
          await reloadSelectedOperation(id);
          return updated;
        }}
        onRetry={onRetryOperation || (async () => { throw new Error("当前无法重试操作。"); })}
        onApply={onApplyPreview || (async () => { throw new Error("当前无法提交整理。"); })}
        onContinueWithMetadata={(operation) => { window.location.hash = operationHref({ ...actionContext, identity: operation.media_key || context.identity }, "folder", operation.id); }}
      />
    </section>
  );
}
