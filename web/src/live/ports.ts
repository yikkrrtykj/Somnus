import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@/lib/api";
import type { Range } from "@/proto/time";
import type { ErrorSource } from "./portErrors";
import { noLink, ofReads, trafficStep } from "./topology";

// Switch ports: who is on them, what they carried and counted, and the
// traffic limits set for them (internal/porthistory, internal/app/ports.go).
// Receiving and sending are the switch's own directions, as on the
// topology page.

export interface PortRef {
  device_id: string;
  device: string;
  port_id: string;
  port: string;
  description: string;
}

// Stay is a device on a port, from when to when it was seen there.
export interface Stay extends PortRef {
  ip: string;
  mac: string;
  from: string;
  to: string;
  current: boolean;
  port_macs: number;
}

export interface Lookup {
  kind: "ip" | "mac" | "port";
  stays: Stay[];
  ports: PortRef[];
  more: boolean;
  reason?: "no_address" | "no_port" | "no_match";
  mac?: string;
  seen_at?: string;
  since: string;
}

export interface PortState extends PortRef {
  status: "up" | "down" | "shut" | "unknown";
  speed_mbps: number | null;
  in_bps: number | null;
  out_bps: number | null;
  utilization: number | null;
  peer_id?: string;
  peer?: string;
  peer_port?: string;
  uplink?: boolean;
  // Power over Ethernet: on, off, idle (nothing wants power) or fault.
  poe?: { state: "on" | "off" | "idle" | "fault"; watts: number | null };
}

export interface HardwarePart {
  name: string;
  state: "ok" | "warning" | "failed";
  celsius?: number;
  limit?: number;
}

export interface Hardware {
  at: string;
  temperatures: HardwarePart[];
  fans: HardwarePart[];
  supplies: HardwarePart[];
  poe: { member: number; watts: number; used: number; ok: boolean }[];
}

export interface PortEvent {
  at: string;
  port: string;
  state: string;
  reason?: string;
}

export interface Limit {
  port_id: string;
  in_mbps: number | null;
  out_mbps: number | null;
  updated_at: string;
}

export type PortLimit = PortState & Omit<Limit, "port_id">;

export interface PortDetail {
  port: PortState;
  stays: Stay[];
  more: boolean;
  events: PortEvent[];
  limit: Limit | null;
  // The port itself, or the members of an aggregate that had errors.
  error_sources: ErrorSource[];
}

export interface DevicePort extends PortState {
  kind: string;
  lag_port_id?: string;
  errors: number | null;
  discards: number | null;
  errors_lasting: boolean;
  here: Stay[];
  here_more: number;
  limited: boolean;
}

export interface DevicePorts {
  ports: DevicePort[];
  events: PortEvent[];
  optics: { port: string; dbm: number; ok: boolean }[];
  hardware: Hardware | null;
  addresses: string[];
}

export interface PortLoads {
  uplinks: Record<string, PortState>;
}

const base = (ws?: string) => `/api/v2/workspaces/${encodeURIComponent(ws ?? "")}`;
const iso = (s: number) => new Date(s * 1000).toISOString().replace(/\.\d{3}Z$/, "Z");

// windowFor is the period of a time range; a live one ends at a whole half
// minute, the pace of the counters.
export function windowFor(range: Range, now: number): [number, number] {
  if (range.mode === "history") return [Math.floor(range.from), Math.floor(range.to)];
  const to = Math.floor(now / 30) * 30;
  return [to - range.window, to];
}

export function useLookup(ws: string | undefined, q: string) {
  return useQuery({
    queryKey: ["port-lookup", ws, q],
    enabled: !!ws && !!q,
    refetchInterval: 60_000,
    retry: false,
    queryFn: ({ signal }) => api<Lookup>("GET", `${base(ws)}/port-lookup?q=${encodeURIComponent(q)}`, undefined, signal),
  });
}

export function usePortDetail(ws: string | undefined, port: string | undefined, [from, to]: [number, number]) {
  return useQuery<PortDetail>({
    queryKey: ["port-detail", ws, port, from, to],
    enabled: !!ws && !!port,
    retry: false,
    placeholderData: (old, prev) => (prev?.queryKey[2] === port ? old : undefined),
    queryFn: ({ signal }) => api<PortDetail>("GET", `${base(ws)}/ports/${encodeURIComponent(port ?? "")}/history?start=${iso(from)}&end=${iso(to)}`, undefined, signal),
  });
}

