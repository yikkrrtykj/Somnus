// The big screens have fixed addresses, short enough to type on a borrowed
// laptop: /event, /infra and /ping. Nobody signs in to watch one, and the
// address stays in the bar, so a reload or a restarted browser opens the
// screen again. ?ws= names the event where several run at once.
export const SCREENS = ["event", "infra", "ping"] as const;
export type ScreenKind = (typeof SCREENS)[number];

export const SCREEN_LABEL = { event: "proto.event.openTournament", infra: "proto.event.openInfra", ping: "proto.event.openPing" } as const satisfies Record<ScreenKind, string>;

const clean = (path: string) => path.replace(/\/+$/, "").toLowerCase();

export function screenAt(path: string): ScreenKind | null {
  return SCREENS.find((s) => `/${s}` === clean(path)) ?? null;
}

// ws only where there is more than one to choose from.
export function screenHref(kind: ScreenKind, ws: string | undefined, events: number): string {
  return `/${kind}${ws && events > 1 ? `?ws=${encodeURIComponent(ws)}` : ""}`;
}

// Addresses that were handed out before: V1's pages (/tournament-64-2layer,
// /topology …), the login-free links (/s/482613, /s/482613/ping, #kiosk=…)
// and the screens inside the console (#/screen/infra?ws=…). Each leads to
// what took its place; null: a current address.
export function movedTo(path: string, hash: string): string | null {
  const p = clean(path);
  const inside = /^#\/screen\/([a-z]+)(\?.*)?$/.exec(hash);
  if (inside) return `/${SCREENS.find((s) => s === inside[1]) ?? "event"}${inside[2] ?? ""}`;
  if (/^#kiosk=/.test(hash)) return "/event";
  if (p === "" || p === "/index.html" || screenAt(path)) return null;
  const code = /^\/s(?:\/[^/]*)?(?:\/([^/]*))?$/.exec(p);
  if (code) return `/${SCREENS.find((s) => s === code[1]) ?? "event"}`;
  if (/^\/(tournament|match)/.test(p)) return "/event";
  if (/^\/infra/.test(p)) return "/infra";
  if (/^\/ping/.test(p)) return "/ping";
  if (/^\/topology/.test(p)) return "/#/topology";
  if (/^\/wireless/.test(p)) return "/#/diag?tool=wifi";
  if (/^\/dhcp/.test(p)) return "/#/diag?tool=dhcp";
  if (/^\/iperf/.test(p)) return "/#/diag?tool=iperf";
  if (/^\/latency/.test(p)) return "/#/diag";
  if (/^\/control/.test(p)) return "/#/admin";
  return "/";
}

// The Workspace a screen shows: ?ws, or the one this browser watched last,
// or the first that runs. undefined while the list is loading, so the
// screen never flashes another one first. Once shown, it stays as long as
// it runs.
export function screenWorkspace(param: string | null | undefined, list: { id: string }[] | undefined, shown: string | undefined, last: string | null): string | undefined {
  if (param) return param;
  if (!list) return shown;
  return (list.find((w) => w.id === shown) ?? list.find((w) => w.id === last) ?? list[0])?.id;
}
