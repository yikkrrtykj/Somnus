import type { BrowserContext, Route } from "@playwright/test";

// Answers of the port, device, alert history and wireless routes for a
// site with a story: the live PC in the director's room (10.10.30.57, on
// OB-01 port 12) had a bad cable for ten minutes half an hour ago. The
// server's own routes are tested in Go; the pages are tested with these.
// Made-up names and addresses.

export const OB = "dev_0b0b0b0b0b0b0b0b0b0b0b01";
const CORE = "dev_c0c0c0c0c0c0c0c0c0c0c001";
export const PC_PORT = "port_ob01_12";
// One unit of a firewall pair, on its own address.
export const FW = "dev_f1f1f1f1f1f1f1f1f1f1f101";
// Two WatchGuards on their own: one tells its memory, the other does not.
export const GUARDS = ["dev_f2f2f2f2f2f2f2f2f2f2f201", "dev_f2f2f2f2f2f2f2f2f2f2f202"] as const;
const iso = (s: number) => new Date(s * 1000).toISOString();
const wave = (x: number, period: number, seed: number) => 0.5 + 0.35 * Math.sin((x / period) * 2 * Math.PI + seed) + 0.15 * Math.sin((x / period) * 7 + seed * 3);

const ref = (n: number, uplink = false) => ({ device_id: OB, device: "OB-01", port_id: uplink ? `port_ob01_u${n}` : `port_ob01_${n}`, port: uplink ? `TenGigabitEthernet1/1/${n}` : `GigabitEthernet1/0/${n}` });
// port: description, address of what is on it, receiving and sending in
// Mbps, power in W.
const PORTS: Record<number, [string, string, number, number, number]> = {
  1: ["OB-switcher", "10.10.30.11", 412, 96, 0],
  2: ["OB-replay", "10.10.30.12", 388, 210, 0],
  3: ["OB-PC-1", "10.10.30.31", 42, 8, 0],
  4: ["OB-PC-2", "10.10.30.32", 36, 5, 0],
  5: ["OB-PC-3", "10.10.30.33", 28, 12, 0],
  6: ["caster-1", "10.10.30.41", 6, 3, 4.1],
  7: ["caster-2", "10.10.30.42", 6, 2, 4.3],
  8: ["AP-OB", "10.10.20.18", 64, 11, 11.8],
  10: ["NDI-camera", "10.10.30.51", 9, 124, 9.6],
  12: ["live-stream", "10.10.30.57", 21, 186, 0],
  13: ["live-backup", "10.10.30.58", 2, 1, 0],
  20: ["printer", "10.10.30.90", 0.1, 0.1, 0],
};
const mac = (n: number) => `3c:52:82:1a:4f:${(0x40 + n).toString(16)}`;

const stay = (n: number, now: number, from = now - 6 * 3600) => ({ ...ref(n), description: PORTS[n]?.[0] ?? "", ip: PORTS[n]?.[1] ?? "", mac: mac(n), from: iso(from), to: iso(now - 40), current: true, port_macs: 1 });

function state(n: number) {
  const p = PORTS[n];
  const [i, o] = [(p?.[2] ?? 0) * 1e6, (p?.[3] ?? 0) * 1e6];
  return { ...ref(n), description: p?.[0] ?? "", status: p ? "up" : "down", speed_mbps: p ? (n === 20 ? 100 : 1000) : null, in_bps: p ? i : 0, out_bps: p ? o : 0, utilization: p ? Math.max(i, o) / 1e9 : 0, poe: { state: p?.[4] ? "on" : "idle", watts: p?.[4] || null } };
}
const uplink = { ...ref(1, true), description: "to-core", status: "up", speed_mbps: 10000, in_bps: 612e6, out_bps: 1014e6, utilization: 0.1014, peer_id: CORE, peer: "core-1", peer_port: "TenGigabitEthernet1/0/5", uplink: true };

const bad = (now: number): [number, number] => [now - 1920, now - 1380];

