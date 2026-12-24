// How the business graph is drawn. From the top: the Internet lines, the
// firewalls, the core. From the core one line goes straight down, and the
// switches stand left and right of it, one to a line of the picture, each
// cable level with its two ports written on it. A switch below another one
// stands further out, beside the one it hangs on. So however many switches
// there are, the picture only gets longer, and no cable, port or name covers
// another one.
//
// Every device is drawn once. A second way up and a cable between two
// neighbours get an upright line of their own; what is left over after that
// (extras) is drawn straight from device to device.
//
// Pure and deterministic; x and y are the middle of a box.

import type { BizCable, BizEdge, BizGraph } from "./businessTopo";
import { naturalCompare, NODE_H, NODE_W, portLines, type LabelBox } from "./topoLayout";

export interface Point {
  x: number;
  y: number;
}
export type NameSide = "below" | "above" | "left" | "right";
export type Side = -1 | 1; // left or right of the line down from the core

// A point on an upright line. dx/dy: it keeps this distance from the device
// "of" when that is moved, along the axis that is given.
export interface Joint extends Point {
  id: string;
  of?: string;
  dx?: number;
  dy?: number;
  dot?: boolean; // drawn: here a cable joins, it does not only cross
}
// An upright line: from the highest to the lowest of its joints.
export interface Upright {
  top: string;
  bottom: string;
  on: string[];
}
export interface WireText {
  text: string;
  off: number; // px from the end of the wire to the middle of the text
  beside?: number; // px the text stands beside an upright wire
}
export interface Wire {
  id: string;
  source: string; // a device or a joint
  target: string;
  dashed?: boolean;
  bonded?: boolean;
  // The link it stands for, or only one of its cables. The lines that several
  // links share stand for none.
  edge?: BizEdge;
  cable?: string;
  ids?: string[]; // the cables it stands for
  from?: WireText;
  to?: WireText;
  // Where it meets the device: at its left or right edge, dy off the middle.
  sourceAt?: { side: Side; dy: number };
  targetAt?: { side: Side; dy: number };
}
export interface Wiring {
  positions: Map<string, Point>;
  names: Map<string, NameSide>;
  heights: Map<string, number>; // of the boxes that are higher than usual
  sides: Map<string, Side>;
  joints: Joint[];
  uprights: Upright[];
  wires: Wire[];
  extras: BizEdge[];
  loose: string[]; // the devices without a link, at the bottom
  labels: LabelBox[]; // where the ports on the wires are written
}
export interface WiringOptions {
  // A phone: everything on the right.
  narrow?: boolean;
  // Where the devices stood before: they stay on their side.
  sides?: Map<string, Side>;
}

const CHAR = 5.6; // px a letter of a port takes (10 px)
const LINE = 11; // px a line of ports is high
const SLOT = 14; // px between two cables of one device
const MAX_CABLES = 4;
const LANE = 10; // px between two upright lines
const PAD = 5; // px around a port on its wire
const ROW = 6; // px between two devices
const FAMILY = 10; // px more between stage… and office…
const NAME = 18; // px a name takes below a box
const HALF_W = NODE_W / 2;
const HALF_H = NODE_H / 2;

const wide = /[\u2e80-\u9fff\uf900-\ufaff\uff00-\uff60]/;
const letters = (s: string, px: number) => [...s].reduce((w, c) => w + (wide.test(c) ? px * 1.8 : px), 0);
export const nameWidth = (s: string): number => letters(s, 6.8) + 2;
export const portWidth = (s: string): number => (s ? Math.max(...portLines(s).split("\n").map((l) => letters(l, CHAR))) + 2 : 0);
const lineCount = (s: string) => (s ? portLines(s).split("\n").length : 0);
// stage1 and stage2.local are of one family.
export const family = (name: string): string => (/^[^\d\s._-]+/.exec(name)?.[0] ?? "").toLowerCase();

// One cable as a device sees it.
interface Slot {
  edge: BizEdge;
  other: string;
  cable?: string;
  ids?: string[];
  far: string; // the port of the other device
  own: string;
  peer: boolean;
  bonded?: boolean;
}

