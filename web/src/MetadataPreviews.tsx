import { useEffect, useMemo, useRef, useState } from "react";
import { request, requestBlob, type MetadataResult, type NFOPreviewResponse, type Source } from "./api";
import { Button } from "./ui";
import PreviewDialog from "./PreviewDialog";
import { transitionView } from "./motion";
import { MetadataSourceLink } from "./MetadataSourceLink";

type MetadataImage = { url: string; field: string; labels: string[] };

function safeImageURL(value: unknown): string {
  if (typeof value !== "string" || !value.trim() || value.length > 4096) return "";
  try {
    const url = new URL(value.trim());
    if ((url.protocol !== "http:" && url.protocol !== "https:") || !url.hostname || url.username || url.password || url.hash) return "";
    return url.href;
  } catch {
    return "";
  }
}

function sourceText(source?: Source) {
  if (!source) return "元数据来源未记录";
  if (source.manual) return source.locked ? "人工修订 · 已锁定" : "人工修订";
  return [source.adapter, source.upstream].filter(Boolean).join(" / ") || "元数据来源未记录";
}

function collectImages(metadata: Record<string, unknown>): { images: MetadataImage[]; invalid: number; truncated: boolean } {
  const candidates: { value: unknown; field: string; label: string }[] = [
    { value: metadata.cover_url, field: "cover_url", label: "封面" },
    { value: metadata.poster_url, field: "poster_url", label: "海报" },
  ];
  const screenshots = Array.isArray(metadata.screenshots) ? metadata.screenshots : [];
  screenshots.slice(0, 10).forEach((value, index) => candidates.push({ value, field: "screenshots", label: `预览图 ${index + 1}` }));
  const images: MetadataImage[] = [];
  const byURL = new Map<string, MetadataImage>();
  let invalid = 0;
  for (const candidate of candidates) {
    if (candidate.value == null || candidate.value === "") continue;
    const url = safeImageURL(candidate.value);
    if (!url) { invalid++; continue; }
    const existing = byURL.get(url);
    if (existing) {
      existing.labels.push(candidate.label);
      continue;
    }
    const image = { url, field: candidate.field, labels: [candidate.label] };
    images.push(image);
    byURL.set(url, image);
  }
  return { images, invalid, truncated: screenshots.length > 10 };
}

function useRemoteImage(url: string, enabled: boolean, attempt: number) {
  const [state, setState] = useState<{ src: string; status: "idle" | "loading" | "ready" | "error" }>({ src: "", status: "idle" });
  useEffect(() => {
    if (!enabled || !url) { setState({ src: "", status: "idle" }); return; }
    const controller = new AbortController();
    let active = true;
    let objectURL = "";
    setState({ src: "", status: "loading" });
    void requestBlob("/media/image-preview", {
      method: "POST",
      body: JSON.stringify({ url }),
      signal: controller.signal,
    }).then((blob) => {
      if (!active) return;
      objectURL = URL.createObjectURL(blob);
      setState({ src: objectURL, status: "ready" });
    }).catch(() => {
      if (active && !controller.signal.aborted) setState({ src: "", status: "error" });
    });
    return () => {
      active = false;
      controller.abort();
      if (objectURL) URL.revokeObjectURL(objectURL);
    };
  }, [url, enabled, attempt]);
  return state;
}

function MetadataImageTile({ image, source, onOpen, transitioning }: { image: MetadataImage; source?: Source; onOpen: (src: string) => void; transitioning: boolean }) {
  const frameRef = useRef<HTMLDivElement>(null);
  const [visible, setVisible] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const preview = useRemoteImage(image.url, visible, attempt);
  useEffect(() => {
    const frame = frameRef.current;
    if (!frame) return;
    if (!("IntersectionObserver" in window)) { setVisible(true); return; }
    const observer = new IntersectionObserver((entries) => {
      if (entries.some((entry) => entry.isIntersecting)) {
        setVisible(true);
        observer.disconnect();
      }
    }, { rootMargin: "180px" });
    observer.observe(frame);
    return () => observer.disconnect();
  }, []);

  return (
    <div className={`metadata-image-item${image.field === "screenshots" ? " is-screenshot" : " is-cover"}`} ref={frameRef}>
      <button
        className="metadata-image-frame"
        type="button"
        disabled={preview.status === "loading" || preview.status === "idle"}
        aria-label={preview.status === "error" ? `重试读取${image.labels.join("、")}` : `查看${image.labels.join("、")}`}
        onClick={() => preview.status === "error" ? setAttempt((value) => value + 1) : preview.src && onOpen(preview.src)}
      >
        {preview.src ? <img src={preview.src} alt={image.labels.join("、")} style={{ viewTransitionName: transitioning ? "avda-media-image" : "none" }} /> : <span>{preview.status === "error" ? "图片暂不可用 · 点击重试" : "正在读取图片…"}</span>}
      </button>
      <div className="metadata-image-caption">
        <strong>{image.labels.join(" / ")}</strong>
        <small><MetadataSourceLink source={source} /></small>
      </div>
    </div>
  );
}