// The bad period is a bad cable: its errors are checksum errors.
function errorReads(now: number) {
  const [b0, b1] = bad(now);
  const read = (at: number, n: number) => ({ at: iso(at), in: 40 + n, out: 0, kinds: { fcs: n, alignment: 0, too_long: 0, internal_rx: 0, symbol: 0, late: 0, excessive: 0, carrier: 0, internal_tx: 0 } });
  return { port_id: PC_PORT, port: "GigabitEthernet1/0/12", member: false, reads: [read(b0 - 300, 0), read(b1 + 120, 100000)] };
}

function metrics(url: URL, now: number) {
  const [from, to, step] = [Date.parse(url.searchParams.get("start") ?? "") / 1000, Date.parse(url.searchParams.get("end") ?? "") / 1000, Number(url.searchParams.get("step") ?? 30)];
  const name = url.pathname.split("/").pop() ?? "";
  const port = url.searchParams.get("port") ?? "";
  const [b0, b1] = bad(now);
  const series: Record<string, (t: number) => number | null> = {};
  if (name === "switch_cpu") series.cpu = (t) => 14 + 9 * wave(t, 1500, 1);
  if (name === "switch_memory") {
    series.used = () => 612e6;
    series.free = () => 880e6;
  }
  if (name === "firewall_unit_cpu") series.cpu = (t) => 5 + 3 * wave(t, 1500, 1);
  if (name === "firewall_unit_memory") {
    series.used = () => 3.4e6;
    series.total = () => 16e6;
  }
  if (name === "watchguard_cpu") series.cpu = (t) => 18 + 6 * wave(t, 1500, 1);
  if (name === "watchguard_memory" && url.searchParams.get("device") === GUARDS[0]) {
    // The last reads have no figure for what is available: the three parts.
    series.total = () => 4e6;
    series.available = (t) => (t > to - 600 ? null : 2.2e6);
    series.free = () => 3e5;
    series.buffers = () => 2e5;
    series.cached = () => 1.5e6;
  }
  if (name === "switch_port_history") {
    const own = port === PC_PORT;
    const [i, o] = own ? [21e6, 186e6] : [612e6, 1014e6];
    const during = (t: number) => own && t >= b0 && t <= b1;
    const cut = (t: number) => own && t >= b0 + 240 && t < b0 + 300;
    let errors = 40;
    let discards = 12;
    const count: Record<number, [number, number]> = {};
    for (let t = from; t <= to; t += step) {
      if (during(t) && !cut(t)) {
        errors += Math.round(step * 2.4 * wave(t, 200, 2));
        discards += Math.round(step * 0.5 * wave(t, 170, 1));
      }
      count[t] = [errors, discards];
    }
    series.in = (t) => (cut(t) ? 0 : i * (0.7 + 0.5 * wave(t, 700, 1)) * (during(t) ? 0.5 : 1));
    series.out = (t) => (cut(t) ? 0 : o * (0.8 + 0.3 * wave(t, 500, 2)) * (during(t) ? 0.35 : 1));
    // A speed test of seconds, twenty minutes ago: the means show little of it.
    const burst = from + Math.floor((to - 1200 - from) / step) * step;
    series.in_peak = (t) => (own && t === burst ? 940e6 : (series.in?.(t) ?? 0) * 1.1);
    series.out_peak = (t) => (series.out?.(t) ?? 0) * 1.1;
    series.in_errors = (t) => count[t]?.[0] ?? null;
    series.out_errors = () => 0;
    series.in_discards = () => 0;
    series.out_discards = (t) => count[t]?.[1] ?? null;
    series.status = (t) => (cut(t) ? 2 : 1);
    series.speed = () => (own ? 1000 : 10000);
  }
  const at: number[] = [];
  for (let t = from; t <= to; t += step) at.push(t);
  return { start: iso(from), end: iso(to), step_seconds: step, series: Object.entries(series).map(([n, f]) => ({ name: n, points: at.flatMap((t) => (f(t) === null ? [] : [{ t: iso(t), v: f(t) }])) })) };
}

const event = (id: string, category: string, subject: string, detail: Record<string, string>, from: number, to: number | null, extra = {}) => ({ id, key: `${category}:${id}`, category, subject, detail, problem_since: iso(from), opened_at: iso(from + 10), resolved_at: to ? iso(to) : null, resolution: to ? "recovered" : null, phase: to ? "" : "firing", acked_at: null, delivery: "sent", ...extra });

