import { useQuery } from "@tanstack/react-query";
import { api } from "@/lib/api";
import type { Range } from "@/proto/time";
import type { DeviceResources, PingResult, WanLine } from "./infra";

// V2.0-D D4: the topology domain (internal/topology Published) and the
// node Inspector (GET /topology/nodes/{id}). Edges join stable Device /
// Port identities; the UI never joins by IP or ifIndex.

export interface TopoNode {
  id: string;
  kind: string;
  role: string;
  name: string;
  identity_state: string;
  lifecycle: string;
  status: string; // worst Ping state of the device's targets, unknown when none
  degree: number;
  stack_members?: number; // inventory stack members (2+: a stack)
  ha_unit?: string; // the configured HA unit this device is
  ha_vip?: boolean; // the device answers on the HA cluster VIP
}

export interface TopoEnd {
  device_id: string;
  port_id: string;
  port_name: string;
  lag_port_id?: string; // the aggregate (port-channel) the port belongs to
}

export interface TopoEdge {
  id: string;
  a: TopoEnd;
  b: TopoEnd;
  sources: string[] | null;
  validity: string;
}

export interface LearnedPort {
  gateway_id: string;
  device_id: string;
  port_id: string;
  port_name: string;
}

export interface TopoPublished {
  version: number;
  computed_at: string;
  valid_until: string;
  nodes: TopoNode[] | null;
  edges: TopoEdge[] | null;
  // The links with a port that is down at either end.
  down_edges?: string[] | null;
  // Configured servers located on a switch edge port (ARP + FDB evidence).
  server_ports?: LearnedPort[] | null;
  // The core switch port of each firewall unit, by its name ("" for a
  // single firewall).
  firewall_ports?: LearnedPort[] | null;
}

export interface PortLive {
  status: string;
  sampled_at: string | null;
  in_bps: number | null;
  out_bps: number | null;
  in_errors_per_s: number | null;
  out_errors_per_s: number | null;
  in_discards_per_s: number | null;
  out_discards_per_s: number | null;
  capacity_bps: number | null;
  in_utilization: number | null;
  out_utilization: number | null;
  validity: string;
}

export interface InspectorPort {
  id: string;
  name: string;
  kind: string;
  state: string;
  lag_port_id?: string;
  admin_down?: boolean; // shut down on the device
  if_index: { if_index: number; boot_epoch: string; since: string } | null;
  component?: { class: string; slot: string };
  bindings?: { service_id: string; service: string; kind: string; role: string; source: string }[];
  operational: { status: string; sampled_at: string | null; speed_bps: string | null; errors: string | null; discards: string | null; source: string; reason?: string };
  live: PortLive | null;
}

export interface Inspector {
  node: TopoNode;
  edges: TopoEdge[] | null;
  neighbours: { id: string; name: string }[] | null;
  ping: PingResult[] | null;
  management_addresses?: string[];
  serial?: string;
  chassis_id?: string;
  sys_object_id?: string;
  ports?: InspectorPort[];
  components: { class: string; slot: string; model?: string; role?: string }[] | null;
  freshness: { source: string; observed_at: string; continuity: string; complete_interfaces: boolean } | null;
  infra: { available: boolean; ha_role?: string; resources: DeviceResources | null; wan_lines?: WanLine[] | null } | null;
  computed_at: string;
}

export function useInspector(ws: string | undefined, id: string | null | undefined) {
  return useQuery({
    queryKey: ["topology-inspector", ws, id],
    enabled: !!ws && !!id,
    refetchInterval: 10_000,
    retry: false,
    queryFn: ({ signal }) => api<Inspector>("GET", `/api/v2/workspaces/${encodeURIComponent(ws ?? "")}/topology/nodes/${encodeURIComponent(id ?? "")}`, undefined, signal),
  });
}

// portStatus: the counters' state when they are read, otherwise the state
// the collector read. "unknown" from one source never hides the other.
export function portStatus(p: Pick<InspectorPort, "live" | "operational">): string {
  const l = p.live?.status;
  return l === "up" || l === "down" ? l : p.operational.status;
}

