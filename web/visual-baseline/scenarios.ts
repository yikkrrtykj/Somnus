import { register, control, type Gen } from "./fakeprom.ts";

// Visual baseline only (Refs #191). Synthetic event networks sized like real
// esports events, built from the product's own inputs:
//   - an inventory fixture for `monitor load-fixture` (quality "synthetic"),
//   - a Workspace configuration applied through draft → pre-flight → Apply,
//   - the Prometheus series the runtime reads (registered in fakeprom.ts).
// None of this is field evidence. Addresses are synthetic (RFC 1918 /
// RFC 5737 ranges); credentials are fixed test values of the fake IOS
// switch (tools/v2/visual-baseline/fakeios).

type Json = Record<string, unknown>;

export interface Scenario {
  id: string;
  name: string;
  layout: string;
  groups: number[][];
  teams: number;
  seats: number;
  fixture: Json;
  config: (c: Json, env: Env) => void;
  /** seat key "team-seat" → address of discovered players */
  players: Record<string, string>;
  undiscovered: string[];
  /** Custom Ping targets, created through POST /ping/custom */
  custom: { job: string; address: string; name: string }[];
}

export interface Env {
  ios: { ssh: number; telnet: number; hostKey: string };
  iosSmall: { ssh: number; telnet: number; hostKey: string };
}

export const IOS_USER = "netops";
export const IOS_PASS = "visual-baseline-pw";
export const IOS_ENABLE = "visual-baseline-en";

// T0 keeps counters well inside float64 integer precision.
const T0 = Math.floor(Date.now() / 1000) - 3 * 86400;

function hash(s: string): number {
  let h = 2166136261;
  for (let i = 0; i < s.length; i++) h = Math.imul(h ^ s.charCodeAt(i), 16777619);
  return h >>> 0;
}

function mac(seed: string): string {
  const h = hash(seed).toString(16).padStart(8, "0");
  return `02:5e:${h.slice(0, 2)}:${h.slice(2, 4)}:${h.slice(4, 6)}:${h.slice(6, 8)}`;
}

// ---- ICMP ------------------------------------------------------------

type Profile = "good" | "warn" | "slow" | "lossy" | "down";
const baseProfile: Record<string, Profile> = {};

function profileOf(addr: string): Profile {
  return control.profiles[addr] ?? baseProfile[addr] ?? "good";
}

function rttOf(addr: string, t: number, step: number): number | null {
  const p = profileOf(addr);
  const n = Math.floor(t / step);
  const jitter = (hash(`${addr}:${n}`) % 1000) / 1000;
  if (p === "down") return null;
  if (p === "lossy" && n % 4 === 0) return null;
  const base = 2 + (hash(addr) % 70) / 10; // 2–9 ms
  const wave = Math.sin((t - T0) / 240 + (hash(addr) % 7)) * 0.8;
  if (p === "slow") return (88 + wave * 6 + jitter * 14) / 1000;
  if (p === "warn") return (38 + wave * 4 + jitter * 9) / 1000;
  return Math.max(0.6, base + wave + jitter * 1.6) / 1000;
}

const icmpStep: Record<string, number> = { "infra-isp-ping": 1, "player-ping": 2, "infra-ap-ping": 5 };

function icmp(ws: string, job: string, addr: string, profile: Profile = "good") {
  baseProfile[addr] = profile;
  const step = icmpStep[job] ?? 2;
  const labels = { job, instance: addr, target_ip: addr };
  register({ ws, addr, step, labels: { __name__: "up", ...labels }, gen: () => 1 });
  register({ ws, addr, step, labels: { __name__: "probe_success", ...labels }, gen: (t) => (rttOf(addr, t, step) === null ? 0 : 1) });
  register({ ws, addr, step, labels: { __name__: "probe_icmp_duration_seconds", phase: "rtt", ...labels }, gen: (t) => rttOf(addr, t, step) ?? 0 });
}

// ---- SNMP-like counters ------------------------------------------------

function wave(base: number, amp: number, period: number, phase: number) {
  // rate in bits/s and its integral in octets (closed form, so a counter
  // and its rate() stay consistent).
  const w = (2 * Math.PI) / period;
  const rate = (t: number) => Math.max(0, base + amp * Math.sin(w * (t - T0) + phase));
  const octets = (t: number) => Math.floor(Math.max(0, (base * (t - T0) - (amp / w) * (Math.cos(w * (t - T0) + phase) - Math.cos(phase))) / 8));
  return { rate, octets };
}

