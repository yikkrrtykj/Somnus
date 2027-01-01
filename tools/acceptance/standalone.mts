#!/usr/bin/env node
// Standalone blank-machine acceptance driver (E-R01). It talks only to the
// installed services on loopback and asserts real collection end to end:
// configuration transaction -> file_sd -> Prometheus/somnus-probe/SNMP Exporter
// -> the runtimes -> /live, history, SSE -> the browser.
//
//   node standalone.mts <phase>     phases: unconfigured | configure | verify | browser | probeless | remember | kept
//                                   | steady | compare | agreed | agreeing | somnus | somnus-force | exporter | reader | device-reads
//
// Environment (all loopback / local):
//   ACC_BASE           base URL                       (http://127.0.0.1:8088)
//   ACC_PROM           Prometheus base URL            (http://127.0.0.1:19090)
//   ACC_PASSWORD_FILE  admin password file (required)
//   ACC_WS             Workspace id                   (acc)
//   ACC_ETC            installed config directory     (/etc/somnus)
//   ACC_FW             simulated firewall (net-snmp snmpd, port 161)      (127.0.0.1)
//   ACC_FW_COMMUNITY   its SNMP community, typed into the configuration      (required)
//   ACC_CORE           simulated core switch (snmpsim stack fixture)      (127.0.0.12)
//   ACC_CORE_PORT      its SNMP port                                       (1161)
//   ACC_REPORT         JSON-lines evidence file (appended)
//   ACC_WEB            repository web/ directory (browser phase: Playwright)
//   ACC_SHOTS          optional screenshot directory (browser phase)
//
// Every check fails the process (exit 1) with the evidence it saw; nothing is
// retried beyond an explicit, bounded wait for data to arrive.

import { appendFileSync, readFileSync, writeFileSync, mkdirSync } from "node:fs";
import { createRequire } from "node:module";
import path from "node:path";

// What the APIs answer; the checks look at the fields they need.
type Json = any;
type Seen = { ok: boolean; evidence?: Json };

const env = (k: string, d: string) => process.env[k] ?? d;
const BASE = env("ACC_BASE", "http://127.0.0.1:8088");
const PROM = env("ACC_PROM", "http://127.0.0.1:19090");
const WS = env("ACC_WS", "acc");
const ETC = env("ACC_ETC", "/etc/somnus");
const FW = env("ACC_FW", "127.0.0.1");
const CORE = env("ACC_CORE", "127.0.0.12");
const CORE_PORT = Number(env("ACC_CORE_PORT", "1161"));
const REPORT = env("ACC_REPORT", "");
const PASSWORD = readFileSync(env("ACC_PASSWORD_FILE", "/nonexistent"), "utf8").trim();

// The simulated network. Seat .31/.32 answer ICMP on loopback; 192.0.2.99
// (TEST-NET-1) never answers: it must be reported down/unknown, never up.
const PLAYERS = { "1-1": "127.0.0.31", "1-2": "127.0.0.32" };
const ISP = "127.0.0.21";
const DOWN = "192.0.2.99";
const FW_UNIT = "127.0.0.2"; // configured physical unit of the single firewall (no agent)
const WAN_IFINDEX = 1; // lo on the simulated firewall: real kernel counters

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));
const now = () => new Date().toISOString();

function record(check: string, ok: boolean, evidence: Json) {
  const line = JSON.stringify({ at: now(), phase: PHASE, check, ok, evidence });
  console.log(`${ok ? "PASS" : "FAIL"} ${check} ${JSON.stringify(evidence).slice(0, 400)}`);
  if (REPORT) appendFileSync(REPORT, line + "\n");
  if (!ok) {
    process.exitCode = 1;
    throw new Error(`acceptance check failed: ${check}`);
  }
}

// waitFor polls fn until it returns a truthy value or the deadline passes;
// the last value/error is the evidence of a failure.
async function waitFor(check: string, fn: () => Promise<Seen>, timeoutMs: number, everyMs = 2000): Promise<Seen> {
  const deadline = Date.now() + timeoutMs;
  let last: Json;
  for (;;) {
    try {
      const v = await fn();
      if (v && v.ok) {
        record(check, true, v.evidence ?? {});
        return v;
      }
      last = v?.evidence ?? v;
    } catch (e) {
      last = String((e as Error)?.message ?? e);
    }
    if (Date.now() > deadline) {
      record(check, false, { waited_ms: timeoutMs, last });
    }
    await sleep(everyMs);
  }
}

