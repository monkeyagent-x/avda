export const notionCreateOutcomeUnknownPrefix = "Notion 创建结果不确定";

export type RetryStep = {
  name: string;
  status: string;
  error?: string | { message?: string };
};
export type RetryOptions = { method: "POST"; body?: string };

const reconciliationPrompt =
  "Notion 创建结果不确定。请先在 Notion 中按作品编号核对。只有你已按编号核对、确认当前不存在该记录时，才选择“确定”；如果记录已存在或无法确认，请选择“取消”。确认后 AVDA 会重新按编号查询，再决定是否创建。";

export function hasAmbiguousNotionCreate(steps: RetryStep[]): boolean {
  return steps.some(
    (step) =>
      step.name === "notion_upsert" &&
      step.status === "failed" &&
      (typeof step.error === "string"
        ? step.error
        : step.error?.message
      )?.startsWith(notionCreateOutcomeUnknownPrefix),
  );
}

// Returns null when the operator declines reconciliation. Ordinary retries
// remain no-body requests; only an explicitly confirmed ambiguous create gets
// the confirmation field consumed by the API.
export function retryRequestOptions(
  steps: RetryStep[],
  confirm: (message: string) => boolean,
): RetryOptions | null {
  if (!hasAmbiguousNotionCreate(steps)) return { method: "POST" };
  if (!confirm(reconciliationPrompt)) return null;
  return {
    method: "POST",
    body: JSON.stringify({ confirm_notion_create_absent: true }),
  };
}
