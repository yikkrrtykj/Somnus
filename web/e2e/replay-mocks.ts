import type { BrowserContext, Route } from "@playwright/test";

// The answers behind the seat replay for one story: at T0 the phone at team 1,
// seat 2 lagged, because the cable of its port was bad for half a minute; ten
// minutes later the player had another phone. The server's own answer is
// tested in Go (internal/app/seatreplay_test.go). Made-up names and addresses.

export const T0 = Math.floor(Date.now() / 1000 / 3600) * 3600 - 5 * 3600 + 1200;
const FROM = T0 - 300;
const TO = T0 + 300;
const iso = (s: number) => new Date(s * 1000).toISOString().replace(".000Z", "Z");
const STAGE = "dev_5a5a5a5a5a5a5a5a5a5a5a01";
const FOH = "dev_f0f0f0f0f0f0f0f0f0f0f001";
const CORE = "dev_c0c0c0c0c0c0c0c0c0c0c001";
const FW = "dev_f1f1f1f1f1f1f1f1f1f1f101";
const PHONE = "10.10.100.23";
export const BAD: [number, number] = [T0 - 22, T0 + 6];

const figures = (rtt: number, loss = 0, max = rtt * 2.4) => ({ probes: 150, loss, rtt_ms: rtt, max_ms: max });
const ping = (key: string, every_s: number, rtt: number, over: object = {}) => ({ key, every_s, periods: [figures(rtt), figures(rtt * 1.1), figures(rtt)], bad_rtt: ["", "", ""], bad_loss: ["", "", ""], ...over });
const port = (device_id: string, port_id: string, name: string, more: object, mbps: [number, number], over: object = {}) => {
  const f = (k: number) => ({ up: true, in_bps: mbps[0] * k * 1e6, out_bps: mbps[1] * k * 1e6, errors: 0, discards: 0 });
  return { device_id, port_id, port: name, speed_mbps: 1000, every_s: 30, periods: [f(1), f(0.96), f(1.03)], bad: ["", "", ""], ...more, ...over };
};
const rate = (i: number, o: number) => ({ every_s: 10, periods: [0.97, 1.02, 1].map((k) => ({ in_bps: i * k * 1e6, out_bps: o * k * 1e6 })) });

const access = port(STAGE, "port_stage1_3", "GigabitEthernet1/0/3", { description: "team 1-2" }, [0.21, 1.4], {
  periods: [
    { up: true, in_bps: 0.21e6, out_bps: 1.4e6, errors: 4, discards: 0 },
    { up: true, in_bps: 0.11e6, out_bps: 0.6e6, errors: 128, discards: 0 },
    { up: true, in_bps: 0.2e6, out_bps: 1.5e6, errors: 0, discards: 0 },
  ],
  bad: ["", "critical", ""],
});

export const replay = {
  team: 1, seat: 2, at: iso(T0), from: iso(FROM), to: iso(TO), way: "then",
  device: { ip: PHONE, mac: "3c:52:82:1a:4f:23", network: "wired", from: iso(T0 - 1130), to: iso(T0 + 742) },
  devices: [
    { ip: "10.10.100.41", mac: "3c:52:82:1a:4f:41", network: "wired", from: iso(T0 + 1010), to: "" },
    { ip: PHONE, mac: "3c:52:82:1a:4f:23", network: "wired", from: iso(T0 - 1130), to: iso(T0 + 742) },
    { ip: PHONE, mac: "3c:52:82:1a:4f:23", network: "wired", from: iso(T0 - 3700), to: iso(T0 - 1560) },
  ],
  access,
  hops: [
    { id: "player", kind: "player", name: "", address: PHONE, ping: ping(`player-ping|${PHONE}`, 2, 4.2, { periods: [figures(4.2, 0.004, 21), figures(5.8, 0.38, 94), figures(4.4, 0, 18)], bad_loss: ["", "critical", ""] }) },
    { id: STAGE, kind: "switch", name: "stage1", address: "10.10.10.11", device_id: STAGE, ping: ping("infra-dist-ping|10.10.10.11", 2, 2.6), ports: [port(STAGE, "port_stage1_u1", "TenGigabitEthernet1/1/1", { peer: "FOH-24P", peer_port: "TenGigabitEthernet1/1/2", speed_mbps: 10000 }, [18, 96])] },
    { id: FOH, kind: "switch", name: "FOH-24P", address: "10.10.10.25", device_id: FOH, ping: ping("infra-dist-ping|10.10.10.25", 2, 2.1), ports: [port(FOH, "port_foh_u1", "TenGigabitEthernet1/1/1", { peer: "core-1", peer_port: "TenGigabitEthernet2/1/1", speed_mbps: 10000 }, [64, 412])] },
    { id: CORE, kind: "core", name: "core-1", address: "10.10.10.254", device_id: CORE, ping: ping("infra-core-ping|10.10.10.254", 2, 0.9) },
    { id: FW, kind: "firewall", name: "FW-1", address: "10.10.10.251", device_id: FW, active: true, ping: ping("infra-fw-unit-ping|10.10.10.251", 2, 0.7) },
    { id: "line|0", kind: "line", name: "电信-1000M", address: "203.0.113.1", ping: ping("infra-isp-ping|203.0.113.1", 1, 3.4), rate: rate(312, 41) },
    { id: "line|1", kind: "line", name: "联通-500M", address: "198.51.100.1", ping: ping("infra-isp-ping|198.51.100.1", 1, 4.8), rate: rate(121, 18) },
    { id: "server|0", kind: "server", name: "游戏服务器", address: "10.10.50.10", ping: ping("infra-srv-ping|10.10.50.10", 2, 1.2) },
  ],
  findings: [
    { hop: "player", kind: "lost", bad: "critical", from: iso(T0 - 14), to: iso(T0 - 6), value: 8 },
    { hop: "player", kind: "loss", bad: "critical", from: iso(BAD[0]), to: iso(BAD[1]), value: 0.38 },
    { hop: "", kind: "errors", bad: "critical", port: "GigabitEthernet1/0/3", from: iso(T0 - 30), to: iso(T0 + 30), value: 128 },
  ],
  events: [
    { at: iso(T0 + 214), at_kind: "received", precision_s: 1, kind: "port", source: "switch_log", subject: "stage1", device_id: STAGE, port: "GigabitEthernet1/0/14", to: "up" },
    { at: iso(T0 - 96), at_kind: "received", precision_s: 1, kind: "config_changed", source: "switch_log", subject: "FOH-24P", device_id: FOH, text: "console by admin" },
    { at: iso(T0 - 188), at_kind: "found", precision_s: 10, kind: "ap_channel", source: "controller", subject: "AP-Stage", from: "44", to: "149", text: "5" },
  ],
  logs: [
    { id: 902, received_at: iso(T0 + 214), source: "10.10.10.11", severity: 3, text: "%LINK-3-UPDOWN: Interface GigabitEthernet1/0/14, changed state to up" },
    { id: 871, received_at: iso(T0 - 3), source: "10.10.10.11", severity: 4, text: "%PHY-4-EXCESSIVE_ERRORS: Excessive FCS, data, or idle word errors found on interface Gi1/0/3" },
    { id: 860, received_at: iso(T0 - 96), source: "10.10.10.25", severity: 5, text: "%SYS-5-CONFIG_I: Configured from console by admin on vty0 (10.10.10.200)" },
  ],
  logs_more: false,
  missing: [] as string[],
};