function ifCounters(ws: string, job: string, idLabel: string, target: string, ifIndex: number, ifName: string, inBps: number, outBps: number, opts: { down?: boolean; speed?: number } = {}) {
  const step = job === "firewall-snmp" ? 5 : 10;
  const id = { job, [idLabel]: target, ifIndex: String(ifIndex), ifName, ifDescr: ifName };
  const rx = wave(inBps, inBps * 0.35, 900 + (ifIndex % 7) * 60, ifIndex);
  const tx = wave(outBps, outBps * 0.3, 700 + (ifIndex % 5) * 80, ifIndex * 2);
  const zero = () => 0;
  // A port switched "down" by the capture driver (control.profiles
  // "<target>#<ifIndex>") stops counting at control.since and reports
  // ifOperStatus down (2).
  const key = `${target}#${ifIndex}`;
  const cut = () => (control.profiles[key] === "down" ? (control.since ?? 0) : Infinity);
  const frozen = (f: (t: number) => number) => (t: number) => f(Math.min(t, cut()));
  const rated = (f: (t: number) => number) => (t: number) => (t >= cut() ? 0 : f(t));
  register({ ws, addr: target, step, labels: { __name__: "ifHCInOctets", ...id }, gen: opts.down ? zero : frozen(rx.octets), rate: opts.down ? zero : rated(rx.rate) });
  register({ ws, addr: target, step, labels: { __name__: "ifHCOutOctets", ...id }, gen: opts.down ? zero : frozen(tx.octets), rate: opts.down ? zero : rated(tx.rate) });
  register({ ws, addr: target, step, labels: { __name__: "ifCounterDiscontinuityTime", ...id }, gen: zero });
  register({ ws, addr: target, step, labels: { __name__: "ifOperStatus", ...id }, gen: (t) => (opts.down || t >= cut() ? 2 : 1) });
  if (job === "infra-switch-ifmib") {
    register({ ws, addr: target, step, labels: { __name__: "ifHighSpeed", ...id }, gen: () => opts.speed ?? 1000 });
    for (const m of ["ifInErrors", "ifOutErrors", "ifInDiscards", "ifOutDiscards"]) {
      const bad = ifIndex % 11 === 3 ? 1 : 0;
      register({ ws, addr: target, step, labels: { __name__: m, ...id }, gen: (t) => Math.floor(((t - T0) / 600) * bad) });
    }
  }
}

function snmpUp(ws: string, job: string, idLabel: string, target: string, step = 10) {
  register({ ws, addr: target, step, labels: { __name__: "up", job, [idLabel]: target }, gen: () => (profileOf(target) === "down" ? 0 : 1) });
}

function sysUpTime(ws: string, job: string, target: string, bootDaysAgo: number) {
  const boot = Math.floor(Date.now() / 1000) - bootDaysAgo * 86400;
  register({ ws, addr: target, step: 30, labels: { __name__: "sysUpTime", job, target_ip: target }, gen: (t) => (profileOf(target) === "down" ? null : (t - boot) * 100) });
}

function ciscoResources(ws: string, target: string) {
  const h = hash(target);
  const cpu: Gen = (t) => (profileOf(target) === "down" ? null : Math.round(8 + (h % 25) + 6 * Math.sin((t - T0) / 500)));
  const total = 1_600_000_000;
  const usedFrac = 0.28 + (h % 40) / 100;
  const job = "infra-switch-resources";
  register({ ws, addr: target, step: 60, labels: { __name__: "cpmCPUTotal5minRev", job, target_ip: target }, gen: cpu });
  register({ ws, addr: target, step: 60, labels: { __name__: "ciscoMemoryPoolUsed", job, target_ip: target, ciscoMemoryPoolType: "1" }, gen: () => (profileOf(target) === "down" ? null : Math.round(total * usedFrac)) });
  register({ ws, addr: target, step: 60, labels: { __name__: "ciscoMemoryPoolFree", job, target_ip: target, ciscoMemoryPoolType: "1" }, gen: () => (profileOf(target) === "down" ? null : Math.round(total * (1 - usedFrac))) });
}

