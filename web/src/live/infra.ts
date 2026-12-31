import type { State } from "./state";

// 2.0-D D2: the infra and ping domain bodies of the unified snapshot
// (internal/infra View, internal/ping View). Only fields the views read
// are typed; a redacted body (no identity-values right) has empty
// addresses, shown as "—", never guessed.

export interface Reach {
  state: string; // up, down, unknown, stale
  sample_at: string | null;
}

export interface InfraPoint {
  t: string;
  bps: number | null;
}

export interface Direction {
  bps: number | null;
  sample_at: string | null;
  validity: string; // valid, unknown, stale
  reason?: string;
  points: InfraPoint[] | null;
}

export interface WanLine {
  id: string;
  name: string;
  gateway?: string;
  wan_ip?: string;
  role: string;
  state: string;
  state_reason?: string; // why an unbound line has no interface
  metric_name?: string;
  metric_target?: string;
  metric_ifindex?: number;
  device_id?: string;
  port_id?: string;
  capacity: { down_bps: number | null; up_bps: number | null; source?: string };
  in: Direction;
  out: Direction;
  in_utilization: number | null;
  out_utilization: number | null;
  utilization_reason?: string;
  quality: string;
  // VB-03: the line's ISP gateway probe (none without one).
  probe?: string;
  // The state of its interface: up, down.
  port?: string;
}

export interface WanInterface {
  name: string;
  alias?: string;
  address?: string;
  up: boolean;
}

export interface HAUnit {
  name: string;
  address: string;
  role: string;
  ha_quality: string;
  reachability: Reach;
}

// A member of a firewall cluster that tells the roles of both; unit: it is
// one of the units, else the name is only a number.
export interface HAMember {
  name: string;
  role: string;
  unit: boolean;
}

export interface BCItem {
  id: string;
  name: string;
  interface: string;
  interface_status: string; // up, down, unknown
  traffic_presence: string; // present, zero, unknown
  traffic_validity: string;
  rx: Direction;
  tx: Direction;
  remote_target?: string;
  remote_reachability?: string;
  reason?: string;
}

export interface BCResult {
  state: string; // ready, unconfigured, error
  items: BCItem[] | null;
  error?: string;
}

export interface ResValue {
  value: number | null;
  state: string; // ok, stale, unknown, unsupported
  reason?: string;
}

export interface DeviceResources {
  id: string;
  name: string;
  address: string;
  device_id?: string;
  vendor?: string;
  unit?: boolean; // a firewall
  cpu_percent: ResValue;
  memory_used_fraction: ResValue;
  uptime_seconds: ResValue;
  error_ports: ResValue;
  discard_ports: ResValue;
}

export interface Gateway {
  id: string;
  name: string;
  kind: string;
  address: string;
  state: string;
  reason?: string;
  rtt_ms: number | null;
  // The middle of the window's samples.
  rtt_median_ms?: number | null;
  // Spread of the window's samples, shown as jitter.
  rtt_stddev_ms?: number | null;
  loss: number | null;
  // The most pings lost in a row lately; absent for none.
  most_lost?: number;
}

export interface InfraSnapshot {
  built_at: string;
  summary: {
    infra_total: number;
    infra_up: number;
    infra_down: number;
    infra_unknown: number;
    isp_online: number;
    isp_total: number;
    device_anomalies: string[] | null;
    // Per domain verdict with its reason (VB-16: the summary's "why").
    domains?: { domain: string; state: string; confidence: string; reason?: string; key: boolean }[] | null;
  };
  wan: { lines: WanLine[] | null; total: { in_bps: number | null; out_bps: number | null; complete: boolean }; error?: string };
  ha: {
    state: string;
    mode?: string;
    vip?: string;
    vip_reachability: Reach;
    units: HAUnit[] | null;
    members?: HAMember[] | null;
    status: string;
    redundancy: string;
    role_switched: boolean;
    error?: string;
  };
  remote_ob: BCResult;
  business_vlans: BCResult;
  gateways: Gateway[] | null;
  resources: DeviceResources[] | null;
  wireless: {
    state: string;
    controller: { scrape: string; aps_reported: number; ap_state: string; error?: string };
    icmp: { total: number; up: number; down: number; lossy: number; unknown: number; stale: number };
    targets?: { state: string; targets: unknown[] | null; left?: { name: string; reason: string }[] | null };
    anomalies: string[] | null;
  };
  // What the search for WAN lines read from each firewall.
  discovery?: { target: string; status: string; last_attempt?: string; interfaces?: WanInterface[] | null }[] | null;
  sources: Record<string, { state: string; error?: string }>;
}

