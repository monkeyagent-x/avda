const CHUNK_RELOAD_KEY = "avda:chunk-reload";
const CHUNK_RELOAD_COOLDOWN_MS = 60_000;

const CHUNK_ERROR_PATTERNS = [
  "failed to fetch dynamically imported module",
  "importing a module script failed",
  "error loading dynamically imported module",
  "loading chunk",
  "chunkloaderror",
];

export function isChunkLoadError(error: unknown): boolean {
  if (!error || typeof error !== "object") return false;
  const candidate = error as { name?: unknown; message?: unknown };
  const name = typeof candidate.name === "string" ? candidate.name.toLowerCase() : "";
  const message = typeof candidate.message === "string" ? candidate.message.toLowerCase() : "";
  const combined = `${name} ${message}`;
  return CHUNK_ERROR_PATTERNS.some((pattern) => combined.includes(pattern));
}

export function hasUnsavedDomWork(doc?: Document | null): boolean {
  if (!doc) return false;
  return Boolean(doc.querySelector('[data-unsaved="true"], dialog[open]'));
}

export function tryRecoverStaleChunk({
  target,
  storage,
  reload,
  hasUnsavedWork = false,
  now = Date.now(),
}: {
  target: string;
  storage: Pick<Storage, "getItem" | "setItem"> | null | undefined;
  reload: () => void;
  hasUnsavedWork?: boolean;
  now?: number;
}): boolean {
  if (hasUnsavedWork || !storage) return false;
  const normalizedTarget = target || "#/";
  try {
    const raw = storage.getItem(CHUNK_RELOAD_KEY);
    if (raw) {
      const previous = JSON.parse(raw) as { target?: unknown; at?: unknown };
      if (
        typeof previous?.at === "number" &&
        now - previous.at >= 0 &&
        now - previous.at < CHUNK_RELOAD_COOLDOWN_MS
      ) {
        return false;
      }
    }
    storage.setItem(CHUNK_RELOAD_KEY, JSON.stringify({ target: normalizedTarget, at: now }));
    reload();
    return true;
  } catch {
    return false;
  }
}