export function wiring(g: BizGraph, opt: WiringOptions = {}): Wiring {
  const out: Wiring = { positions: new Map(), names: new Map(), heights: new Map(), sides: new Map(), joints: [], uprights: [], wires: [], extras: [], loose: [], labels: [] };
  const node = new Map(g.nodes.map((n) => [n.id, n]));
  const nameOf = (id: string) => node.get(id)?.name ?? "";
  // Servers after the switches; then by name.
  const last = (id: string) => (node.get(id)?.kind === "server" ? 1 : 0);
  const byName = (a: string, b: string) => last(a) - last(b) || naturalCompare(nameOf(a) || a, nameOf(b) || b) || a.localeCompare(b);
  const used = new Set<BizEdge>();
  const portAt = (e: BizEdge, id: string) => (e.source === id ? e.sl : e.tl) ?? "";
  const at = (id: string) => out.positions.get(id) as Point;

  const joint = (p: Omit<Joint, "id">): string => {
    const id = `__joint-${out.joints.length}`;
    out.joints.push({ id, ...p });
    return id;
  };
  const wire = (w: Omit<Wire, "id">) => out.wires.push({ id: `__wire-${out.wires.length}`, ...w });
  const place = (id: string, x: number, y: number, side: NameSide) => {
    out.positions.set(id, { x, y });
    out.names.set(id, side);
  };
  const label = (text: string, x: number, y: number) => {
    if (text) out.labels.push({ x, y, w: portWidth(text), h: lineCount(text) * LINE });
  };
  const upright = (on: string[], dashed: boolean) => {
    const ys = on.map((id) => (out.joints.find((j) => j.id === id) as Joint).y);
    const x = (out.joints.find((j) => j.id === on[0]) as Joint).x;
    const [top, bottom] = [joint({ x, y: Math.min(...ys) }), joint({ x, y: Math.max(...ys) })];
    out.uprights.push({ top, bottom, on });
    wire({ source: top, target: bottom, dashed });
  };

  // ---- who hangs on whom: by the hops from the core ------------------------
  const unlinkedRow = g.rows.find((r) => r.kind === "unlinked")?.row;
  const down = g.nodes
    .filter((n) => n.kind !== "isp" && n.kind !== "firewall" && n.row !== unlinkedRow)
    .map((n) => n.id)
    .sort(byName);
  const isDown = new Set(down);
  const nbr = new Map<string, { to: string; edge: BizEdge }[]>();
  for (const edge of g.edges) {
    if (edge.link === "ha" || !isDown.has(edge.source) || !isDown.has(edge.target)) continue;
    nbr.set(edge.source, [...(nbr.get(edge.source) ?? []), { to: edge.target, edge }]);
    nbr.set(edge.target, [...(nbr.get(edge.target) ?? []), { to: edge.source, edge }]);
  }
  const level = new Map<string, number>();
  const spread = (from: string[]) => {
    let next = from.filter((id) => !level.has(id));
    for (let d = 0; next.length; d++) {
      for (const id of next) level.set(id, d);
      next = [...new Set(next.flatMap((id) => (nbr.get(id) ?? []).map((x) => x.to)))].filter((id) => !level.has(id));
    }
  };
  const isps = g.nodes.filter((n) => n.kind === "isp").map((n) => n.id);
  const fws = g.nodes.filter((n) => n.kind === "firewall").map((n) => n.id);
  let roots = down.filter((id) => node.get(id)?.kind === "core");
  // Without a core the switch at the firewall is the top, then the one with
  // the most links of whatever is not reached yet.
  if (!roots.length) roots = down.filter((id) => g.edges.some((e) => (e.source === id && fws.includes(e.target)) || (e.target === id && fws.includes(e.source))));
  spread(roots);
  for (const id of [...down].sort((a, b) => (nbr.get(b)?.length ?? 0) - (nbr.get(a)?.length ?? 0) || byName(a, b)))
    if (!level.has(id)) {
      roots.push(id);
      spread([id]);
    }

  // The cables of each device: up, and to a neighbour as far out as itself.
  const slots = new Map<string, Slot[]>();
  const parent = new Map<string, string>();
  const kids = new Map<string, string[]>();
  // Devices that something joins beside the tree; they stand together.
  const joined: [string, string][] = [];
  const cablesOf = (edge: BizEdge, id: string, other: string, peer: boolean): Slot[] => {
    const own = edge.source === id;
    const ends = (c: Pick<BizCable, "sl" | "tl">) => ({ far: own ? c.tl : c.sl, own: own ? c.sl : c.tl });
    const all = edge.cables ?? [];
    if (!all.length) return [{ edge, other, peer, ...ends({ sl: edge.sl ?? "", tl: edge.tl ?? "" }), bonded: edge.bonded, ids: edge.ids }];
    const more = all.length - MAX_CABLES;
    return all.slice(0, MAX_CABLES).map((c, i) => {
      const e = ends(c);
      return more > 0 && i === MAX_CABLES - 1 ? { edge, other, peer, cable: c.id, far: e.far, ids: all.slice(i).map((x) => x.id), own: `${e.own} +${more}`, bonded: true } : { edge, other, peer, cable: c.id, ids: [c.id], ...e, bonded: all.length === 1 && edge.bonded };
    });
  };
  for (const id of down) {
    const l = level.get(id) ?? 0;
    if (!l) continue;
    const up = (nbr.get(id) ?? []).filter((x) => level.get(x.to) === l - 1).sort((a, b) => byName(a.to, b.to));
    const real = up.filter((x) => x.edge.link !== "logical");
    // Only configured: one dashed line says it, whatever the number of cores.
    for (const x of up) if (x.edge.link === "logical") used.add(x.edge);
    const ways = real.length ? real : up.slice(0, 1);
    for (const x of ways) used.add(x.edge);
    slots.set(id, ways.flatMap((x) => cablesOf(x.edge, id, x.to, false)));
    const first = ways[0]?.to as string;
    parent.set(id, first);
    kids.set(first, [...(kids.get(first) ?? []), id]);
    for (const x of ways.slice(1)) joined.push([first, x.to]);
  }
  // Those a cable leaves outwards: their name is below, out of its way.
  const upper = new Set([...slots.values()].flat().map((s) => s.other));
  const chainTo = (id: string): string[] => {
    const l = [id];
    for (let p = parent.get(id); p !== undefined; p = parent.get(p)) l.push(p);
    return l;
  };
  const neighbours = g.edges.filter((e) => !used.has(e) && e.link === "physical" && level.has(e.source) && level.get(e.source) === level.get(e.target) && (level.get(e.source) ?? 0) > 0);

  // Of brothers, those that are joined somewhere below come one after another.
  const groupsOf = (ids: string[], pairs: [string, string][]): string[][] => {
    const of = new Map(ids.map((id) => [id, id]));
    const top = (id: string): string => (of.get(id) === id ? id : top(of.get(id) as string));
    const here = (id: string) => chainTo(id).find((x) => of.has(x));
    for (const [a, b] of pairs) {
      const [x, y] = [here(a), here(b)];
      if (x && y && top(x) !== top(y)) of.set(ids.indexOf(top(x)) < ids.indexOf(top(y)) ? top(y) : top(x), ids.indexOf(top(x)) < ids.indexOf(top(y)) ? top(x) : top(y));
    }
    const sets = new Map<string, string[]>();
    for (const id of ids) sets.set(top(id), [...(sets.get(top(id)) ?? []), id]);
    return [...sets.values()];
  };
  let pairs: [string, string][] = [...joined, ...neighbours.map((e): [string, string] => [e.source, e.target])];
  const first = [...new Set(roots.flatMap((r) => kids.get(r) ?? []))].sort(byName);
  // A ring through most of the site would put all of it on one side.
  if (!opt.narrow && first.length > 5 && groupsOf(first, pairs).some((x) => x.length > first.length * 0.6)) pairs = joined;
  for (const [id, list] of kids) kids.set(id, groupsOf([...list].sort(byName), pairs).flat());

  // ---- how much room each device needs, with all that hangs on it ----------
  const boxH = (id: string) => Math.max(NODE_H, ((slots.get(id)?.length ?? 1) - 1) * SLOT + 18);
  interface Block {
    up: number; // px from its middle
    down: number;
    put: (y: number) => void;
  }
  const rowY = new Map<string, number>();
  const stack = (ids: string[]): { h: number; mids: number[]; blocks: Block[] } => {
    const blocks = ids.map(block);
    let y = 0;
    const mids = blocks.map((b, i) => {
      y += (i ? ROW : 0) + b.up;
      const mid = y;
      y += b.down;
      return mid;
    });
    return { h: y, mids, blocks };
  };
  function block(id: string): Block {
    const below = kids.get(id) ?? [];
    const half = boxH(id) / 2 + 1;
    if (!below.length) return { up: half, down: half + (upper.has(id) ? NAME : 0), put: (y) => rowY.set(id, y) };
    const s = stack(below);
    const mid = ((s.mids[0] as number) + (s.mids.at(-1) as number)) / 2;
    const [up, dn] = [Math.max(half, mid), Math.max(half + NAME, s.h - mid)];
    return {
      up,
      down: dn,
      put: (y) => {
        rowY.set(id, y);
        s.blocks.forEach((b, i) => b.put(y - mid + (s.mids[i] as number)));
      },
    };
  }
  for (const e of neighbours) {
    const same = groupsOf(first, pairs).find((x) => x.includes(chainTo(e.source).at(-2) as string));
    if (!same?.includes(chainTo(e.target).at(-2) as string)) continue;
    used.add(e);
    slots.set(e.source, [...(slots.get(e.source) ?? []), ...cablesOf(e, e.source, e.target, true)]);
    slots.set(e.target, [...(slots.get(e.target) ?? []), ...cablesOf(e, e.target, e.source, true)]);
  }

  // ---- left and right ------------------------------------------------------
  const units = groupsOf(first, pairs).map((ids) => ({ ids, h: stack(ids).h + ROW, fam: last(ids[0] as string) ? "\u0000server" : family(nameOf(ids[0] as string)) }));
  const total = units.reduce((s, u) => s + u.h, 0);
  const sideOf = new Map<(typeof units)[number], Side>();
  const lean = () => units.reduce((s, u) => s + u.h * (sideOf.get(u) ?? 0), 0);
  if (opt.narrow) for (const u of units) sideOf.set(u, 1);
  else {
    // Those that were there stay; a new one goes to its family.
    if (opt.sides?.size) {
      for (const u of units) {
        const was = u.ids.map((id) => opt.sides?.get(id)).find((x) => x !== undefined);
        if (was) sideOf.set(u, was);
      }
      if (sideOf.size)
        for (const u of units) {
          if (sideOf.has(u)) continue;
          const kin = units.filter((x) => x.fam === u.fam && sideOf.has(x)).map((x) => sideOf.get(x));
          const both = kin.includes(-1) && kin.includes(1);
          sideOf.set(u, kin.length && !both ? (kin[0] as Side) : lean() > 0 ? -1 : 1);
        }
    }
    if (!sideOf.size || (units.length > 1 && Math.abs(lean()) > Math.max(total * 0.4, 160))) {
      sideOf.clear();
      // The first ones left, the rest right; a family is only parted where
      // the sides would be far from even.
      let best = { cut: units.length > 1 ? 1 : 0, cost: Infinity };
      let sum = 0;
      units.forEach((u, i) => {
        const parted = i > 0 && units[i - 1]?.fam === u.fam;
        const cost = Math.abs(total - 2 * sum) + (parted ? total * 0.2 : 0);
        if (cost < best.cost && (i > 0 || units.length === 1)) best = { cut: i, cost };
        sum += u.h;
      });
      units.forEach((u, i) => sideOf.set(u, i < best.cut ? -1 : 1));
    }
  }
  const columns: Record<Side, typeof units> = { [-1]: [], 1: [] };
  for (const u of units) columns[sideOf.get(u) as Side].push(u);

  // ---- above the core ------------------------------------------------------
  const seenPorts = (id: string) => {
    const own = g.edges.filter((e) => e.link !== "ha" && (e.source === id || e.target === id));
    const below = own.filter((e) => !isps.includes(e.source === id ? e.target : e.source));
    return {
      top: below.map((e) => portAt(e, id)).find(Boolean) ?? "",
      bottom: [...new Set(below.map((e) => portAt(e, e.source === id ? e.target : e.source)).filter(Boolean))].join(", "),
    };
  };
  // The length of an upright wire with ports at both ends.
  const reach = (list: { top: string; bottom: string }[]) => {
    const [t, b] = [Math.max(0, ...list.map((d) => lineCount(d.top))), Math.max(0, ...list.map((d) => lineCount(d.bottom)))];
    return 12 + (t + b) * LINE + (t && b ? 8 : 0) + (t || b ? 0 : 8);
  };
  const line = (ids: string[], half: (id: string, i: number) => { l: number; r: number }, step: number, y: number, x: number, side: (i: number) => NameSide): number => {
    let end = 0;
    const mids = ids.map((id, i) => {
      const e = half(id, i);
      const mid = i ? Math.max(end + 22 + e.l, step + (prev as number)) : e.l;
      end = mid + e.r;
      prev = mid;
      return mid;
    });
    const middle = opt.narrow ? HALF_W : ((mids[0] ?? 0) + (mids.at(-1) ?? 0)) / 2;
    ids.forEach((id, i) => place(id, x + (mids[i] as number) - middle, y, side(i)));
    return end;
  };
  let prev: number | undefined;
  // between draws all links between two rows on one level line.
  const between = (above: string[], lower: string[], level_: number) => {
    const links = g.edges.filter((e) => !used.has(e) && e.link !== "ha" && ((above.includes(e.source) && lower.includes(e.target)) || (above.includes(e.target) && lower.includes(e.source))));
    const ids = [...above, ...lower].filter((id) => links.some((e) => e.source === id || e.target === id)).sort((a, b) => at(a).x - at(b).x);
    const cabled = (id: string) => links.some((e) => e.link === "physical" && (e.source === id || e.target === id));
    const js = ids.map((id) => joint({ x: at(id).x, y: level_, of: id, dx: 0 }));
    const real = ids.map((id, i) => (cabled(id) ? i : -1)).filter((i) => i >= 0);
    for (let i = 1; i < ids.length; i++)
      if (at(ids[i - 1] as string).x !== at(ids[i] as string).x) wire({ source: js[i - 1] as string, target: js[i] as string, dashed: !(real.length && i - 1 >= (real[0] as number) && i <= (real.at(-1) as number)) });
    ids.forEach((id, i) => {
      const own = links.filter((e) => e.source === id || e.target === id);
      for (const e of own) used.add(e);
      const p = at(id);
      if (lower.includes(id)) return void wire({ source: js[i] as string, target: id, dashed: !cabled(id) });
      const text = seenPorts(id);
      const w = (s: string) => PAD + portWidth(s) / 2;
      const off = (s: string) => 3 + (lineCount(s) * LINE) / 2;
      wire({
        source: id,
        target: js[i] as string,
        dashed: !cabled(id),
        bonded: own.some((e) => e.bonded),
        edge: own.length === 1 ? own[0] : undefined,
        ids: own.flatMap((e) => e.ids ?? []),
        ...(text.top && lower.some((x) => roots.includes(x)) ? { from: { text: text.top, off: off(text.top), beside: w(text.top) } } : {}),
        ...(text.bottom ? { to: { text: text.bottom, off: off(text.bottom), beside: w(text.bottom) } } : {}),
      });
      if (text.top && lower.some((x) => roots.includes(x))) label(text.top, p.x + w(text.top), p.y + HALF_H + off(text.top));
      label(text.bottom, p.x + w(text.bottom), level_ - off(text.bottom));
    });
  };
  let y = 0;
  if (isps.length) {
    y += 16 + HALF_H; // the name is above
    const half = (id: string) => ({ l: Math.max(HALF_W, nameWidth(nameOf(id)) / 2), r: Math.max(HALF_W, nameWidth(nameOf(id)) / 2, PAD + portWidth(seenPorts(id).bottom)) });
    line(isps, half, 0, y, 0, () => "above");
    y += HALF_H + (fws.length ? reach(isps.map((id) => ({ top: "", bottom: seenPorts(id).bottom }))) : 20);
  }
  if (fws.length) {
    const bus = y;
    y += (isps.length ? 14 : 0) + HALF_H;
    // The names of a pair are outside, away from the line between them.
    const side = (i: number): NameSide => (fws.length > 1 && i === 0 ? "left" : "right");
    const half = (id: string, i: number) => {
      const p = seenPorts(id);
      const ports = PAD + Math.max(portWidth(p.top), portWidth(p.bottom));
      const name = HALF_W + 6 + nameWidth(nameOf(id));
      return { l: side(i) === "left" ? name : HALF_W, r: Math.max(HALF_W, ports, side(i) === "right" ? name : 0) };
    };
    line(fws, half, 150, y, 0, side);
    if (isps.length) between(isps, fws, bus);
    y += HALF_H;
  }
  const cores = roots;
  if (cores.length) {
    const linked = cores.filter((id) => g.edges.some((e) => (fws.includes(e.source) && e.target === id) || (fws.includes(e.target) && e.source === id)));
    const bus = y + (linked.length ? reach(fws.map(seenPorts)) : 0);
    y = bus + (linked.length ? 14 : fws.length || isps.length ? 24 : 0) + HALF_H;
    const inner = Math.max(0, ...g.edges.filter((e) => cores.includes(e.source) && cores.includes(e.target)).map((e) => portWidth(e.sl ?? "") + portWidth(e.tl ?? "") + 20));
    const side = (i: number): NameSide => (cores.length > 1 && i === 0 ? "left" : "right");
    const half = (id: string, i: number) => {
      const name = HALF_W + 6 + nameWidth(nameOf(id));
      return { l: side(i) === "left" ? name : HALF_W, r: side(i) === "right" ? name : HALF_W };
    };
    line(cores, half, Math.max(150, NODE_W + inner), y, 0, side);
    // One level line says that all of them are joined: only true for one
    // core, or where the links are only configured.
    const mixed = linked.length > 1 && g.edges.some((e) => e.link === "physical" && ((fws.includes(e.source) && linked.includes(e.target)) || (fws.includes(e.target) && linked.includes(e.source))));
    if (fws.length && linked.length && !mixed) between(fws, linked, bus);
    y += HALF_H;
  }

  // ---- the lines down from the core, and the rows on both sides ------------
  const trunks = cores.filter((id) => kids.get(id)?.length || down.some((x) => slots.get(x)?.some((s) => !s.peer && s.other === id)));
  const middle = trunks.length ? (at(trunks[0] as string).x + at(trunks.at(-1) as string).x) / 2 : 0;
  const trunkX = new Map(trunks.map((id, i) => [id, middle + (i - (trunks.length - 1) / 2) * LANE]));
  const start = y + 14 + (trunks.length > 1 ? trunks.length * LANE : 0);
  let bottom = y;
  for (const side of [-1, 1] as const) {
    let top = start;
    columns[side].forEach((u, i) => {
      if (i && columns[side][i - 1]?.fam !== u.fam) top += FAMILY;
      const s = stack(u.ids);
      s.blocks.forEach((b, k) => b.put(top + (s.mids[k] as number)));
      top += s.h + ROW;
    });
    bottom = Math.max(bottom, top);
  }
  const tops = new Map<string, string[]>(); // the joints on each line down
  // lanes gives upright lines that pass each other places of their own.
  const lanes = (list: { id: string; from: number; to: number }[]): { at: Map<string, number>; n: number } => {
    const ends: number[] = [];
    const where = new Map<string, number>();
    for (const l of [...list].sort((a, b) => a.from - b.from || a.to - b.to)) {
      let k = ends.findIndex((e) => e < l.from - 2);
      if (k < 0) k = ends.length;
      ends[k] = l.to;
      where.set(l.id, k);
    }
    return { at: where, n: ends.length };
  };
  for (const side of [-1, 1] as const) {
    const here = columns[side].flatMap((u) => u.ids);
    let col = here;
    let edge = trunks.length ? Math.abs(side < 0 ? Math.min(...trunkX.values()) - middle : Math.max(...trunkX.values()) - middle) : 0;
    let above: string[] = [];
    while (col.length) {
      const own = col.flatMap((id) => slots.get(id) ?? []);
      // Cables to one above are higher on the box than those to one below.
      for (const id of col) {
        const s = slots.get(id) ?? [];
        const rank = (x: Slot) => (x.peer ? ((rowY.get(x.other) ?? 0) < (rowY.get(id) ?? 0) ? -1 : 1) : 0);
        s.sort((a, b) => rank(a) - rank(b));
      }
      const slotY = (id: string, s: Slot) => {
        const l = slots.get(id) as Slot[];
        return (rowY.get(id) as number) + (l.indexOf(s) - (l.length - 1) / 2) * SLOT;
      };
      const span = (ys: number[]) => ({ from: Math.min(...ys), to: Math.max(...ys) });
      const ups = [...new Set(own.filter((s) => !s.peer).map((s) => s.other))];
      const outer = above.length ? lanes(ups.map((p) => ({ id: p, ...span([rowY.get(p) as number, ...col.flatMap((id) => (slots.get(id) ?? []).filter((s) => !s.peer && s.other === p).map((s) => slotY(id, s)))]) }))) : null;
      const cross = lanes(
        neighbours
          .filter((e) => used.has(e) && col.includes(e.source))
          .flatMap((e) => {
            const [a, b] = [(slots.get(e.source) ?? []).filter((s) => s.edge === e), (slots.get(e.target) ?? []).filter((s) => s.edge === e)];
            return a.map((s, i) => ({ id: `${e.id}/${i}`, ...span([slotY(e.source, s), slotY(e.target, b[i] as Slot)]) }));
          }),
      );
      const hang = Math.max(0, ...above.filter((id) => upper.has(id)).map((id) => nameWidth(nameOf(id)) / 2 - HALF_W));
      const base = above.length ? edge + HALF_W + hang + 8 : edge;
      const free = base + (outer ? (outer.n - 1) * LANE : 0);
      const wFar = Math.max(0, ...own.map((s) => (s.peer ? 0 : portWidth(s.far))));
      const wOwn = Math.max(0, ...own.map((s) => portWidth(s.own)));
      const tail = Math.max(wOwn ? wOwn + 2 * PAD : 12, ...col.filter((id) => upper.has(id)).map((id) => nameWidth(nameOf(id)) / 2 - HALF_W + 6));
      const box = free + (wFar ? wFar + 2 * PAD : 12) + (cross.n ? cross.n * LANE : 0) + tail + (wFar || wOwn ? 0 : 20) + HALF_W;
      const X = (d: number) => middle + side * d;
      for (const id of col) {
        const h = boxH(id);
        if (h > NODE_H) out.heights.set(id, h);
        place(id, X(box), rowY.get(id) as number, upper.has(id) ? "below" : side < 0 ? "left" : "right");
        out.sides.set(id, side);
      }
      const inside = -side as Side;
      const dots = trunks.length > 1 && !above.length ? true : (outer?.n ?? 0) > 1;
      const onLane = new Map<string, string[]>();
      for (const id of col)
        for (const s of slots.get(id) ?? []) {
          const sy = slotY(id, s);
          const dy = sy - (rowY.get(id) as number);
          const dashed = s.edge.link === "logical";
          const text = { ...(s.own ? { to: { text: s.own, off: PAD + portWidth(s.own) / 2 } } : {}) };
          label(s.own, X(box - HALF_W - PAD - portWidth(s.own) / 2), sy);
          if (s.peer) {
            const mine = (slots.get(id) as Slot[]).filter((x) => x.edge === s.edge).indexOf(s);
            const key = `${s.edge.id}/${mine}`;
            const px = box - HALF_W - tail - (cross.at.get(key) ?? 0) * LANE - 2;
            const j = joint({ x: X(px), y: sy, of: id, dy });
            onLane.set(key, [...(onLane.get(key) ?? []), j]);
            wire({ source: j, target: id, edge: s.edge, cable: s.cable, ids: s.ids, bonded: s.bonded, targetAt: { side: inside, dy }, ...text });
            continue;
          }
          const lane = above.length ? base + (outer?.at.get(s.other) ?? 0) * LANE : side * ((trunkX.get(s.other) as number) - middle);
          const j = joint({ x: X(lane), y: sy, of: id, dy, dot: dots });
          const list = above.length ? onLane : tops;
          list.set(s.other, [...(list.get(s.other) ?? []), j]);
          const off = free - lane + PAD + portWidth(s.far) / 2;
          label(s.far, X(lane + off), sy);
          wire({ source: j, target: id, edge: s.edge, cable: s.cable, ids: s.ids, bonded: s.bonded, dashed, targetAt: { side: inside, dy }, ...(s.far ? { from: { text: s.far, off } } : {}), ...text });
        }
      for (const [key, list] of onLane) {
        const from = ups.includes(key);
        const dashed = from && out.wires.filter((w) => list.includes(w.source)).every((w) => w.dashed);
        if (from) {
          const p = joint({ x: X(base + (outer?.at.get(key) ?? 0) * LANE), y: rowY.get(key) as number, of: key, dy: 0 });
          wire({ source: key, target: p, dashed, sourceAt: { side, dy: 0 } });
          list.push(p);
        }
        upright(list, dashed);
      }
      above = col;
      edge = box;
      col = col.flatMap((id) => kids.get(id) ?? []);
    }
  }
  trunks.forEach((id, i) => {
    const list = tops.get(id);
    if (!list) return;
    const x = trunkX.get(id) as number;
    const dashed = out.wires.filter((w) => list.includes(w.source)).every((w) => w.dashed);
    const ly = y + 8 + (x === at(id).x ? 0 : i * LANE);
    const head = joint({ x, y: ly });
    if (x !== at(id).x) {
      const c = joint({ x: at(id).x, y: ly, of: id, dx: 0 });
      wire({ source: id, target: c, dashed });
      wire({ source: c, target: head, dashed });
    } else wire({ source: id, target: head, dashed });
    upright([head, ...list], dashed);
  });

  // ---- devices without a link: last, in as many lines as they need ---------
  const loose = (out.loose = g.nodes
    .filter((n) => !out.positions.has(n.id))
    .map((n) => n.id)
    .sort(byName));
  const xs = [...out.positions.values()].map((p) => p.x);
  const room = opt.narrow ? 340 : Math.max(800, xs.length ? Math.max(...xs) - Math.min(...xs) : 0);
  const rows: string[][] = [[]];
  let w = 0;
  const widthOf = (id: string) => Math.max(NODE_W, nameWidth(nameOf(id)));
  for (const id of loose) {
    if (w && w + widthOf(id) > room) {
      rows.push([]);
      w = 0;
    }
    rows.at(-1)?.push(id);
    w += widthOf(id) + 22;
  }
  y = bottom + 24;
  for (const ids of rows) {
    if (!ids.length) continue;
    line(ids, (id) => ({ l: widthOf(id) / 2, r: widthOf(id) / 2 }), 0, y + HALF_H, opt.narrow ? 30 : 0, () => "below");
    y += NODE_H + NAME + 12;
  }

  out.extras = g.edges.filter((e) => !used.has(e));
  return out;
}