function history(now: number) {
  const [b0] = bad(now);
  return {
    events: [
      event("ev-traffic", "port_traffic", "OB-01 GigabitEthernet1/0/12", { device_id: OB, port_id: PC_PORT, port: "GigabitEthernet1/0/12", description: "live-stream", direction: "out", value: "186.4", threshold: "150" }, now - 420, null),
      event("ev-ap", "ap_icmp", "AP-Hall-3", { address: "10.10.20.13" }, now - 1500, null, { acked_at: iso(now - 1300) }),
      event("ev-net", "network", "OB-01 GigabitEthernet1/0/12", { device_id: OB }, b0 + 240, b0 + 300),
      event("ev-switch", "infra", "stage-b", { address: "10.10.10.46" }, now - 9200, now - 8990),
      event("ev-isp", "isp_bandwidth", "ISP-B", { direction: "in", value: "93", threshold: "90" }, now - 6400, now - 5200, { delivery: "suppressed_muted" }),
      event("ev-cpu", "device_resource", "core-1", { device_id: CORE, value: "91", threshold: "90" }, now - 12800, now - 12100),
    ],
    records: [
      { at: iso(now - 2700), kind: "moved", subject: "10.10.30.58", device_id: OB, port_id: "port_ob01_13", from: "OB-01 Gi1/0/14", to: "OB-01 Gi1/0/13" },
      { at: iso(now - 7300), kind: "config_changed", subject: "OB-01", device_id: OB, text: "console by admin" },
      { at: iso(now - 8000), kind: "ap_channel", subject: "AP-Hall-1", from: "44", to: "153", text: "5" },
      { at: iso(now - 11000), kind: "new_device", subject: "OB-01", device_id: OB },
    ],
  };
}

function accessPoints(now: number) {
  const ap = (name: string, ip: string, port: string, clients: number, busy: [number, number], online = true) => ({ name, model: "U6-Pro", address: ip, state: online ? "up" : "down", online, rtt_ms: online ? 2.4 : null, clients, uptime_seconds: online ? 432000 : null, radios: online ? [{ band: "2.4", channel: 6, busy: busy[0], clients: Math.round(clients * 0.2) }, { band: "5", channel: 44, busy: busy[1], clients: Math.round(clients * 0.8) }] : [], device_id: OB, device: "OB-01", port_id: `port_${name}`, port });
  return {
    controller: { state: "ok" },
    aps: [ap("AP-Hall-1", "10.10.20.11", "GigabitEthernet1/0/21", 61, [0.71, 0.48]), ap("AP-Hall-2", "10.10.20.12", "GigabitEthernet1/0/22", 48, [0.55, 0.36]), ap("AP-Stage", "10.10.20.14", "GigabitEthernet1/0/23", 22, [0.93, 0.31]), ap("AP-OB", "10.10.20.18", "GigabitEthernet1/0/8", 9, [0.34, 0.12]), ap("AP-Hall-3", "10.10.20.13", "GigabitEthernet1/0/24", 0, [0, 0], false)],
    trend: Array.from({ length: 180 }, (_, i) => ({ at: iso(now - (180 - i) * 60), clients: Math.round(70 + i * 0.35 + 14 * wave(i, 60, 1)) })),
  };
}

function wireless() {
  const d = (i: number, name: string, ap: string, dbm: number, band: string, state = "up") => ({ address: `10.10.40.${i}`, mac: mac(i), team: 0, seat: 0, state, rtt_ms: state === "up" ? 4 + (i % 7) : null, loss: 0, connected: true, name, ap, ssid: "EVENT", signal_dbm: dbm, band });
  return { configured: true, controller: { state: "ok" }, devices: [d(21, "judge-iPad", "AP-Stage", -81, "2.4"), d(22, "media-laptop", "AP-Hall-1", -78, "5"), d(23, "caster-phone", "AP-OB", -52, "5"), d(24, "staff-phone-1", "AP-Hall-1", -61, "5"), d(25, "staff-phone-2", "AP-Hall-2", -64, "5", "down"), d(26, "check-in-pad", "AP-Hall-2", -58, "5")] };
}

