import type { RescrapeBatchItem, RescrapeBatchSummary } from "./api";

export function isBatchItemApplyEligible(item: Pick<RescrapeBatchItem, "status" | "plan_version" | "blockers">): boolean {
  return item.status === "succeeded" && Boolean(item.plan_version) && !(item.blockers?.length);
}

export function parseBatchSummary(value: unknown): RescrapeBatchSummary | null {
  if (!value || typeof value !== "object") return null;
  const candidate = value as Partial<RescrapeBatchSummary>;
  if (typeof candidate.total !== "number") return null;
  return candidate as RescrapeBatchSummary;
}

export function buildBatchApplySelection(
  items: Pick<RescrapeBatchItem, "target_path" | "status" | "plan_version" | "blockers">[],
  selectedPaths: Record<string, boolean>,
): { target_path: string; plan_version: string }[] {
  return items
    .filter((item) => isBatchItemApplyEligible(item) && selectedPaths[item.target_path] && item.plan_version)
    .map((item) => ({ target_path: item.target_path, plan_version: item.plan_version! }));
}
