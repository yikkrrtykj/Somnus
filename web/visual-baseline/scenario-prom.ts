import { createServer, type Server } from "node:http";

// RC.3 visual baseline (Issue #191): a deterministic stand-in for the
// Prometheus HTTP query API, a superset of e2e/fakeprom.ts. Besides the
// Blackbox ICMP selectors it answers the SNMP raw-sample selectors the
// infra runtime sends (firewall WAN counters, HA role, Cisco CPU/memory,
// uptime, IF-MIB ports), so the views can be photographed populated, and
// it has scenario modes for the abnormal states:
//
//   normal     every configured series answers with fresh samples
//   stale      samples stop 20 minutes before the query time
//   empty      every query is an honest empty result (no data)
//   down       every query fails with HTTP 503 (Prometheus unreachable)
//
// POST /__vb/mode {"mode": "..."} switches the mode. Synthetic addresses
// only (documentation ranges and 10.99.0.0/16).
export const VB_PROM_PORT = 18292;

export type Mode = "normal" | "stale" | "empty" | "down";
let mode: Mode = "normal";
const T0 = Math.floor(Date.now() / 1000) - 86_400;
const BOOT = Math.floor(Date.now() / 1000) - Math.round(12.3 * 86_400);

type Profile = "near" | "good" | "spiky" | "lossy" | "slow" | "warn" | "down";
const FIXED: Record<string, Profile> = {
  "192.0.2.1": "good",
  "192.0.2.2": "near",
  "192.0.2.3": "near",
  "192.0.2.4": "near",
  "192.0.2.45": "good",
  "192.0.2.46": "slow",
  "203.0.113.1": "good",
  "203.0.113.9": "lossy",
  "192.0.2.60": "down",
  // RC.4: three more ISP gateways and five game servers.
  "203.0.113.17": "good",
  "203.0.113.25": "good",
  "203.0.113.33": "lossy",
  "198.51.100.10": "good",
  "198.51.100.11": "good",
  "198.51.100.12": "slow",
  "198.51.100.13": "good",
  "198.51.100.14": "down",
  // A switch that answers a few pings late when its CPU is busy.
  "198.51.100.15": "spiky",
  // The outside addresses of the firewall (the second does not answer), and
  // the DNS servers added on the Ping page.
  "203.0.113.2": "near",
  "203.0.113.10": "down",
  "8.8.8.8": "warn",
  "1.1.1.1": "good",
  "9.9.9.9": "good",
};

// RC.4 B3: an address that stops answering at a given time (before it,
// its normal profile). POST /__vb/drop {"addr": "...", "ago_seconds": n}
// marks it; {"clear": true} forgets every mark.
const DROPPED = new Map<string, number>();
// Devices added on the Ping page are told by their id. POST /__vb/custom
// {"addr": "...", "id": "..."}.
const CUSTOM = new Map<string, string>();

// Players: seat t-s is 10.99.t.s. A fixed, readable spread of states:
// most seats good, a few warn / slow / lossy / down.
function profile(addr: string): Profile | null {
  if (addr in FIXED) return FIXED[addr] ?? null;
  const m = /^10\.99\.(\d+)\.(\d+)$/.exec(addr);
  if (!m) return null;
  const k = (Number(m[1]) * 7 + Number(m[2])) % 23;
  return k === 0 ? "down" : k === 5 ? "slow" : k === 11 ? "lossy" : k === 17 ? "warn" : "good";
}

function hash(s: string): number {
  let h = 2166136261;
  for (let i = 0; i < s.length; i++) h = Math.imul(h ^ s.charCodeAt(i), 16777619);
  return h >>> 0;
}

