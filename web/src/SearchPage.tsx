import { useEffect, useRef, useState, type FormEvent } from "react";
import { Button, Checkbox, Input } from "./ui";
import { AppIcon, type AppIconName } from "./AppIcon";
import CachedExternalImage from "./CachedExternalImage";
import { request, type MediaRoot, type SearchSource, type UnifiedSearchResponse, type UnifiedSearchSourceResult } from "./api";
import type { WorkContext } from "./workContext";
import JellyfinCover from "./JellyfinCover";
import { AddToReleaseListButton } from "./AddToReleaseListButton";
import { ActorExternalSearchLinks, ExternalSearchLinks, workNumberSearchTerm } from "./ExternalSearchLinks";
import { MagnetSearchResults } from "./MagnetLinks";

const sourceOptions: { id: SearchSource; name: string; detail: string }[] = [
  { id: "javdb", name: "JavDB", detail: "站点候选与封面" },
  { id: "metatube", name: "MetaTube", detail: "已配置时优先查询" },
  { id: "r18dev", name: "R18.dev", detail: "备用番号查询来源" },
  { id: "jellyfin", name: "媒体服务器", detail: "Jellyfin 或 Emby 的媒体库条目" },
  { id: "local", name: "本地目录", detail: "已配置目录中的视频和 STRM 索引" },
  { id: "notion", name: "Notion", detail: "个人目录记录" },
];

const statusLabels: Record<UnifiedSearchSourceResult["status"], string> = {
  ok: "已查询",
  not_configured: "未配置",
  unsupported_query: "仅支持番号",
  authentication_required: "需要登录",
  challenge: "站点验证",
  rate_limited: "请求受限",
  identity_conflict: "身份待核",
  protocol_error: "数据格式异常",
  timeout: "超时",
  unavailable: "暂不可用",
  forbidden: "访问被拒",
  cancelled: "已取消",
  error: "查询失败",
};

function sourceName(source: SearchSource) {
  return sourceOptions.find((option) => option.id === source)?.name || source;
}

function sourceIcon(source: SearchSource): AppIconName {
  return ({ javdb: "film", metatube: "metadata", r18dev: "search", jellyfin: "jellyfin", local: "folder", notion: "document" } as const)[source];
}

function notConfiguredHint(source: SearchSource) {
  if (source === "metatube") return "请先在服务与设置中配置 MetaTube 服务地址。";
  if (source === "r18dev") return "R18.dev 是公开的番号查询来源，无需单独配置。";
  if (source === "javdb") return "请先在设置页导入 Cookie 或完成专用浏览器登录。";
  if (source === "notion") return "请先在 Notion 页配置 Token 并选择 data source。";
  if (source === "local") return "请先在设置页填写导入目录或媒体库目录，并确保 AVDA 对目录有读取权限。";
  return "请先在设置页配置媒体服务器地址和 API Key。";
}

function displayDate(value?: string) {
  if (!value) return "";
  const parsed = new Date(value);
  return Number.isNaN(parsed.valueOf()) ? value : parsed.toLocaleDateString("zh-CN");
}

function safeR18ActressURL(value?: string) {
  if (!value) return "";
  try {
    const url = new URL(value);
    return url.protocol === "https:" && url.hostname === "r18.dev" && url.pathname === "/videos/vod/movies/list/" && url.searchParams.get("type") === "actress" && /^\d+$/.test(url.searchParams.get("id") || "") ? url.href : "";
  } catch { return ""; }
}

function safeSearchURL(value?: string, source?: SearchSource) {
  if (!value || !source) return "";
  try {
    const url = new URL(value);
    const host = url.hostname.toLowerCase();
    if ((url.protocol !== "https:" && !(source === "jellyfin" && url.protocol === "http:")) || url.username || url.password || (url.port && url.port !== (url.protocol === "https:" ? "443" : "80"))) return "";
    if (source === "javdb" && (host === "javdb.com" || host.endsWith(".javdb.com"))) return url.href;
    if (source === "r18dev" && (host === "r18.dev" || host.endsWith(".r18.dev"))) return url.href;
    if (source === "metatube" && ["jav321.com", "javdb.com", "javbus.com", "dmm.co.jp", "dmm.com", "mgstage.com", "heyzo.com", "tokyo-hot.com"].some((domain) => host === domain || host.endsWith(`.${domain}`))) return url.href;
    if (source === "jellyfin" && (url.protocol === "http:" || url.protocol === "https:")) return url.href;
    if (source === "notion" && (host === "notion.so" || host.endsWith(".notion.so") || host === "notion.com" || host.endsWith(".notion.com"))) return url.href;
  } catch {
    return "";
  }
  return "";
}

