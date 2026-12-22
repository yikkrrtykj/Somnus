// UX-11: a layered topology layout. Devices sit in rows by their place in
// the network (edge routers, firewalls, core, stage/access, servers and
// APs), so a link is drawn between rows instead of through unrelated
// devices on one line; devices without any link are a separate last row
// and never look chained to the rest. Within a row devices are ordered by
// the mean position of their already placed neighbours (fewer crossings),
// then by name. Pure and deterministic: the same graph always gets the
// same positions.

export interface LayoutNode {
  id: string;
  kind: string;
  role: string;
  name: string;
}
export interface LayoutEdge {
  a: { device_id: string };
  b: { device_id: string };
}

export const ROW_GAP = 130;
export const COL_GAP = 160;
export const ISOLATED = 99;

// Layer names (i18n keys under proto.topo.layer) of the tiers.
export const TIER_NAMES: Record<number, string> = { 0: "edge", 1: "firewall", 2: "core", 3: "access", 4: "other", [ISOLATED]: "unlinked" };

// Natural order of interface names: Gi1/0/2 before Gi1/0/10 (VB-20).
export function naturalCompare(a: string, b: string): number {
  return a.localeCompare(b, undefined, { numeric: true, sensitivity: "base" });
}

export function tierOf(n: { kind: string; role: string }): number {
  if (n.kind === "router" || n.kind === "gateway") return 0;
  if (n.kind === "firewall" || n.role === "firewall") return 1;
  if (n.role === "core") return 2;
  if (n.role === "stage" || n.role === "access") return 3;
  return 4;
}

// The y of every used tier (for the layer labels of the canvas).
export function tierRows(nodes: LayoutNode[], edges: LayoutEdge[]): { tier: number; y: number; count: number }[] {
  const linked = new Set<string>();
  for (const e of edges) if (e.a.device_id !== e.b.device_id) (linked.add(e.a.device_id), linked.add(e.b.device_id));
  const ids = new Set(nodes.map((n) => n.id));
  const count = new Map<number, number>();
  for (const n of nodes) {
    const tier = linked.has(n.id) && [...edges].some((e) => (e.a.device_id === n.id && ids.has(e.b.device_id)) || (e.b.device_id === n.id && ids.has(e.a.device_id))) ? tierOf(n) : ISOLATED;
    count.set(tier, (count.get(tier) ?? 0) + 1);
  }
  return [...count.keys()]
    .sort((a, b) => a - b)
    .map((tier, row) => ({ tier, y: row * ROW_GAP + (tier === ISOLATED ? ROW_GAP / 2 : 0), count: count.get(tier) ?? 0 }));
}

export function layeredPositions(nodes: LayoutNode[], edges: LayoutEdge[]): Map<string, { x: number; y: number }> {
  const ids = new Set(nodes.map((n) => n.id));
  const nbr = new Map<string, Set<string>>();
  for (const e of edges) {
    const a = e.a.device_id;
    const b = e.b.device_id;
    if (a === b || !ids.has(a) || !ids.has(b)) continue;
    if (!nbr.has(a)) nbr.set(a, new Set());
    if (!nbr.has(b)) nbr.set(b, new Set());
    nbr.get(a)?.add(b);
    nbr.get(b)?.add(a);
  }
  const rows = new Map<number, LayoutNode[]>();
  for (const n of nodes) {
    const tier = nbr.has(n.id) ? tierOf(n) : ISOLATED;
    if (!rows.has(tier)) rows.set(tier, []);
    rows.get(tier)?.push(n);
  }
  const pos = new Map<string, { x: number; y: number }>();
  const byName = (a: LayoutNode, b: LayoutNode) => (a.name || a.id).localeCompare(b.name || b.id) || a.id.localeCompare(b.id);
  [...rows.keys()]
    .sort((a, b) => a - b)
    .forEach((tier, row) => {
      const list = rows.get(tier) ?? [];
      const center = (n: LayoutNode): number | null => {
        const xs = [...(nbr.get(n.id) ?? [])].map((id) => pos.get(id)?.x).filter((x): x is number => x !== undefined);
        return xs.length ? xs.reduce((s, x) => s + x, 0) / xs.length : null;
      };
      const keyed = list.map((n) => ({ n, c: center(n) }));
      keyed.sort((p, q) => (p.c !== null && q.c !== null && p.c !== q.c ? p.c - q.c : p.c === null && q.c !== null ? 1 : p.c !== null && q.c === null ? -1 : byName(p.n, q.n)));
      const y = row * ROW_GAP + (tier === ISOLATED ? ROW_GAP / 2 : 0);
      keyed.forEach(({ n }, i) => pos.set(n.id, { x: (i - (keyed.length - 1) / 2) * COL_GAP, y }));
    });
  return pos;
}

// Port labels sit at the two ends of a link, each right next to its own
// device (as in V1): above a box the label touches it, below a box it
// follows the device name. A label only moves further along its link when
// that place is taken (parallel links, a dense fan), and never past the
// middle, so the port of one device cannot be read as the other's.

export interface LabelNode {
  id: string;
  name: string;
  kind: string;
  x: number;
  y: number;
}
export interface LabelEdge {
  id: string;
  source: string;
  target: string;
  sl: string;
  tl: string;
}
export interface LabelBox {
  x: number;
  y: number;
  w: number;
  h: number;
}
export interface PortLabels {
  so: number; // px from the source's outline to the label's centre
  to: number; // the same from the target
  source?: LabelBox;
  target?: LabelBox;
}

export const NODE_W = 46;
export const NODE_H = 32;
export const FAN_STEP = 26; // px between the curves of parallel links
const HALF_W = (NODE_W + 3) / 2; // half the box with its outline
const HALF_H = (NODE_H + 3) / 2;
const STEP = 2;
const REACH = 200; // px a label may move away from its device at most