export function useDevicePorts(ws: string | undefined, device: string | undefined, [from, to]: [number, number]) {
  return useQuery<DevicePorts>({
    queryKey: ["device-ports", ws, device, from, to],
    enabled: !!ws && !!device,
    retry: false,
    placeholderData: (old, prev) => (prev?.queryKey[2] === device ? old : undefined),
    queryFn: ({ signal }) => api<DevicePorts>("GET", `${base(ws)}/switches/${encodeURIComponent(device ?? "")}/ports?start=${iso(from)}&end=${iso(to)}`, undefined, signal),
  });
}

export function usePortLoads(ws: string | undefined) {
  return useQuery({
    queryKey: ["port-loads", ws],
    enabled: !!ws,
    refetchInterval: 15_000,
    retry: false,
    queryFn: ({ signal }) => api<PortLoads>("GET", `${base(ws)}/port-loads`, undefined, signal),
  });
}

export function usePortLimits(ws: string | undefined) {
  return useQuery({
    queryKey: ["port-limits", ws],
    enabled: !!ws,
    refetchInterval: 30_000,
    queryFn: async ({ signal }) => (await api<{ limits: PortLimit[] }>("GET", `${base(ws)}/port-limits`, undefined, signal)).limits,
  });
}

// Both null takes the limit away.
export function useSetPortLimit(ws: string | undefined) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (l: { port: string; in_mbps: number | null; out_mbps: number | null }) =>
      api("PUT", `${base(ws)}/ports/${encodeURIComponent(l.port)}/limit`, { in_mbps: l.in_mbps, out_mbps: l.out_mbps }),
    onSuccess: () => {
      for (const k of ["port-limits", "port-detail", "device-ports"]) void qc.invalidateQueries({ queryKey: [k, ws] });
    },
  });
}

interface MetricsResult {
  start: string;
  end: string;
  step_seconds: number;
  series: { name: string; points: { t: string; v: number }[] }[];
}

type Values = (number | null)[];

function useMetrics<T>(name: string, ws: string | undefined, device: string | undefined, port: string | undefined, [from, to]: [number, number], read: (r: MetricsResult) => T) {
  const q = `device=${encodeURIComponent(device ?? "")}${port ? `&port=${encodeURIComponent(port)}` : ""}&start=${iso(from)}&end=${iso(to)}&step=${trafficStep(to - from)}`;
  return useQuery<T>({
    queryKey: [name, ws, device, port, q],
    enabled: !!ws && !!device && to > from,
    retry: false,
    placeholderData: (old, prev) => (prev?.queryKey[2] === device && prev?.queryKey[3] === port ? old : undefined),
    queryFn: async ({ signal }) => read(await api<MetricsResult>("GET", `${base(ws)}/metrics/${name}?${q}`, undefined, signal)),
  });
}

const at = (s: string) => Math.round(Date.parse(s) / 1000);

// grid lays the named series on the steps of the served period; an instant
// without a reading stays null.
export function grid(r: MetricsResult, names: string[]): { from: number; to: number; step: number; t: number[]; values: Values[] } {
  const [from, to] = [at(r.start), at(r.end)];
  const maps = names.map((n) => new Map((r.series.find((s) => s.name === n)?.points ?? []).map((p) => [at(p.t), p.v])));
  const t: number[] = [];
  if (maps.some((m) => m.size)) for (let x = from; x <= to; x += r.step_seconds) t.push(x);
  return { from, to, step: r.step_seconds, t, values: maps.map((m) => t.map((x) => m.get(x) ?? null)) };
}

// counted turns a raw counter into what it counted since the reading
// before. A switch that restarted counts from zero again. Packets counted
// while there was no reading stand at the next one, so the sum is exact.
export function counted(raw: Values): Values {
  let last: number | null = null;
  return raw.map((v) => {
    if (v === null) return null;
    const n = last === null ? null : v >= last ? v - last : v;
    last = v;
    return n;
  });
}

const add = (a: Values, b: Values): Values => a.map((x, i) => (x === null && (b[i] ?? null) === null ? null : (x ?? 0) + (b[i] ?? 0)));
export const total = (v: Values): number | null => (v.some((x) => x !== null) ? v.reduce<number>((n, x) => n + (x ?? 0), 0) : null);