function safeThumbnailURL(value?: string, source?: SearchSource) {
  if (!value) return "";
  try {
    const url = new URL(value);
    const host = url.hostname.toLowerCase();
    const metatubeImageDomains = ["jav321.com", "javdb.com", "javbus.com", "dmm.co.jp", "dmm.com", "mgstage.com", "heyzo.com", "tokyo-hot.com"];
    if (url.protocol === "https:" && !url.username && !url.password && (!url.port || url.port === "443") && (host === "jdbstatic.com" || host.endsWith(".jdbstatic.com") || host === "javdb.com" || host.endsWith(".javdb.com") || source === "r18dev" && (host === "pics.dmm.co.jp" || host.endsWith(".pics.dmm.co.jp")) || source === "metatube" && (metatubeImageDomains.some((domain) => host === domain || host.endsWith(`.${domain}`)) || host === "pics.dmm.co.jp" || host.endsWith(".pics.dmm.co.jp")))) return url.href;
  } catch {
    return "";
  }
  return "";
}

function normalizeIdentity(value: string) {
  return value.trim().replace(/[\s-]+/g, "").toUpperCase();
}

type IdentityMatch = "exact" | "related" | "none";

function identityMatch(item: UnifiedSearchSourceResult["items"][number], identity: string): IdentityMatch {
  const expected = normalizeIdentity(identity);
  if (!expected) return "none";
  if (item.number && normalizeIdentity(item.number) === expected) return "exact";
  return [item.number, item.title, item.summary, item.source_path]
    .filter(Boolean)
    .some((value) => normalizeIdentity(value!).includes(expected)) ? "related" : "none";
}

const sourceOrder: SearchSource[] = ["local", "jellyfin", "notion", "javdb", "metatube", "r18dev"];

function orderedSources(sources: UnifiedSearchSourceResult[]) {
  return [...sources].sort((a, b) => sourceOrder.indexOf(a.source) - sourceOrder.indexOf(b.source));
}

function descriptiveMatch(response: UnifiedSearchResponse, identity: string) {
  const exactItems = orderedSources(response.sources).flatMap((source) =>
    source.status === "ok" ? source.items.filter((item) => identityMatch(item, identity) === "exact").map((item) => ({ source: source.source, item })) : [],
  );
  const preferredSource: SearchSource[] = ["javdb", "metatube", "r18dev", "jellyfin", "notion", "local"];
  return preferredSource
    .map((source) => exactItems.find((match) => match.source === source && match.item.title && normalizeIdentity(match.item.title) !== normalizeIdentity(identity)))
    .find((match) => match !== undefined);
}