// ---- Inventory ----------------------------------------------------------

interface Dev {
  ref: string;
  host: string;
  addr: string;
  kind: string;
  role: string;
  vendor: string;
  model?: string;
  ifs: [number, string][];
  bootDays: number;
}

function obs(d: Dev): Json {
  return {
    ref: d.ref,
    offset_seconds: -120,
    observation: {
      source: "fixture",
      management_address: d.addr,
      hostname: d.host,
      sys_object_id: d.vendor === "cisco" ? "1.3.6.1.4.1.9.1.2066" : undefined,
      vendor: d.vendor,
      serial: `VB${hash(d.ref + d.addr).toString(16).toUpperCase().padStart(9, "0")}`,
      chassis_id: mac(`chassis:${d.addr}`),
      chassis_verified: true,
      chassis_id_subtype: "mac",
      boot_epoch: `vb-boot-${d.bootDays}`,
      kind: d.kind,
      role: d.role,
      complete_interfaces: d.ifs.length > 0,
      interfaces: d.ifs.map(([i, n]) => ({ if_index: i, name: n, if_type: n.startsWith("Vlan") ? 53 : n.startsWith("Port-channel") ? 161 : 6 })),
    },
  };
}

function gi(n: number, from = 1, prefix = "GigabitEthernet1/0/"): [number, string][] {
  return Array.from({ length: n }, (_, i) => [10100 + from + i, `${prefix}${from + i}`] as [number, string]);
}

function te(n: number): [number, string][] {
  return Array.from({ length: n }, (_, i) => [10200 + 1 + i, `TenGigabitEthernet1/1/${1 + i}`] as [number, string]);
}

interface Link {
  a: Dev;
  aPort: string;
  b: Dev;
  bPort: string;
}

// ---- Scenario builder ------------------------------------------------

interface Spec {
  id: string;
  name: string;
  layout: string;
  groups: number[][];
  teams: number;
  seats: number;
  net: number; // third octet base
  isps: { name: string; down: number; up: number; cap: number; role: string; ifIndex: number; gw: string; down_state?: boolean }[];
  ha: boolean;
  dist: string[];
  access: string[];
  aps: number;
  remoteOB: boolean;
  vlans: [string, number, string][];
  servers: [string, number][];
  playerProfiles: Record<string, Profile>;
  undiscovered: string[];
  offlineSwitches: string[];
  dhcp: "ssh" | "telnet" | "none";
  iperf: boolean;
}