export interface PortSeries {
  from: number;
  to: number;
  step: number;
  t: number[];
  in: Values;
  out: Values;
  // The highest read of each step, when in and out are means.
  inPeak?: { step: number; values: Values };
  outPeak?: { step: number; values: Values };
  // Packets since the point before.
  errors: Values;
  discards: Values;
  inErrors: Values;
  outErrors: Values;
  inDiscards: Values;
  outDiscards: Values;
  // No link, so nothing to read.
  off: boolean[];
  // null: no reading.
  up: (boolean | null)[];
  speed: number | null;
}

export function portSeries(r: MetricsResult): PortSeries {
  const g = grid(r, ["in", "out", "in_errors", "out_errors", "in_discards", "out_discards", "status", "speed", "in_peak", "out_peak"]);
  const v = (i: number) => g.values[i] ?? [];
  const [ie, oe, id, od] = [counted(v(2)), counted(v(3)), counted(v(4)), counted(v(5))];
  const [rx, tx] = [ofReads(v(0), v(8), g.step), ofReads(v(1), v(9), g.step)];
  const speeds = v(7).filter((x): x is number => x !== null && x > 0);
  return {
    from: g.from,
    to: g.to,
    step: g.step,
    t: g.t,
    in: rx.line,
    out: tx.line,
    inPeak: rx.peak,
    outPeak: tx.peak,
    errors: add(ie, oe),
    discards: add(id, od),
    inErrors: ie,
    outErrors: oe,
    inDiscards: id,
    outDiscards: od,
    off: noLink(v(6), [v(0), v(1)]),
    up: v(6).map((x) => (x === null ? null : x === 1)),
    speed: speeds[speeds.length - 1] ?? null,
  };
}

export function usePortSeries(ws: string | undefined, device: string | undefined, port: string | undefined, window: [number, number]) {
  return useMetrics("switch_port_history", ws, device, port, window, portSeries);
}

// Whose CPU and memory: a switch's, or those of a firewall by its make.
export type LoadOf = "switch" | "firewall_unit" | "watchguard";

export function useSwitchLoad(ws: string | undefined, device: string | undefined, window: [number, number], of: LoadOf = "switch") {
  const cpu = useMetrics(`${of}_cpu`, ws, device, undefined, window, (r) => grid(r, ["cpu"]));
  const own = useMetrics("firewall_unit_memory", ws, of === "firewall_unit" ? device : undefined, undefined, window, (r) => {
    const g = grid(r, ["used", "total"]);
    const [used, total] = [g.values[0] ?? [], g.values[1] ?? []];
    return { ...g, values: [used.map((u, i) => (u === null || !total[i] ? null : (u / total[i]) * 100))] };
  });
  // Cache is not in use; without a figure for what is available it is free
  // memory, buffers and cache together (internal/infra/watchguard.go).
  const guard = useMetrics("watchguard_memory", ws, of === "watchguard" ? device : undefined, undefined, window, (r) => {
    const g = grid(r, ["total", "available", "free", "buffers", "cached"]);
    const at = (row: number, i: number) => g.values[row]?.[i] ?? null;
    return {
      ...g,
      values: [
        (g.values[0] ?? []).map((total, i) => {
          const [free, buffers, cached] = [at(2, i), at(3, i), at(4, i)];
          const left = at(1, i) ?? (free === null || buffers === null || cached === null ? null : free + buffers + cached);
          return !total || left === null ? null : (1 - left / total) * 100;
        }),
      ],
    };
  });
  const mem = useMetrics("switch_memory", ws, of === "switch" ? device : undefined, undefined, window, (r) => {
    const g = grid(r, ["used", "free"]);
    const [used, free] = [g.values[0] ?? [], g.values[1] ?? []];
    return { ...g, values: [used.map((u, i) => (u === null || (free[i] ?? null) === null || u + (free[i] ?? 0) <= 0 ? null : (u / (u + (free[i] ?? 0))) * 100))] };
  });
  return { cpu, mem: of === "firewall_unit" ? own : of === "watchguard" ? guard : mem };
}

// Trouble is a period in which the port counted errors or discards, or had
// no link.
export interface Trouble {
  from: number;
  to: number;
  errors: number;
  inErrors: number;
  outErrors: number;
  discards: number;
  outDiscards: number;
  downs: number;
}

// The counters are looked back over a minute, so one missed link shows in
// the points of that minute.
const LOOKBACK = 60;

