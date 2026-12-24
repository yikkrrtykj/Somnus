import type { BCItem, Direction } from "./infra";
import type { State } from "./state";

// Decisions of the fullscreen infrastructure screen that need no page.

// Columns of the traffic cells for n cells: a line of up to four, then
// rows as even as they get (six are three and three, not four and two).
export function trafficColumns(n: number): number {
  return n <= 4 ? Math.max(n, 1) : n <= 6 ? 3 : n <= 8 ? 4 : n <= 10 ? 5 : 6;
}

// Traffic as the site sees it. A switch receives on its VLAN interface what
// the clients send, so its tx is their download; a tunnel interface
// receives from the remote end.
export function siteTraffic(kind: "vlan" | "tunnel", it: Pick<BCItem, "rx" | "tx">): { down: Direction; up: Direction } {
  return kind === "vlan" ? { down: it.tx, up: it.rx } : { down: it.rx, up: it.tx };
}

const RANK: Record<State, number> = { critical: 0, degraded: 1, stale: 2, unknown: 3, normal: 4, unconfigured: 5 };

// Down first, then slow, without data, normal with a finding, normal, and
// what never answered a ping; the given order within each.
export function worstFirst<T extends { state: State; note?: string; noPing?: boolean }>(rows: T[]): T[] {
  const rank = (r: T) => (r.noPing ? 9 : r.state === "normal" && r.note ? 3.5 : RANK[r.state]);
  return rows
    .map((r, i) => ({ r, i }))
    .sort((a, b) => rank(a.r) - rank(b.r) || a.i - b.i)
    .map((x) => x.r);
}
