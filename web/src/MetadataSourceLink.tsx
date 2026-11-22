import type { Source } from "./api";

type MetadataSource = Partial<Source> | { adapter?: string; upstream?: string; url?: string; manual?: boolean; locked?: boolean };

function allowedHost(host: string, domains: string[]) {
  return domains.some((domain) => host === domain || host.endsWith(`.${domain}`));
}

export function metadataSourceURL(source?: MetadataSource) {
  if (!source || source.manual || !source.url) return "";
  try {
    const url = new URL(source.url);
    const host = url.hostname.toLowerCase();
    if (url.protocol !== "https:" || url.username || url.password || (url.port && url.port !== "443")) return "";
    if (source.adapter === "r18dev" && allowedHost(host, ["r18.dev"])) return url.href;
    if (source.adapter === "javdb" && allowedHost(host, ["javdb.com"])) return url.href;
    if (source.adapter === "dmm" && allowedHost(host, ["dmm.co.jp", "dmm.com"])) return url.href;
    if (source.adapter !== "metatube") return "";
    const upstream = (source.upstream || "").trim().toLowerCase().replace(/[^a-z0-9]/g, "");
    const providerDomains: Record<string, string[]> = {
      jav321: ["jav321.com"], javdb: ["javdb.com"], javbus: ["javbus.com"],
      fanza: ["dmm.co.jp", "dmm.com"], dmm: ["dmm.co.jp", "dmm.com"],
      mgstage: ["mgstage.com"], heyzo: ["heyzo.com"], tokyohot: ["tokyo-hot.com"],
    };
    const domains = providerDomains[upstream];
    return domains && allowedHost(host, domains) ? url.href : "";
  } catch {
    return "";
  }
}

export function metadataSourceText(source?: MetadataSource) {
  if (!source) return "来源未标注";
  if (source.manual) return source.locked ? "人工修订 · 已锁定" : "人工修订";
  return [source.adapter, source.upstream].filter(Boolean).join(" · ") || "来源未标注";
}

export function MetadataSourceLink({ source, className = "metadata-source-link" }: { source?: MetadataSource; className?: string }) {
  const label = metadataSourceText(source);
  const href = metadataSourceURL(source);
  return href
    ? <a className={className} href={href} target="_blank" rel="noopener noreferrer" aria-label={`打开元数据来源：${label}`}>{label}<span aria-hidden="true"> ↗</span></a>
    : <span className={className}>{label}</span>;
}
