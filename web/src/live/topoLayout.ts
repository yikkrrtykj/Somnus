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

export const ROW_GAP = 120;
export const COL_GAP = 150;

export function tierOf(n: { kind: string; role: string }): number {
  if (n.kind === "router" || n.kind === "gateway") return 0;
  if (n.kind === "firewall" || n.role === "firewall") return 1;
  if (n.role === "core") return 2;
  if (n.role === "stage" || n.role === "access") return 3;
  return 4;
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
  const ISOLATED = 99;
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
