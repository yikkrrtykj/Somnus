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

// The screens a login-free link can open (auth.KioskScreens).
export const KIOSK_SCREENS = ["tournament", "infra", "ping"] as const;
export type KioskScreen = (typeof KIOSK_SCREENS)[number];
const isScreen = (s: string | null | undefined): s is KioskScreen => KIOSK_SCREENS.includes(s as KioskScreen);

// kioskLink is the address of one screen of a link. The token stays in the
// fragment: it is never sent to the server in a URL.
export const kioskLink = (base: string, token: string, screen: KioskScreen) => `${base}#kiosk=${token}&screen=${screen}`;

export function readKioskLink(hash: string): { token: string; screen: KioskScreen | null } | null {
  const m = /^#kiosk=([A-Za-z0-9_\-.~]+)(?:&screen=([a-z]+))?$/.exec(hash);
  return m?.[1] ? { token: m[1], screen: isScreen(m[2]) ? m[2] : null } : null;
}

// kioskScreen is the screen to show: the one in the address when the link
// opens it, else the first the link opens.
export function kioskScreen(path: string, allowed: readonly string[] | undefined): KioskScreen {
  const open = (allowed ?? []).filter(isScreen);
  const asked = path.startsWith("/screen/") ? path.slice(8) : null;
  if (isScreen(asked) && open.includes(asked)) return asked;
  return open[0] ?? "tournament";
}

// Without identity rights the server replaces an address by a token
// (addr-…): it says nothing to anyone, so a wall screen leaves it out.
export const withoutTokens = (address: string | null | undefined): string => (address && !/^addr-[0-9a-f]{12}$/.test(address) ? address : "");