// Several ports of a bonded link are listed below each other.
export const portLines = (s: string): string => s.replace(/, /g, "\n");

const overlap = (a: LabelBox, b: LabelBox): number => {
  const w = Math.min(a.x + a.w / 2, b.x + b.w / 2) - Math.max(a.x - a.w / 2, b.x - b.w / 2);
  const h = Math.min(a.y + a.h / 2, b.y + b.h / 2) - Math.max(a.y - a.h / 2, b.y - b.h / 2);
  return w > 0 && h > 0 ? w * h : 0;
};

// Placed boxes by grid cell: a label is only compared with what is near it,
// so a network of hundreds of switches does not freeze the page.
const CELL = 64;
class Placed {
  private cells = new Map<string, LabelBox[]>();
  private *keys(b: LabelBox) {
    for (let x = Math.floor((b.x - b.w / 2) / CELL); x <= Math.floor((b.x + b.w / 2) / CELL); x++)
      for (let y = Math.floor((b.y - b.h / 2) / CELL); y <= Math.floor((b.y + b.h / 2) / CELL); y++) yield `${x},${y}`;
  }
  add(b: LabelBox) {
    for (const k of this.keys(b)) {
      const l = this.cells.get(k);
      if (l) l.push(b);
      else this.cells.set(k, [b]);
    }
  }
  // The area b covers, or any value from limit up once it reaches limit.
  hit(b: LabelBox, limit: number): number {
    const seen = new Set<LabelBox>();
    for (const k of this.keys(b)) for (const t of this.cells.get(k) ?? []) seen.add(t);
    let sum = 0;
    for (const t of seen) {
      sum += overlap(b, t);
      if (sum >= limit) break;
    }
    return sum;
  }
}

// Distance from a device's centre to its outline in direction (ux, uy).
function outline(kind: string, ux: number, uy: number): number {
  const x = Math.abs(ux) / HALF_W;
  const y = Math.abs(uy) / HALF_H;
  if (kind === "isp" || kind === "router" || kind === "gateway") return 1 / (x + y);
  if (kind === "server") return 1 / Math.hypot(x, y);
  return 1 / Math.max(x, y);
}

export function portLabelOffsets(nodes: LabelNode[], edges: LabelEdge[]): Map<string, PortLabels> {
  const at = new Map(nodes.map((n) => [n.id, n]));
  const order = new Map(nodes.map((n, i) => [n.id, i]));
  const pairOf = (e: LabelEdge) => ((order.get(e.source) ?? 0) < (order.get(e.target) ?? 0) ? `${e.source}|${e.target}` : `${e.target}|${e.source}`);
  const parallel = new Map<string, string[]>();
  for (const e of edges) {
    const l = parallel.get(pairOf(e));
    if (l) l.push(e.id);
    else parallel.set(pairOf(e), [e.id]);
  }
  const taken = new Placed();
  for (const n of nodes) {
    taken.add({ x: n.x, y: n.y, w: 2 * HALF_W, h: 2 * HALF_H });
    // The name is drawn right below the box (12 px).
    if (n.name) taken.add({ x: n.x, y: n.y + NODE_H / 2 + 12, w: n.name.length * 6.8 + 2, h: 14 });
  }
  const out = new Map<string, PortLabels>();
  const ends: { e: LabelEdge; own: LabelNode; ux: number; uy: number; start: number; len: number; bow: number; text: string; side: "source" | "target" }[] = [];
  for (const e of edges) {
    out.set(e.id, { so: 0, to: 0 });
    const a = at.get(e.source);
    const b = at.get(e.target);
    if (!a || !b) continue;
    const d = Math.hypot(b.x - a.x, b.y - a.y);
    if (!d) continue;
    const ux = (b.x - a.x) / d;
    const uy = (b.y - a.y) / d;
    const sa = outline(a.kind, ux, uy);
    const sb = outline(b.kind, ux, uy);
    const len = Math.max(0, d - sa - sb);
    // How far the link bows out sideways when it
    // shares its two devices with other links (Cytoscape's bezier fan).
    const group = parallel.get(pairOf(e)) ?? [];
    const bow = (group.indexOf(e.id) - (group.length - 1) / 2) * FAN_STEP * ((order.get(e.source) ?? 0) < (order.get(e.target) ?? 0) ? 1 : -1);
    if (e.sl) ends.push({ e, own: a, ux, uy, start: sa, len, bow, text: portLines(e.sl), side: "source" });
    if (e.tl) ends.push({ e, own: b, ux: -ux, uy: -uy, start: sb, len, bow: -bow, text: portLines(e.tl), side: "target" });
  }
  // The shortest links have the least room, so they choose first.
  ends.sort((p, q) => p.len - q.len);
  for (const { e, own, ux, uy, start, len, bow, text, side } of ends) {
    const lines = text.split("\n");
    const w = Math.max(...lines.map((l) => l.length)) * 5.6 + 3;
    const h = lines.length * 10 + 3;
    let best: { off: number; box: LabelBox; hit: number } | null = null;
    for (let off = 0; off <= Math.min(len * 0.48, REACH); off += STEP) {
      const k = len ? off / len : 0;
      const shift = 2 * k * (1 - k) * bow;
      const box = { x: own.x + ux * (start + off) - uy * shift, y: own.y + uy * (start + off) + ux * shift, w, h };
      const hit = taken.hit(box, best?.hit ?? Infinity);
      if (!best || hit < best.hit) best = { off, box, hit };
      if (!hit) break;
    }
    if (!best) continue;
    taken.add(best.box);
    const r = out.get(e.id) as PortLabels;
    r[side] = best.box;
    if (side === "source") r.so = best.off;
    else r.to = best.off;
  }
  return out;
}
