import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { api } from "@/lib/api";
import { fmtMs } from "@/proto/format";

// The route to a configured target, router by router, beside a normal one: the
// server keeps those itself while the network is fine, unless one was marked
// by hand. It compares them (internal/routetrace); here the
// result is put into words, on the page and for the carrier. It says from
// which hop on the two differ, never whose fault that is.

export interface RouteTarget {
  key: string;
  name: string;
  group: "server" | "custom" | "isp";
  address: string;
}

export interface RouteHop {
  n: number;
  addresses: string[];
  sent: number;
  answered: number;
  rtt_ms: number | null;
  target?: boolean;
  refused?: boolean;
}

export interface RouteRun {
  id: string;
  at: string;
  name: string;
  address: string;
  hops: RouteHop[];
  line_state: "seen" | "only" | "unknown" | "inside" | "none";
  line?: { name: string; gateway?: string; address?: string };
}

export interface RouteDiff {
  different: number[];
  first: number;
  unseen: number;
  slower: boolean;
  slower_from: number;
  moved: boolean;
  other_line: boolean;
}

// against is the id of the normal one nearest to it.
export type RouteRunView = RouteRun & { against?: string; diff: RouteDiff | null };

export interface RouteView {
  normals: RouteRun[];
  auto: boolean;
  // The address of the target or the line has changed since.
  stale: boolean;
  runs: RouteRunView[];
}

export interface RouteStatus {
  targets: RouteTarget[];
  lines: number;
  busy: boolean;
  target: RouteView | null;
}

const url = (ws: string) => `/api/workspaces/${encodeURIComponent(ws)}/diagnostics/route`;

export const routeHref = (key: string) => `#/diag?tool=route&target=${encodeURIComponent(key)}`;

// The key of a pinged target as it is traced: one added on the Ping page
// keeps its key when its address changes.
export const routeKeyOf = (p: { key: string; custom_id?: string }) => (p.custom_id ? `custom:${p.custom_id}` : p.key);
export const TRACED_GROUPS: readonly string[] = ["server", "custom", "isp"];

export function useRoutes(ws: string | undefined, target: string) {
  return useQuery<RouteStatus>({
    queryKey: ["routes", ws, target],
    enabled: !!ws,
    retry: false,
    queryFn: ({ signal }) => api<RouteStatus>("GET", `${url(ws ?? "")}?target=${encodeURIComponent(target)}`, undefined, signal),
  });
}

export function useRouteActions(ws: string | undefined) {
  const qc = useQueryClient();
  const onSettled = () => qc.invalidateQueries({ queryKey: ["routes", ws] });
  const trace = useMutation({ mutationFn: (target: string) => api<RouteRun>("POST", url(ws ?? ""), { target }), onSettled });
  const normal = useMutation({ mutationFn: (r: { target: string; run: string }) => api<RouteView>("PUT", `${url(ws ?? "")}/normal`, r), onSettled });
  return { trace, normal };
}

export const routeEnd = (r: RouteRun) => r.hops.find((h) => h.target);
// A hop of silence at the end only says that the way goes on unseen.
export const routeLength = (r: RouteRun) => routeEnd(r)?.n ?? r.hops.reduce((n, h) => (h.answered ? h.n : n), 0);