function ping(addr: string, t: number, step: number): { ok: number; rtt: number | null } {
  const n = Math.floor(t / step);
  const dropAt = DROPPED.get(addr);
  if (dropAt !== undefined && t >= dropAt) return { ok: 0, rtt: null };
  switch (profile(addr)) {
    case "down":
      return { ok: 0, rtt: null };
    case "lossy":
      return n % 3 === 0 ? { ok: 0, rtt: null } : { ok: 1, rtt: 0.006 };
    case "slow":
      return { ok: 1, rtt: 0.095 };
    case "spiky": {
      const h = hash(`${addr}:${n}`);
      // Now and then one answer of 60 to 150 ms; for four minutes of every
      // forty most of them are slow.
      const busy = t % 2400 > 1500 && t % 2400 < 1740;
      return { ok: h % 211 === 0 ? 0 : 1, rtt: h % 211 === 0 ? null : h % 41 === 0 ? 0.06 + (h % 90) / 1000 : busy ? 0.018 + (h % 160) / 10000 : 0.0016 + (h % 22) / 10000 };
    }
    case "warn":
      return { ok: 1, rtt: 0.038 + (hash(`${addr}:${n}`) % 60) / 10000 };
    case "near":
      return { ok: 1, rtt: 0.0005 + (hash(`${addr}:${n}`) % 30) / 100000 };
    case "good":
      return { ok: 1, rtt: 0.003 + (hash(`${addr}:${n}`) % 50) / 10000 };
    default:
      return { ok: 0, rtt: null };
  }
}

// WAN lines on the firewall (instance|ifIndex): base bit rates in/out.
const WAN: Record<string, [number, number]> = {
  "192.0.2.2|3": [620e6, 180e6],
  "192.0.2.2|4": [240e6, 60e6],
  "192.0.2.2|5": [380e6, 90e6],
  "192.0.2.2|6": [150e6, 40e6],
  "192.0.2.2|7": [90e6, 25e6],
};
// The VLAN interfaces of the core: from the clients, to the clients.
const VLAN: Record<string, [number, number]> = { "10": [38e6, 260e6], "20": [410e6, 180e6], "30": [620e6, 95e6], "40": [22e6, 145e6] };
// Counter of a sinusoidally varying rate (bits/s) as octets.
function octets(base: number, t: number, phase: number): number {
  const tt = t - T0;
  return Math.round((base * (tt + 75 - 75 * Math.cos(tt / 300 + phase))) / 8);
}

const CPU: Record<string, number> = { "192.0.2.1": 23, "192.0.2.45": 71 };
const MEM: Record<string, number> = { "192.0.2.1": 0.42, "192.0.2.45": 0.88 };
const HA: Record<string, number> = { "192.0.2.3": 4, "192.0.2.4": 3 };

// The firewall is a Hillstone, or a WatchGuard: a cluster, or a single one
// that does not tell its memory (POST /__vb/firewall).
type Make = "hillstone" | "watchguard" | "watchguard-single";
let make: Make = "hillstone";
const GUARD_JOB = "infra-fw-watchguard-snmp";
const GUARD_UPTIME: Record<string, number> = { "192.0.2.2": 0, "192.0.2.3": 0, "192.0.2.4": 7200 };
const GUARD_CPU: Record<string, (t: number) => number> = {
  "192.0.2.2": (t) => 1800 + 700 * Math.sin(t / 700),
  "192.0.2.3": (t) => 1800 + 700 * Math.sin(t / 700),
  "192.0.2.4": (t) => 500 + 200 * Math.sin(t / 900),
};
function guard(name: string, addr: string, t: number): number | null {
  const single = make === "watchguard-single";
  if (make === "hillstone" || !(addr in GUARD_UPTIME)) return null;
  const member = { wgFirstMemberId: 1, wgSecondMemberId: 1, wgFirstMemberRole: 3, wgSecondMemberRole: 2 }[name];
  if (member !== undefined) return single ? null : member;
  if (name === "wgClusterEnabled") return single ? 0 : 1;
  if (name === "wgSystemCpuUtil1") return Math.round(GUARD_CPU[addr]?.(t) ?? 0);
  if (name === "sysUpTime") return (t - BOOT + (GUARD_UPTIME[addr] ?? 0)) * 100;
  if (single) return null;
  if (name === "memTotalReal") return 3_900_000;
  if (name === "memSysAvail") return 2_300_000 + Math.round(90_000 * Math.sin(t / 1100));
  return null;
}
const GUARD_LABELS: Record<string, Record<string, string>> = { wgFirstMemberId: { wgFirstMemberId: "SYN-A" }, wgSecondMemberId: { wgSecondMemberId: "SYN-B" } };

function unquote(s: string): string {
  return (JSON.parse(`"${s}"`) as string).replace(/\\(.)/g, "$1");
}

