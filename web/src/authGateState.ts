import type { AuthStatusResponse } from "./api";

export function isAuthGateRequired(
  status: Pick<AuthStatusResponse, "setup_required" | "authenticated"> | null | undefined,
): boolean {
  if (!status) return true;
  return Boolean(status.setup_required || !status.authenticated);
}

export function shouldShowAuthGate(
  status: Pick<AuthStatusResponse, "setup_required" | "authenticated"> | null | undefined,
  authRequired: boolean,
): boolean {
  return Boolean(authRequired || status?.setup_required);
}