function SearchResultCard({
  item,
  source,
  identity,
  suggestedTitle,
  onOpenWork,
}: {
  item: UnifiedSearchSourceResult["items"][number];
  source: SearchSource;
  identity: string;
  suggestedTitle: string;
  onOpenWork: (context: WorkContext) => void;
}) {
  const url = safeSearchURL(item.url, source);
  const thumbnail = source === "jellyfin" ? "jellyfin" : safeThumbnailURL(item.thumbnail, source);
  const match = identityMatch(item, identity);
  const exact = match === "exact";
  const actors = (item.actors || []).map((name) => name.trim()).filter(Boolean);
  const genres = (item.genres || []).map((genre) => genre.trim()).filter(Boolean);
  const titleIncludesNumber = Boolean(item.number && item.title && normalizeIdentity(item.title).includes(normalizeIdentity(item.number)));
  const className = `unified-result${thumbnail ? " has-cover" : ""}${source === "jellyfin" ? " is-jellyfin" : ""}`;
  const workContext: WorkContext = {
    identity: item.number || identity || undefined,
    title: item.title || suggestedTitle || undefined,
    coverUrl: source !== "jellyfin" ? safeThumbnailURL(item.thumbnail, source) || undefined : undefined,
    releaseDate: item.date,
    sourceURL: safeSearchURL(item.url, source) || undefined,
    root: source === "local" ? (item.root_key as MediaRoot | undefined) || (item.root_label === "媒体库" ? "library" : "import") : undefined,
    path: source === "local" ? item.source_path : undefined,
    pathKind: source === "local" && item.source_path ? "video" : undefined,
    source,
    sourceId: source === "local" ? undefined : item.id,
  };
  const releaseWork = {
    number: item.number || identity || undefined,
    title: item.title || suggestedTitle || item.number || identity || "未命名作品",
    date: item.date,
    cover_url: source !== "jellyfin" ? safeThumbnailURL(item.thumbnail, source) || undefined : undefined,
    actors,
    source,
    source_id: item.id,
    source_url: safeSearchURL(item.url, source) || undefined,
    source_path: item.source_path,
  };
  const openButton = <button className="unified-result-action unified-result-open-workbench" type="button" onClick={() => onOpenWork(workContext)}><AppIcon name="external" size={15} />打开作品工作台</button>;
  const card = (
    <>
      {thumbnail === "jellyfin" ? <JellyfinCover itemId={item.id} title={item.title} className="unified-result-cover" /> : thumbnail && (
        <CachedExternalImage
          className="unified-result-cover"
          src={thumbnail}
          alt=""
        />
      )}
      <div className="unified-result-content">
        <div className="unified-result-meta">
          <span>{item.kind || sourceName(source)}</span>
          {match === "exact" && <span className="unified-match-label is-exact">番号吻合</span>}
          {match === "related" && <span className="unified-match-label">相关候选</span>}
          {item.date && <time dateTime={item.date}>{displayDate(item.date)}</time>}
          {item.root_label && <span className="unified-result-root">位置 · {item.root_label}</span>}
        </div>
        <h3>{item.title || "无标题"}</h3>
        {item.number && !titleIncludesNumber && <strong className="unified-result-number">{item.number}</strong>}
        {(item.source_path || item.summary) && <p className={item.source_path ? "unified-result-path" : undefined}>{item.source_path || item.summary}</p>}
        {actors.length ? <p className="unified-result-actors"><span>演员 · </span>{actors.map((name, index) => {
          const href = safeR18ActressURL(item.actor_links?.[name]);
          return <span className="unified-result-actor" key={`${name}-${index}`}>{index > 0 && "、"}{href ? <a href={href} target="_blank" rel="noopener noreferrer">{name}<span aria-hidden="true"> ↗</span></a> : name}<ActorExternalSearchLinks query={name} className="actor-external-search-links" ariaLabel={`搜索演员 ${name}`} /></span>;
        })}</p> : null}
        {genres.length ? <p className="unified-result-genres"><span>类型 · </span>{genres.join("、")}</p> : null}
        {(item.director || item.studio || item.series || item.runtime) && <p className="unified-result-details">{[
          item.director && `导演 · ${item.director}`,
          item.studio && `制作 · ${item.studio}`,
          item.series && `系列 · ${item.series}`,
          item.runtime ? `时长 · ${item.runtime} 分钟` : "",
        ].filter(Boolean).join("　/　")}</p>}
        {item.description && <p className="unified-result-description"><span>简介 · </span>{item.description}</p>}
        {item.status_label && <span className="unified-result-label">{item.status_label}</span>}
      </div>
    </>
  );

  return (
    <div className="unified-result-entry">
      <article className={`${className}${exact ? " is-exact" : ""}`}>{card}</article>
      <div className="unified-result-actions">
        <div className="unified-result-link-group" aria-label="作品外部链接">
          {url && <a className="unified-result-external" href={url} target="_blank" rel="noopener noreferrer">{sourceName(source)} 来源 <span aria-hidden="true">↗</span></a>}
          <ExternalSearchLinks query={workNumberSearchTerm(item.number || identity)} className="result-external-search-links" ariaLabel={`${item.number || identity} 外部站点搜索`} />
        </div>
        <div className="unified-result-command-group">
          <AddToReleaseListButton work={releaseWork} className="unified-result-action unified-result-add-list" />
          {openButton}
        </div>
      </div>
    </div>
  );
}