function matcher(q: string, label: string): string[] | null {
  const m = new RegExp(`(?:^|[{,])${label}(=~|=)"((?:[^"\\\\]|\\\\.)*)"`).exec(q);
  if (!m) return null;
  const v = unquote(m[2] ?? "");
  return m[1] === "=~" ? v.split("|") : [v];
}

function pingInterval(job: string): number {
  if (job === "infra-isp-ping") return 1;
  if (job === "player-ping" || job === "infra-ap-ping") return 5;
  return 2;
}

type Series = { metric: Record<string, string>; values: [number, string][] };

function rawSeries(q: string, at: number): Series[] {
  const names = matcher(q, "__name__") ?? [];
  const jobs = matcher(q, "job") ?? [];
  const job = jobs[0] ?? "";
  const label = matcher(q, "target_ip") ? "target_ip" : matcher(q, "instance") ? "instance" : "";
  const addrs = label ? (matcher(q, label) ?? []) : [];
  // The interfaces of the business VLANs on the core have the VLAN number
  // as their index; the ports of the switches start far above.
  const vlans = new Set((matcher(q, "ifIndex") ?? []).filter((i) => job === "infra-switch-ifmib" && Number(i) <= 4094));
  const ifIndexes = (matcher(q, "ifIndex") ?? []).filter((i) => !vlans.has(i));
  const win = Number(/\[(\d+)s\]\s*$/.exec(q)?.[1] ?? 0);
  if (!win || !addrs.length) return [];
  const end = mode === "stale" ? at - 1200 : at;
  const out: Series[] = [];
  const ts = (step: number) => {
    const r: number[] = [];
    for (let t = Math.floor(end / step) * step; t > at - win; t -= step) r.unshift(t);
    return r;
  };
  const push = (name: string, labels: Record<string, string>, times: number[], f: (t: number) => number | null) => {
    const values: [number, string][] = [];
    for (const t of times) {
      const v = f(t);
      if (v !== null) values.push([t, String(v)]);
    }
    if (values.length) out.push({ metric: { __name__: name, job, ...labels }, values });
  };

  if (job.endsWith("-ping")) {
    const step = pingInterval(job);
    for (const addr of addrs) {
      if (!profile(addr)) continue;
      const id = job === "custom-ping" ? CUSTOM.get(addr) : undefined;
      const base = { [label]: addr, ...(id ? { custom_id: id, instance: id } : {}) };
      const times = ts(step);
      if (names.includes("up")) push("up", base, times, () => 1);
      if (names.includes("probe_success")) push("probe_success", base, times, (t) => ping(addr, t, step).ok);
      if (names.includes("probe_icmp_duration_seconds")) push("probe_icmp_duration_seconds", { phase: "rtt", ...base }, times, (t) => ping(addr, t, step).rtt ?? 0);
    }
    return out;
  }

  const step = 30;
  const times = ts(step);
  for (const addr of addrs) {
    const base = { [label]: addr };
    if (jobs.includes(GUARD_JOB))
      for (const n of names) if (n !== "up" && !n.startsWith("sysHA")) push(n, { ...base, ...GUARD_LABELS[n], job: GUARD_JOB }, times, (t) => guard(n, addr, t));
    if (job === GUARD_JOB) continue;
    if (names.includes("up")) push("up", base, times, () => 1);
    if (names.includes("sysUpTime")) push("sysUpTime", base, times, (t) => (t - BOOT) * 100);
    if (names.includes("sysHAStatus") && make === "hillstone" && addr in HA) push("sysHAStatus", base, times, () => HA[addr] ?? null);
    if (names.includes("cpmCPUTotal5minRev") && addr in CPU) push("cpmCPUTotal5minRev", { ...base, cpmCPUTotalIndex: "1000" }, times, () => CPU[addr] ?? null);
    if (addr in MEM) {
      const total = 1_600_000_000;
      const used = Math.round(total * (MEM[addr] ?? 0));
      if (names.includes("ciscoMemoryPoolUsed")) push("ciscoMemoryPoolUsed", { ...base, ciscoMemoryPoolType: "1" }, times, () => used);
      if (names.includes("ciscoMemoryPoolFree")) push("ciscoMemoryPoolFree", { ...base, ciscoMemoryPoolType: "1" }, times, () => total - used);
    }
    for (const idx of ifIndexes) {
      const il = { ...base, ifIndex: idx };
      const wan = WAN[`${addr}|${idx}`];
      const [bin, bout] = wan ?? [80e6 + (hash(`${addr}:${idx}`) % 300) * 1e6, 20e6 + (hash(`${idx}:${addr}`) % 90) * 1e6];
      const ph = (hash(`${addr}|${idx}`) % 628) / 100;
      if (names.includes("ifHCInOctets")) push("ifHCInOctets", il, times, (t) => octets(bin, t, ph));
      if (names.includes("ifHCOutOctets")) push("ifHCOutOctets", il, times, (t) => octets(bout, t, ph + 1));
      if (names.includes("ifCounterDiscontinuityTime")) push("ifCounterDiscontinuityTime", il, times, () => 0);
      if (names.includes("ifOperStatus")) push("ifOperStatus", il, times, () => 1);
      if (names.includes("ifHighSpeed")) push("ifHighSpeed", il, times, () => (wan ? 1000 : 10000));
      // One port of stage-a gains input errors; everything else is clean.
      const errs = addr === "192.0.2.45" && idx === "10124";
      if (names.includes("ifInErrors")) push("ifInErrors", il, times, (t) => (errs ? Math.floor((t - T0) / 60) : 0));
      for (const n of ["ifOutErrors", "ifInDiscards", "ifOutDiscards"]) if (names.includes(n)) push(n, il, times, () => 0);
    }
    // Releases up to 2.2.5 ask for business VLANs by interface name.
    if (job === "infra-switch-ifmib")
      for (const n of new Set([...vlans, ...[...(matcher(q, "ifName") ?? []).join("|").matchAll(/vl(?:an)?(\d+)/gi)].map((m) => m[1] ?? "")])) {
        const h = hash(`rate${n}`);
        const [bin, bout] = VLAN[n] ?? [(2 + (h % 90)) * 1e6, (8 + (h % 310)) * 1e6];
        const il = { ...base, ifIndex: n, ifName: `Vlan${n}` };
        const ph = (hash(`vlan${n}`) % 628) / 100;
        if (names.includes("ifHCInOctets")) push("ifHCInOctets", il, times, (t) => octets(bin, t, ph));
        if (names.includes("ifHCOutOctets")) push("ifHCOutOctets", il, times, (t) => octets(bout, t, ph + 1));
        if (names.includes("ifCounterDiscontinuityTime")) push("ifCounterDiscontinuityTime", il, times, () => 0);
        if (names.includes("ifOperStatus")) push("ifOperStatus", il, times, () => 1);
      }
    // Device resources ask for errors without ifIndex: report the ports.
    if (!ifIndexes.length && !vlans.size && names.includes("ifInErrors") && addr === "192.0.2.45") {
      push("ifInErrors", { ...base, ifIndex: "10124" }, times, (t) => Math.floor((t - T0) / 60));
      push("ifInErrors", { ...base, ifIndex: "10101" }, times, () => 0);
    }
  }
  return out;
}

