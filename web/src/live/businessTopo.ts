// RC.4 I: the business main chain of an event network (V1 topology.js):
//
//   ISP → Firewall / HA → Core → Aggregation / Access (by depth) → Servers
//
// Devices and their physical links come from discovery (the topology
// projection); ISP lines, the firewall when discovery has none, and the
// game / infrastructure servers come from the configuration (the infra
// snapshot). Like V1, a chain link that discovery has not confirmed is a
// logical link (configured relation, drawn dashed): ISP → firewall,
// firewall → core, and core → an access switch without a discovered
// uplink. A server is never attached without evidence; devices in no chain
// sit in a separate last row. Pure and deterministic.
//
// Redundancy (V1 parity): a firewall HA pair is drawn as its configured
// units side by side with an HA relation between them (a discovered device
// is matched to its unit by management address, the shared VIP is never a
// box of its own); a core stack is one logical switch drawn as one
// node, as in V1. Neither invents a cable.

import { COL_GAP, ROW_GAP, naturalCompare, tierOf, type LayoutEdge, type LayoutNode } from "./topoLayout";

export type BizKind = "isp" | "firewall" | "core" | "access" | "server" | "other";
export type BizSource = "discovered" | "configured";

export interface BizNode {
  id: string;
  name: string;
  kind: BizKind;
  source: BizSource;
  status: string; // up, down, degraded, unknown (the caller's state words)
  row: number;
  depth?: number; // access: hops below the core (1 = directly under it)
  device?: string; // a discovered device id (opens the Inspector)
  // A configured firewall or member: opens what is known of it, with the
  // ports of the cluster (device), which answer on the shared address only.
  unit?: string;
  // An ISP line or a configured server: opens what is known of it.
  item?: boolean;
}

export interface BizEdge {
  id: string;
  source: string;
  target: string;
  link: "physical" | "logical" | "ha";
  sl?: string;
  tl?: string;
  // V1 parity: every discovered cable between two drawn devices is one
  // line; a port-channel (LAG member) or more than one cable is bonded
  // (drawn thick) and each end lists its ports.
  ids?: string[];
  bonded?: boolean;
  // The switch port a cable without a discovered other end opens.
  at?: SwitchPort;
}

export interface SwitchPort {
  device: string;
  port: string;
  name: string;
}

export interface BizGraph {
  nodes: BizNode[];
  edges: BizEdge[];
  rows: { row: number; kind: BizKind | "unlinked"; depth?: number }[];
  positions: Map<string, { x: number; y: number }>;
}

export interface BizDevice extends LayoutNode {
  status: string;
  stack_members?: number;
  ha_unit?: string;
  ha_vip?: boolean;
}
export interface BizDeviceEdge extends LayoutEdge {
  id: string;
  a: { device_id: string; port_name?: string; lag_port_id?: string };
  b: { device_id: string; port_name?: string; lag_port_id?: string };
}
export interface BizConfigured {
  // port: the firewall interface the line is on, by name.
  isps: { id: string; name: string; status: string; port?: string }[];
  // at: the switch port the firewall or server is learned on (ARP + FDB
  // evidence, RC.4 I); absent for a remote or cloud server.
  firewalls: { id: string; name: string; status: string; at?: SwitchPort }[];
  servers: { id: string; name: string; status: string; at?: SwitchPort }[];
}

const kindOf = (d: LayoutNode): BizKind => {
  const t = tierOf(d);
  return t === 1 ? "firewall" : t === 2 ? "core" : t === 3 ? "access" : "other";
};

