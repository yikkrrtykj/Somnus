import { ApiError } from "@/lib/api";

// UX-10: when the DHCP device is in its per-device cooldown. The server
// says so either as a 429 (dhcp_rate_limited, nothing cached yet) or on a
// cached view (rate_limited). Returns the end of the cooldown in epoch ms,
// measured from when that answer arrived, or null.
export function dhcpCooldownUntil(
  error: unknown,
  errorAt: number,
  view: { rate_limited?: boolean; retry_after_seconds?: number } | undefined,
  viewAt: number,
): number | null {
  let until: number | null = null;
  if (error instanceof ApiError && error.status === 429) {
    const sec = Number(error.params?.retry_after_seconds);
    until = errorAt + (Number.isFinite(sec) && sec > 0 ? sec : 30) * 1000;
  }
  if (view?.rate_limited) {
    const sec = view.retry_after_seconds ?? 30;
    const v = viewAt + (sec > 0 ? sec : 30) * 1000;
    until = until === null ? v : Math.max(until, v);
  }
  return until;
}

// Whole seconds left until `until` (0 once passed).
export function secondsLeft(until: number | null, now: number): number {
  return until === null ? 0 : Math.max(0, Math.ceil((until - now) / 1000));
}
