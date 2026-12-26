import { useEffect, useRef, useState } from "react";
import { requestBlob } from "./api";

function safeURL(value: string) {
  try {
    const url = new URL(value);
    return (url.protocol === "https:" || url.protocol === "http:") && !url.username && !url.password && !url.hash ? url.href : "";
  } catch {
    return "";
  }
}

export default function CachedExternalImage({
  src, alt, className, onError, onLoad,
}: {
  src: string; alt: string; className?: string; onError?: (image: HTMLImageElement) => void; onLoad?: (image: HTMLImageElement) => void;
}) {
  const imageRef = useRef<HTMLImageElement>(null);
  const onErrorRef = useRef(onError);
  const onLoadRef = useRef(onLoad);
  const [visible, setVisible] = useState(false);
  const [cachedSrc, setCachedSrc] = useState("");
  const url = safeURL(src);
  onErrorRef.current = onError;
  onLoadRef.current = onLoad;

  useEffect(() => {
    const image = imageRef.current;
    if (!image) return;
    if (!("IntersectionObserver" in window)) { setVisible(true); return; }
    const observer = new IntersectionObserver((entries) => {
      if (entries.some((entry) => entry.isIntersecting)) {
        setVisible(true);
        observer.disconnect();
      }
    }, { rootMargin: "220px" });
    observer.observe(image);
    return () => observer.disconnect();
  }, []);

  useEffect(() => {
    if (!visible || !url) { setCachedSrc(""); return; }
    const controller = new AbortController();
    let active = true;
    let objectURL = "";
    setCachedSrc("");
    void requestBlob("/media/image-preview", {
      method: "POST",
      body: JSON.stringify({ url }),
      signal: controller.signal,
    }).then((blob) => {
      if (!active) return;
      objectURL = URL.createObjectURL(blob);
      setCachedSrc(objectURL);
    }).catch(() => {
      if (active && !controller.signal.aborted && imageRef.current) onErrorRef.current?.(imageRef.current);
    });
    return () => {
      active = false;
      controller.abort();
      if (objectURL) URL.revokeObjectURL(objectURL);
    };
  }, [url, visible]);

  return <img ref={imageRef} src={cachedSrc || undefined} className={className} alt={alt} loading="lazy" referrerPolicy="no-referrer" onLoad={(event) => onLoadRef.current?.(event.currentTarget)} onError={(event) => onErrorRef.current?.(event.currentTarget)} />;
}