function SourcePanel({
  result,
  sequence,
  identity,
  suggestedTitle,
  onOpenWork,
}: {
  result: UnifiedSearchSourceResult;
  sequence: number;
  identity: string;
  suggestedTitle: string;
  onOpenWork: (context: WorkContext) => void;
}) {
  const [showAll, setShowAll] = useState(false);
  const label = statusLabels[result.status] || "查询失败";
  const checkedAt = result.checked_at ? new Date(result.checked_at).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit", second: "2-digit" }) : "";
  const detail = result.status === "ok"
    ? `${result.items.length} 条结果${result.source === "javdb" && result.items.length > 5 ? " · 展示最相关的 5 条" : ""} · ${result.elapsed_ms} ms${checkedAt ? ` · 读取于 ${checkedAt}` : ""}`
    : `${result.error || "等待查询"}${checkedAt ? ` · 读取于 ${checkedAt}` : ""}`;
  const rankedItems = [...result.items].sort((a, b) => {
    const score = (item: typeof a) => identityMatch(item, identity) === "exact" ? 2 : identityMatch(item, identity) === "related" ? 1 : 0;
    return score(b) - score(a);
  });
  const visibleItems = result.source === "javdb" && !showAll ? rankedItems.slice(0, 5) : rankedItems;
  return (
    <section className="unified-source-panel" id={`unified-source-${result.source}`} aria-labelledby={`search-${result.source}-title`} data-source={result.source}>
      <header className="unified-source-heading">
        <span className="unified-source-sequence" aria-hidden="true">{String(sequence).padStart(2, "0")}</span>
        <div>
          <h2 id={`search-${result.source}-title`}><AppIcon className="section-title-icon" name={sourceIcon(result.source)} size={19} />{sourceName(result.source)}</h2>
          <p>{detail}</p>
        </div>
        <span className={`unified-source-status unified-source-${result.status}`}>{label}</span>
      </header>
      {result.status === "ok" && result.items.length > 0 ? (
        <>
          <div className={`unified-result-list ${result.source === "javdb" ? "unified-result-list-posters" : ""}`}>
            {visibleItems.map((item) => <SearchResultCard key={`${result.source}:${item.id}`} item={item} source={result.source} identity={identity} suggestedTitle={suggestedTitle} onOpenWork={onOpenWork} />)}
          </div>
          {result.source === "javdb" && rankedItems.length > 5 && (
            <button className="unified-result-more" type="button" onClick={() => setShowAll((value) => !value)}>
              {showAll ? "收起候选" : `展开其余 ${rankedItems.length - 5} 条候选`}
            </button>
          )}
        </>
      ) : result.status === "ok" ? (
        <div className="unified-empty">没有找到匹配记录。</div>
      ) : result.status === "not_configured" ? (
        <div className="unified-empty">{notConfiguredHint(result.source)} {result.source !== "r18dev" && <a href={result.source === "notion" ? "#/notion" : result.source === "javdb" ? "#/settings/javdb" : "#/settings/services"}>前往配置</a>}</div>
      ) : result.status === "unsupported_query" ? (
        <div className="unified-empty">{sourceName(result.source)} 只接受可识别的作品番号；其他来源仍会按当前搜索词查询。</div>
      ) : (
        <div className="unified-empty">
          {sourceRecoveryHint(result)}{" "}
          {["authentication_required", "challenge", "forbidden"].includes(result.status) && sourceSettingsHref(result.source) && <><a href={sourceSettingsHref(result.source)}>检查{sourceName(result.source)}设置</a>。 </>}
          其他来源的查询不受影响；可用上方“重新搜索”再次查询。
        </div>
      )}
    </section>
  );
}

function sourceRecoveryHint(result: UnifiedSearchSourceResult) {
  switch (result.status) {
    case "authentication_required": return "该来源需要有效凭据，请检查对应的 Cookie 或 API Key。";
    case "challenge": return "站点要求完成验证，请先在设置中更新登录状态。";
    case "rate_limited": return "请求频率受到限制，稍后再试。";
    case "identity_conflict": return `${sourceName(result.source)} 返回的作品身份与查询番号不一致，已拦截该结果；核对番号后可重新搜索。`;
    case "protocol_error": return `${sourceName(result.source)} 返回的数据格式不符合预期，可稍后重试；其他来源结果仍可使用。`;
    case "timeout": return "来源响应超时，检查服务连接后重试。";
    case "unavailable": return "来源服务暂时无法连接，稍后重试。";
    case "forbidden": return "当前凭据没有读取权限，请检查账号权限或服务配置。";
    case "cancelled": return "本次查询已取消，可重新搜索。";
    default: return result.error || "来源查询失败，请检查连接后重试。";
  }
}