function build(s: Spec): Scenario {
  const ws = s.id;
  const p = `172.16.${s.net}`;
  const fw: Dev = {
    ref: "fw", host: s.ha ? `${ws.toUpperCase()}-FW-VIP` : `${ws.toUpperCase()}-FW`, addr: `${p}.1`, kind: "firewall", role: "firewall", vendor: "hillstone",
    ifs: [...s.isps.map((l) => [l.ifIndex, `ethernet0/${l.ifIndex - 10}`] as [number, string]), [20, "ethernet0/8"], [101, "tunnel1"], [102, "tunnel2"]], bootDays: 41,
  };
  const core: Dev = { ref: "core", host: `${ws.toUpperCase()}-C9300-CORE`, addr: `${p}.10`, kind: "switch", role: "core", vendor: "cisco",
    ifs: [...gi(24), ...te(4), [5001, "Port-channel1"], ...s.vlans.map(([, v]) => [v, `Vlan${v}`] as [number, string])], bootDays: 23 };
  const dists: Dev[] = s.dist.map((n, i) => ({ ref: `dist-${i + 1}`, host: n, addr: `${p}.${21 + i}`, kind: "switch", role: n.toLowerCase().includes("stage") ? "stage" : "other", vendor: "cisco", ifs: [...gi(12), ...te(2)], bootDays: 12 + i }));
  const access: Dev[] = s.access.map((n, i) => ({ ref: `acc-${i + 1}`, host: n, addr: `${p}.${31 + i}`, kind: "switch", role: "access", vendor: "cisco", ifs: gi(s.id === "pmgc" ? 24 : 12), bootDays: 5 + (i % 4) }));
  const wlc: Dev | null = s.aps ? { ref: "wlc", host: `${ws.toUpperCase()}-UNIFI-CTRL`, addr: `${p}.50`, kind: "server", role: "server", vendor: "ubiquiti", ifs: [], bootDays: 30 } : null;
  const units: Dev[] = (s.ha ? [["FW-A", 2], ["FW-B", 3]] : [["FW-UNIT", 2]]).map(([n, o]) => ({ ref: `fw-${String(n).toLowerCase()}`, host: s.ha ? `${ws.toUpperCase()}-${n}` : `${fw.host}-UNIT`, addr: `${p}.${o}`, kind: "firewall", role: "firewall", vendor: "hillstone", ifs: [], bootDays: 41 }));
  const devices = [fw, ...units, core, ...dists, ...access, ...(wlc ? [wlc] : [])];

  // Topology: fw — core — distribution — access.
  const links: Link[] = [{ a: core, aPort: "GigabitEthernet1/0/1", b: fw, bPort: "ethernet0/8" }];
  dists.forEach((d, i) => links.push({ a: core, aPort: `TenGigabitEthernet1/1/${(i % 4) + 1}`, b: d, bPort: "TenGigabitEthernet1/1/1" }));
  access.forEach((a, i) => {
    const up = dists.length ? dists[i % dists.length] : core;
    if (!up) return;
    links.push({ a: up, aPort: `GigabitEthernet1/0/${1 + Math.floor(i / Math.max(1, dists.length))}`, b: a, bPort: "GigabitEthernet1/0/24".replace("24", s.id === "pmgc" ? "24" : "12") });
  });
  if (wlc) links.push({ a: core, aPort: "GigabitEthernet1/0/20", b: wlc, bPort: "eth0" });

  // ---- Prometheus series ----
  const offline = new Set(s.offlineSwitches);
  // WAN on the firewall (firewall-snmp, instance label).
  for (const l of s.isps) ifCounters(ws, "firewall-snmp", "instance", fw.addr, l.ifIndex, `ethernet0/${l.ifIndex - 10}`, l.down * 1e6, l.up * 1e6, { down: l.down_state });
  snmpUp(ws, "firewall-snmp", "instance", fw.addr, 5);
  sysUpTime(ws, "infra-fw-snmp", fw.addr, fw.bootDays);
  if (s.remoteOB) {
    ifCounters(ws, "firewall-snmp", "instance", fw.addr, 101, "tunnel1", 42e6, 8e6);
    ifCounters(ws, "firewall-snmp", "instance", fw.addr, 102, "tunnel2", 0, 0, { down: true });
  }
  // HA units.
  if (s.ha) {
    register({ ws, step: 10, labels: { __name__: "sysHAStatus", job: "infra-fw-ha-snmp", target_ip: `${p}.2` }, gen: () => 4 });
    register({ ws, step: 10, labels: { __name__: "sysHAStatus", job: "infra-fw-ha-snmp", target_ip: `${p}.3` }, gen: () => 3 });
  }
  // Switch resources, uptime and ports.
  for (const d of [core, ...dists, ...access]) {
    if (offline.has(d.host)) baseProfile[d.addr] = "down";
    ciscoResources(ws, d.addr);
    sysUpTime(ws, "infra-switch-snmp", d.addr, d.bootDays);
    snmpUp(ws, "infra-switch-ifmib", "target_ip", d.addr);
    for (const [i, n] of d.ifs) {
      const isVlan = n.startsWith("Vlan");
      const busy = n.startsWith("Ten") ? 2400e6 : n.startsWith("Port") ? 1800e6 : isVlan ? 180e6 : 35e6 + (i % 9) * 12e6;
      const portDown = !isVlan && (i % 13 === 7 || offline.has(d.host));
      ifCounters(ws, "infra-switch-ifmib", "target_ip", d.addr, i, n, busy, busy * 0.4, { down: portDown, speed: n.startsWith("Ten") ? 10000 : 1000 });
    }
  }
  // Device ICMP (infra Ping jobs).
  const targets: { job: string; address: string; name: string }[] = [];
  const add = (job: string, address: string, name: string, prof?: Profile) => {
    targets.push({ job, address, name });
    icmp(ws, job, address, prof ?? (offline.has(name) ? "down" : "good"));
  };
  add("infra-core-ping", core.addr, core.host);
  add("infra-fw-ping", fw.addr, fw.host);
  if (!s.ha) add("infra-fw-unit-ping", `${p}.2`, `${fw.host}-UNIT`);
  if (s.ha) {
    add("infra-fw-unit-ping", `${p}.2`, `${ws.toUpperCase()}-FW-A`);
    add("infra-fw-unit-ping", `${p}.3`, `${ws.toUpperCase()}-FW-B`);
  }
  for (const l of s.isps) add("infra-isp-ping", l.gw, `${l.name} GW`, l.down_state ? "down" : undefined);
  for (const d of dists) add("infra-dist-ping", d.addr, d.host);
  for (const d of access) add("infra-dist-ping", d.addr, d.host);
  for (const [n, o] of s.servers) add("infra-srv-ping", `${p}.${o}`, n, n.includes("LOG") ? "warn" : undefined);
  if (s.remoteOB) {
    icmp(ws, "custom-ping", "198.51.100.20", "good");
    icmp(ws, "custom-ping", "198.51.100.21", "down");
  }
  const customTargets: { job: string; address: string; name: string }[] = [];
  if (s.id === "pmgc") {
    for (const [n, o, prof] of [["Game Server SG", 40, "good"], ["Game Server HK", 41, "warn"], ["Anti-cheat API", 42, "lossy"]] as [string, number, Profile][]) {
      customTargets.push({ job: "custom-ping", address: `10.250.1.${o}`, name: n });
      icmp(ws, "custom-ping", `10.250.1.${o}`, prof);
    }
  }
  // Wireless (UniFi poller).
  const apRange = `172.16.${s.net + 100}.0/24`;
  if (wlc) {
    register({ ws, step: 30, labels: { __name__: "up", job: "unifi", instance: wlc.addr }, gen: () => 1 });
    for (let i = 1; i <= s.aps; i++) {
      const ip = `172.16.${s.net + 100}.${10 + i}`;
      const name = i <= 4 ? `AP-STAGE-${i}` : i <= 8 ? `AP-PROD-${i - 4}` : `AP-HALL-${i - 8}`;
      register({ ws, step: 30, labels: { __name__: "unpoller_device_info", job: "unifi", instance: wlc.addr, type: "uap", site_name: "default", mac: mac(`ap:${ws}:${i}`), ip, name, model: "U7PG2", version: "6.6.77" }, gen: () => 1 });
      icmp(ws, "infra-ap-ping", ip, i === s.aps ? "down" : "good");
    }
  }
  // Players.
  const players: Record<string, string> = {};
  for (let team = 1; team <= s.teams; team++) {
    for (let seat = 1; seat <= s.seats; seat++) {
      const key = `${team}-${seat}`;
      if (s.undiscovered.includes(key)) continue;
      const ip = `10.${s.net}.${team}.${10 + seat}`;
      players[key] = ip;
      icmp(ws, "player-ping", ip, s.playerProfiles[key] ?? "good");
    }
  }

  // ---- Fixture ----
  const fixture: Json = {
    quality: "synthetic",
    workspace: {
      id: ws,
      name: s.name,
      settings: { event_name: s.name, stage_layout: s.layout, stage_groups: s.groups, remote_ob: { enabled: s.remoteOB, mappings: [], source: "fixture" }, business_vlan: { enabled: s.vlans.length > 0, mappings: [], source: "fixture" } },
    },
    devices: devices.map(obs),
    links: links.map((l) => ({ offset_seconds: -60, source: "lldp", local_ref: l.a.ref, local_port: l.aPort, remote_chassis_id: mac(`chassis:${l.b.addr}`), remote_port: l.bPort, hold_seconds: 86400 })),
    runs: [{ source: "icmp", offset_seconds: -30, states: devices.map((d) => ({ category: "infra", ref: d.ref, state: offline.has(d.host) ? "down" : "up" })) }],
  };

  const config = (c: Json, env: Env) => {
    const ios = s.id === "pmgc" ? env.ios : env.iosSmall;
    c.basics = { ...(c.basics as Json), event_name: s.name };
    c.infra = {
      isp: {
        auto_discovery: false,
        discovery_targets: [],
        wan_keywords: [],
        lines: s.isps.map((l, i) => ({ name: l.name, metric_target: fw.addr, metric_ifindex: l.ifIndex, gateway: l.gw, role: l.role, order: i + 1 })),
        capacity: s.isps.map((l) => ({ isp: l.name, down_mbps: l.cap, up_mbps: Math.round(l.cap / 2), source: "contract" })),
      },
      firewall: { name: fw.host, vip: fw.addr, ha_mode: s.ha ? "active_standby" : "none", units: s.ha ? [{ name: `${ws.toUpperCase()}-FW-A`, address: `${p}.2` }, { name: `${ws.toUpperCase()}-FW-B`, address: `${p}.3` }] : [{ name: `${fw.host}-UNIT`, address: `${p}.2` }] },
      tunnels: s.remoteOB
        ? [
            { name: "Remote OB Shanghai", service: "remote_ob", target: fw.addr, interface: "tunnel1", configured_isp: s.isps[0]?.name ?? "", remote_target: "OB-Shanghai" },
            { name: "Remote OB Backup", service: "remote_ob", target: fw.addr, interface: "tunnel2", configured_isp: s.isps[1]?.name ?? "", remote_target: "OB-Backup" },
          ]
        : [],
      business_vlans: s.vlans.map(([name, vlan, purpose]) => ({ name, purpose, target: core.addr, vlan })),
      gateways: [
        { name: "Core GW", kind: "core", address: core.addr },
        { name: fw.host, kind: "firewall_vip", address: fw.addr },
        ...(s.ha ? [{ name: `${ws.toUpperCase()}-FW-A`, kind: "firewall_unit", address: `${p}.2` }, { name: `${ws.toUpperCase()}-FW-B`, kind: "firewall_unit", address: `${p}.3` }] : [{ name: `${fw.host}-UNIT`, kind: "firewall_unit", address: `${p}.2` }]),
        ...s.isps.map((l) => ({ name: `${l.name} GW`, kind: "isp_gateway", address: l.gw })),
        ...(s.remoteOB ? [{ name: "OB-Shanghai", kind: "remote", address: "198.51.100.20" }, { name: "OB-Backup", kind: "remote", address: "198.51.100.21" }] : []),
      ],
      resources: [core, ...dists, ...access].map((d) => ({ name: d.host, address: d.addr, vendor: "cisco" })),
      ...(wlc ? { wireless: { enabled: true, controller: wlc.addr, sites: ["default"], ap_ranges: [apRange], publish_targets: false } } : {}),
    };
    const monitor = (c.monitor ?? {}) as Json;
    c.monitor = {
      ...monitor,
      targets,
      custom: { enabled: customTargets.length > 0 },
      topology: { enabled: true },
      players: { enabled: true, layout: s.layout, team_order: s.groups.flat(), static: Object.entries(players).map(([k, ip]) => `${k}=${ip}`) },
    };
    c.bigscreen = { ...(c.bigscreen as Json), layout: s.layout, stage_groups: s.groups };
    const diag = (c.diagnostics ?? {}) as Json;
    c.diagnostics = {
      ...diag,
      dhcp:
        s.dhcp === "none"
          ? { kind: "" }
          : s.dhcp === "ssh"
            ? { kind: "cisco_ssh", address: "127.0.0.1", port: ios.ssh, username: IOS_USER, password: { $secret: { value: IOS_PASS } }, enable_password: { $secret: { value: IOS_ENABLE } }, ssh_host_key: ios.hostKey, refresh_seconds: 60 }
            : { kind: "cisco_telnet", address: "127.0.0.1", port: ios.telnet, username: IOS_USER, password: { $secret: { value: IOS_PASS } }, enable_password: { $secret: { value: IOS_ENABLE } }, refresh_seconds: 60 },
      iperf: s.iperf ? { enabled: true, allow_custom: false, allow_internal: true, servers: [{ label: "iPerf Hall", server: `${p}.62`, ports: "5201-5205" }] } : { enabled: false, servers: [] },
    };
  };

  return { id: ws, name: s.name, layout: s.layout, groups: s.groups, teams: s.teams, seats: s.seats, fixture, config, players, undiscovered: s.undiscovered, custom: customTargets };
}

