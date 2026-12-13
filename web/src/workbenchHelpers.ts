import type { MediaDirectoryEntry } from "./api";
import type { WorkContext, WorkContextFocus } from "./workContext";

export type WorkStage = "library" | "import" | "external";
export type WorkbenchTab = "overview" | "files" | "metadata" | "subtitle" | "operations";

export function resolveWorkStage(context: Pick<WorkContext, "root" | "path">): WorkStage {
  if (context.root === "library" && context.path) return "library";
  if (context.root?.startsWith("import") && context.path) return "import";
  return "external";
}

export function isStrmMedia(path?: string, pathKind?: MediaDirectoryEntry["kind"]): boolean {
  return pathKind === "strm" || /\.strm$/i.test((path || "").trim());
}

export function stripLeadingIdentity(title: string, identity: string): string {
  const cleanTitle = title.trim();
  const cleanIdentity = identity.trim();
  if (!cleanTitle || !cleanIdentity) return cleanTitle;
  const escaped = cleanIdentity.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const stripped = cleanTitle.replace(new RegExp(`^\\[?${escaped}\\]?(?:\\s*[-:|·—–/]+\\s*|\\s+)`, "i"), "").trim();
  return stripped || cleanTitle;
}

export function normalizeWorkbenchTab(focus?: WorkContextFocus, operationId?: string): WorkbenchTab {
  if (focus === "files" || focus === "metadata" || focus === "subtitle" || focus === "operations") {
    return focus;
  }
  if (operationId) return "operations";
  return "overview";
}

export interface LocalEntrySummary {
  total: number;
  mediaCount: number;
  strmCount: number;
  nfoCount: number;
  imageCount: number;
  subtitleCount: number;
  otherCount: number;
  subtitleEntries: MediaDirectoryEntry[];
}

export function summarizeLocalEntries(entries: MediaDirectoryEntry[]): LocalEntrySummary {
  let mediaCount = 0;
  let strmCount = 0;
  let nfoCount = 0;
  let imageCount = 0;
  let subtitleCount = 0;
  let otherCount = 0;
  const subtitleEntries: MediaDirectoryEntry[] = [];

  for (const entry of entries) {
    if (entry.kind === "strm" || (entry.kind === "video" && /\.strm$/i.test(entry.name))) {
      mediaCount += 1;
      strmCount += 1;
    } else if (entry.kind === "video") {
      mediaCount += 1;
    } else if (entry.kind === "nfo") {
      nfoCount += 1;
    } else if (entry.kind === "image") {
      imageCount += 1;
    } else if (entry.kind === "subtitle") {
      subtitleCount += 1;
      subtitleEntries.push(entry);
    } else {
      otherCount += 1;
    }
  }

  return {
    total: entries.length,
    mediaCount,
    strmCount,
    nfoCount,
    imageCount,
    subtitleCount,
    otherCount,
    subtitleEntries,
  };
}
