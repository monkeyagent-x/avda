import type { MediaDirectoryEntry, MediaRoot } from "./api";

export type WorkContextFocus = "overview" | "metadata" | "files" | "subtitle" | "workflow" | "operations";

export interface WorkContext {
  workId?: string;
  identity?: string;
  title?: string;
  coverUrl?: string;
  releaseDate?: string;
  sourceURL?: string;
  root?: MediaRoot;
  path?: string;
  pathKind?: MediaDirectoryEntry["kind"];
  source?: string;
  sourceId?: string;
  operationId?: string;
  workflowId?: string;
  runId?: string;
  candidateId?: string;
  focus?: WorkContextFocus;
}

function contextParams(context: WorkContext) {
  const params = new URLSearchParams();
  const values: [string, string | undefined][] = [
    ["work_id", context.workId], ["identity", context.identity], ["title", context.title], ["cover_url", context.coverUrl], ["release_date", context.releaseDate], ["source_url", context.sourceURL], ["root", context.root],
    ["path", context.path], ["path_kind", context.pathKind], ["source", context.source], ["source_id", context.sourceId],
    ["operation_id", context.operationId], ["workflow_id", context.workflowId],
    ["run_id", context.runId], ["candidate_id", context.candidateId], ["focus", context.focus],
  ];
  for (const [key, value] of values) if (value?.trim()) params.set(key, value.trim());
  return params;
}

export function workbenchHref(context: WorkContext) {
  const query = contextParams(context).toString();
  return `#/workbench${query ? `?${query}` : ""}`;
}

export function operationHref(context: WorkContext, focus: "metadata" | "folder" | "subtitle", operationId?: string) {
  const workFocus = focus === "folder" ? "files" : focus;
  const query = contextParams({ ...context, coverUrl: undefined, focus: workFocus, operationId }).toString();
  return `#/workbench${query ? `?${query}` : ""}`;
}

export function operationDetailHref(context: WorkContext, operationId: string) {
  const query = contextParams({ ...context, coverUrl: undefined, operationId, focus: "operations" }).toString();
  return `#/workbench${query ? `?${query}` : ""}`;
}

export function readWorkContext(routeValue = window.location.hash.slice(1)): WorkContext {
  const queryAt = routeValue.indexOf("?");
  const params = new URLSearchParams(queryAt >= 0 ? routeValue.slice(queryAt + 1).split("#")[0] : "");
  const root = params.get("root");
  const focus = params.get("focus");
  return {
    workId: params.get("work_id") || undefined,
    identity: params.get("identity") || undefined,
    title: params.get("title") || undefined,
    coverUrl: params.get("cover_url") || undefined,
    releaseDate: params.get("release_date") || undefined,
    sourceURL: params.get("source_url") || undefined,
    root: root === "import" || root === "library" || root?.startsWith("import:") ? root as MediaRoot : undefined,
    path: params.get("path") || undefined,
    pathKind: ["directory", "image", "nfo", "video", "subtitle", "strm", "file"].includes(params.get("path_kind") || "")
      ? params.get("path_kind") as MediaDirectoryEntry["kind"] : undefined,
    source: params.get("source") || undefined,
    sourceId: params.get("source_id") || undefined,
    operationId: params.get("operation_id") || undefined,
    workflowId: params.get("workflow_id") || undefined,
    runId: params.get("run_id") || undefined,
    candidateId: params.get("candidate_id") || undefined,
    focus: focus === "metadata" || focus === "files" || focus === "subtitle" || focus === "workflow" || focus === "operations" ? focus : "overview",
  };
}

export function identityFromFilename(value: string) {
  const parsed = parseMediaFilename(value);
  return parsed.confidence === "recognized" ? parsed.number : "";
}

export function parseMediaFilename(value: string) {
  const basename = value.replace(/\\/g, "/").split("/").pop() || value;
  let stem = basename.replace(/\.[^.]+$/, "").trim().toUpperCase().replace(/^\[/, "").replace(/^[A-Z0-9.-]+\.[A-Z]{2,}@/, "");
  const variants: string[] = [];
  let changed = true;
  while (changed) {
    changed = false;
    const part = stem.match(/(?:[_ .-]+(?:CD|DISC|PART|PT)[ _.-]*0*([1-9]\d*)|\(0*([1-9]\d*)\))$/i);
    if (part) {
      variants.push(`第 ${part[1] || part[2]} 段`);
      stem = stem.slice(0, -part[0].length).trim();
      changed = true;
      continue;
    }
    const quality = stem.match(/(?:[ ._-]+(2160P|1080P|720P|480P|4K|8K|HD|FHD|H\.?265|H\.?264|HEVC|AVC|X264|X265|REMUX|BLURAY|WEB[-_ ]?DL|WEB))$/i);
    if (quality) {
      variants.push(quality[1].replace(/[ ._-]/g, "").toUpperCase());
      stem = stem.slice(0, -quality[0].length).trim();
      changed = true;
    }
  }
  const subtitle = stem.match(/[-_](CH|C)$/i);
  if (subtitle) {
    variants.push(`字幕版 ${subtitle[1].toUpperCase()}`);
    stem = stem.slice(0, -subtitle[0].length).trim();
  }
  const fc2 = stem.match(/^FC2[-_ ]?PPV[-_ ]?([0-9]{5,})(.*)$/i);
  const caribbean = stem.match(/^CARIBBEANCOM[-_ ]([0-9]{6})[-_ ]([0-9]{3})$/i);
  const tmaCompact = stem.match(/^(T[0-9]{1,2})([0-9]{3})$/i);
  const tmaNumeric = stem.match(/^([0-9]{2}ID)([0-9]{3})$/i);
  const noCode = stem.match(/^(N[0-9]{4}|RB[0-9]{3}|LB[0-9]{4}|SR[0-9]{3}|HEYZO[-_ ]?[0-9]{3,5}|MKD[-_ ]?S[0-9]{1,4}|S2M(?:BD)?[-_ ]?[0-9]{2,4}|[0-9]{4}GIRL[-_ ]?[0-9]{4,6})$/i);
  const standard = stem.match(/^([A-Z0-9]{2,10})[-_. ]+([0-9]{2,6})(.*)$/i);
  const number = fc2 ? `FC2-PPV-${fc2[1]}` : caribbean ? `CARIBBEANCOM-${caribbean[1]}-${caribbean[2]}` : tmaCompact ? `${tmaCompact[1]}-${tmaCompact[2]}` : tmaNumeric ? `${tmaNumeric[1]}-${tmaNumeric[2]}` : noCode ? noCode[1].replace(/[_ ]/g, "-").toUpperCase() : standard ? `${standard[1]}-${standard[2]}`.toUpperCase() : "";
  if (fc2 && fc2[2].replace(/[-_. ]/g, "")) variants.push(`待核对尾缀 ${fc2[2].replace(/^[-_. ]+|[-_. ]+$/g, "")}`);
  if (standard && !caribbean && standard[3].replace(/[-_. ]/g, "")) variants.push(`待核对尾缀 ${standard[3].replace(/^[-_. ]+|[-_. ]+$/g, "")}`);
  const validNumber = number && !stem.startsWith("CARIBBEANCOM") || caribbean ? number : "";
  const confidence = !validNumber ? "none" as const : variants.some((variant) => variant.startsWith("待核对尾缀")) ? "needs_review" as const : "recognized" as const;
  return { number: validNumber, variants, confidence };
}