function sourceSettingsHref(source: SearchSource) {
  if (source === "javdb") return "#/settings/javdb";
  if (source === "metatube") return "#/settings/services";
  if (source === "notion") return "#/notion";
  if (source === "local") return "#/settings";
  if (source === "jellyfin") return "#/settings/services";
  return "";
}

function IdentitySummary({ response, identity }: { response: UnifiedSearchResponse; identity: string }) {
  const sourceResults = orderedSources(response.sources);
  const exactItems = sourceResults.flatMap((source) =>
    source.status === "ok" ? source.items.filter((item) => identityMatch(item, identity) === "exact").map((item) => ({ source: source.source, item })) : [],
  );
  const canonical = descriptiveMatch(response, identity)?.item || exactItems[0]?.item;
  const poster = safeThumbnailURL(exactItems.find((match) => match.source === "javdb")?.item.thumbnail, "javdb");
  const evidence = sourceResults.map((source) => {
    const matches = source.status === "ok" ? source.items.filter((item) => identityMatch(item, identity) === "exact") : [];
    const related = source.status === "ok" ? source.items.filter((item) => identityMatch(item, identity) === "related") : [];
    let value = source.status === "ok" ? "未找到精确匹配" : statusLabels[source.status] || "查询失败";
    if (source.status === "ok" && source.source === "javdb") value = `${source.items.length} 条候选 · ${matches.length} 条番号吻合${related.length ? ` · ${related.length} 条相关` : ""}`;
    if (source.status === "ok" && source.source === "jellyfin") value = matches.length ? `${matches.length} 条番号吻合的媒体` : related.length ? `${related.length} 条相关候选` : "未找到媒体库记录";
    if (source.status === "ok" && source.source === "metatube") value = matches.length ? `${matches.length} 条番号吻合的作品` : related.length ? `${related.length} 条相关候选` : "未找到 MetaTube 记录";
    if (source.status === "ok" && source.source === "r18dev") value = matches.length ? `${matches.length} 条番号吻合的作品` : related.length ? `${related.length} 条相关候选` : "未找到 R18.dev 记录";
    if (source.status === "ok" && source.source === "notion") value = matches[0]?.status_label || (matches.length ? `${matches.length} 条番号吻合的目录记录` : related.length ? `${related.length} 条相关候选` : "未找到目录记录");
    if (source.status === "ok" && source.source === "local") {
      const importCount = matches.filter((item) => item.root_label === "导入目录").length;
      const libraryCount = matches.filter((item) => item.root_label === "媒体库").length;
      value = [importCount ? `导入目录 ${importCount}` : "", libraryCount ? `媒体库 ${libraryCount}` : ""].filter(Boolean).join(" · ") || (related.length ? `${related.length} 条相关候选` : "未找到本地文件");
    }
    return { source: source.source, value };
  });

  return (
    <section className={`unified-identity${poster ? " has-cover" : ""}`} aria-labelledby="unified-identity-title">
      {poster && <CachedExternalImage className="unified-identity-cover" src={poster} alt="" />}
      <div className="unified-identity-main">
        <div className="unified-identity-heading">
          <div>
            <h2 id="unified-identity-title">{canonical?.title || identity}</h2>
            <strong className="unified-identity-number">{identity}</strong>
          </div>
          <span>同一作品的来源核对</span>
        </div>
        <dl className="unified-identity-evidence">
          {evidence.map((item) => <div key={item.source}><dt>{sourceName(item.source)}</dt><dd>{item.value}</dd></div>)}
        </dl>
      </div>
    </section>
  );
}