export interface InfraView {
  snapshot: InfraSnapshot;
  addresses_redacted: boolean;
  freshness: string; // fresh, stale
  state: string; // healthy, degraded, down, unknown, unconfigured
  all_good: boolean;
  monitoring_confidence: string;
}

export interface PingResult {
  key: string;
  // A player's place; 0 or absent for any other device.
  team?: number;
  seat?: number;
  id: string;
  job: string;
  category: string;
  group: string;
  name: string;
  address: string;
  device_id?: string;
  // A device added on the Ping page.
  custom_id?: string;
  state: string; // up, degraded, down, unknown, stale, expired
  reason?: string;
  rtt_ms: number | null;
  // The middle of the window's samples.
  rtt_median_ms?: number | null;
  // Spread of the window's samples, shown as jitter.
  rtt_stddev_ms?: number | null;
  loss: number | null;
  // The most pings lost in a row lately; absent for none.
  most_lost?: number;
  sample_at: string | null;
}

export interface PingView {
  computed_at: string;
  valid_until: string;
  groups: { group: string; total: number; up: number; degraded: number; down: number; unknown: number; stale: number }[] | null;
  targets: PingResult[] | null;
  custom_enabled: boolean;
  source_errors: Record<string, string> | null;
  // Devices added on the Ping page; key is their target while pinged.
  custom?: { id: string; name: string; key?: string; wall?: boolean }[] | null;
}

// A firewall or ISP gateway that is pinged by itself and has never answered
// (the server decides): not down, some never answer by design.
export const neverAnswered = (x?: { reason?: string } | null): boolean => x?.reason === "never_answered";

// A line works when its gateway answers; one whose gateway answers no ping,
// or that has none, when its traffic is read.
export function lineReach(l: Pick<WanLine, "probe" | "in" | "out">): string {
  if (l.probe && l.probe !== "none" && l.probe !== "unknown") return l.probe;
  return l.in.validity === "valid" || l.out.validity === "valid" ? "up" : "unknown";
}

// A line that is known to work by its traffic alone: its gateway has never
// answered a ping.
export const byTraffic = (l: Pick<WanLine, "probe" | "in" | "out">, gateway?: { reason?: string } | null): boolean => neverAnswered(gateway) && lineReach(l) === "up";

// The firewall interface a line is on, by the name on the device: found by
// the line's name on it or by its address.
export function lineInterface(l: Pick<WanLine, "metric_name" | "metric_target" | "wan_ip" | "state">, discovery: InfraSnapshot["discovery"]): string | undefined {
  if (l.state === "unbound") return undefined;
  const list = discovery?.find((d) => d.target === l.metric_target)?.interfaces ?? [];
  const one = (fits: (i: WanInterface) => boolean) => {
    const found = list.filter(fits);
    return found.length === 1 ? found[0]?.name : undefined;
  };
  return one((i) => !!l.metric_name && (i.name === l.metric_name || i.alias === l.metric_name)) ?? one((i) => !!l.wan_ip && i.address?.split("/")[0] === l.wan_ip);
}

export const verdictState = (s?: string): State =>
  s === "healthy" ? "normal" : s === "degraded" ? "degraded" : s === "down" ? "critical" : s === "stale" ? "stale" : s === "unconfigured" ? "unconfigured" : "unknown";

export const pingState = (s?: string): State =>
  s === "up" ? "normal" : s === "degraded" ? "degraded" : s === "down" ? "critical" : s === "stale" || s === "expired" ? "stale" : "unknown";

export const reachState = (s?: string): State => (s === "up" ? "normal" : s === "down" ? "critical" : s === "stale" ? "stale" : "unknown");

export const ifState = (s?: string): State => (s === "up" ? "normal" : s === "down" ? "critical" : "unknown");

export const resState = (v: ResValue): State => (v.state === "ok" ? "normal" : v.state === "stale" ? "stale" : v.state === "unsupported" ? "unconfigured" : "unknown");

