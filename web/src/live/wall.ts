import type { BCItem, Direction } from "./infra";
import type { State } from "./state";

// Decisions of the fullscreen infrastructure screen that need no page.

// More cells than this and only the Internet lines keep their curves.
const CURVES = 24;
const PER_ROW = 6;

// Rows of n cells, as even as they get, the short ones first.
const split = (n: number, rows: number) => Array.from({ length: rows }, (_, i) => Math.floor((n + i) / rows));

// How the traffic cells stand: how many in each row, every row the full
// width, and how many rows from the top have curves. The Internet lines come
// first, so they get the wider cells and stay in one row where they can.
export function trafficRows(lines: number, others: number): { rows: number[]; curves: number } {
  const n = lines + others;
  if (n > CURVES) {
    const top = split(lines, Math.ceil(lines / PER_ROW));
    return { rows: [...top, ...split(others, Math.ceil(others / PER_ROW))], curves: top.length };
  }
  const rows = split(n, n === 0 ? 0 : n <= (lines > 2 ? 4 : 3) ? 1 : n <= 10 ? 2 : n <= 18 ? 3 : 4);
  return { rows: (rows[0] ?? 0) < lines ? rows.reverse() : rows, curves: rows.length };
}

// The room below the top line of a 1920 x 1080 screen, in pixels, shared by
// the traffic and the lists: a cell without its curve, the gap between rows,
// a list row. The console gives some of it to its top bar.
const ROOM = 944;
const TOP_BAR = 45;
const CELL = 58;
const GAP = 8;
const LIST_ROW = 29;
// Higher than this a curve tells no more.
const HIGHEST = 440;

// How high the curves are and how many list rows fit below them, when the
// lists need so many. What the lists cannot use goes to the curves.
export function wallRoom(rows: number, curves: number, need: number, console = false): { chart: number; room: number } {
  const least = curves < rows ? 90 : curves === 1 ? 190 : curves === 2 ? 112 : curves === 3 ? 64 : 50;
  const fits = (chart: number) => Math.max(8, Math.floor((ROOM - (console ? TOP_BAR : 0) - rows * CELL - curves * chart - Math.max(0, rows - 1) * GAP) / LIST_ROW));
  const chart = curves ? Math.min(HIGHEST, least + Math.floor((Math.max(0, fits(least) - need) * LIST_ROW) / curves)) : 0;
  return { chart, room: fits(chart) };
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

// The way out (firewall, its outside addresses, gateways, DNS): down first,
// then by latency, the slowest on top, last what has no reading or never
// answers. The order there was (prev, by key) stays while nobody stands
// clearly below a faster one, so the list does not jump with every reading.
export function slowestFirst<T extends { key: string; state: State; median: number | null; noPing?: boolean }>(rows: T[], prev: string[] = []): T[] {
  const rank = (r: T) => (r.state === "critical" ? 0 : r.noPing ? 3 : r.median === null || r.state === "unknown" || r.state === "stale" ? 2 : 1);
  const of = (n: number) => rows.filter((r) => rank(r) === n);
  const v = (r: T) => r.median ?? 0;
  const timed = of(1).sort((a, b) => v(b) - v(a));
  const kept = of(1).sort((a, b) => prev.indexOf(a.key) - prev.indexOf(b.key));
  const stays = kept.every((a, i) => prev.includes(a.key) && kept.slice(i + 1).every((b) => v(b) <= v(a) + Math.max(0.2, v(a) * 0.05)));
  return [...of(0), ...(stays ? kept : timed), ...of(2), ...of(3)];
}