export default function SearchPage({ onOpenWork, initialQuery = "", initialMagnetSearch = false }: { onOpenWork: (context: WorkContext) => void; initialQuery?: string; initialMagnetSearch?: boolean }) {
  const [query, setQuery] = useState(initialQuery);
  const [includeMagnets, setIncludeMagnets] = useState(initialMagnetSearch);
  const [magnetIdentity, setMagnetIdentity] = useState("");
  const [magnetRequestVersion, setMagnetRequestVersion] = useState(0);
  const [selected, setSelected] = useState<SearchSource[]>(["javdb", "jellyfin", "notion"]);
  const [metadataSourceLoaded, setMetadataSourceLoaded] = useState(false);
  const [metadataSourcePreference, setMetadataSourcePreference] = useState<SearchSource>("r18dev");
  const [response, setResponse] = useState<UnifiedSearchResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const autoSearchRequest = useRef("");
  const searchSequence = useRef(0);
  const identity = response
    ? response.sources.flatMap((source) => source.items).find((item) =>
        item.number && normalizeIdentity(item.number) === normalizeIdentity(response.query),
      )?.number || (/^[A-Z][A-Z0-9]{0,19}-[0-9]{2,8}[A-Z0-9-]*$/i.test(response.query.trim()) ? response.query.trim() : "")
    : "";

  const toggleSource = (source: SearchSource) => {
    setSelected((current) => current.includes(source) ? current.filter((item) => item !== source) : [...current, source]);
  };

  const search = async (term: string, sources: SearchSource[], searchMagnets = false) => {
    if (!term || (sources.length === 0 && !searchMagnets)) return;
    const sequence = ++searchSequence.current;
    setLoading(sources.length > 0);
    setError("");
    if (searchMagnets) {
      setMagnetIdentity(term);
      setMagnetRequestVersion((version) => version + 1);
    } else {
      setMagnetIdentity("");
    }
    if (sources.length === 0) {
      if (sequence === searchSequence.current) {
        setResponse(null);
        setLoading(false);
      }
      return;
    }
    try {
      const result = await request<UnifiedSearchResponse>("/search", {
        method: "POST",
        body: JSON.stringify({ query: term, sources }),
      });
      if (sequence === searchSequence.current) setResponse(result);
    } catch (err) {
      if (sequence === searchSequence.current) setError(err instanceof Error ? err.message : "搜索请求失败，请重试。");
    } finally {
      if (sequence === searchSequence.current) setLoading(false);
    }
  };

  useEffect(() => {
    let active = true;
    void request<{ items: { id: "metatube" | "r18dev"; configured: boolean }[] }>("/metadata/adapters")
      .then(({ items }) => {
        if (!active) return;
        const preferred: SearchSource = items?.some((item) => item.id === "metatube" && item.configured) ? "metatube" : "r18dev";
        setMetadataSourcePreference(preferred);
        setSelected((current) => [...current.filter((source) => source !== "metatube" && source !== "r18dev"), preferred]);
      })
      .catch(() => {
        if (!active) return;
        setMetadataSourcePreference("r18dev");
        setSelected((current) => [...current.filter((source) => source !== "metatube" && source !== "r18dev"), "r18dev"]);
      })
      .finally(() => { if (active) setMetadataSourceLoaded(true); });
    return () => { active = false; };
  }, []);

  useEffect(() => {
    setIncludeMagnets(initialMagnetSearch);
  }, [initialMagnetSearch]);

  useEffect(() => {
    const term = initialQuery.trim();
    setQuery(term);
    const searchKey = `${term}\n${initialMagnetSearch}`;
    if (!term || !metadataSourceLoaded || autoSearchRequest.current === searchKey) return;
    autoSearchRequest.current = searchKey;
    void search(term, ["javdb", metadataSourcePreference, "jellyfin", "notion"], initialMagnetSearch);
  }, [initialQuery, initialMagnetSearch, metadataSourceLoaded, metadataSourcePreference]);

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    const term = query.trim();
    if (!term || (selected.length === 0 && !includeMagnets) || loading || !metadataSourceLoaded) return;
    autoSearchRequest.current = `${term}\n${includeMagnets}`;
    const params = new URLSearchParams({ keyword: term });
    if (includeMagnets) params.set("magnets", "1");
    window.location.hash = `/search?${params.toString()}`;
    await search(term, selected, includeMagnets);
  };

  return (
    <>
      <header className="page-header unified-search-header">
        <div>
          <h1><AppIcon className="page-title-icon" name="search" size={27} />统一搜索</h1>
          <p>核对作品来源，需要时同时搜索磁力链接。</p>
        </div>
        {response && <time className="unified-checked-at" dateTime={response.checked_at}>查询于 {displayDate(response.checked_at)} {new Date(response.checked_at).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit" })}</time>}
      </header>

      <form className="unified-search-box" onSubmit={(event) => void submit(event)}>
        <div className="unified-search-input-row">
        <label className="field" htmlFor="unified-query">
            番号、标题或文件名
            <Input id="unified-query" value={query} maxLength={200} onChange={(event) => setQuery(event.target.value)} placeholder="输入番号、片名或关键词" disabled={loading} required />
          </label>
          <Button className="primary unified-search-submit" type="submit" disabled={loading || !metadataSourceLoaded || !query.trim() || (selected.length === 0 && !includeMagnets)}>
            <AppIcon name={loading ? "refresh" : "search"} size={17} />{loading ? "正在查询…" : response ? "重新搜索" : "搜索"}
          </Button>
        </div>
        <fieldset className="unified-source-picker">
          <legend>
            <span>查询范围</span>
            <small className="unified-source-default">{metadataSourceLoaded ? `元数据默认：${sourceName(metadataSourcePreference)}` : "正在读取来源配置…"}</small>
          </legend>
          <div className="unified-source-options">
            {sourceOptions.map((source) => (
              <label key={source.id} title={source.detail} className={`unified-source-option ${selected.includes(source.id) ? "selected" : ""}`}>
                <Checkbox checked={selected.includes(source.id)} onCheckedChange={() => toggleSource(source.id)} disabled={loading || !metadataSourceLoaded} />
                <span><strong>{source.name}</strong></span>
              </label>
            ))}
            <label className={`unified-magnet-option${includeMagnets ? " selected" : ""}`} title="同时搜索 BT4G 与 Sukebei">
              <Checkbox checked={includeMagnets} onCheckedChange={(checked) => setIncludeMagnets(checked === true)} disabled={loading} />
              <span><strong>磁力链接</strong></span>
            </label>
          </div>
        </fieldset>
        {error && <p className="unified-search-error" role="alert">{error}</p>}
      </form>

      {!response && !magnetIdentity ? (
        <section className="unified-search-welcome" aria-live="polite">
          <div>
            <h2><AppIcon className="section-title-icon" name="search" size={19} />从作品编号开始核对</h2>
            <p>搜索只读取选中的来源。打开作品工作台后，可以从同一身份继续查询元数据、整理文件或查找字幕。</p>
          </div>
        </section>
      ) : (
        <div className="unified-search-results" aria-live="polite">
          {response && identity && <IdentitySummary response={response} identity={identity} />}
          {response && response.sources.length > 1 && <nav className="unified-source-index" aria-label="跳转到查询来源">
            <span>来源速览</span>
            {orderedSources(response.sources).map((source) => <button key={source.source} type="button" onClick={() => document.getElementById(`unified-source-${source.source}`)?.scrollIntoView({ block: "start" })}>
              <strong>{sourceName(source.source)}</strong>
              <small>{source.status === "ok" ? `${source.items.length} 条结果` : statusLabels[source.status] || "查询失败"}</small>
            </button>)}
          </nav>}
          {response && orderedSources(response.sources).map((result, index) => <SourcePanel key={result.source} result={result} sequence={index + 1} identity={identity} suggestedTitle={identity ? descriptiveMatch(response, identity)?.item.title || "" : ""} onOpenWork={onOpenWork} />)}
          {magnetIdentity && <section className="unified-source-panel unified-magnet-panel" id="unified-source-magnets" aria-labelledby="search-magnets-title">
            <header className="unified-source-heading">
              <div>
                <h2 id="search-magnets-title"><AppIcon className="section-title-icon" name="link" size={19} />磁力链接</h2>
                <p>“{magnetIdentity}” · BT4G 与 Sukebei</p>
              </div>
            </header>
            <div className="unified-magnet-content">
            <MagnetSearchResults identity={magnetIdentity} active requestVersion={magnetRequestVersion} compact />
            </div>
          </section>}
        </div>
      )}
    </>
  );
}