let session: { cookie: string; csrf: string };
async function login() {
  const r = await fetch(`${BASE}/api/auth/login`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ username: "admin", password: PASSWORD }),
  });
  if (!r.ok) throw new Error(`login ${r.status}`);
  const cookie = (r.headers.get("set-cookie") ?? "").split(";")[0];
  const csrf = (await r.json()).data.csrf_token;
  session = { cookie, csrf };
}

async function call(method: string, p: string, body?: Json): Promise<Json> {
  if (!session) await login();
  const r = await fetch(BASE + p, {
    method,
    headers: { "Content-Type": "application/json", Accept: "application/json", Cookie: session.cookie, "X-CSRF-Token": session.csrf },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const t = await r.text();
  let j;
  try {
    j = JSON.parse(t);
  } catch {
    j = t;
  }
  if (!r.ok) throw new Error(`${method} ${p}: ${r.status} ${t.slice(0, 300)}`);
  return j?.data ?? j;
}

async function prom(query: string): Promise<Json> {
  const r = await fetch(`${PROM}/api/v1/query?query=${encodeURIComponent(query)}`);
  const j = await r.json();
  if (j.status !== "success") throw new Error(`prometheus ${query}: ${JSON.stringify(j).slice(0, 200)}`);
  return j.data;
}

// samples returns the raw sample timestamps (s) of one series over window.
async function sampleSpacing(selector: string, window: string): Promise<Json> {
  const d = await prom(`${selector}[${window}]`);
  if (d.result.length !== 1) return { n: 0, series: d.result.length };
  const ts = d.result[0].values.map((v) => Number(v[0]));
  const gaps = ts.slice(1).map((t, i) => t - ts[i]).sort((a, b) => a - b);
  const med = gaps.length ? gaps[Math.floor(gaps.length / 2)] : null;
  return { n: ts.length, median_s: med, max_s: gaps.length ? gaps[gaps.length - 1] : null, labels: d.result[0].metric };
}

const base = `/api/workspaces/${WS}/config`;

async function applyConfig(edit: (config: Json) => void, label: string) {
  const act = await call("GET", base);
  const cfg = structuredClone(act.config);
  edit(cfg);
  const d = await call("POST", `${base}/drafts`, { expected_version: 0, base_revision: act.revision.revision, body: cfg });
  const pf = await call("POST", `${base}/drafts/${d.id}/preflight`);
  record(`${label}.preflight`, pf.ok === true, { checks: pf.checks.filter((c) => c.status !== "pass") });
  const ap = await call("POST", `${base}/apply`, { draft_id: d.id, preflight_id: pf.id, expected_revision: act.revision.revision, request_key: `acc-${label}-${Date.now()}` });
  await waitFor(`${label}.apply`, async () => {
    const op = await call("GET", `${base}/operations/${ap.operation.id}`);
    if (op.state === "failed" || op.state === "recovered") return { ok: false, evidence: op };
    return { ok: op.state === "applied", evidence: { id: op.id, state: op.state, modules: op.modules, to_revision: op.to_revision } };
  }, 240_000, 1000);
}

// ---------------------------------------------------------------- phases

async function unconfigured() {
  // A fresh install has no Workspace, publishes no target and scrapes only
  // its own components: the product shows "not configured", not data.
  const wss = await call("GET", `/api/workspaces`);
  record("unconfigured.no_workspace", Array.isArray(wss) && wss.length === 0, { workspaces: wss });
  const t = await (await fetch(`${PROM}/api/v1/targets?state=active`)).json();
  const jobs = [...new Set<string>(t.data.activeTargets.map((x) => x.labels.job))].sort();
  record("unconfigured.only_self_scrapes", jobs.every((j) => ["prometheus", "somnus-probe", "blackbox-exporter", "snmp-exporter", "somnus-snmp"].includes(j)), { jobs });
  for (const p of ["/healthz", "/readyz"]) {
    const r = await fetch(BASE + p);
    record(`unconfigured${p}`, r.status === 200, { status: r.status });
  }
}

async function configure() {
  const created = await call("POST", `/api/workspaces`, { id: WS, name: "Acceptance" });
  record("configure.workspace_created", created.id === WS && created.lifecycle === "disabled", { id: created.id, lifecycle: created.lifecycle });
  await applyConfig((c) => {
    c.basics.event_name = "Standalone Acceptance";
    c.bigscreen = { ...c.bigscreen, layout: "match-5v5" };
    // B1 collection: the device identities Infra Ping and WAN bind to.
    c.collection = {
      allowed_cidrs: ["127.0.0.0/8"],
      credentials: {
        fw: { version: "2c", community: { $secret: { value: env("ACC_FW_COMMUNITY", "") } } },
        core: { version: "2c", community_file: `${ETC}/snmp/community-core` },
      },
      targets: [
        { address: FW, kind: "switch", role: "core", credential: "fw", capabilities: ["ifmib", "entity"], inventory_period: "1m" },
        { address: CORE, port: CORE_PORT, kind: "switch", role: "core", credential: "core", capabilities: ["ifmib", "entity", "lldp"], inventory_period: "1m" },
      ],
    };
    c.monitor = {
      targets: [
        { job: "infra-core-ping", address: CORE, name: "core-1" },
        { job: "infra-isp-ping", address: ISP, name: "ISP-A" },
        { job: "infra-fw-ping", address: FW, name: "fw" },
        { job: "infra-core-ping", address: DOWN, name: "core-down" },
      ],
      topology: { enabled: true },
      players: { enabled: true, layout: "match-5v5", static: Object.entries(PLAYERS).map(([s, ip]) => `${s}=${ip}`) },
    };
    c.infra = {
      isp: { lines: [{ name: "ISP-A", gateway: ISP, metric_target: FW, metric_ifindex: WAN_IFINDEX, role: "active" }] },
      // B2 HA model: the logical firewall is the VIP (the WAN lines are read
      // there and counted); a physical unit has its own address. The unit
      // address has no agent: only the VIP carries the WAN evidence.
      firewall: { name: "fw", vip: FW, ha_mode: "none", units: [{ name: "fw-a", address: FW_UNIT }] },
      gateways: [{ name: "core-gw", kind: "core", address: CORE }],
      tunnels: [],
      business_vlans: [],
      resources: [],
    };
  }, "configure.config");
  const lc = await call("GET", `/api/workspaces/${WS}/lifecycle`);
  const en = await call("POST", `/api/workspaces/${WS}/lifecycle/transitions`, { to: "active", expected_generation: lc.lifecycle.generation, reason: "standalone acceptance" });
  record("configure.workspace_enabled", en.state === "active", { state: en.state, generation: en.generation });
}

// remember turns the Feishu page on and keeps the whole configuration as the
// page reads it; kept finds every value of it again after an upgrade or a
// rollback (a newer release may have fields of its own beside them).
const KEPT = `${path.dirname(env("ACC_REPORT", "/tmp/report.jsonl"))}/config-kept.json`;
function lost(was, is, at = "") {
  if (Array.isArray(was)) {
    return Array.isArray(is) && is.length === was.length ? was.flatMap((x, i) => lost(x, is[i], `${at}/${i}`)) : [{ at, was, is }];
  }
  if (was && typeof was === "object") return Object.keys(was).flatMap((k) => lost(was[k], is?.[k], `${at}/${k}`));
  return was === is ? [] : [{ at, was, is }];
}
async function remember() {
  await applyConfig((c) => {
    c.notifications = { ...c.notifications, feishu: { ...(c.notifications?.feishu ?? {}), enabled: true, categories: ["infra", "isp_bandwidth"], webhook: { $secret: { value: "https://open.feishu.cn/open-apis/bot/v2/hook/EXAMPLE-ROBOT" } } } };
  }, "remember.feishu");
  const { config } = await call("GET", base);
  record("remember.config", config.notifications.feishu.enabled === true, { feishu: config.notifications.feishu });
  writeFileSync(KEPT, JSON.stringify(config));
}

async function kept() {
  const was = JSON.parse(readFileSync(KEPT, "utf8"));
  const { config } = await call("GET", base);
  const gone = lost(was, config);
  record("kept.configuration", gone.length === 0, { sections: Object.keys(config).length, feishu: config.notifications.feishu, lost: gone });
}

async function verify() {
  // 1. Targets published and scraped (file_sd).
  await waitFor("collect.prometheus_targets_up", async () => {
    const t = await (await fetch(`${PROM}/api/v1/targets?state=active`)).json();
    const ours = t.data.activeTargets.filter((x) => x.labels.workspace_id === WS);
    const byJob: Record<string, string[]> = {};
    for (const x of ours) (byJob[x.labels.job] ??= []).push(`${x.labels.instance}:${x.health}`);
    const need = ["infra-isp-ping", "infra-core-ping", "infra-fw-ping", "player-ping", "firewall-snmp"];
    const ok = need.every((j) => (byJob[j] ?? []).some((s) => s.endsWith(":up")));
    return { ok, evidence: byJob };
  }, 120_000);

  // 2. Real ICMP: reachable targets succeed, the unreachable one fails.
  await waitFor("collect.icmp", async () => {
    const d = await prom(`probe_success{workspace_id="${WS}"}`);
    const v = Object.fromEntries(d.result.map((r) => [`${r.metric.job}|${r.metric.instance}`, Number(r.value[1])]));
    const ok = v["infra-isp-ping|ISP-A"] === 1 && v["infra-core-ping|core-1"] === 1 && v[`player-ping|${PLAYERS["1-1"]}`] === 1 &&
      v[`player-ping|${PLAYERS["1-2"]}`] === 1 && v["infra-core-ping|core-down"] === 0;
    return { ok, evidence: v };
  }, 120_000);

  // 3. Real SNMP protocol scrape, whichever program reads: lo counters grow.
  await waitFor("collect.snmp_if_mib", async () => {
    // The VIP (simulated firewall) answers; the configured unit address has
    // no agent and must be scraped as down (a failed scrape is not data).
    const d = await prom(`rate(ifHCInOctets{job="firewall-snmp",workspace_id="${WS}",instance="${FW}",ifIndex="${WAN_IFINDEX}"}[1m])`);
    const up = await prom(`up{job="firewall-snmp",workspace_id="${WS}"}`);
    const byInst = Object.fromEntries(up.result.map((r) => [r.metric.instance, Number(r.value[1])]));
    const rate = d.result.length === 1 ? Number(d.result[0].value[1]) : null;
    const unitData = await prom(`count(ifHCInOctets{job="firewall-snmp",workspace_id="${WS}",instance="${FW_UNIT}"})`);
    const ok = byInst[FW] === 1 && byInst[FW_UNIT] === 0 && unitData.result.length === 0 && rate !== null && rate > 0;
    return { ok, evidence: { rate_bytes_s: rate, up: byInst, unit_series: unitData.result.length } };
  }, 180_000, 5000);

  // 4. Effective intervals from raw sample timestamps (not configuration):
  //    Players 2 s, ISP 1 s, Infra 2 s.
  for (const [check, sel, want] of [
    ["interval.player_2s", `probe_success{job="player-ping",instance="${PLAYERS["1-1"]}",workspace_id="${WS}"}`, 2],
    ["interval.isp_1s", `probe_success{job="infra-isp-ping",workspace_id="${WS}"}`, 1],
    ["interval.infra_2s", `probe_success{job="infra-core-ping",instance="core-1",workspace_id="${WS}"}`, 2],
  ] as [string, string, number][]) {
    await waitFor(check, async () => {
      const s = await sampleSpacing(sel, "40s");
      const ok = s.n >= Math.floor(30 / want) && Math.abs(s.median_s - want) <= 0.25 && s.max_s <= want * 2 + 0.5;
      return { ok, evidence: s };
    }, 120_000, 5000);
  }

  // 5. Device identities from real SNMP inventory (B1 collection).
  await waitFor("identity.devices_verified", async () => {
    const dv = await call("GET", `/api/workspaces/${WS}/devices`);
    const st = Object.fromEntries(dv.map((d) => [d.management_addresses.map((a) => a.address).join(","), d.identity_state]));
    return { ok: st[FW] === "verified" && st[CORE] === "verified", evidence: st };
  }, 300_000, 5000);

  // 6. The runtimes on real data (Ping, Players/tournament, Infra/WAN, topology).
  await waitFor("live.ping_groups", async () => {
    const live = await call("GET", `/api/workspaces/${WS}/live`);
    const p = live.domains.ping.body;
    const g = Object.fromEntries(p.groups.map((x) => [x.group, x]));
    const downSeen = p.anomalies.some((a) => a.name === "core-down");
    const ok = g.isp?.up === 1 && g.core?.up >= 1 && g.player?.up === 2 && downSeen && live.domains.ping.expired === false;
    return { ok, evidence: { groups: p.groups, anomalies: p.anomalies } };
  }, 180_000);

  await waitFor("live.players_real_rtt", async () => {
    const live = await call("GET", `/api/workspaces/${WS}/live`);
    const t = live.domains.tournament.body;
    const seat = t.teams.find((x) => x.team === 1).seats.find((s) => s.seat === 1);
    const pl = live.domains.players.body.teams[0].seats[0].entries[0];
    const ok = t.layout === "match-5v5" && seat.status === "online" && typeof seat.rtt_ms === "number" && seat.rtt_ms > 0 &&
      pl.address === PLAYERS["1-1"] && pl.ping_state === "up";
    return { ok, evidence: { layout: t.layout, seat, entry: { address: pl.address, ping_state: pl.ping_state, rtt_ms: pl.rtt_ms } } };
  }, 60_000);

  await waitFor("live.topology_real_devices", async () => {
    const live = await call("GET", `/api/workspaces/${WS}/live`);
    const n = live.domains.topology.body.nodes;
    return { ok: n.length >= 2 && n.some((x) => x.name === "synthetic-stack-1"), evidence: n.map((x) => `${x.name}:${x.identity_state}:${x.status}`) };
  }, 120_000);

  await waitFor("live.wan_rx_tx", async () => {
    const live = await call("GET", `/api/workspaces/${WS}/live`);
    const w = live.domains.event_wan.body;
    const l = w.lines.find((x) => x.name === "ISP-A");
    return { ok: !!l && l.state === "ok" && typeof l.rx_bps === "number" && l.rx_bps > 0 && typeof l.tx_bps === "number", evidence: { lines: w.lines.map(({ rx_trend, tx_trend, ...x }) => x), complete: w.complete } };
  }, 240_000, 5000);

  // 7. History from the real TSDB (Ping trend and WAN history).
  await waitFor("history.ping_trend", async () => {
    const live = await call("GET", `/api/workspaces/${WS}/live`);
    const want = { core: CORE, isp: ISP, player: PLAYERS["1-1"] };
    const ev: Json = {};
    let ok = true;
    for (const [what, addr] of Object.entries(want)) {
      const tgt = live.domains.ping.body.targets.find((t) => t.address === addr);
      if (!tgt) { ok = false; ev[what] = "no_target"; continue; }
      const h = await call("GET", `/api/workspaces/${WS}/ping/history?range=15m&target=${encodeURIComponent(tgt.key)}`);
      const series = h.series.find((x) => x.key === tgt.key);
      const pts = (series?.segments ?? []).flatMap((g) => g.points ?? []);
      const good = pts.filter((x) => x.valid && x.ok && typeof x.rtt_ms === "number" && x.rtt_ms > 0);
      ev[what] = { key: tgt.key, points: pts.length, ok_points: good.length, unattributed: series?.unattributed?.length ?? 0 };
      if (good.length < 5) ok = false;
    }
    return { ok, evidence: ev };
  }, 120_000, 5000);

  // 8. Live/SSE delivery: two or more snapshot frames on the stream.
  await waitFor("live.sse_frames", async () => {
    if (!session) await login();
    const ctl = new AbortController();
    const r = await fetch(`${BASE}/api/workspaces/${WS}/stream`, { headers: { Cookie: session.cookie, Accept: "text/event-stream" }, signal: ctl.signal });
    if (!r.ok) return { ok: false, evidence: { status: r.status } };
    const reader = r.body!.getReader();
    const dec = new TextDecoder();
    let buf = "";
    const started = Date.now();
    const events: Json[] = [];
    while (Date.now() - started < 8000 && events.length < 3) {
      const { value, done } = await reader.read();
      if (done) break;
      buf += dec.decode(value, { stream: true });
      for (let i; (i = buf.indexOf("\n\n")) >= 0; ) {
        const frame = buf.slice(0, i);
        buf = buf.slice(i + 2);
        const ev = /^event: (.*)$/m.exec(frame)?.[1] ?? "message";
        const id = /^id: (.*)$/m.exec(frame)?.[1];
        events.push({ ev, id, ms: Date.now() - started, bytes: frame.length });
      }
    }
    ctl.abort();
    return { ok: events.length >= 2 && events.some((e) => e.bytes > 200), evidence: events };
  }, 60_000);

  // 9. The Feishu page decides, and nobody ticked it: nothing was sent.
  const { status } = await call("GET", `/api/workspaces/${WS}/alerts`);
  record("safety.nothing_sent", status.sending === "on" && status.stats.sent === 0, { sending: status.sending, sent: status.stats.sent });
}

// The probe is stopped: what it asked is unknown, on the pages and in the
// alerts, and never down.
async function probeless() {
  const alerts = async () => (await call("GET", `/api/workspaces/${WS}/alerts`)).events ?? [];
  const before = new Set((await alerts()).map((e) => JSON.stringify([e.id, e.state])));
  await waitFor("probeless.unknown", async () => {
    const live = await call("GET", `/api/workspaces/${WS}/live`);
    const targets = live.domains.ping.body.targets.map((t) => `${t.key}:${t.state}`);
    const seat = live.domains.tournament.body.teams.find((x) => x.team === 1).seats.find((s) => s.seat === 1);
    const ok = targets.length > 0 && targets.every((t) => t.endsWith(":unknown")) && seat.status !== "offline" && seat.status !== "online";
    return { ok, evidence: { targets, seat: seat.status } };
  }, 60_000);
  // Longer than the ten seconds after which a device that is down is one.
  await sleep(20_000);
  const live = await call("GET", `/api/workspaces/${WS}/live`);
  const down = live.domains.ping.body.targets.filter((t) => t.state === "down");
  const raised = (await alerts()).filter((e) => !before.has(JSON.stringify([e.id, e.state])));
  record("probeless.no_alert", down.length === 0 && raised.length === 0, { down: down.map((t) => t.key), raised });
}

// For a minute on end nothing is unknown any more. In the first minutes of a new
// installation what discovery finds (lines, gateways) joins the configuration,
// and the domains it goes to publish anew, unknown for one refresh. From here
// on a component that is not well is a fault.
async function steady() {
  const began = Date.now();
  let since = 0;
  const seen: string[] = [];
  await waitFor("steady.all_components_well", async () => {
    const body = (await call("GET", `/api/workspaces/${WS}/live`)).domains.system_health?.body ?? {};
    const states = Object.entries(body.component_states ?? {}).map(([n, x]: [string, Json]) => `${n}:${x.state}`);
    const bad = states.filter((x) => !/:(ok|disabled)$/.test(x));
    for (const d of ["ping", "infra", "players"]) if (!body.domains?.[d]?.available || body.domains[d].expired) bad.push(`${d}:late`);
    const at = Math.round((Date.now() - began) / 1000);
    if (!states.length || bad.length) {
      since = 0;
      seen.push(`${at}s ${bad.join(",")}`);
    } else since ||= Date.now();
    return { ok: since > 0 && Date.now() - since >= 60_000, evidence: { components: states.length, not_well: seen.slice(-8), after_s: at } };
  }, 300_000);
}

// The two programs that read by SNMP: compared beside each other, changed
// over to somnus-snmp and back, with the series going on.
const READER = `/api/system/snmp-reader`;
const READER_PORT = { exporter: 19116, somnus: 19117 };

async function compare() {
  const s = await call("POST", `${READER}/comparison`, { running: true });
  record("reader.comparison_started", s.reader === "exporter" && s.comparison.running && s.programs.exporter && s.programs.somnus, { reader: s.reader, programs: s.programs });
}

async function agreed() {
  await waitFor("reader.agreed", async () => {
    const s = await call("GET", READER);
    const { devices, ...sum } = s.comparison ?? { devices: [] };
    const state = Object.fromEntries(devices.map((d) => [d.address, d.state]));
    // The firewall answers both programs; the unit and the gateway have no
    // agent on port 161 and answer neither.
    // What Somnus itself reads of the firewall is in it as well: far more
    // values than its metrics have.
    const ok = s.agreed && sum.verdict === "same" && sum.once === 0 && sum.missed === 0 && sum.values > 100 && state[FW] === "same" && state[FW_UNIT] === "silent" && state[CORE] === "silent";
    return { ok, evidence: { agreed: s.agreed, ...sum, state, details: devices.filter((d) => d.differences || d.why) } };
  }, 600_000, 5000);
}

// deviceReads waits until somnus-snmp, started again just now with everything
// else, was asked for what Somnus itself reads of the firewall and the core.
async function deviceReads() {
  await waitFor("reader.device_reads", async () => {
    const page = await (await fetch(`http://127.0.0.1:${READER_PORT.somnus}/metrics`)).text();
    const n = Number(/^somnus_snmp_device_reads_total (\d+)$/m.exec(page)?.[1] ?? 0);
    return { ok: n >= 2, evidence: { reads: n } };
  }, 60_000);
  await verify();
}

// routes: a target that has been steady has its normal route kept by the
// server itself, and one traced now is the same.
async function routes() {
  const url = `/api/workspaces/${WS}/diagnostics/route`;
  const isp = (await call("GET", url)).targets.find((t) => t.address === ISP);
  const view = async () => (await call("GET", `${url}?target=${encodeURIComponent(isp.key)}`)).target;
  await waitFor("routes.normal_kept", async () => {
    const v = await view();
    return { ok: v.auto && !v.stale && v.normals.length === 1, evidence: { runs: v.runs.length, normals: v.normals.map((n) => ({ at: n.at, line: n.line_state, hops: n.hops.length, rtt_ms: n.hops.at(-1).rtt_ms })) } };
  }, 300_000, 5000);
  await call("POST", url, { target: isp.key });
  const [run] = (await view()).runs;
  record("routes.same_as_normal", run.diff?.first === 0 && run.diff.slower === false, { at: run.at, hops: run.hops, diff: run.diff });
}

// The verdict takes up to ten minutes: some jobs are read that seldom. A short
// run asks for less: nothing that was read so far differs, and the firewall
// has been compared.
async function agreeing() {
  await waitFor("reader.nothing_differs", async () => {
    const { devices, ...sum } = (await call("GET", READER)).comparison ?? { devices: [] };
    const state = Object.fromEntries(devices.map((d) => [d.address, d.state]));
    const ok = ["waiting", "same"].includes(sum.verdict) && sum.once === 0 && sum.missed === 0 && sum.values > 100 && ["waiting", "same"].includes(state[FW]) && ["waiting", "silent"].includes(state[FW_UNIT]) && ["waiting", "silent"].includes(state[CORE]);
    return { ok, evidence: { ...sum, state, details: devices.filter((d) => d.differences || d.why) } };
  }, 60_000, 5000);
}

// readBy waits until Prometheus asks this program for every SNMP target and
// has its answers, and finds each series once.
type Reader = "exporter" | "somnus";
async function readBy(reader: Reader) {
  await waitFor(`reader.read_by_${reader}`, async () => {
    const t = await (await fetch(`${PROM}/api/v1/targets?state=active`)).json();
    const snmp = t.data.activeTargets.filter((x) => new URL(x.scrapeUrl).pathname === "/snmp");
    const ports = [...new Set(snmp.map((x) => Number(new URL(x.scrapeUrl).port)))];
    const fw = snmp.filter((x) => x.labels.instance === FW && x.labels.job === "firewall-snmp");
    const twice = await prom(`count by (job, ifIndex) (ifHCInOctets{workspace_id="${WS}"}) > 1`);
    const ok = snmp.length >= 4 && ports.length === 1 && ports[0] === READER_PORT[reader] && fw.length === 1 && fw[0].health === "up" && Date.parse(fw[0].lastScrape) > 0 && twice.result.length === 0;
    return { ok, evidence: { targets: snmp.length, ports, firewall: fw[0]?.health, error: fw[0]?.lastError, twice: twice.result.length } };
  }, 120_000);
}

const use = (reader: Reader, force: boolean) => async () => {
  const s = await call("PUT", READER, { reader, force });
  record(`reader.use_${reader}`, s.reader === reader && !s.partly, { reader: s.reader, since: s.since });
  await readBy(reader);
  // No gap: the ten second counters of the last minute are all there.
  await waitFor(`reader.no_gap_${reader}`, async () => {
    const s = await sampleSpacing(`ifHCInOctets{job="firewall-snmp",instance="${FW}",ifIndex="${WAN_IFINDEX}",workspace_id="${WS}"}`, "60s");
    return { ok: s.n >= 5 && s.max_s <= 20.5, evidence: s };
  }, 90_000, 5000);
};

// reader finds the program in use where it was left.
async function reader() {
  await readBy(env("ACC_READER", "exporter") as Reader);
}

async function browser() {
  const req = createRequire(path.join(env("ACC_WEB", "web"), "package.json"));
  const { chromium } = req("playwright");
  const shots = env("ACC_SHOTS", "");
  if (shots) mkdirSync(shots, { recursive: true });
  await login();
  const b = await chromium.launch();
  const page = await b.newPage({ viewport: { width: 1920, height: 1080 } });
  // HTTP failures are judged per request (url, status) against a short
  // allowlist; every other console error (CSP, script) fails the check.
  const errors: string[] = [];
  const http: Json[] = [];
  page.on("console", (m) => m.type() === "error" && !m.text().startsWith("Failed to load resource") && errors.push(m.text()));
  page.on("pageerror", (e) => errors.push(String(e)));
  page.on("response", (r) => {
    if (r.status() < 400) return;
    const u = new URL(r.url());
    // Expected: the session probe before sign-in, and the B3-R2-3 refusal of a
    // history batch holding an unattributable target (core-down and the
    // firewall unit without an agent: no device), which the UI then reads key
    // by key (only those two are refused alone).
    const allowed = (r.status() === 401 && u.pathname === `/api/auth/session`) ||
      (r.status() === 409 && u.pathname === `/api/workspaces/${WS}/ping/history` &&
        (u.searchParams.getAll("target").length > 1 || [`infra-core-ping|${DOWN}`, `infra-fw-unit-ping|${FW_UNIT}`].includes(u.searchParams.get("target") ?? "")));
    http.push({ status: r.status(), path: u.pathname, targets: u.searchParams.getAll("target"), allowed });
  });
  try {
    // Watching asks for no account, the configuration does.
    await page.goto(`${BASE}/#/admin`);
    await page.locator('input[name="username"]').fill("admin");
    await page.locator('input[name="password"]').fill(PASSWORD);
    await page.getByTestId("login-submit").click();
    await page.getByTestId("logout").waitFor({ timeout: 30_000 });
    await page.goto(`${BASE}/#/ping`);
    const card = page.getByTestId(`ping-card-infra-core-ping:${CORE}`);
    await card.waitFor({ timeout: 30_000 });
    await page.waitForFunction((sel) => document.querySelector(sel)?.getAttribute("data-reading") === "ok", `[data-testid="ping-card-infra-core-ping:${CORE}"]`, { timeout: 30_000 });
    record("browser.ping_card_live", true, { text: (await card.textContent())?.slice(0, 120) });
    // Trend charts carry real history for every attributable card, also
    // when one target of the same request batch is not attributable.
    const trendCards = [`infra-core-ping:${CORE}`, `infra-fw-ping:${FW}`, `infra-isp-ping:${ISP}`];
    await page.waitForFunction((ids) => ids.every((id) => Number(document.querySelector(`[data-testid="ping-card-${id}"]`)?.getAttribute("data-history-points") ?? 0) >= 5), trendCards, { timeout: 60_000 }).catch(() => {});
    const pts: Record<string, number> = {};
    for (const id of trendCards) pts[id] = Number(await page.getByTestId(`ping-card-${id}`).getAttribute("data-history-points"));
    const unavailable = await page.getByTestId("ping-history-unavailable").count();
    record("browser.ping_trend_history", unavailable === 0 && Object.values(pts).every((n) => n >= 5), { points: pts, history_unavailable_banner: unavailable });
    if (shots) await page.screenshot({ path: path.join(shots, "ping.png") });

    await page.goto(`${BASE}/#/event`);
    const ip = page.getByTestId("seat-1-1-ip");
    await ip.waitFor({ timeout: 30_000 });
    const ipText = await ip.textContent();
    record("browser.event_seat", (ipText ?? "").includes(PLAYERS["1-1"]), { text: ipText });
    if (shots) await page.screenshot({ path: path.join(shots, "event.png") });

    for (const v of ["infra", "topology"]) {
      await page.goto(`${BASE}/#/${v}`);
      await page.waitForFunction((sel) => document.querySelector(sel)?.getAttribute("data-status") === "valid", `[data-testid="view-${v}"]`, { timeout: 30_000 });
      record(`browser.view_${v}_valid`, true, {});
      if (shots) await page.screenshot({ path: path.join(shots, `${v}.png`) });
    }
    // The page of the two SNMP readers, where the release has one.
    await page.goto(`${BASE}/#/health`);
    await page.getByTestId("view-health").waitFor({ timeout: 30_000 });
    if ((await fetch(`${BASE}/api/system/snmp-reader`, { headers: { Cookie: session?.cookie ?? "" } })).status === 200) {
      await page.waitForFunction(() => document.querySelector('[data-testid="reader-now"]')?.textContent === "SNMP Exporter", undefined, { timeout: 30_000 });
      record("browser.snmp_reader", true, { text: await page.getByTestId("reader-body").textContent() });
    }
    if (shots) await page.screenshot({ path: path.join(shots, "health.png") });
    record("browser.no_console_errors", errors.length === 0 && http.every((h) => h.allowed), { errors, refused: http.filter((h) => !h.allowed), http });
  } finally {
    await b.close();
  }
}

const PHASE = process.argv[2];
const phases = { unconfigured, configure, verify, browser, probeless, remember, kept, steady, compare, agreed, agreeing, routes, reader, "device-reads": deviceReads,
  somnus: use("somnus", false), "somnus-force": use("somnus", true), exporter: use("exporter", false) };
if (!phases[PHASE]) {
  console.error(`usage: standalone.mts ${Object.keys(phases).join("|")}`);
  process.exit(2);
}
try {
  await phases[PHASE]();
} catch (e) {
  console.error(String((e as Error)?.stack ?? e));
  process.exitCode = 1;
}
