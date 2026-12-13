import { ApiError } from "@/lib/api";

// UX-15: why a Kiosk cannot show the screen. "invalid": the credential was
// refused (wrong, expired or revoked: 401/403; 404: its Workspace is
// gone); only a new link helps, so no retry. "busy": too many attempts (429). "offline": the server could
// not be reached or failed; both retry by themselves.
export type KioskFailure = "invalid" | "busy" | "offline";
export function kioskFailure(e: unknown): KioskFailure | null {
  if (!e) return null;
  if (e instanceof ApiError) {
    if (e.status === 401 || e.status === 403 || e.status === 404) return "invalid";
    if (e.status === 429) return "busy";
  }
  return "offline";
}

// The back-off of a failed exchange: 5 s doubling up to 60 s.
export function kioskRetryDelay(attempt: number): number {
  return Math.min(60_000, 5_000 * 2 ** Math.min(attempt, 4));
}