// late: the latency of a switch whose CPU is busy at times. Most answers take
// 2 ms, one in two hundred 60 to 140, and for a few minutes of every hour most of
// them are slow. One in four hundred is lost.
function late(t: number): number | null {
  const h = Math.imul(t ^ 0x5bd1e995, 0x01000193) >>> 7;
  if (h % 397 === 0) return null;
  if (h % 199 === 0) return 60 + (h % 80);
  return t % 3600 > 2000 && t % 3600 < 2260 ? 16 + (h % 140) / 10 : 1.6 + (h % 19) / 10;
}

function pingHistory(key: string, start: number, end: number) {
  const at = (t: number) => iso(t);
  const all: [number, number | null][] = [];
  for (let t = Math.ceil(start / 2) * 2; t <= end; t += 2) all.push([t, late(t)]);
  const rank = (v: number[], q: number) => v[Math.max(0, Math.ceil(q * v.length) - 1)] ?? null;
  const sum = (part: [number, number | null][]) => {
    const v = part.flatMap(([, x]) => (x === null ? [] : [x])).sort((a, b) => a - b);
    return { probes: part.length, failures: part.length - v.length, v, avg: v.length ? v.reduce((a, b) => a + b, 0) / v.length : null };
  };
  const s = sum(all);
  const stats = { probes: s.probes, failures: s.failures, loss: s.probes ? s.failures / s.probes : null, rtt_avg_ms: s.avg, rtt_p95_ms: rank(s.v, 0.95), rtt_max_ms: rank(s.v, 1), percentile_source: "raw" };
  const seg = { generation: 0, address: "10.10.10.31", from: at(start), to: at(end), stats };
  const step = end - start > 21600 ? 300 : 60;
  const buckets = () => {
    const out = [];
    for (let t = start; t < end; t += step) {
      const b = sum(all.filter(([x]) => x >= t && x < t + step));
      out.push({ from: at(t), to: at(t + step), probes: b.probes, failures: b.failures, scrape_failures: 0, rtt_samples: b.v.length, rtt_min_ms: rank(b.v, 0), rtt_max_ms: rank(b.v, 1), rtt_avg_ms: b.avg, rtt_median_ms: rank(b.v, 0.5), rtt_p10_ms: rank(b.v, 0.1), rtt_p90_ms: rank(b.v, 0.9) });
    }
    return out;
  };
  return {
    start: at(start), end: at(end),
    series: [{ key, name: "OB-01", job: "infra-dist-ping", group: "distribution", segments: [end - start <= 3600 ? { ...seg, mode: "raw", points: all.map(([t, x]) => ({ at: at(t), valid: true, ok: x !== null, rtt_ms: x })) } : { ...seg, mode: "aggregate", step_seconds: step, buckets: buckets() }] }],
  };
}