export function businessGraph(devices: BizDevice[], links: BizDeviceEdge[], cfg: BizConfigured): BizGraph {
  const ids = new Set(devices.map((d) => d.id));
  const physical = links.filter((e) => e.a.device_id !== e.b.device_id && ids.has(e.a.device_id) && ids.has(e.b.device_id));
  const nbr = new Map<string, Set<string>>();
  for (const e of physical) {
    for (const [x, y] of [
      [e.a.device_id, e.b.device_id],
      [e.b.device_id, e.a.device_id],
    ] as const) {
      if (!nbr.has(x)) nbr.set(x, new Set());
      nbr.get(x)?.add(y);
    }
  }
  const kind = new Map(devices.map((d) => [d.id, kindOf(d)]));
  const byName = (a: { name: string; id: string }, b: { name: string; id: string }) => naturalCompare(a.name || a.id, b.name || b.id) || a.id.localeCompare(b.id);

  // Access depth: breadth first from the core through access switches over
  // discovered links only.
  const depth = new Map<string, number>();
  let frontier = devices.filter((d) => kind.get(d.id) === "core").map((d) => d.id);
  for (let level = 1; frontier.length && level <= 8; level++) {
    const next: string[] = [];
    for (const id of frontier) {
      for (const n of [...(nbr.get(id) ?? [])].sort()) {
        if (kind.get(n) === "access" && !depth.has(n)) {
          depth.set(n, level);
          next.push(n);
        }
      }
    }
    frontier = next;
  }

  const nodes: BizNode[] = [];
  const edges: BizEdge[] = [];
  for (const l of cfg.isps) nodes.push({ id: `isp:${l.id}`, name: l.name, kind: "isp", source: "configured", status: l.status, row: 0, item: true });
  const fwDevices = devices.filter((d) => kind.get(d.id) === "firewall");
  // Discovered links of a device stand for its box: a device drawn as an
  // HA unit node keeps its links under the unit's id.
  const alias = new Map<string, string>();
  if (cfg.firewalls.length >= 2) {
    // HA: one box per configured unit, the discovered unit device when its
    // management address matches; the VIP device is the cluster, not a box,
    // and what a member opens.
    const cluster = fwDevices.find((x) => x.ha_vip)?.id;
    for (const f of cfg.firewalls) {
      const d = fwDevices.find((x) => x.ha_unit === f.name) ?? devices.find((x) => x.ha_unit === f.name);
      if (d) {
        nodes.push({ id: d.id, name: f.name, kind: "firewall", source: "discovered", status: d.status, row: 1, device: d.id, unit: f.name });
      } else {
        nodes.push({ id: `fw:${f.id}`, name: f.name, kind: "firewall", source: "configured", status: f.status, row: 1, device: cluster, unit: f.name });
      }
    }
    const unitIds = new Set(nodes.filter((n) => n.kind === "firewall").map((n) => n.id));
    const first = nodes.find((n) => n.kind === "firewall");
    for (const d of fwDevices) {
      if (unitIds.has(d.id)) continue;
      if (d.ha_vip && first) alias.set(d.id, first.id); // the cluster's links attach to the pair
      else nodes.push({ id: d.id, name: d.name || d.id, kind: "firewall", source: "discovered", status: d.status, row: 1, device: d.id });
    }
  } else if (fwDevices.length) {
    for (const d of fwDevices) nodes.push({ id: d.id, name: d.name || d.id, kind: "firewall", source: "discovered", status: d.status, row: 1, device: d.id });
  } else {
    for (const f of cfg.firewalls) nodes.push({ id: `fw:${f.id}`, name: f.name, kind: "firewall", source: "configured", status: f.status, row: 1, unit: f.name });
  }
  // A device drawn as a firewall unit is in no other row.
  const placed = new Set([...nodes.map((n) => n.id), ...alias.keys()]);
  for (const id of placed) if (kind.has(id) && kind.get(id) !== "firewall") kind.set(id, "firewall");
  const cores = devices.filter((d) => kind.get(d.id) === "core");
  for (const d of cores) {
    nodes.push({ id: d.id, name: d.name || d.id, kind: "core", source: "discovered", status: d.status, row: 2, device: d.id });
  }
  const maxDepth = Math.max(0, ...depth.values());
  const accessRow = (dp: number) => 2 + dp;
  // An access switch without a discovered path to the core still belongs
  // to the access layer (first row), with a logical uplink.
  for (const d of devices.filter((x) => kind.get(x.id) === "access")) {
    const dp = depth.get(d.id) ?? 1;
    nodes.push({ id: d.id, name: d.name || d.id, kind: "access", source: "discovered", status: d.status, row: accessRow(dp), depth: dp, device: d.id });
  }
  const serverRow = accessRow(Math.max(1, maxDepth)) + 1;
  // V1 parity: a located server sits under the switch it is learned on;
  // one without evidence (remote, cloud) has no link and sits last.
  const unlinkedRow = serverRow + 1;
  const parentOf = (s: BizConfigured["servers"][number]) => {
    const id = s.at ? (alias.get(s.at.device) ?? s.at.device) : undefined;
    return id ? nodes.find((n) => n.id === id) : undefined;
  };
  for (const s of cfg.servers) {
    const parent = parentOf(s);
    nodes.push({ id: `srv:${s.id}`, name: s.name, kind: "server", source: "configured", status: s.status, row: parent ? parent.row + 1 : unlinkedRow, item: true });
  }
  for (const d of devices.filter((x) => kind.get(x.id) === "other")) {
    const linked = [...(nbr.get(d.id) ?? [])].some((n) => kind.get(n) !== "other");
    nodes.push({ id: d.id, name: d.name || d.id, kind: "other", source: "discovered", status: d.status, row: linked ? serverRow : unlinkedRow, device: d.id });
  }

  // Physical links between drawn devices, as discovered.
  const covered = new Set<string>();
  const pair = (a: string, b: string) => (a < b ? `${a}|${b}` : `${b}|${a}`);
  const drawn = new Set(nodes.map((n) => n.id));
  const groups = new Map<string, { a: string; b: string; ids: string[]; pa: Set<string>; pb: Set<string>; lag: boolean }>();
  for (const e of [...physical].sort((x, y) => x.id.localeCompare(y.id))) {
    const a = alias.get(e.a.device_id) ?? e.a.device_id;
    const b = alias.get(e.b.device_id) ?? e.b.device_id;
    if (a === b || !drawn.has(a) || !drawn.has(b)) continue;
    const k = pair(a, b);
    const g = groups.get(k) ?? { a, b, ids: [], pa: new Set<string>(), pb: new Set<string>(), lag: false };
    // Ends follow the group's first orientation.
    const [ea, eb] = g.a === a ? [e.a, e.b] : [e.b, e.a];
    g.ids.push(e.id);
    if (ea.port_name) g.pa.add(ea.port_name);
    if (eb.port_name) g.pb.add(eb.port_name);
    g.lag ||= Boolean(ea.lag_port_id || eb.lag_port_id);
    groups.set(k, g);
  }
  const ports = (s: Set<string>) => {
    const l = [...s].sort(naturalCompare);
    return l.length > 2 ? `${l.slice(0, 2).join(", ")} +${l.length - 2}` : l.join(", ");
  };
  for (const [k, g] of [...groups].sort(([x], [y]) => x.localeCompare(y))) {
    const ids = [...g.ids].sort();
    const bonded = g.lag || ids.length > 1;
    edges.push({ id: ids[0] as string, source: g.a, target: g.b, link: "physical", sl: ports(g.pa), tl: ports(g.pb), ids, bonded });
    covered.add(k);
  }
  // A located server's link: the switch port with ARP + FDB evidence.
  for (const sv of cfg.servers) {
    const parent = parentOf(sv);
    if (!parent) continue;
    edges.push({ id: `srv:${sv.id}@${parent.id}`, source: parent.id, target: `srv:${sv.id}`, link: "physical", sl: sv.at?.name, at: sv.at });
    covered.add(pair(parent.id, `srv:${sv.id}`));
  }
  // Logical chain links (configured relation, never shown as a cable).
  const fwNodes = nodes.filter((n) => n.kind === "firewall");
  const ispNodes = nodes.filter((n) => n.kind === "isp");
  const coreNodes = nodes.filter((n) => n.kind === "core");
  const logical = (a: BizNode, b: BizNode, tl?: string) => {
    if (covered.has(pair(a.id, b.id))) return;
    covered.add(pair(a.id, b.id));
    edges.push({ id: `logical:${a.id}>${b.id}`, source: a.id, target: b.id, link: "logical", ...(tl ? { tl } : {}) });
  };
  // A firewall's cable into the core, from the core port it is learned on.
  let located = false;
  for (const f of cfg.firewalls) {
    const box = f.at && (cfg.firewalls.length >= 2 ? fwNodes.find((n) => n.name === f.name) : fwNodes.length === 1 ? fwNodes[0] : undefined);
    const core = coreNodes.find((c) => c.id === f.at?.device);
    if (!box || !core || !f.at || covered.has(pair(box.id, core.id))) continue;
    edges.push({ id: `fw:${box.id}@${core.id}`, source: box.id, target: core.id, link: "physical", tl: f.at.name, at: f.at });
    covered.add(pair(box.id, core.id));
    located = true;
  }
  // The HA relation of a configured pair (V1: an "HA" bond, not a cable).
  if (cfg.firewalls.length >= 2) {
    const units = fwNodes.filter((n) => cfg.firewalls.some((f) => f.name === n.name));
    for (let i = 1; i < units.length; i++) {
      const a = units[i - 1] as BizNode;
      const b = units[i] as BizNode;
      if (!covered.has(pair(a.id, b.id))) edges.push({ id: `ha:${a.id}>${b.id}`, source: a.id, target: b.id, link: "ha" });
      covered.add(pair(a.id, b.id));
    }
  }
  for (const f of fwNodes) for (const [i, n] of ispNodes.entries()) logical(n, f, cfg.isps[i]?.port);
  // Firewall → core only when discovery shows no link from the firewall
  // layer into the core at all, or shows it unit by unit and misses one.
  const fwToCore = fwNodes.some((f) => coreNodes.some((c) => covered.has(pair(f.id, c.id))));
  const bare = (f: BizNode) => !coreNodes.some((c) => covered.has(pair(f.id, c.id)));
  if (!fwToCore || located) for (const f of fwNodes.filter(bare)) for (const c of coreNodes) logical(f, c);
  for (const n of nodes.filter((x) => x.kind === "access" && !depth.has(x.id))) for (const c of coreNodes) logical(c, n);

  // Positions: rows top to bottom; within a row by the mean x of placed
  // neighbours (fewer crossings), then natural name order.
  const adj = new Map<string, string[]>();
  for (const e of edges) {
    adj.set(e.source, [...(adj.get(e.source) ?? []), e.target]);
    adj.set(e.target, [...(adj.get(e.target) ?? []), e.source]);
  }
  const used = [...new Set(nodes.map((n) => n.row))].sort((a, b) => a - b);
  const positions = new Map<string, { x: number; y: number }>();
  const rows: BizGraph["rows"] = [];
  used.forEach((row, i) => {
    const list = nodes.filter((n) => n.row === row);
    const center = (n: BizNode): number | null => {
      const xs = (adj.get(n.id) ?? []).map((id) => positions.get(id)?.x).filter((x): x is number => x !== undefined);
      return xs.length ? xs.reduce((s, x) => s + x, 0) / xs.length : null;
    };
    const keyed = list.map((n) => ({ n, c: center(n) }));
    keyed.sort((p, q) => (p.c !== null && q.c !== null && p.c !== q.c ? p.c - q.c : p.c === null && q.c !== null ? 1 : p.c !== null && q.c === null ? -1 : byName(p.n, q.n)));
    const y = i * ROW_GAP + (row === unlinkedRow ? ROW_GAP / 2 : 0);
    keyed.forEach(({ n }, j) => positions.set(n.id, { x: (j - (keyed.length - 1) / 2) * COL_GAP, y }));
    const first = list[0];
    rows.push({ row, kind: row === unlinkedRow ? "unlinked" : (first?.kind ?? "other"), depth: first?.kind === "access" ? first.depth : undefined });
  });
  return { nodes, edges, rows, positions };
}

// The switches on the map none of whose cables were read.
export function withoutCable(g: BizGraph): BizNode[] {
  const wired = new Set(g.edges.filter((e) => e.link === "physical").flatMap((e) => [e.source, e.target]));
  return g.nodes.filter((n) => (n.kind === "core" || n.kind === "access") && !wired.has(n.id));
}

// Only a discovered link can go stale: a server's link comes from the
// configured server and carries no discovery ids.
export const staleLink = (e: Pick<BizEdge, "ids">, valid: Set<string>): boolean => !!e.ids && !e.ids.some((id) => valid.has(id));
