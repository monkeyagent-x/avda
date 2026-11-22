import { useEffect, useRef, useState } from "react";
import { request, requestBlob, type ReleaseMediaLink, type ReleasePreviewImage } from "./api";
import { Button } from "./ui";
import PreviewDialog from "./PreviewDialog";
import { transitionView } from "./motion";

const providerLabels: Record<string, string> = { r18dev: "R18.dev", metatube: "MetaTube", javdb: "JavDB", javbus: "JavBus", dmm: "FANZA" };
const dynamicPreviewProviders = new Set(["r18dev", "metatube", "dmm"]);
const previewProxyPrefixes = ["/api/v1/integrations/javdb/preview-stream/", "/api/v1/release/preview-stream/"];

const imageBlobCache = new Map<string, Blob>();
const imageBlobRequests = new Map<string, Promise<Blob>>();
const imageBlobQueue: Array<() => void> = [];
let activeImageBlobRequests = 0;
const maxConcurrentImageRequests = 4;

function fetchCachedImage(url: string) {
  const cached = imageBlobCache.get(url);
  if (cached) {
    imageBlobCache.delete(url);
    imageBlobCache.set(url, cached);
    return Promise.resolve(cached);
  }
  const existing = imageBlobRequests.get(url);
  if (existing) return existing;
  const request = new Promise<Blob>((resolve, reject) => {
    const run = () => {
      activeImageBlobRequests++;
      void requestBlob("/media/image-preview", { method: "POST", body: JSON.stringify({ url }) })
        .then((blob) => {
          imageBlobCache.set(url, blob);
          while (imageBlobCache.size > 80) imageBlobCache.delete(imageBlobCache.keys().next().value!);
          resolve(blob);
        })
        .catch(reject)
        .finally(() => {
          imageBlobRequests.delete(url);
          activeImageBlobRequests--;
          imageBlobQueue.shift()?.();
        });
    };
    if (activeImageBlobRequests < maxConcurrentImageRequests) run();
    else imageBlobQueue.push(run);
  });
  imageBlobRequests.set(url, request);
  return request;
}

function formatCheckedAt(value: string) {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? "" : new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" }).format(date);
}

function safeImageURL(value: string) {
  try {
    const url = new URL(value);
    return url.protocol === "https:" && !url.username && !url.password && !url.hash ? url.href : "";
  } catch {
    return "";
  }
}

function safeVideoURL(value: string) {
  try {
    const basePath = import.meta.env.BASE_URL.endsWith("/") ? import.meta.env.BASE_URL.slice(0, -1) : import.meta.env.BASE_URL;
    const proxyPrefix = previewProxyPrefixes.find((prefix) => value.startsWith(prefix));
    const candidate = proxyPrefix ? `${basePath}${value}` : value;
    const url = new URL(candidate, window.location.origin);
    if (url.username || url.password || url.hash) return "";
    if (url.protocol === "https:") return url.href;
    return url.origin === window.location.origin && previewProxyPrefixes.some((prefix) => url.pathname.includes(prefix)) ? url.href : "";
  } catch {
    return "";
  }
}

function useRemoteImage(url: string, enabled: boolean, attempt: number) {
  const [state, setState] = useState<{ src: string; status: "idle" | "loading" | "ready" | "error" }>({ src: "", status: "idle" });
  useEffect(() => {
    if (!enabled || !url) { setState({ src: "", status: "idle" }); return; }
    let active = true;
    let objectURL = "";
    setState({ src: "", status: "loading" });
    void fetchCachedImage(url).then((blob) => {
      if (!active) return;
      objectURL = URL.createObjectURL(blob);
      setState({ src: objectURL, status: "ready" });
    }).catch(() => {
      if (active) setState({ src: "", status: "error" });
    });
    return () => {
      active = false;
      if (objectURL) URL.revokeObjectURL(objectURL);
    };
  }, [url, enabled, attempt]);
  return state;
}

function GalleryTile({
  image, index, title, transitioning, onOpen,
}: {
  image: ReleasePreviewImage; index: number; title: string; transitioning: boolean; onOpen: (src: string) => void;
}) {
  const frameRef = useRef<HTMLButtonElement>(null);
  const [visible, setVisible] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const url = safeImageURL(image.url);
  const preview = useRemoteImage(url, visible, attempt);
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

  const retryOrOpen = () => {
    if (preview.status === "error") setAttempt((value) => value + 1);
    else if (preview.src) onOpen(preview.src);
  };

  return (
    <button
      ref={frameRef}
      className={`release-watch-gallery-tile${preview.status === "error" ? " is-error" : ""}`}
      type="button"
      disabled={preview.status === "idle" || preview.status === "loading" || !url}
      aria-label={preview.status === "error" ? `重试读取第 ${index + 1} 张预览图` : `查看第 ${index + 1} 张预览图：${title}`}
      onClick={retryOrOpen}
    >
      {preview.src
        ? <img src={preview.src} alt={`${title}，预览图 ${index + 1}`} loading="lazy" referrerPolicy="no-referrer" style={{ viewTransitionName: transitioning ? "avda-media-image" : "none" }} />
        : <span>{preview.status === "error" ? "图片暂不可用 · 点击重试" : "正在读取预览图…"}</span>}
    </button>
  );
}