// ping: the address whose latency history the page of the switch shows.
export async function mockPorts(ctx: BrowserContext, ping = "192.0.2.45") {
  const now = Math.floor(Date.now() / 1000);
  const json = (data: unknown) => (r: Route) => (r.request().method() === "GET" ? r.fulfill({ json: { data } }) : r.continue());
  const on = (path: string, f: (r: Route) => unknown) => ctx.route((u) => new RegExp(`^/api/v2/workspaces/[^/]+${path}$`).test(u.pathname), f);
  const rows = [...Array(24).keys()].map((i) => i + 1).map((n) => ({ ...state(n), kind: "physical", errors: n === 12 ? 1264 : n === 7 ? 1 : 0, errors_lasting: n === 12, discards: n === 12 ? 262 : n === 1 ? 14 : 0, here: PORTS[n] ? [stay(n, now)] : [], here_more: 0, limited: n === 12 }));
  const events = [{ at: iso(bad(now)[0] + 243), port: "GigabitEthernet1/0/12", state: "down" }, { at: iso(bad(now)[0] + 291), port: "GigabitEthernet1/0/12", state: "up" }];
  await on("/port-lookup", (r) => {
    const q = (new URL(r.request().url()).searchParams.get("q") ?? "").toLowerCase();
    const n = Object.keys(PORTS).map(Number).find((k) => PORTS[k]?.[1] === q || mac(k) === q);
    if (n) return json({ kind: "ip", stays: [stay(n, now)], ports: [], more: false, mac: mac(n), since: iso(now - 86400 * 2) })(r);
    const ports = Object.keys(PORTS).map(Number).filter((k) => PORTS[k]?.[0].toLowerCase().includes(q) || "ob-01".includes(q)).map((k) => ({ ...ref(k), description: PORTS[k]?.[0] }));
    return json({ kind: /^[\d.]+$/.test(q) ? "ip" : "port", stays: [], ports, more: false, ...(ports.length ? {} : { reason: /^[\d.]+$/.test(q) ? "no_address" : "no_match" }), since: iso(now - 86400 * 2) })(r);
  });
  await on("/ports/[^/]+/history", json({ port: state(12), stays: [stay(12, now)], more: false, events, error_sources: [errorReads(now)], limit: { port_id: PC_PORT, in_mbps: null, out_mbps: 150, updated_at: iso(now - 4000) } }));
  await on("/metrics/(switch_(port_history|cpu|memory)|firewall_unit_(cpu|memory)|watchguard_(cpu|memory))", (r) => json(metrics(new URL(r.request().url()), now))(r));
  await on(`/switches/${OB}/ports`, json({
    ports: [...rows, { ...uplink, kind: "physical", errors: 0, errors_lasting: false, discards: 0, here: [], here_more: 0, limited: false }],
    events,
    optics: [{ port: "TenGigabitEthernet1/1/1", dbm: -3.2, ok: true }],
    hardware: {
      at: iso(now - 200),
      temperatures: [{ name: "SW#1, Sensor#1", state: "ok", celsius: 41, limit: 56 }],
      fans: [{ name: "Fan 1", state: "ok" }, { name: "Fan 2", state: "failed" }, { name: "Fan 3", state: "ok" }],
      supplies: [{ name: "PS1", state: "ok" }],
      poe: [{ member: 1, watts: 370, used: 48, ok: true }],
    },
    addresses: ["10.10.10.31"],
  }));
  await on(`/topology/nodes/${OB}`, json({
    node: { id: OB, kind: "switch", role: "access", name: "OB-01", identity_state: "verified", lifecycle: "active", status: "up", degree: 1 },
    edges: [], neighbours: [], management_addresses: ["10.10.10.31"], serial: "FOCDEMO0B01", components: [{ class: "chassis", slot: "1", model: "WS-C2960X-24PS-L" }], freshness: null, computed_at: iso(now),
    ping: [{ key: `infra-dist-ping|${ping}`, id: "x", job: "infra-dist-ping", category: "lan", group: "distribution", name: "OB-01", address: "10.10.10.31", state: "up", rtt_ms: 2.1, loss: 0, sample_at: iso(now) }],
    ports: rows.map((p) => ({ id: p.port_id, name: p.port, kind: "physical", state: "present", if_index: null, operational: { status: p.status, sampled_at: iso(now), speed_bps: null, errors: null, discards: null, source: "x" }, live: { status: p.status, sampled_at: iso(now), in_bps: p.in_bps, out_bps: p.out_bps, in_errors_per_s: 0, out_errors_per_s: 0, in_discards_per_s: 0, out_discards_per_s: 0, capacity_bps: p.speed_mbps ? p.speed_mbps * 1e6 : null, in_utilization: 0, out_utilization: 0, validity: "valid" } })),
    infra: { available: true, resources: { address: "10.10.10.31", name: "OB-01", cpu_percent: { value: 17, state: "ok" }, memory_used_fraction: { value: 0.41, state: "ok" }, uptime_seconds: { value: 5.2 * 86400, state: "ok" } }, wan_lines: [] },
  }));
  const wan = (n: number, i: number, o: number) => ({ device_id: FW, device: "FW-1", port_id: `port_fw_${n}`, port: `ethernet0/${n}`, description: "", status: i ? "up" : "down", speed_mbps: i ? 1000 : null, in_bps: i, out_bps: o, utilization: i / 1e9, poe: null, kind: "physical", errors: 0, errors_lasting: false, discards: 0, here: [], here_more: 0, limited: false });
  const unit = [wan(0, 312e6, 41e6), wan(2, 88e6, 12e6), wan(4, 0, 0)];
  await on(`/switches/${FW}/ports`, json({ ports: unit, events: [], optics: [], hardware: null, addresses: ["10.10.10.251"] }));
  await on(`/topology/nodes/${FW}`, json({
    node: { id: FW, kind: "firewall", role: "firewall", name: "FW-1", ha_unit: "FW-1", identity_state: "verified", lifecycle: "active", status: "up", degree: 0 },
    edges: [], neighbours: [], management_addresses: ["10.10.10.251"], serial: "SYN0000F001", components: [], freshness: null, computed_at: iso(now),
    ping: [{ key: "infra-fw-unit-ping|10.10.10.251", id: "y", job: "infra-fw-unit-ping", category: "lan", group: "firewall_unit", name: "FW-1", address: "10.10.10.251", state: "up", rtt_ms: 0.8, loss: 0, sample_at: iso(now) }],
    ports: unit.map((p) => ({ id: p.port_id, name: p.port, kind: "physical", state: "present", if_index: null, operational: { status: p.status, sampled_at: iso(now), speed_bps: null, errors: null, discards: null, source: "x" }, live: null })),
    infra: { available: true, ha_role: "master", resources: { address: "10.10.10.251", name: "FW-1", unit: true, cpu_percent: { value: 6, state: "ok" }, memory_used_fraction: { value: 0.21, state: "ok" }, uptime_seconds: { value: 2.3 * 86400, state: "ok" } }, wan_lines: [] },
  }));
  for (const [i, id] of GUARDS.entries()) {
    const address = `10.10.10.${241 + i}`;
    await on(`/switches/${id}/ports`, json({ ports: [], events: [], optics: [], hardware: null, addresses: [address] }));
    await on(`/topology/nodes/${id}`, json({
      node: { id, kind: "firewall", role: "firewall", name: `WG-${i + 1}`, identity_state: "verified", lifecycle: "active", status: "up", degree: 0 },
      edges: [], neighbours: [], management_addresses: [address], serial: "", components: [], freshness: null, computed_at: iso(now), ping: [], ports: [],
      infra: { available: true, resources: { address, name: `WG-${i + 1}`, vendor: "watchguard", unit: true, cpu_percent: { value: 18, state: "ok" }, memory_used_fraction: i ? { value: null, state: "unsupported", reason: "not_reported_by_device" } : { value: 0.5, state: "ok" }, uptime_seconds: { value: 86400, state: "ok" } }, wan_lines: [] },
    }));
  }
  await on("/ping/history", (r) => {
    const q = new URL(r.request().url()).searchParams;
    const keys = q.getAll("target");
    if (keys.length !== 1 || keys[0] !== `infra-dist-ping|${ping}`) return r.fallback();
    return json(pingHistory(keys[0], Date.parse(q.get("start") ?? "") / 1000, Date.parse(q.get("end") ?? "") / 1000))(r);
  });
  await on("/port-loads", json({ uplinks: {} }));
  await on("/port-limits", json({ limits: [{ ...state(12), in_mbps: null, out_mbps: 150, updated_at: iso(now - 4000) }, { ...uplink, in_mbps: 8000, out_mbps: 8000, updated_at: iso(now - 90000) }] }));
  await on("/alert-history", json(history(now)));
  await on("/alerts", json({ events: history(now).events.filter((e) => !e.resolved_at), status: { shadow_mode: false, sending: "on", stats: { sent: 6, failed: 0, suppressed: 0, fired: 4, resolved: 2 } } }));
  await on("/alert-mutes", json({ mutes: [{ id: "am-1", scope: "category", value: "ap_icmp", label: "", reason: "布场", created_at: iso(now - 1200), until: iso(now + 2400) }] }));
  await on("/access-points", json(accessPoints(now)));
  await on("/wireless-devices", json(wireless()));
}