// A value is only shown when it is valid; otherwise null ("—", never 0).
export const okValue = (v?: ResValue): number | null => (v && v.state === "ok" && typeof v.value === "number" ? v.value : null);

const ts = (s: string) => Math.floor(Date.parse(s) / 1000);

// align: several point series on their union of real timestamps (a
// missing point is a gap).
export function align(series: (InfraPoint[] | null | undefined)[]): { t: number[]; values: (number | null)[][] } {
  const at = new Set<number>();
  for (const s of series) for (const p of s ?? []) at.add(ts(p.t));
  const t = [...at].filter(Number.isFinite).sort((a, b) => a - b);
  const index = new Map(t.map((x, i) => [x, i]));
  const values = series.map((s) => {
    const v: (number | null)[] = new Array(t.length).fill(null);
    for (const p of s ?? []) {
      const i = index.get(ts(p.t));
      if (i !== undefined) v[i] = p.bps;
    }
    return v;
  });
  return { t, values };
}

// A rate and its course as they come: the points, evenly spaced, and the
// reading beside them, which is newer.
export interface Rate {
  bps: number | null;
  sample_at?: string | null;
  points: InfraPoint[] | null;
}
const SPAN = 900;

// course: two directions of one line. It ends with the readings shown beside
// it and hangs on them alone, so both change in one step.
export function course(a: Rate, b: Rate): { t: number[]; values: (number | null)[][] } {
  const c = align([a.points, b.points]);
  const last = Math.max(...[a, b].map((x) => (x.bps === null || !x.sample_at ? 0 : ts(x.sample_at) || 0)));
  if (!last) return c;
  const step = (c.t[1] ?? 0) - (c.t[0] ?? 0) || 30;
  const from = Math.floor(last / step) * step - SPAN + step;
  const kept = c.t.flatMap((t, i) => (t >= from && t < last ? [i] : []));
  return { t: [...kept.map((i) => c.t[i] ?? 0), last], values: c.values.map((v, k) => [...kept.map((i) => v[i] ?? null), (k ? b : a).bps]) };
}

// The device Ping groups of the overview: network devices and servers.
export const DEVICE_GROUPS = ["core", "distribution", "stage", "firewall_vip", "firewall_unit", "server"];

// What the reader may not see comes as a token (addr-…, mac-…) in its
// place: it says nothing to anyone, so it is shown as absent.
export const dash = (s?: string | null) => (s && !/^(addr-|mac-)+[0-9a-f]{12}$/.test(s) ? s : "—");

// A name somebody typed with such an address in it, without the token.
export const bare = (name: string) => name.replace(/\s*(addr-|mac-)+[0-9a-f]{12}\b/g, "").trim();

// An address that is not one of the public Internet: a private range, or the
// one a provider shares between its customers (100.64.0.0/10).
export function insideAddress(ip: string): boolean {
  const [a = 0, b = 0] = ip.split(".").map(Number);
  return /^\d+(\.\d+){3}$/.test(ip) ? a === 10 || a === 127 || (a === 172 && b >= 16 && b < 32) || (a === 192 && b === 168) || (a === 169 && b === 254) || (a === 100 && b >= 64 && b < 128) : /^f[cd]/i.test(ip);
}

// The group of the APs in the Ping view (internal/ping GroupAP).
export const AP_GROUP = "ap_icmp";

// noRateYet: a rate takes two reads in a row and there will be one soon, as after
// a restart. That is no failure.
const SOON = new Set(["awaiting_next_read", "single_sample", "current_segment_pending", "binding_changed", "binding_not_current"]);
export const noRateYet = (reason?: string | null): boolean => !!reason && SOON.has(reason);

// wanTop is the top of a traffic chart of these lines: the largest bandwidth
// set for them, or a little above the traffic where that is more. Undefined,
// for a chart that scales by itself, when one has none.
export function wanTop(lines: Pick<WanLine, "capacity">[], values: (number | null | undefined)[][]): number | undefined {
  const set = lines.map((l) => Math.max(l.capacity.down_bps ?? 0, l.capacity.up_bps ?? 0));
  if (!set.length || set.some((v) => v <= 0)) return undefined;
  const top = Math.max(...set);
  const most = values.reduce((a, l) => l.reduce<number>((b, v) => Math.max(b, v ?? 0), a), 0);
  return most > top ? most * 1.05 : top;
}