// The WAN history range query (infra/wan_history.go wanRateQuery):
// (rate(ifHC{In,Out}Octets{...}[w]) * 8) unless resets / discontinuity.
// Answered with the exact rate of the synthetic counter at each step.
function rangeSeries(q: string, start: number, end: number, step: number): Series[] {
  const own = /^(\w+)(\{[^}]*\})( \/ 100)?$/.exec(q);
  const addr = own ? (matcher(own[2] ?? "", "target_ip")?.[0] ?? "") : "";
  if (own && step && matcher(own[2] ?? "", "job")?.[0] === GUARD_JOB) {
    const values: [number, string][] = [];
    for (let t = start; t <= end; t += step) {
      const v = guard(own[1] ?? "", addr, t);
      if (v !== null) values.push([t, String(own[3] ? v / 100 : v)]);
    }
    return values.length ? [{ metric: { __name__: own[1] ?? "", job: GUARD_JOB, target_ip: addr }, values }] : [];
  }
  const m = /^\(rate\(\{([^}]*)\}\[\d+s\]\) \* 8\)/.exec(q);
  if (!m || !step || !(end >= start)) return [];
  const sel = `{${m[1]}}`;
  const name = matcher(sel, "__name__")?.[0] ?? "";
  const inst = matcher(sel, "instance")?.[0] ?? "";
  const idx = matcher(sel, "ifIndex")?.[0] ?? "";
  const wan = WAN[`${inst}|${idx}`];
  if (!wan || (name !== "ifHCInOctets" && name !== "ifHCOutOctets")) return [];
  const base = name === "ifHCInOctets" ? wan[0] : wan[1];
  const ph = (hash(`${inst}|${idx}`) % 628) / 100 + (name === "ifHCInOctets" ? 0 : 1);
  const values: [number, string][] = [];
  const stop = mode === "stale" ? end - 1200 : end;
  for (let t = start; t <= stop; t += step) values.push([t, String((octets(base, t, ph) - octets(base, t - 60, ph)) * 8 / 60)]);
  return values.length ? [{ metric: { job: matcher(sel, "job")?.[0] ?? "", instance: inst, ifIndex: idx }, values }] : [];
}

