// The big screens have fixed addresses, short enough to type on a borrowed
// laptop: /event, /infra and /ping. Nobody signs in to watch one, and the
// address stays in the bar, so a reload or a restarted browser opens the
// screen again. ?ws= names the event where several run at once.
export const SCREENS = ["event", "infra", "ping"] as const;
export type ScreenKind = (typeof SCREENS)[number];

const clean = (path: string) => path.replace(/\/+$/, "").toLowerCase();

// The language an address may ask for: /event/en, #/event/en, ?lang=en. It
// is that page's alone and changes neither the account's language nor the
// one set for the screens.
const ASKED: Record<string, "zh-CN" | "en-US"> = { en: "en-US", "en-us": "en-US", zh: "zh-CN", "zh-cn": "zh-CN" };
const asked = (v: string | null | undefined) => ASKED[(v ?? "").toLowerCase()] ?? null;

function parts(path: string): { kind: ScreenKind; lang: "zh-CN" | "en-US" | null } | null {
  const m = /^\/([a-z]+)(?:\/([a-z-]+))?$/.exec(clean(path));
  const kind = SCREENS.find((s) => s === m?.[1]);
  const lang = asked(m?.[2]);
  return kind && (lang || !m?.[2]) ? { kind, lang } : null;
}

export function screenAt(path: string): ScreenKind | null {
  return parts(path)?.kind ?? null;
}

// The language the address asks for; null: none.
export function languageAsked(at: { pathname: string; search: string; hash: string }): "zh-CN" | "en-US" | null {
  const screen = parts(at.pathname);
  if (screen) return screen.lang ?? asked(new URLSearchParams(at.search).get("lang"));
  const [path, query] = at.hash.replace(/^#/, "").split("?");
  return parts(path ?? "")?.lang ?? asked(new URLSearchParams(query ?? "").get("lang"));
}

// A path of the console without the language in it.
export function pathOf(path: string): string {
  const s = parts(path);
  return s?.lang ? `/${s.kind}` : path;
}

// A link inside the console from a page whose address asks for a language
// asks for it too.
export function inLanguage(href: string, lang: "zh-CN" | "en-US" | null): string {
  if (!lang || !href.startsWith("#/")) return href;
  const [path = "", query] = href.slice(1).split("?");
  const short = lang === "en-US" ? "en" : "zh";
  const q = new URLSearchParams(query ?? "");
  q.delete("lang");
  const s = parts(path);
  if (!s) q.set("lang", short);
  const rest = q.toString();
  return `#${s ? `/${s.kind}/${short}` : path}${rest ? `?${rest}` : ""}`;
}

// Addresses that were handed out before: the old pages
// (/tournament-64-2layer, /topology …), the login-free links (/s/482613,
// /s/482613/ping, #kiosk=…) and the screens inside the console
// (#/screen/infra?ws=…). Each leads to what took its place; null: a current
// address.
export function movedTo(path: string, hash: string): string | null {
  const p = clean(path);
  const inside = /^#\/screen\/([a-z]+)(\?.*)?$/.exec(hash);
  if (inside) return `/${SCREENS.find((s) => s === inside[1]) ?? "event"}${inside[2] ?? ""}`;
  if (/^#kiosk=/.test(hash)) return "/event";
  if (p === "" || p === "/index.html" || screenAt(path)) return null;
  const code = /^\/s(?:\/[^/]*)?(?:\/([^/]*))?$/.exec(p);
  if (code) return `/${SCREENS.find((s) => s === code[1]) ?? "event"}`;
  if (/^\/(tournament|match|event\/)/.test(p)) return "/event";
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
