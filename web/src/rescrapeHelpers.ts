import type { Adapter, MetadataResult, Operation, RescrapePlan, RescrapeReceipt } from "./api";

const validAdapters = new Set<Adapter>(["metatube", "javdb", "dmm", "r18dev"]);

export interface MetaTubeCandidateChoice {
  upstream: string;
  title: string;
  number: string;
}

export interface SelectedCandidateRef {
  adapter: Adapter;
  upstream?: string;
  upstream_id?: string;
  number?: string;
}

export interface MetadataCandidateChoice {
  key: string;
  adapter: Adapter;
  upstream: string;
  upstreamID: string;
  url: string;
  requestedIdentity: string;
  reportedIdentity: string;
  number: string;
  title: string;
  releaseDate: string;
  actors: string[];
  maker: string;
  metadata: Record<string, unknown>;
  exactMatch: boolean;
}

export function resolveEnabledAdapters(response: unknown): Adapter[] | null {
  if (!response || typeof response !== "object") return null;
  const candidate = response as { enabled_adapters?: unknown; settings?: { enabled_adapters?: unknown } };
  const raw = Array.isArray(candidate.enabled_adapters)
    ? candidate.enabled_adapters
    : Array.isArray(candidate.settings?.enabled_adapters)
      ? candidate.settings.enabled_adapters
      : null;
  if (!raw) return null;
  const filtered = raw.filter((item): item is Adapter => typeof item === "string" && validAdapters.has(item as Adapter));
  return filtered.length > 0 ? filtered : null;
}

export function extractMetaTubeCandidates(plan: RescrapePlan | null): MetaTubeCandidateChoice[] {
  const outcomes = plan?.metadata_result?.outcomes;
  if (!Array.isArray(outcomes)) return [];
  const metatube = outcomes.find((outcome) => outcome?.adapter === "metatube");
  if (!metatube || !Array.isArray(metatube.candidates)) return [];
  const seen = new Set<string>();
  const choices: MetaTubeCandidateChoice[] = [];
  for (const item of metatube.candidates) {
    if (!item || typeof item !== "object") continue;
    const record = item as { source?: { upstream?: unknown }; metadata?: { title?: unknown; number?: unknown } };
    const upstream = typeof record.source?.upstream === "string" ? record.source.upstream.trim() : "";
    if (!upstream || seen.has(upstream)) continue;
    seen.add(upstream);
    choices.push({
      upstream,
      title: typeof record.metadata?.title === "string" ? record.metadata.title.trim() : "",
      number: typeof record.metadata?.number === "string" ? record.metadata.number.trim() : "",
    });
  }
  return choices;
}

export function rescrapeRecoveryLabel(operation: Operation, receipt: RescrapeReceipt | null): string {
  if (operation.status === "failed" && operation.error_code === "stale_plan") return "按当前文件重新预览";
  const failedWithReceipt = operation.status === "failed" && operation.error_code === "rescrape_apply_failed";
  const partial = operation.status === "needs_review" && operation.error_code === "partial_success";
  if ((partial || failedWithReceipt) && receipt?.results.some((asset) => asset.status === "failed")) return "仅预览失败项";
  return "";
}

export function extractMetadataCandidates(
  result: MetadataResult | null | undefined,
  requestedNumber?: string,
): MetadataCandidateChoice[] {
  const outcomes = result?.outcomes;
  if (!Array.isArray(outcomes)) return [];
  const normalizedRequest = (requestedNumber || "").trim().toUpperCase();
  const seen = new Set<string>();
  const choices: MetadataCandidateChoice[] = [];
  for (const outcome of outcomes) {
    if (!outcome || !Array.isArray(outcome.candidates)) continue;
    for (let index = 0; index < outcome.candidates.length; index++) {
      const item = outcome.candidates[index];
      if (!item || typeof item !== "object") continue;
      const record = item as {
        requested_identity?: unknown;
        reported_identity?: unknown;
        source?: { adapter?: unknown; upstream?: unknown; upstream_id?: unknown; url?: unknown };
        metadata?: Record<string, unknown>;
      };
      const rawAdapter = typeof record.source?.adapter === "string" ? record.source.adapter.trim() : outcome.adapter;
      if (!validAdapters.has(rawAdapter as Adapter)) continue;
      const adapter = rawAdapter as Adapter;
      const upstream = typeof record.source?.upstream === "string" ? record.source.upstream.trim() : "";
      const upstreamID = typeof record.source?.upstream_id === "string" ? record.source.upstream_id.trim() : "";
      const url = typeof record.source?.url === "string" ? record.source.url.trim() : "";
      const metadata = record.metadata && typeof record.metadata === "object" ? record.metadata : {};
      const number = typeof metadata.number === "string" ? metadata.number.trim() : "";
      const title = typeof metadata.title === "string" ? metadata.title.trim() : "";
      const releaseDate = typeof metadata.release_date === "string" ? metadata.release_date.trim() : "";
      const maker = typeof metadata.maker === "string" ? metadata.maker.trim() : "";
      const actors = Array.isArray(metadata.actors)
        ? metadata.actors.filter((actor): actor is string => typeof actor === "string" && actor.trim() !== "").map((actor) => actor.trim())
        : [];
      const requestedIdentity = typeof record.requested_identity === "string" ? record.requested_identity.trim() : "";
      const reportedIdentity = typeof record.reported_identity === "string" ? record.reported_identity.trim() : "";
      const dedupeKey = `${adapter}|${upstream}|${upstreamID}|${number.toUpperCase()}|${title}`;
      if (seen.has(dedupeKey)) continue;
      seen.add(dedupeKey);
      const effectiveReported = (reportedIdentity || number).toUpperCase();
      const effectiveNumber = number.toUpperCase();
      const exactMatch = normalizedRequest !== "" && effectiveReported === normalizedRequest && (effectiveNumber === "" || effectiveNumber === normalizedRequest);
      choices.push({
        key: `${adapter}:${upstream}:${upstreamID}:${index}`,
        adapter,
        upstream,
        upstreamID,
        url,
        requestedIdentity,
        reportedIdentity,
        number,
        title,
        releaseDate,
        actors,
        maker,
        metadata,
        exactMatch,
      });
    }
  }
  return choices;
}

export function buildRescrapePreviewPayload(input: {
  targetPath: string;
  number: string;
  adapters: Adapter[];
  metaTubeUpstream?: string;
  selectedCandidate?: SelectedCandidateRef;
  includeNFO: boolean;
  includePoster: boolean;
  includeCover: boolean;
  workContextID?: string;
}) {
  const upstream = input.adapters.includes("metatube") ? (input.metaTubeUpstream || "").trim() : "";
  return {
    root: "library" as const,
    target_path: input.targetPath,
    number: input.number.trim(),
    adapters: input.adapters,
    ...(upstream ? { metatube_upstream: upstream } : {}),
    ...(input.selectedCandidate ? { selected_candidate: input.selectedCandidate } : {}),
    include_nfo: input.includeNFO,
    include_poster: input.includePoster,
    include_cover: input.includeCover,
    ...(input.workContextID ? { work_context_id: input.workContextID } : {}),
  };
}
