import type { JavDBVideoList, JavDBVideoListsResponse } from "./api";
import { canonicalJavDBVideoURL } from "./javdb-video-lists.ts";

export interface JavDBRemovalSubmission {
  video_url: string;
  list_id: string;
  identity_confirmed: true;
}

const validListID = /^[A-Za-z0-9_-]{1,128}$/;

/** Return only list rows from a complete, authenticated response for its exact video URL. */
export function selectableJavDBLists(
  result: JavDBVideoListsResponse | null,
): JavDBVideoList[] {
  if (!result || result.status !== "authenticated") return [];
  if (!canonicalJavDBVideoURL(result.video_id, result.video_url)) return [];
  if (!Array.isArray(result.lists) || result.lists.length === 0) return [];

  const seen = new Set<string>();
  const checked: JavDBVideoList[] = [];
  for (const list of result.lists) {
    if (!list || typeof list.id !== "string" || !validListID.test(list.id) ||
        typeof list.name !== "string" || typeof list.checked !== "boolean" || seen.has(list.id)) {
      return [];
    }
    seen.add(list.id);
    if (list.checked) checked.push(list);
  }
  return checked;
}

export function createJavDBRemovalSubmission(
  result: JavDBVideoListsResponse | null,
  listID: string,
  identityConfirmed: boolean,
): JavDBRemovalSubmission | null {
  if (!identityConfirmed || !selectableJavDBLists(result).some((list) => list.id === listID)) return null;
  const videoURL = result && canonicalJavDBVideoURL(result.video_id, result.video_url);
  if (!videoURL) return null;
  return { video_url: videoURL, list_id: listID, identity_confirmed: true };
}

export function isAmbiguousJavDBRemovalError(error: unknown): boolean {
  const value = typeof error === "string"
    ? error
    : error && typeof error === "object" && "message" in error && typeof error.message === "string"
      ? error.message
      : "";
  return value.startsWith("JAVDB_REMOVE_AMBIGUOUS:");
}

export function javDBReconcileError(error: unknown): { confirmationRequired: boolean; message: string } {
  const code = error && typeof error === "object" && "code" in error && typeof error.code === "string"
    ? error.code
    : "";
  if (code === "javdb_retry_confirmation_required") {
    return {
      confirmationRequired: true,
      message: "只读核对发现作品仍在所选清单中。AVDA 尚未发送移除请求；如要再尝试一次，请先明确确认。",
    };
  }
  if (code === "javdb_unavailable" || code === "javdb_reconcile_unavailable") {
    return { confirmationRequired: false, message: "JavDB 当前无法核对，任务状态未改变。请检查登录态后重试核对。" };
  }
  if (code === "javdb_reconciliation_unavailable") {
    return { confirmationRequired: false, message: "JavDB 没有返回完整、已认证的清单状态；任务仍保持失败，没有发送移出请求。" };
  }
  if (code === "admin_auth_required") {
    return { confirmationRequired: false, message: "此核对操作需要管理员凭证；任务状态未改变。" };
  }
  if (code === "unauthorized") {
    return { confirmationRequired: false, message: "管理员凭证缺失或无效；核对未完成，任务状态未改变。" };
  }
  return { confirmationRequired: false, message: "核对请求未完成，不能确认移出结果。请查看任务阶段状态后再试。" };
}