export const LAYOUT_GROUPS: Record<string, number[][]> = {
  "match-5v5": [[1, 2]],
  "tournament-6": [[1, 2, 3], [4, 5, 6]],
  "tournament-64-2layer": [[9, 10, 11, 12, 13, 14, 15, 16], [1, 2, 3, 4, 5, 6, 7, 8]],
  "tournament-64-233": [[11, 12, 13, 14, 15, 16], [5, 6, 7, 8, 9, 10], [1, 2, 3, 4]],
  "tournament-64-332": [[13, 14, 15, 16], [7, 8, 9, 10, 11, 12], [1, 2, 3, 4, 5, 6]],
};

export function scenarios(): Scenario[] {
  const pmgc = build({
    id: "pmgc",
    name: "PMGC-scale Finals (synthetic)",
    layout: "tournament-64-233",
    groups: LAYOUT_GROUPS["tournament-64-233"] as number[][],
    teams: 16,
    seats: 4,
    net: 64,
    isps: [
      { name: "CT-1G", down: 620, up: 180, cap: 1000, role: "active", ifIndex: 11, gw: "203.0.113.1" },
      { name: "CU-1G", down: 410, up: 95, cap: 1000, role: "active", ifIndex: 12, gw: "203.0.113.65" },
      { name: "CM-500M", down: 120, up: 30, cap: 500, role: "standby", ifIndex: 13, gw: "203.0.113.129" },
    ],
    ha: true,
    dist: ["STAGE-A-3850", "STAGE-B-3850", "PROD-3850", "OB-3850"],
    access: ["PLAYER-SW-1", "PLAYER-SW-2", "PLAYER-SW-3", "PLAYER-SW-4", "PROD-SW-1", "PROD-SW-2", "BROADCAST-SW", "OFFICE-SW"],
    aps: 12,
    remoteOB: true,
    vlans: [["Players", 10, "player"], ["Production", 20, "production"], ["Broadcast", 21, "media"], ["Business", 40, "other"], ["Guest", 50, "other"]],
    servers: [["LOG-SRV", 60], ["DNS-NTP", 61], ["IPERF-HALL", 62]],
    playerProfiles: { "3-2": "slow", "5-1": "warn", "7-4": "lossy", "12-1": "down", "9-3": "warn" },
    undiscovered: ["15-3", "15-4"],
    offlineSwitches: [],
    dhcp: "ssh",
    iperf: true,
  });
  const cup5 = build({
    id: "cup5",
    name: "5v5 Studio Cup (synthetic)",
    layout: "match-5v5",
    groups: LAYOUT_GROUPS["match-5v5"] as number[][],
    teams: 2,
    seats: 5,
    net: 5,
    isps: [{ name: "CT-500M", down: 210, up: 60, cap: 500, role: "active", ifIndex: 11, gw: "203.0.113.193" }],
    ha: false,
    dist: [],
    access: ["STAGE-SW", "PROD-SW"],
    aps: 0,
    remoteOB: false,
    vlans: [],
    servers: [["OBS-PC", 60]],
    playerProfiles: { "2-4": "slow" },
    undiscovered: [],
    offlineSwitches: [],
    dhcp: "telnet",
    iperf: false,
  });
  const six = build({
    id: "six",
    name: "Six-team Invitational (synthetic)",
    layout: "tournament-6",
    groups: LAYOUT_GROUPS["tournament-6"] as number[][],
    teams: 6,
    seats: 3,
    net: 6,
    isps: [
      { name: "CT-1G", down: 380, up: 120, cap: 1000, role: "active", ifIndex: 11, gw: "198.51.100.1" },
      { name: "CU-500M", down: 0, up: 0, cap: 500, role: "standby", ifIndex: 12, gw: "198.51.100.65", down_state: true },
    ],
    ha: true,
    dist: ["STAGE-3850"],
    access: ["PLAYER-SW-1", "PLAYER-SW-2", "PROD-SW"],
    aps: 4,
    remoteOB: false,
    vlans: [["Players", 10, "player"], ["Production", 20, "production"]],
    servers: [["LOG-SRV", 60]],
    playerProfiles: { "4-2": "lossy", "6-3": "slow" },
    undiscovered: ["2-3"],
    offlineSwitches: ["PLAYER-SW-2"],
    dhcp: "none",
    iperf: false,
  });
  return [pmgc, cup5, six];
}