// troubles: what is less than two minutes (or two points) apart is one.
export function troubles(s: PortSeries): Trouble[] {
  const out: Trouble[] = [];
  const gap = Math.max(120, 2 * s.step);
  let was: boolean | null = null;
  s.t.forEach((t, i) => {
    const errors = s.errors[i] ?? 0;
    const discards = s.discards[i] ?? 0;
    const n = { inErrors: s.inErrors[i] ?? 0, outErrors: s.outErrors[i] ?? 0, outDiscards: s.outDiscards[i] ?? 0 };
    const down = s.up[i] === false;
    // A port without a link all along was not interrupted.
    const cut = down && was === true;
    if (s.up[i] !== null && s.up[i] !== undefined) was = s.up[i] ?? null;
    if (!errors && !discards && !cut) return;
    const last = out[out.length - 1];
    if (last && t - s.step - last.to <= gap) {
      last.to = t;
      last.errors += errors;
      last.inErrors += n.inErrors;
      last.outErrors += n.outErrors;
      last.outDiscards += n.outDiscards;
      last.discards += discards;
      last.downs += cut ? 1 : 0;
    } else out.push({ from: t - s.step, to: t, errors, discards, ...n, downs: cut ? 1 : 0 });
  });
  return out;
}

// linkRuns: the state of the link as consecutive periods.
export function linkRuns(s: PortSeries): { from: number; to: number; up: boolean | null }[] {
  const out: { from: number; to: number; up: boolean | null }[] = [];
  s.t.forEach((t, i) => {
    const up = s.up[i] ?? null;
    const last = out[out.length - 1];
    if (last && last.up === up) last.to = t;
    else out.push({ from: last ? last.to : t, to: t, up });
  });
  return out.filter((r) => r.to > r.from);
}

// interruptions: how often the link went down, and for about how long.
export function interruptions(s: PortSeries): { n: number; seconds: number } {
  let n = 0;
  let seconds = 0;
  linkRuns(s).forEach((r, i, all) => {
    if (r.up !== false) return;
    if (i > 0 && all.slice(0, i).some((x) => x.up === true)) n++;
    seconds += Math.max(s.step, r.to - r.from - Math.max(0, LOOKBACK - s.step));
  });
  return { n, seconds };
}

// stayAt picks the port a device was on in a period: the newest stay that
// reaches into it, otherwise the nearest one before or after.
export function stayAt(stays: Stay[], [from, to]: [number, number]): { stay: Stay; inside: boolean } | undefined {
  const t = (s: string) => Date.parse(s) / 1000;
  const inside = stays.find((s) => t(s.from) <= to && (s.current || t(s.to) >= from));
  if (inside) return { stay: inside, inside: true };
  const away = (s: Stay) => (t(s.from) > to ? t(s.from) - to : from - t(s.to));
  const near = [...stays].sort((a, b) => away(a) - away(b))[0];
  return near && { stay: near, inside: false };
}

// shortPort: GigabitEthernet1/0/8 is Gi1/0/8.
export function shortPort(name: string): string {
  const m = /^(GigabitEthernet|TenGigabitEthernet|TwentyFiveGigE|HundredGigE|FortyGigabitEthernet|TwoGigabitEthernet|FiveGigabitEthernet|FastEthernet|Port-channel|Ethernet)(?=\d)/i.exec(name);
  const short: Record<string, string> = { gigabitethernet: "Gi", tengigabitethernet: "Te", twentyfivegige: "Twe", hundredgige: "Hu", fortygigabitethernet: "Fo", twogigabitethernet: "Tw", fivegigabitethernet: "Fi", fastethernet: "Fa", "port-channel": "Po", ethernet: "Eth" };
  return m?.[1] ? `${short[m[1].toLowerCase()] ?? m[1]}${name.slice(m[1].length)}` : name;
}

// shortNames does so for each name in a text: "OB-01 GigabitEthernet1/0/8".
export const shortNames = (text: string) => text.split(" ").map(shortPort).join(" ");

// The address of the page of a port, and of a device.
export const portHref = (port: string) => `#/diag?tool=port&port=${encodeURIComponent(port)}`;
export const lookupHref = (q: string) => `#/diag?tool=port&q=${encodeURIComponent(q)}`;
export const deviceHref = (id: string) => `#/device?id=${encodeURIComponent(id)}`;