export function ReleaseWatchGallery({
  title, number, images, videos, releaseDate, checkedAt, galleryCheckedAt,
}: {
  title: string; number?: string; images: ReleasePreviewImage[]; videos: ReleaseMediaLink[]; releaseDate?: string; checkedAt?: string; galleryCheckedAt?: string;
}) {
  const [selectedIndex, setSelectedIndex] = useState<number | null>(null);
  const [selectedVideoIndex, setSelectedVideoIndex] = useState<number | null>(null);
  const [selectedSrc, setSelectedSrc] = useState("");
  const [transitioningURL, setTransitioningURL] = useState("");
  const [attempt, setAttempt] = useState(0);
  const [videoAttempt, setVideoAttempt] = useState(0);
  const [videoFailed, setVideoFailed] = useState(false);
  const [videoLoading, setVideoLoading] = useState(false);
  const sectionRef = useRef<HTMLElement>(null);
  const videoRef = useRef<HTMLVideoElement>(null);
  const [prefetchEnabled, setPrefetchEnabled] = useState(false);
  const usableImages = images.filter((image) => safeImageURL(image.url));
  const usableVideos = videos.filter((video) => video.kind === "preview_video" && (
    !!safeVideoURL(video.url) ||
    (!!video.resolve_url && video.provider === "javdb" && !!safeVideoURL(video.resolve_url)) ||
    (!!video.resolve_provider && dynamicPreviewProviders.has(video.resolve_provider)) ||
    (video.provider === "javbus" && !!number)
  ));
  const currentImage = selectedIndex === null ? undefined : usableImages[selectedIndex];
  const currentVideo = selectedVideoIndex === null ? undefined : usableVideos[selectedVideoIndex];
  const currentURL = currentImage ? safeImageURL(currentImage.url) : "";
  const fetchedPreview = useRemoteImage(currentURL, selectedIndex !== null && !selectedSrc, attempt);
  const fullPreview = selectedSrc ? { src: selectedSrc, status: "ready" as const } : fetchedPreview;
  const releaseTime = releaseDate ? Date.parse(`${releaseDate}T23:59:59`) : Number.NaN;
  const notReleased = Number.isFinite(releaseTime) && releaseTime > Date.now();

  useEffect(() => {
    const video = videoRef.current;
    if (!video || selectedVideoIndex === null || !currentVideo) return;
    let active = true;
    let hls: { destroy: () => void } | null = null;
    const controller = new AbortController();
    setVideoFailed(false);
    setVideoLoading(true);
    const failPlayback = () => {
      if (!active) return;
      setVideoLoading(false);
      if (selectedVideoIndex + 1 < usableVideos.length) {
        setSelectedVideoIndex(selectedVideoIndex + 1);
        setVideoAttempt(0);
      } else {
        setVideoFailed(true);
      }
    };

    void (async () => {
      let playbackURL = "";
      if (currentVideo.resolve_url) {
        const resolved = await request<{ url: string }>("/integrations/javdb/preview-url", {
          method: "POST",
          body: JSON.stringify({ resolver_url: currentVideo.resolve_url }),
          signal: controller.signal,
        });
        playbackURL = safeVideoURL(resolved.url);
      } else if (currentVideo.provider === "javbus" && number) {
        const resolved = await request<{ url: string }>("/release/preview-url", {
          method: "POST",
          body: JSON.stringify({ provider: "javbus", number }),
          signal: controller.signal,
        });
        playbackURL = safeVideoURL(resolved.url);
      } else if (currentVideo.resolve_provider && number) {
        const resolved = await request<{ url: string }>("/release/preview-url", {
          method: "POST",
          body: JSON.stringify({ provider: currentVideo.resolve_provider, number }),
          signal: controller.signal,
        });
        playbackURL = safeVideoURL(resolved.url);
      } else {
        playbackURL = safeVideoURL(currentVideo.url);
      }
      if (!playbackURL) throw new Error("预告地址无效");
      if (!active) return;

      const videoURL = new URL(playbackURL);
      const isHLS = videoURL.pathname.toLowerCase().endsWith(".m3u8") || previewProxyPrefixes.some((prefix) => videoURL.pathname.includes(prefix));
      if (!isHLS) {
        video.src = playbackURL;
        setVideoLoading(false);
        return;
      }

      const supportsNativeHLS = !!video.canPlayType("application/vnd.apple.mpegurl");
      if (supportsNativeHLS && "ManagedMediaSource" in window) {
        video.src = playbackURL;
        setVideoLoading(false);
        return;
      }
      const { default: Hls } = await import("hls.js");
      if (!active) return;
      if (Hls.isSupported()) {
        const instance = new Hls({ enableWorker: true });
        hls = instance;
        instance.on(Hls.Events.ERROR, (_event, data) => {
          if (active && data.fatal) failPlayback();
        });
        instance.on(Hls.Events.MANIFEST_PARSED, () => {
          if (active) setVideoLoading(false);
        });
        instance.on(Hls.Events.MEDIA_ATTACHED, () => instance.loadSource(playbackURL));
        instance.attachMedia(video);
        return;
      }
      if (supportsNativeHLS) {
        video.src = playbackURL;
        setVideoLoading(false);
        return;
      }
      throw new Error("当前浏览器不支持 HLS 预告视频");
    })().catch(() => failPlayback());

    return () => {
      active = false;
      controller.abort();
      hls?.destroy();
      video.pause();
      video.removeAttribute("src");
      video.load();
    };
  }, [currentVideo?.resolve_url, currentVideo?.url, selectedVideoIndex, usableVideos.length, videoAttempt]);

  useEffect(() => {
    const section = sectionRef.current;
    if (!section) return;
    if (!("IntersectionObserver" in window)) { setPrefetchEnabled(true); return; }
    const observer = new IntersectionObserver((entries) => {
      if (entries.some((entry) => entry.isIntersecting)) {
        setPrefetchEnabled(true);
        observer.disconnect();
      }
    }, { rootMargin: "420px" });
    observer.observe(section);
    return () => observer.disconnect();
  }, []);

  useEffect(() => {
    if (!prefetchEnabled) return;
    for (const image of usableImages) {
      const url = safeImageURL(image.url);
      if (url) void fetchCachedImage(url).catch(() => undefined);
    }
  }, [prefetchEnabled, images]);

  useEffect(() => {
    if (selectedIndex === null || usableImages.length < 2) return;
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === "ArrowLeft") {
        event.preventDefault();
        movePreview(-1);
      } else if (event.key === "ArrowRight") {
        event.preventDefault();
        movePreview(1);
      }
    };
    window.addEventListener("keydown", handleKeyDown);
    return () => window.removeEventListener("keydown", handleKeyDown);
  }, [selectedIndex, usableImages.length]);

  const openPreview = (index: number, src: string) => {
    const image = usableImages[index];
    if (!image) return;
    transitionView({
      scope: "media-image",
      before: () => setTransitioningURL(image.url),
      update: () => { setSelectedIndex(index); setSelectedVideoIndex(null); setSelectedSrc(src); setTransitioningURL(""); },
      fallback: () => { setSelectedIndex(index); setSelectedVideoIndex(null); setSelectedSrc(src); setTransitioningURL(""); },
      after: () => setTransitioningURL(""),
    });
    if (!src) setAttempt((value) => value + 1);
  };

  const closePreview = () => {
    if (selectedIndex === null) {
      setSelectedVideoIndex(null);
      setVideoFailed(false);
      return;
    }
    const image = usableImages[selectedIndex];
    transitionView({
      scope: "media-image",
      update: () => { setSelectedIndex(null); setSelectedVideoIndex(null); setSelectedSrc(""); setTransitioningURL(image?.url || ""); },
      fallback: () => { setSelectedIndex(null); setSelectedSrc(""); },
      after: () => setTransitioningURL(""),
    });
  };

  const movePreview = (offset: number) => {
    if (selectedIndex === null || usableImages.length < 2) return;
    setSelectedSrc("");
    setAttempt(0);
    setSelectedIndex((selectedIndex + offset + usableImages.length) % usableImages.length);
  };

  const openVideo = (index: number) => {
    setSelectedIndex(null);
    setSelectedSrc("");
    setSelectedVideoIndex(index);
    setVideoAttempt(0);
    setVideoFailed(false);
  };

  if (!usableImages.length && !usableVideos.length) {
    const checkedLabel = galleryCheckedAt ? formatCheckedAt(galleryCheckedAt) : "";
    return <p className="release-watch-gallery-empty">
      {checkedLabel
        ? <>当前没有可展示的预览图 · 最近查找 {checkedLabel}{notReleased ? " · 发行日期未到，来源之后可能更新" : ""}</>
        : checkedAt ? "元数据已读取，图库来源尚未核对。" : "图库来源尚未核对。"}
    </p>;
  }

  const imageOverflow = usableImages.length > (usableVideos.length ? 3 : 4);
  const visibleCount = imageOverflow ? (usableVideos.length ? 2 : 3) : usableImages.length;
  const providers = [...new Set([
    ...usableVideos.map((video) => video.provider || ""),
    ...usableImages.map((image) => image.provider || ""),
  ].filter(Boolean).map((id) => providerLabels[id] || id))];
  const provider = providers.join("、") || "作品来源";
  return (
    <section ref={sectionRef} className="release-watch-gallery" aria-label={`${number ? `${number} ` : ""}${title}的图片和视频预览`}>
      <div className="release-watch-gallery-heading"><strong>预览</strong><span>{usableImages.length} 张图片{usableVideos.length ? ` · ${usableVideos.length} 段视频` : ""} · {provider}</span></div>
      <div className="release-watch-gallery-grid">
        {usableVideos.length > 0 && <button className="release-watch-gallery-tile release-watch-gallery-video-tile" type="button" onClick={() => openVideo(0)} aria-label={`播放 ${providerLabels[usableVideos[0].provider || ""] || "来源"} 预览视频`}>
          <span className="release-watch-video-play" aria-hidden="true">▶</span><strong>播放预览</strong><small>{providerLabels[usableVideos[0].provider || ""] || usableVideos[0].provider || "预览视频"}</small>
        </button>}
        {usableImages.slice(0, visibleCount).map((image, index) => (
          <GalleryTile
            key={image.url}
            image={image}
            index={index}
            title={title}
            transitioning={!currentImage && transitioningURL === image.url}
            onOpen={(src) => openPreview(index, src)}
          />
        ))}
        {imageOverflow && <button className="release-watch-gallery-more" type="button" onClick={() => openPreview(visibleCount, "")} aria-label={`查看剩余 ${usableImages.length - visibleCount} 张预览图`}><strong>+{usableImages.length - visibleCount}</strong><span>张预览</span></button>}
      </div>
      <PreviewDialog
        open={selectedIndex !== null || selectedVideoIndex !== null}
        title={`${number ? `${number} · ` : ""}${title} · ${currentVideo ? "预览视频" : "预览图"}`}
        description={currentVideo ? `${providerLabels[currentVideo.provider || ""] || currentVideo.provider || "来源"} · 直接从来源播放` : `${providerLabels[currentImage?.provider || ""] || currentImage?.provider || provider} · ${(selectedIndex ?? 0) + 1}/${usableImages.length}`}
        className="image-preview-dialog release-watch-gallery-dialog"
        onClose={closePreview}
      >
        {currentImage && <div className="release-watch-gallery-viewer">
          {fullPreview.src
            ? <img className="metadata-image-full" src={fullPreview.src} alt={`${title}，预览图 ${(selectedIndex ?? 0) + 1}`} style={{ viewTransitionName: "avda-media-image" }} />
            : <p role={fullPreview.status === "error" ? "alert" : "status"}>{fullPreview.status === "error" ? "预览图读取失败。" : "正在读取预览图…"}</p>}
          {fullPreview.status === "error" && <Button type="button" onClick={() => setAttempt((value) => value + 1)}>重试读取</Button>}
          {usableImages.length > 1 && <div className="release-watch-gallery-navigation"><Button type="button" onClick={() => movePreview(-1)}>上一张</Button><span>{(selectedIndex ?? 0) + 1} / {usableImages.length}</span><Button type="button" onClick={() => movePreview(1)}>下一张</Button></div>}
        </div>}
        {currentVideo && <div className="release-watch-gallery-viewer release-watch-video-viewer">
          {!videoFailed ? <video key={`${currentVideo.url}:${videoAttempt}`} ref={videoRef} controls playsInline preload="metadata" onError={() => {
            setVideoLoading(false);
            if (selectedVideoIndex !== null && selectedVideoIndex + 1 < usableVideos.length) {
              setSelectedVideoIndex(selectedVideoIndex + 1);
              setVideoAttempt(0);
            } else {
              setVideoFailed(true);
            }
          }} /> : <p role="alert">这个预览地址暂时无法播放。</p>}
          {videoLoading && !videoFailed && <p role="status">正在从来源获取预告地址…</p>}
          {usableVideos.length > 1 && <div className="release-watch-gallery-navigation"><span>来源</span>{usableVideos.map((video, index) => <Button key={`${video.provider}:${video.url}`} type="button" aria-pressed={selectedVideoIndex === index} onClick={() => openVideo(index)}>{providerLabels[video.provider || ""] || video.provider || `来源 ${index + 1}`}</Button>)}</div>}
          {videoFailed && <Button type="button" onClick={() => { setVideoFailed(false); setVideoAttempt((value) => value + 1); }}>重试播放</Button>}
        </div>}
      </PreviewDialog>
    </section>
  );
}
