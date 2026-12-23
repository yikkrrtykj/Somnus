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

// The screens a login-free address can open (auth.KioskScreens).
export const KIOSK_SCREENS = ["tournament", "infra", "ping"] as const;
export type KioskScreen = (typeof KIOSK_SCREENS)[number];

// A screen's address is short enough to type on a borrowed laptop:
// /s/482613, or /s/482613/ping for one of several screens. It stays in the
// address bar, so a reload or a restarted browser opens the screen again.
export interface ScreenAddress {
  code: string;
  screen: KioskScreen | null;
}
export function screenAddress(path: string): ScreenAddress | null {
  const m = /^\/s\/([^/]*)(?:\/([^/]*))?\/?$/.exec(path);
  if (!m) return null;
  return { code: (m[1] ?? "").replace(/\D/g, ""), screen: KIOSK_SCREENS.find((s) => s === m[2]) ?? null };
}

// The screen to show of those the address opens; null: several, and the
// address names none of them.
export function kioskScreen(asked: KioskScreen | null, allowed: readonly string[] | undefined): KioskScreen | null {
  const open = KIOSK_SCREENS.filter((s) => (allowed ?? []).includes(s));
  if (asked && open.includes(asked)) return asked;
  return open.length > 1 ? null : (open[0] ?? "tournament");
}

// Without identity rights the server replaces an address by a token
// (addr-…): it says nothing to anyone, so a wall screen leaves it out.
export const withoutTokens = (address: string | null | undefined): string => (address && !/^addr-[0-9a-f]{12}$/.test(address) ? address : "");