export function setMode(m: Mode) {
  mode = m;
}

export function startScenarioProm(port = VB_PROM_PORT): Promise<Server> {
  const srv = createServer((req, res) => {
    let body = "";
    req.on("data", (c: Buffer) => (body += c.toString()));
    req.on("end", () => {
      const url = new URL(req.url ?? "/", "http://x");
      res.setHeader("Content-Type", "application/json");
      if (url.pathname === "/__vb/drop") {
        const d = JSON.parse(body || "{}") as { addr?: string; ago_seconds?: number; clear?: boolean };
        if (d.clear) DROPPED.clear();
        if (d.addr) DROPPED.set(d.addr, Math.floor(Date.now() / 1000) - (d.ago_seconds ?? 0));
        res.end(JSON.stringify({ dropped: [...DROPPED.keys()] }));
        return;
      }
      if (url.pathname === "/__vb/custom") {
        const d = JSON.parse(body || "{}") as { addr?: string; id?: string };
        if (d.addr && d.id) CUSTOM.set(d.addr, d.id);
        res.end(JSON.stringify({ custom: [...CUSTOM.keys()] }));
        return;
      }
      if (url.pathname === "/__vb/firewall") {
        make = (JSON.parse(body || "{}") as { make?: Make }).make ?? "hillstone";
        res.end(JSON.stringify({ make }));
        return;
      }
      if (url.pathname === "/__vb/mode") {
        const m = (JSON.parse(body || "{}") as { mode?: Mode }).mode;
        if (m && ["normal", "stale", "empty", "down"].includes(m)) mode = m;
        res.end(JSON.stringify({ mode }));
        return;
      }
      if (mode === "down") {
        res.statusCode = 503;
        res.end(JSON.stringify({ status: "error", errorType: "unavailable", error: "visual baseline: Prometheus down" }));
        return;
      }
      const form = new URLSearchParams(req.method === "POST" ? body : url.search);
      const q = form.get("query") ?? "";
      const at = Number(form.get("time") ?? Date.now() / 1000);
      if (url.pathname === "/api/v1/query") {
        // The totals of the ports ask for the last value of each series.
        const last = /^last_over_time\((.*)\)\[1s:1s\]$/s.exec(q)?.[1];
        const ranged = last !== undefined || /\[\d+s\]\s*$/.test(q);
        const series = ranged && mode !== "empty" ? rawSeries(last ?? q, at) : [];
        const result = last === undefined ? series : series.map((s) => ({ ...s, values: s.values.slice(-1).map((v) => [at, v[1]]) }));
        res.end(JSON.stringify({ status: "success", data: { resultType: ranged ? "matrix" : "vector", result } }));
        return;
      }
      if (url.pathname === "/api/v1/query_range") {
        const result = mode === "empty" ? [] : rangeSeries(q, Number(form.get("start")), Number(form.get("end")), Number(form.get("step")));
        res.end(JSON.stringify({ status: "success", data: { resultType: "matrix", result } }));
        return;
      }
      if (url.pathname.startsWith("/api/v1/status") || url.pathname === "/-/ready" || url.pathname === "/-/healthy") {
        res.end(JSON.stringify({ status: "success", data: {} }));
        return;
      }
      res.statusCode = 404;
      res.end(JSON.stringify({ status: "error", errorType: "not_found", error: "not found" }));
    });
  });
  return new Promise((ok) => srv.listen(port, "127.0.0.1", () => ok(srv)));
}