const noise = (t: number) => ((Math.imul(t ^ 0x5bd1e995, 0x01000193) >>> 7) % 100) / 100;

function course(key: string, from: number, to: number) {
  const every = key.startsWith("infra-isp") ? 1 : 2;
  const base = replay.hops.find((h) => h.ping.key === key)?.ping.periods[0]?.rtt_ms ?? 3;
  const points = [];
  for (let t = Math.ceil(from / every) * every; t <= to; t += every) {
    const bad = key.startsWith("player") && t >= BAD[0] && t <= BAD[1];
    const lost = bad && ((t >= T0 - 14 && t <= T0 - 6) || noise(t) < 0.25);
    points.push({ at: iso(t), valid: true, ok: !lost, rtt_ms: lost ? null : base * (0.8 + 0.5 * noise(t)) + (bad ? 90 * noise(t + 1) : noise(t + 7) > 0.97 ? 14 : 0), loss: lost ? 1 : bad ? 0.2 : 0 });
  }
  return { start: iso(from), end: iso(to), series: [{ key, name: "", job: key.split("|")[0], group: "", segments: [{ generation: 0, address: "", from: iso(from), to: iso(to), mode: "raw", stats: { probes: points.length, failures: 0, loss: 0, rtt_avg_ms: base, rtt_p95_ms: base, rtt_max_ms: base, percentile_source: "raw" }, points }] }] };
}

function counters(url: URL) {
  const n = (k: string) => Date.parse(url.searchParams.get(k) ?? "") / 1000;
  const [from, to, step] = [n("start"), n("end"), Number(url.searchParams.get("step") ?? 30)];
  const bad = (t: number) => url.searchParams.get("port") === access.port_id && t >= T0 - 30 && t <= T0 + 30;
  const k = url.searchParams.get("port") === access.port_id ? 1 : 60;
  let errors = 12;
  const at: number[] = [];
  for (let t = from; t <= to; t += step) at.push(t);
  const count = new Map(at.map((t) => [t, (errors += bad(t) ? 43 : 0)]));
  const f: Record<string, (t: number) => number> = { in: (t) => k * 0.21e6 * (bad(t) ? 0.5 : 0.8 + 0.4 * noise(t)), out: (t) => k * 1.4e6 * (bad(t) ? 0.4 : 0.8 + 0.4 * noise(t + 3)), in_errors: (t) => count.get(t) ?? 0, out_errors: () => 0, in_discards: () => 0, out_discards: () => 0, status: () => 1, speed: () => 1000 };
  return { start: iso(from), end: iso(to), step_seconds: step, series: Object.entries(f).map(([name, v]) => ({ name, points: at.map((t) => ({ t: iso(t), v: v(t) })) })) };
}

// mockReplay answers what the page asks; asked are the replays it asked for.
export async function mockReplay(ctx: BrowserContext, answer: (q: URLSearchParams) => object = () => replay) {
  const asked: string[] = [];
  const on = (path: string, f: (u: URL) => unknown) => ctx.route((u) => new RegExp(`^/api/v2/workspaces/[^/]+${path}$`).test(u.pathname), (r: Route) => r.fulfill({ json: { data: f(new URL(r.request().url())) } }));
  await on("/seat-replay", (u) => {
    asked.push(u.search);
    return answer(u.searchParams);
  });
  await on("/ping/history", (u) => course(u.searchParams.get("target") ?? "", Date.parse(u.searchParams.get("start") ?? "") / 1000, Date.parse(u.searchParams.get("end") ?? "") / 1000));
  await on("/metrics/switch_port_history", counters);
  return asked;
}