// What came out, the most important first.
export function routeSays(t: TFunction, r: RouteRun, normal: RouteRun | null, d: RouteDiff | null): string[] {
  const out: string[] = [];
  const end = routeEnd(r);
  if (!end) {
    const n = routeLength(r);
    const refused = r.hops.some((h) => h.refused);
    out.push(!n ? t("live.route.allSilent") : t(refused ? "live.route.refused" : "live.route.unreached", { n }));
  }
  if (normal && d) {
    const raw = { interpolation: { escapeValue: false } };
    if (d.moved) out.push(t("live.route.moved", { was: normal.address, is: r.address, ...raw }));
    if (d.other_line) out.push(t("live.route.otherLine", { was: normal.line?.name ?? "", is: r.line?.name ?? "", ...raw }));
    if (d.first) {
      // Silent hops right before it: it may have begun there.
      const maybe = d.unseen ? t(d.unseen === 1 ? "live.route.unseenOne" : "live.route.unseen", { a: d.first - d.unseen, b: d.first - 1 }) : "";
      out.push(t("live.route.from", { n: d.first }) + maybe);
    } else if (end) out.push(t("live.route.same"));
    const was = routeEnd(normal);
    if (was && end) out.push(t(d.slower_from ? "live.route.latencyFrom" : "live.route.latency", { was: fmtMs(was.rtt_ms), is: fmtMs(end.rtt_ms), n: d.slower_from }));
  }
  if (end && end.answered < end.sent) out.push(t("live.route.lost", { lost: end.sent - end.answered, sent: end.sent }));
  return out;
}

export function lineSays(t: TFunction, r: RouteRun): string {
  const n = r.hops.find((h) => r.line?.gateway && h.addresses.includes(r.line.gateway))?.n;
  return t(`live.route.line.${r.line_state}` as "live.route.line.seen", { name: r.line?.name ?? "", n: n ?? 0, interpolation: { escapeValue: false } });
}

// A carrier reads it in another place and on another day: whole dates with
// their offset.
function stamp(iso: string): string {
  const d = new Date(iso);
  const p = (n: number) => String(n).padStart(2, "0");
  const off = -d.getTimezoneOffset();
  const zone = `UTC${off < 0 ? "-" : "+"}${Math.floor(Math.abs(off) / 60)}${off % 60 ? `:${p(Math.abs(off) % 60)}` : ""}`;
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())} ${zone}`;
}

export function routeCopy(t: TFunction, name: string, r: RouteRun, normal: RouteRun | null, d: RouteDiff | null): string {
  const raw = { interpolation: { escapeValue: false } };
  const comma = t("live.route.comma");
  const told = (what: string, x: RouteRun) => {
    const end = routeEnd(x);
    const said = t("live.route.copyRun", { what, time: stamp(x.at), hops: t("live.route.hops", { n: routeLength(x) }), rtt: end ? fmtMs(end.rtt_ms) : t("live.route.copyNoRtt"), ...raw });
    return x !== r && x.line ? `${said}${comma}${x.line.name}` : said;
  };
  const cell = (h: RouteHop | undefined) => {
    if (!h) return "-";
    if (!h.answered) return t("live.route.silent");
    return `${h.addresses.join("/")} ${fmtMs(h.rtt_ms)}${h.answered < h.sent ? ` ${t("live.route.answers", { n: h.answered, of: h.sent })}` : ""}`;
  };
  const against = normal && normal.id !== r.id ? normal : null;
  const last = Math.max(routeLength(r), against ? routeLength(against) : 0);
  const hop = (x: RouteRun, n: number) => x.hops.find((h) => h.n === n && n <= Math.max(routeLength(x), 1));
  const rows = Array.from({ length: last }, (_, i) => i + 1).map((n) =>
    against ? [n, cell(hop(against, n)), cell(hop(r, n)), d?.different.includes(n) ? t("live.route.different") : ""].join(" | ").replace(/ \| $/, "") : `${n} | ${cell(hop(r, n))}`,
  );
  return [
    t("live.route.copyTitle", { name, address: r.address, ...raw }),
    `${t("live.route.copyFrom")}${r.line?.address ? `${comma}${t("live.route.copyAddress", { ip: r.line.address, ...raw })}` : ""}`,
    lineSays(t, r),
    ...(against ? [told(t("live.route.normal"), against)] : []),
    told(t("live.route.current"), r),
    ...(against || !routeEnd(r) ? [t("live.route.copyResult", { text: routeSays(t, r, against, d).join(t("live.route.join")), ...raw })] : []),
    "",
    against ? `${t("live.route.hop")} | ${t("live.route.normal")} | ${t("live.route.current")}` : `${t("live.route.hop")} | ${t("live.route.current")}`,
    ...rows,
  ].join("\n");
}
