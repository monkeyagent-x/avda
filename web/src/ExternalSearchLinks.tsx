import { AppIcon } from "./AppIcon";

export function workNumberSearchTerm(value?: string) {
  const candidate = value?.trim().toUpperCase().replace(/\s+/g, "") || "";
  return /^[A-Z][A-Z0-9]{0,19}-[0-9]{2,8}[A-Z0-9-]*$/.test(candidate) ? candidate : "";
}

type SearchSite = "jable" | "missav" | "javbus" | "javdb";

function externalSearchURL(site: SearchSite, query: string) {
  const normalized = query.trim().replace(/\s+/g, " ");
  if (!normalized || normalized.length > 120) return "";
  try {
    const path = encodeURIComponent(normalized);
    if (site === "jable") return `https://jable.tv/search/${path}/`;
    if (site === "missav") return `https://missav.ws/en/search/${path}`;
    if (site === "javbus") return `https://www.javbus.com/searchstar/${path}`;
    return `https://javdb.com/search?f=actor&q=${path}`;
  } catch {
    return "";
  }
}

export function ExternalSearchLinks({
  query,
  className = "",
  ariaLabel = "外部站点搜索",
}: {
  query?: string;
  className?: string;
  ariaLabel?: string;
}) {
  const jableURL = query ? externalSearchURL("jable", query) : "";
  const missavURL = query ? externalSearchURL("missav", query) : "";
  if (!jableURL && !missavURL) return null;

  return (
    <span className={`external-search-links ${className}`.trim()} role="group" aria-label={ariaLabel}>
      {jableURL && <a href={jableURL} target="_blank" rel="noopener noreferrer">Jable <AppIcon name="external" size={12} /></a>}
      {missavURL && <a href={missavURL} target="_blank" rel="noopener noreferrer">MissAV <AppIcon name="external" size={12} /></a>}
    </span>
  );
}

export function ActorExternalSearchLinks({
  query,
  className = "",
  ariaLabel = "演员外部搜索",
}: {
  query?: string;
  className?: string;
  ariaLabel?: string;
}) {
  const links = ([
    ["javdb", "JavDB"],
    ["javbus", "JavBus"],
    ["jable", "Jable"],
    ["missav", "MissAV"],
  ] as const).flatMap(([site, label]) => {
    const href = query ? externalSearchURL(site, query) : "";
    return href ? [{ href, label }] : [];
  });
  if (!links.length) return null;

  return (
    <details className={`actor-search-popover ${className}`.trim()}>
      <summary title={ariaLabel} aria-label={ariaLabel}><AppIcon name="external" size={12} /><span>外站</span></summary>
      <div className="actor-search-popover-menu" role="group" aria-label={ariaLabel}>
        {links.map((link) => <a key={link.label} href={link.href} target="_blank" rel="noopener noreferrer">{link.label}<AppIcon name="external" size={12} /></a>)}
      </div>
    </details>
  );
}
