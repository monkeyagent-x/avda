export function formatBytes(value: number): string {
  if (!Number.isFinite(value) || value < 0) return "—";
  if (value < 1024) return `${value} B`;
  const units = ["KB", "MB", "GB", "TB"];
  let amount = value;
  for (const unit of units) {
    amount /= 1024;
    if (amount < 1024 || unit === "TB") return `${amount.toFixed(amount >= 10 ? 0 : 1)} ${unit}`;
  }
  return "—";
}

export function safeCoverURL(value: unknown): string {
  if (typeof value !== "string" || !value.trim()) return "";
  try {
    const url = new URL(value);
    return url.protocol === "https:" && !url.username && !url.password ? url.href : "";
  } catch {
    return "";
  }
}

export function newID(prefix: string): string {
  return `${prefix}-${globalThis.crypto?.randomUUID?.() || `${Date.now()}-${Math.random().toString(36).slice(2)}`}`;
}

export function errorMessage(value: unknown, fallback = "操作失败，请稍后重试。"): string {
  if (value instanceof Error && value.message.trim()) return value.message;
  return fallback;
}