export function MetadataImageGallery({ result }: { result: MetadataResult }) {
  const collected = useMemo(() => collectImages(result.metadata || {}), [result.metadata]);
  const [selected, setSelected] = useState<{ image: MetadataImage; src: string } | null>(null);
  const [transitioningURL, setTransitioningURL] = useState("");

  const openPreview = (image: MetadataImage, src: string) => transitionView({
    scope: "media-image",
    before: () => setTransitioningURL(image.url),
    update: () => { setSelected({ image, src }); setTransitioningURL(""); },
    fallback: () => { setSelected({ image, src }); setTransitioningURL(""); },
    after: () => setTransitioningURL(""),
  });

  const closePreview = () => {
    if (!selected) return;
    const image = selected.image;
    transitionView({
      scope: "media-image",
      update: () => { setSelected(null); setTransitioningURL(image.url); },
      fallback: () => setSelected(null),
      after: () => setTransitioningURL(""),
    });
  };

  if (!collected.images.length && !collected.invalid) return null;
  return (
    <section className="metadata-image-gallery" aria-labelledby="metadata-image-gallery-title">
      <header>
        <h3 id="metadata-image-gallery-title">封面与预览图</h3>
        <span>{collected.images.length} 张可预览</span>
      </header>
      {collected.images.length > 0 && (
        <div className="metadata-image-grid">
          {collected.images.map((image) => (
            <MetadataImageTile
              key={image.url}
              image={image}
              source={result.provenance?.[image.field]}
              transitioning={!selected && transitioningURL === image.url}
              onOpen={(src) => openPreview(image, src)}
            />
          ))}
        </div>
      )}
      {collected.invalid > 0 && <p className="preview-footnote">{collected.invalid} 个图片地址格式无效，已跳过。</p>}
      {collected.truncated && <p className="preview-footnote">截图较多，仅展示前 10 张。</p>}
      <PreviewDialog open={!!selected} title={selected?.image.labels.join(" / ") || "图片预览"} description={selected ? sourceText(result.provenance?.[selected.image.field]) : undefined} className="image-preview-dialog" onClose={closePreview}>
        {selected && <img className="metadata-image-full" src={selected.src} alt={selected.image.labels.join("、")} style={{ viewTransitionName: "avda-media-image" }} />}
      </PreviewDialog>
    </section>
  );
}

export function GeneratedNFOPreviewButton({ metadata }: { metadata: Record<string, unknown> | undefined }) {
  const number = typeof metadata?.number === "string" ? metadata.number.trim() : "";
  const title = typeof metadata?.title === "string" ? metadata.title.trim() : "";
  const canPreview = !!number && !!title;
  const [open, setOpen] = useState(false);
  const [content, setContent] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);

  const showPreview = async () => {
    if (!metadata || !canPreview || loading) return;
    setOpen(true);
    setError("");
    setContent("");
    setLoading(true);
    try {
      const result = await request<NFOPreviewResponse>("/nfo-preview", {
        method: "POST",
        body: JSON.stringify({ metadata }),
      });
      setContent(result.content);
    } catch (previewError) {
      setError(previewError instanceof Error ? previewError.message : "生成 NFO 预览失败，请稍后重试。");
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="nfo-preview-action">
      <Button type="button" aria-busy={loading} disabled={!canPreview || loading} onClick={() => void showPreview()}>{loading && <span className="avda-button-activity" aria-hidden="true"/>}{loading ? "正在生成预览…" : "预览生成的 NFO"}</Button>
      {!canPreview && <small>补齐作品编号和标题后可预览。</small>}
      <PreviewDialog open={open} title="NFO 正文" description="这是文件整理时会写入的 XML 内容。此次预览只读取当前元数据，不会写入文件。" className="nfo-preview-dialog" onClose={() => setOpen(false)}>
        {error ? <p className="preview-error" role="alert">{error}</p> : loading ? <p className="preview-state" role="status" aria-busy="true">正在按当前格式生成 NFO…</p> : <pre className="nfo-source">{content}</pre>}
      </PreviewDialog>
    </div>
  );
}
