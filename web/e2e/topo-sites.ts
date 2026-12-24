// Made-up sites for the drawing of the topology (topo-wires.spec.ts).
import { businessGraph, type BizDevice, type BizDeviceEdge, type BizGraph } from "../src/live/businessTopo";
import { NODE_H, NODE_W, type LabelBox } from "../src/live/topoLayout";
import { nameWidth, type Wire, type Wiring } from "../src/live/topoWires";

export const dev = (id: string, role: string, kind = "switch"): BizDevice => ({ id, name: id, role, kind, status: "up" });
export const link = (id: string, a: string, b: string, pa = "Gi1/0/1", pb = "Gi1/0/1"): BizDeviceEdge => ({ id, a: { device_id: a, port_name: pa }, b: { device_id: b, port_name: pb } });

const KINDS = ["stage", "office", "content", "hero", "media"];

// site: a stacked core with n switches; every third has two uplinks, and with
// deep every fifth hangs below another one (every tenth below that).
export function site(n: number, o: { deep?: boolean; lines?: number; cores?: number } = {}): BizGraph {
  const cores = Array.from({ length: o.cores ?? 1 }, (_, i) => dev(i ? `zhuji-core${i + 1}` : "zhuji-core", "core"));
  const devices = [...cores];
  const links: BizDeviceEdge[] = [];
  let port = 1;
  let up = "";
  for (let i = 0; i < n; i++) {
    const id = `${KINDS[i % KINDS.length]}${Math.floor(i / KINDS.length) + 1}`;
    devices.push(dev(id, "access"));
    if (o.deep && i % 5 === 4 && up) {
      links.push(link(`d${i}`, up, id, "Gi1/0/48", "Gi1/0/52"));
      if (i % 10 === 4) {
        devices.push(dev(`${id}-desk`, "access"));
        links.push(link(`dd${i}`, id, `${id}-desk`, "Gi1/0/24", "Gi0/1"));
      }
      continue;
    }
    up = id;
    for (const c of cores) links.push(link(`a${c.id}${i}`, c.id, id, `Te1/1/${port}`, "Te1/1/1"));
    if (i % 3 === 0 && cores.length === 1) links.push(link(`b${i}`, "zhuji-core", id, `Te2/1/${port}`, "Te2/1/1"));
    port++;
  }
  return businessGraph(devices, links, {
    isps: Array.from({ length: o.lines ?? 2 }, (_, i) => ({ id: `l${i}`, name: ["telcom-1000M", "unicom-500M", "移动专线", "backup"][i] ?? `isp${i}`, status: "up", port: ["ethernet0/0", "ethernet0/2", "ethernet0/4", "ethernet0/5"][i] })),
    firewalls: [
      { id: "0", name: "FW-251", status: "up", at: { device: "zhuji-core", port: "f0", name: "Gi1/0/47" } },
      { id: "1", name: "FW-252", status: "up", at: { device: "zhuji-core", port: "f1", name: "Gi1/0/48" } },
    ],
    servers: [{ id: "s1", name: "monitor", status: "up", at: { device: "zhuji-core", port: "p9", name: "Gi2/0/9" } }, { id: "s2", name: "cloud", status: "up" }],
  });
}

export interface Seg {
  w: Wire;
  a: { x: number; y: number };
  b: { x: number; y: number };
}
export function segments(d: Wiring): Seg[] {
  const joints = new Map(d.joints.map((j) => [j.id, j]));
  const end = (id: string, at?: Wire["targetAt"]) => {
    const p = joints.get(id) ?? d.positions.get(id);
    if (!p) throw new Error(`no ${id}`);
    return at ? { x: p.x + (at.side * NODE_W) / 2, y: p.y + at.dy } : { x: p.x, y: p.y };
  };
  return d.wires.map((w) => ({ w, a: end(w.source, w.sourceAt), b: end(w.target, w.targetAt) }));
}
export interface Box extends LabelBox {
  id: string;
  what: "device" | "name" | "port";
}
export function boxes(g: BizGraph, d: Wiring): Box[] {
  const out: Box[] = [];
  for (const n of g.nodes) {
    const p = d.positions.get(n.id);
    if (!p) throw new Error(`${n.id} has no place`);
    const h = d.heights.get(n.id) ?? NODE_H;
    out.push({ id: n.id, what: "device", x: p.x, y: p.y, w: NODE_W, h });
    const w = nameWidth(n.name);
    const side = d.names.get(n.id);
    const [dx, dy] = side === "left" ? [-(NODE_W / 2 + 6 + w / 2), 0] : side === "right" ? [NODE_W / 2 + 6 + w / 2, 0] : side === "above" ? [0, -(h / 2 + 9)] : [0, h / 2 + 11];
    out.push({ id: n.id, what: "name", x: p.x + dx, y: p.y + dy, w, h: 14 });
  }
  for (const l of d.labels) out.push({ ...l, id: "", what: "port" });
  return out;
}
const overlap = (a: LabelBox, b: LabelBox) => Math.abs(a.x - b.x) < (a.w + b.w) / 2 - 0.5 && Math.abs(a.y - b.y) < (a.h + b.h) / 2 - 0.5;
// clashes lists whatever covers something else.
export function clashes(g: BizGraph, d: Wiring): string[] {
  const out: string[] = [];
  const all = boxes(g, d);
  all.forEach((a, i) => {
    for (const b of all.slice(i + 1)) if (overlap(a, b)) out.push(`${a.what} ${a.id} @${a.x | 0},${a.y | 0} on ${b.what} ${b.id} @${b.x | 0},${b.y | 0}`);
  });
  const segs = segments(d);
  for (const s of segs) {
    const line = { x: (s.a.x + s.b.x) / 2, y: (s.a.y + s.b.y) / 2, w: Math.abs(s.a.x - s.b.x) + 1, h: Math.abs(s.a.y - s.b.y) + 1 };
    if (line.w > 1.01 && line.h > 1.01) out.push(`slanted ${s.w.source} ${s.w.target}`);
    for (const b of all) {
      if (b.what === "device" && (b.id === s.w.source || b.id === s.w.target)) continue;
      // A port stands on its own level wire.
      if (b.what === "port" && line.h < 2 && Math.abs(line.y - b.y) < 1) continue;
      if (overlap(line, b)) out.push(`wire ${s.w.source}>${s.w.target} on ${b.what} ${b.id} @${b.x | 0},${b.y | 0}`);
    }
  }
  // Two lines that go the same way never lie on each other.
  const key = (s: Seg) => ({ up: Math.abs(s.a.x - s.b.x) < 0.5, at: Math.abs(s.a.x - s.b.x) < 0.5 ? s.a.x : s.a.y, lo: Math.abs(s.a.x - s.b.x) < 0.5 ? Math.min(s.a.y, s.b.y) : Math.min(s.a.x, s.b.x), hi: Math.abs(s.a.x - s.b.x) < 0.5 ? Math.max(s.a.y, s.b.y) : Math.max(s.a.x, s.b.x) });
  const ks = segs.map((s) => ({ s, ...key(s) })).filter((k) => k.hi - k.lo > 0.5);
  ks.forEach((p, i) => {
    for (const q of ks.slice(i + 1)) if (p.up === q.up && Math.abs(p.at - q.at) < 3 && Math.min(p.hi, q.hi) - Math.max(p.lo, q.lo) > 1) out.push(`wires on one line ${p.s.w.source}>${p.s.w.target} / ${q.s.w.source}>${q.s.w.target} at ${p.at | 0}`);
  });
  return out;
}
