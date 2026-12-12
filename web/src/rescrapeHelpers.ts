import type { Adapter, Operation, RescrapePlan, RescrapeReceipt } from "./api";

const validAdapters = new Set<Adapter>(["metatube", "javdb", "dmm", "r18dev"]);

export interface MetaTubeCandidateChoice {
  upstream: string;
  title: string;
  number: string;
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

export function buildRescrapePreviewPayload(input: {
  targetPath: string;
  number: string;
  adapters: Adapter[];
  metaTubeUpstream?: string;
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
    include_nfo: input.includeNFO,
    include_poster: input.includePoster,
    include_cover: input.includeCover,
    ...(input.workContextID ? { work_context_id: input.workContextID } : {}),
  };
}