// perSecond adds the two directions of a rate; null only when neither is known.
export function perSecond(a: number | null | undefined, b: number | null | undefined): number | null {
  return a == null && b == null ? null : (a ?? 0) + (b ?? 0);
}

interface MetricsResult {
  start: string;
  end: string;
  step_seconds: number;
  series: { name: string; points: { t: string; v: number }[] }[];
}

export interface PortTraffic {
  from: number;
  to: number;
  t: number[];
  in: (number | null)[];
  out: (number | null)[];
  inPeak?: { step: number; values: (number | null)[] };
  outPeak?: { step: number; values: (number | null)[] };
  off: boolean[]; // no link
}

const MAX_POINTS = 240;

// trafficStep: the 30 s scrape for a short range, coarser for a long one.
export function trafficStep(seconds: number): number {
  return Math.max(30, Math.ceil(seconds / MAX_POINTS / 30) * 30);
}

// noLink tells the instants at which a port had no link and nothing was read:
// its counters are not asked for then. status is the ifOperStatus at the same
// instants; where that is not known, a gap stays a gap.
export function noLink(status: (number | null)[], read: (number | null)[][]): boolean[] {
  return status.map((x, i) => (x ?? 1) !== 1 && read.every((v) => (v[i] ?? null) === null));
}

// ofReads: a rate read from a switch every 30 s. Over a short range the points
// are the reads themselves; over a longer one the mean of each step, with the
// highest read in it beside them.
export function ofReads(mean: (number | null)[], most: (number | null)[], step: number): { line: (number | null)[]; peak?: { step: number; values: (number | null)[] } } {
  if (step <= 30) return { line: mean.map((v, i) => most[i] ?? v) };
  return most.some((v) => v !== null) ? { line: mean, peak: { step, values: most } } : { line: mean };
}

// portTraffic lays both directions on the steps of the served range; a
// missing instant is a gap, never zero.
export function portTraffic(r: MetricsResult): PortTraffic {
  const at = (s: string) => Math.round(Date.parse(s) / 1000);
  const [from, to] = [at(r.start), at(r.end)];
  const values = (name: string) => new Map((r.series.find((s) => s.name === name)?.points ?? []).map((p) => [at(p.t), p.v]));
  const [rx, tx, status] = [values("in"), values("out"), values("status")];
  const t: number[] = [];
  if (rx.size || tx.size || status.size) for (let x = from; x <= to; x += r.step_seconds) t.push(x);
  const on = (m: Map<number, number>) => t.map((x) => m.get(x) ?? null);
  const [i, o] = [on(rx), on(tx)];
  const [a, b] = [ofReads(i, on(values("in_peak")), r.step_seconds), ofReads(o, on(values("out_peak")), r.step_seconds)];
  return { from, to, t, in: a.line, out: b.line, inPeak: a.peak, outPeak: b.peak, off: noLink(on(status), [i, o]) };
}

export function usePortTraffic(ws: string | undefined, device: string, port: string, range: Range, now: number) {
  const live = range.mode === "live";
  const to = live ? Math.floor(now / 30) * 30 : range.to;
  const from = live ? to - range.window : range.from;
  const iso = (s: number) => new Date(s * 1000).toISOString();
  const q = `device=${encodeURIComponent(device)}&port=${encodeURIComponent(port)}&start=${iso(from)}&end=${iso(to)}&step=${trafficStep(to - from)}`;
  return useQuery<PortTraffic>({
    queryKey: ["port-traffic", ws, device, port, q],
    enabled: !!ws,
    retry: false,
    placeholderData: (old, prev) => (prev?.queryKey[3] === port ? old : undefined),
    queryFn: async ({ signal }) => portTraffic(await api<MetricsResult>("GET", `/api/v2/workspaces/${encodeURIComponent(ws ?? "")}/metrics/switch_port_history?${q}`, undefined, signal)),
  });
}
