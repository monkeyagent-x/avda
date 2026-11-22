import { useEffect, useRef, useState } from "react";
import { requestBlob } from "./api";

export default function JellyfinCover({ itemId, title, className = "" }: { itemId: string; title: string; className?: string }) {
  const frameRef = useRef<HTMLSpanElement>(null);
  const [visible, setVisible] = useState(false);
  const [src, setSrc] = useState("");
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    const frame = frameRef.current;
    if (!frame) return;
    if (!("IntersectionObserver" in window)) { setVisible(true); return; }
    const observer = new IntersectionObserver((entries) => {
      if (entries.some((entry) => entry.isIntersecting)) {
        setVisible(true);
        observer.disconnect();
      }
    }, { rootMargin: "220px" });
    observer.observe(frame);
    return () => observer.disconnect();
  }, []);

  useEffect(() => {
    if (!visible || !itemId) return;
    let active = true;
    let objectURL = "";
    const controller = new AbortController();
    void requestBlob(`/integrations/jellyfin/items/${encodeURIComponent(itemId)}/image`, { signal: controller.signal }).then((blob) => {
      if (!active) return;
      objectURL = URL.createObjectURL(blob);
      setSrc(objectURL);
    }).catch(() => { if (active && !controller.signal.aborted) setFailed(true); });
    return () => {
      active = false;
      controller.abort();
      if (objectURL) URL.revokeObjectURL(objectURL);
    };
  }, [itemId, visible]);

  return <span className={`jellyfin-cover ${className}`} ref={frameRef} aria-label={`${title} 封面`}>
    {src ? <img src={src} alt={`${title} 封面`} loading="lazy" /> : <span className="jellyfin-cover-placeholder">{failed ? "封面暂不可用" : "正在读取封面"}</span>}
  </span>;
}
