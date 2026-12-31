import { execFileSync, spawn, type ChildProcess } from "node:child_process";
import { randomBytes } from "node:crypto";
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { VB_PROM_PORT } from "./scenario-prom";

// RC.3 visual baseline (Issue #191): the real Go binary (cmd/monitor) with
// the embedded web/dist/app build and SQLite in a temporary directory, on
// ports of its own so it never collides with the product E2E (18191).
// Every scenario is applied through the real configuration transaction
// (draft → pre-flight → Apply); nothing in the product knows about it.

export const PORT = 18291;
export const BASE = `http://127.0.0.1:${PORT}`;
export const TELNET_PORT = 18293;
export const SSH_PORT = 18294;
export const SNMP_PORT = 18295;
export const PASSWORD = "vb correct horse battery";
export const USERS = { admin: "admin", oper: "operator", view: "viewer" } as const;
export const CISCO = { username: "admin", password: "vb-pw", enable: "vb-en" };

export const repo = resolve(fileURLToPath(new URL(".", import.meta.url)), "..", "..");

// The demo fixture with the firewall WAN interfaces added and every device
// observed an hour back, so the infra bindings cover the whole 15 minute
// trend window (B2-R01) and trends render full.
function vbFixture(): string {
  const f = JSON.parse(readFileSync(join(repo, "fixtures/v2/demo/workspace.json"), "utf8")) as {
    devices: { ref: string; offset_seconds: number; observation: Record<string, unknown> }[];
    links: { offset_seconds: number }[];
  };
  for (const d of f.devices) {
    d.offset_seconds = -3600;
    if (d.ref === "fw") {
      d.observation.interfaces = [
        { if_index: 3, name: "ethernet0/1", if_type: 6 },
        { if_index: 4, name: "ethernet0/2", if_type: 6 },
        // RC.4: up to five ISP lines.
        { if_index: 5, name: "ethernet0/3", if_type: 6 },
        { if_index: 6, name: "ethernet0/4", if_type: 6 },
        { if_index: 7, name: "ethernet0/5", if_type: 6 },
      ];
      d.observation.complete_interfaces = true;
    }
    // RC.4 I: the core is a two-member stack (ENTITY-MIB stack members).
    if (d.ref === "core") {
      d.observation.components = [
        { class: "stack_member", slot: "1", serial: "FOCDEMO0001", model: "C9300-48P", role: "active" },
        { class: "stack_member", slot: "2", serial: "FOCDEMO0011", model: "C9300-48P", role: "standby" },
      ];
      d.observation.complete_components = true;
      // The gateways of the business VLANs stand on the core.
      d.observation.interfaces = [
        ...(d.observation.interfaces as { name: string }[]).filter((i) => !/^Vlan/.test(i.name)),
        ...MANY_VLANS.map((v) => ({ if_index: v.vlan, name: `Vlan${v.vlan}`, if_type: 53 })),
      ];
    }
  }
  // The two HA units, so their sysHAStatus binds to a device (B2-R01).
  for (const [ref, addr, serial] of [["fw-a", "192.0.2.3", "HSVBUNIT0003"], ["fw-b", "192.0.2.4", "HSVBUNIT0004"]] as const)
    f.devices.push({ ref, offset_seconds: -3600, observation: { source: "fixture", management_address: addr, hostname: ref, vendor: "hillstone", serial, boot_epoch: "vb-boot-1", kind: "firewall", role: "firewall" } });
  for (const l of f.links) l.offset_seconds = -3500;
  return JSON.stringify(f);
}

export function startServer(): { procs: ChildProcess[]; dir: string; hostKey: string } {
  const dir = mkdtempSync(join(tmpdir(), "monitor-vb-"));
  const bin = process.env.VB_MONITOR_BIN ?? join(dir, "monitor");
  if (!process.env.VB_MONITOR_BIN) execFileSync("go", ["build", "-o", bin, "./cmd/monitor"], { cwd: repo, stdio: "inherit" });
  const cisco = join(dir, "fakecisco");
  execFileSync("go", ["build", "-o", cisco, "./tools/v2/visual-baseline/fakecisco"], { cwd: repo, stdio: "inherit" });
  // RC.4 R04: synthetic switches over SNMP (loopback agents) so the real
  // collector gathers LLDP, FDB and ARP evidence for the topology.
  const fakesnmp = join(dir, "fakesnmp");
  execFileSync("go", ["build", "-o", fakesnmp, "./tools/v2/visual-baseline/fakesnmp"], { cwd: repo, stdio: "inherit" });
  const community = randomBytes(9).toString("hex");
  const communityFile = join(dir, "snmp-community");
  writeFileSync(communityFile, community, { mode: 0o600 });
  writeFileSync(
    join(dir, "collection.json"),
    JSON.stringify({
      workspaces: [
        {
          workspace_id: "demo",
          allowed_cidrs: ["127.0.0.0/8"],
          credentials: { vb: { version: "2c", community_file: communityFile } },
          targets: [
            { address: "127.0.0.2", port: SNMP_PORT, kind: "switch", role: "access", credential: "vb", capabilities: ["ifmib", "lldp", "fdb", "arp"], arp_period: "60s", fdb_period: "60s" },
            { address: "127.0.0.3", port: SNMP_PORT, kind: "switch", role: "access", credential: "vb", capabilities: ["ifmib", "lldp", "fdb"], fdb_period: "60s" },
          ],
        },
      ],
    }),
  );
  const cfg = join(dir, "config.json");
  const targets = join(dir, "targets");
  mkdirSync(join(targets, "players"), { recursive: true });
  mkdirSync(join(targets, "custom"), { recursive: true });
  writeFileSync(join(dir, "infra.json"), JSON.stringify({ workspaces: [] }));
  writeFileSync(join(dir, "monitor.json"), JSON.stringify({ workspaces: {} }));
  writeFileSync(
    cfg,
    JSON.stringify({
      data_dir: join(dir, "data"),
      listen: `127.0.0.1:${PORT}`,
      log_level: "warn",
      prometheus_url: `http://127.0.0.1:${VB_PROM_PORT}`,
      infra_enabled: true,
      infra_file: join(dir, "infra.json"),
      monitor_enabled: true,
      monitor_file: join(dir, "monitor.json"),
      monitor_player_target_dir: join(targets, "players"),
      monitor_custom_target_dir: join(targets, "custom"),
      // Test harness only: the collection scope is the two loopback
      // synthetic agents above (127.0.0.2/3), nothing else is reachable.
      collection_enabled: true,
      notifications_enabled: false,
      syslog_listen: "off",
      collection_file: join(dir, "collection.json"),
    }),
  );
  const run = (args: string[], input?: string) =>
    execFileSync(bin, [args[0] ?? "", "-config", cfg, ...args.slice(1)], { cwd: repo, input, encoding: "utf8", stdio: ["pipe", "pipe", "pipe"] });
  run(["migrate"]);
  const fx = join(dir, "vb-fixture.json");
  writeFileSync(fx, vbFixture());
  run(["load-fixture", "-file", fx]);
  // A second, never configured Workspace: the unconfigured states.
  run(["workspace-create", "-workspace", "blank", "-name", "Unconfigured Workspace"]);
  for (const [name, role] of Object.entries(USERS)) {
    run(["user-create", "-username", name], PASSWORD + "\n");
    run(["user-grant", "-username", name, "-role", role, ...(role === "admin" ? [] : ["-workspace", "demo"])]);
    if (role !== "admin") run(["user-grant", "-username", name, "-role", role, "-workspace", "blank"]);
  }
  // A pending identity review: one address, two hostnames.
  const now = Date.now();
  for (const [i, host] of ["edge-vb", "edge-vb-b"].entries()) {
    const f = join(dir, `obs-${i}.json`);
    writeFileSync(f, JSON.stringify({ workspace_id: "demo", collector: "vb", quality: "complete",
      observation: { observed_at: new Date(now - (2 - i) * 60_000).toISOString(), source: "snmp", management_address: "192.0.2.199", hostname: host, boot_epoch: "b1", kind: "switch", role: "access" } }));
    run(["observe", "-file", f]);
  }
  const keyFile = join(dir, "cisco-hostkey.pub");
  const ciscoProc = spawn(cisco, ["-telnet", `127.0.0.1:${TELNET_PORT}`, "-ssh", `127.0.0.1:${SSH_PORT}`, "-hostkey-out", keyFile,
    "-fixtures", join(repo, "fixtures/v2/cisco")], { cwd: repo, stdio: ["ignore", "pipe", "inherit"] });
  const snmpProc = spawn(fakesnmp, ["-community", community, "-stack", `127.0.0.2:${SNMP_PORT}`, "-access", `127.0.0.3:${SNMP_PORT}`, "-fixtures", join(repo, "fixtures/v2/b1-snmp")], {
    cwd: repo,
    stdio: ["ignore", "pipe", "inherit"],
  });
  const proc = spawn(bin, ["serve", "-config", cfg], { cwd: repo, stdio: ["ignore", "inherit", "inherit"] });
  return { procs: [proc, ciscoProc, snmpProc], dir, hostKey: keyFile };
}

type Json = Record<string, unknown>;
export interface Session {
  cookie: string;
  csrf: string;
}

export async function call(method: string, path: string, sess: Session, body?: unknown): Promise<Json> {
  const r = await fetch(`${BASE}${path}`, {
    method,
    headers: { "Content-Type": "application/json", Accept: "application/json", Cookie: sess.cookie, "X-CSRF-Token": sess.csrf },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const j = (await r.json().catch(() => ({}))) as Json;
  if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${JSON.stringify(j)}`);
  return (j.data ?? {}) as Json;
}

export async function signIn(username = "admin"): Promise<Session> {
  const login = await fetch(`${BASE}/api/v2/auth/login`, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ username, password: PASSWORD }) });
  if (!login.ok) throw new Error(`login: ${login.status}`);
  const cookie = (login.headers.get("set-cookie") ?? "").split(";")[0] ?? "";
  const csrf = ((await login.json()) as { data: { csrf_token: string } }).data.csrf_token;
  return { cookie, csrf };
}

export type Config = Json & { bigscreen?: Json; monitor?: Json; diagnostics?: Json };

// applyConfig applies an edit of a Workspace configuration through the
// real transaction and waits for the operation to be applied.
export async function applyConfig(sess: Session, edit: (c: Config) => void, ws = "demo"): Promise<void> {
  const base = `/api/v2/workspaces/${ws}/config`;
  const active = await call("GET", base, sess);
  const config = structuredClone(active.config) as Config;
  edit(config);
  const revision = (active.revision as { revision: number }).revision;
  const d = await call("POST", `${base}/drafts`, sess, { expected_version: 0, base_revision: revision, body: config });
  const preflight = await call("POST", `${base}/drafts/${d.id as string}/preflight`, sess);
  if (!preflight.ok) throw new Error(`pre-flight failed: ${JSON.stringify(preflight)}`);
  const applied = await call("POST", `${base}/apply`, sess, { draft_id: d.id, preflight_id: preflight.id, expected_revision: revision, request_key: `vb-${Date.now()}-${Math.random()}` });
  const opId = (applied.operation as { id: string }).id;
  const deadline = Date.now() + 30_000;
  for (;;) {
    const op = await call("GET", `${base}/operations/${opId}`, sess);
    if (op.state === "applied") return;
    if (op.state === "failed" || op.state === "recovered" || Date.now() > deadline) throw new Error(`apply: ${JSON.stringify(op)}`);
    await new Promise((r) => setTimeout(r, 300));
  }
}

// Event scenarios: layout, team order and the seats with a discovered
// player (seat t-s is 10.99.t.s; scenario-prom gives each a state).
export interface Stage {
  id: string;
  layout: string;
  groups: number[][];
  teamSize: number;
  // Seats without a discovered player (never ready).
  missing: string[];
}

export const STAGES: Stage[] = [
  { id: "large-64", layout: "tournament-64-233", groups: [[11, 12, 13, 14, 15, 16], [5, 6, 7, 8, 9, 10], [1, 2, 3, 4]], teamSize: 4, missing: ["16-3", "16-4", "9-2"] },
  { id: "large-64-2layer", layout: "tournament-64-2layer", groups: [[9, 10, 11, 12, 13, 14, 15, 16], [1, 2, 3, 4, 5, 6, 7, 8]], teamSize: 4, missing: ["16-3", "16-4", "9-2"] },
  { id: "large-64-332", layout: "tournament-64-332", groups: [[13, 14, 15, 16], [7, 8, 9, 10, 11, 12], [1, 2, 3, 4, 5, 6]], teamSize: 4, missing: ["16-3", "16-4", "9-2"] },
  { id: "match-5v5", layout: "match-5v5", groups: [[1, 2]], teamSize: 5, missing: ["2-5"] },
  { id: "tournament-6", layout: "tournament-6", groups: [[1, 2, 3], [4, 5, 6]], teamSize: 3, missing: ["6-3"] },
];

export function seats(stage: Stage): string[] {
  const out: string[] = [];
  for (const team of stage.groups.flat()) for (let s = 1; s <= stage.teamSize; s++) if (!stage.missing.includes(`${team}-${s}`)) out.push(`${team}-${s}=10.99.${team}.${s}`);
  return out;
}

export const DEVICE_TARGETS = [
  { job: "infra-core-ping", address: "192.0.2.1", name: "core-1" },
  { job: "infra-fw-ping", address: "192.0.2.2", name: "fw-1" },
  { job: "infra-fw-ping", address: "192.0.2.3", name: "fw-a" },
  { job: "infra-fw-ping", address: "192.0.2.4", name: "fw-b" },
  { job: "infra-dist-ping", address: "192.0.2.45", name: "stage-a" },
  { job: "infra-dist-ping", address: "192.0.2.46", name: "stage-b" },
  { job: "infra-isp-ping", address: "203.0.113.1", name: "ISP-A" },
  { job: "infra-isp-ping", address: "203.0.113.9", name: "ISP-B" },
  { job: "infra-srv-ping", address: "192.0.2.60", name: "log-server" },
];

export const BUSINESS_VLANS = [
  { name: "选手", purpose: "player", target: "192.0.2.1", vlan: 10 },
  { name: "制作", purpose: "production", target: "192.0.2.1", vlan: 20 },
  { name: "OB", purpose: "ob", target: "192.0.2.1", vlan: 30 },
  { name: "媒体", purpose: "media", target: "192.0.2.1", vlan: 40 },
];
// More of them, for the layout by number.
export const MANY_VLANS = [
  ...BUSINESS_VLANS,
  ...["裁判", "解说", "直播推流", "回放", "灯光", "音频", "大屏", "嘉宾", "票务", "安保", "办公", "访客 WiFi", "赞助商", "化妆间", "仓库", "餐饮", "打印", "监控", "运维", "备用"].map((name, i) => ({ name, purpose: "other", target: "192.0.2.1", vlan: 50 + 10 * i })),
];

export const INFRA = {
  isp: {
    lines: [
      { name: "ISP-A", metric_target: "192.0.2.2", metric_ifindex: 3, gateway: "203.0.113.1", role: "active" },
      { name: "ISP-B", metric_target: "192.0.2.2", metric_ifindex: 4, gateway: "203.0.113.9", role: "standby" },
    ],
    capacity: [
      { isp: "ISP-A", down_mbps: 1000, up_mbps: 500, source: "contract" },
      { isp: "ISP-B", down_mbps: 500, up_mbps: 100, source: "contract" },
    ],
  },
  firewall: { name: "fw", vip: "192.0.2.2", ha_mode: "active_standby", units: [{ name: "fw-a", address: "192.0.2.3" }, { name: "fw-b", address: "192.0.2.4" }] },
  tunnels: [],
  business_vlans: [],
  gateways: [
    { name: "core-gw", kind: "core", address: "192.0.2.1" },
    { name: "isp-a-gw", kind: "isp_gateway", address: "203.0.113.1" },
    { name: "isp-b-gw", kind: "isp_gateway", address: "203.0.113.9" },
  ],
  icmp: { loss_pct: 5, rtt_ms: 50 },
  resources: [
    { name: "core-1", address: "192.0.2.1", vendor: "cisco" },
    { name: "stage-a", address: "192.0.2.45", vendor: "cisco" },
    { name: "fw-1", address: "192.0.2.2", vendor: "hillstone" },
  ],
};

export async function applyStage(sess: Session, stage: Stage): Promise<void> {
  await applyConfig(sess, (c) => {
    c.bigscreen = { ...(c.bigscreen ?? {}), layout: stage.layout, stage_groups: stage.groups };
    c.infra = INFRA;
    c.monitor = {
      ...(c.monitor ?? {}),
      targets: DEVICE_TARGETS,
      topology: { enabled: true },
      players: { enabled: true, layout: stage.layout, team_order: stage.groups.flat(), static: seats(stage) },
    };
  });
}

export type DhcpKind = "disabled" | "cisco_telnet" | "cisco_ssh";

// username: "admin+<fault>" selects a fault of the simulated switch (RC.4 R02).
export async function applyDhcp(sess: Session, kind: DhcpKind, hostKey?: string, username: string = CISCO.username): Promise<void> {
  await applyConfig(sess, (c) => {
    const diag = (c.diagnostics ?? {}) as Json;
    if (kind === "disabled") diag.dhcp = { kind: "" };
    else
      diag.dhcp = {
        kind,
        address: "127.0.0.1",
        port: kind === "cisco_ssh" ? SSH_PORT : TELNET_PORT,
        username,
        password: { $secret: { value: CISCO.password } },
        enable_password: { $secret: { value: CISCO.enable } },
        ...(kind === "cisco_ssh" && hostKey ? { ssh_host_key: hostKey } : {}),
      };
    c.diagnostics = diag;
  });
}

// The outside address of each line, and three DNS servers added on the Ping
// page with the first one on the infrastructure screen; they stay for the
// tests after it.
export async function applyWayOut(sess: Session): Promise<void> {
  await applyConfig(sess, (c) => {
    const infra = structuredClone(c.infra ?? {}) as { isp: { lines: Json[] } };
    infra.isp.lines.forEach((l, i) => (l.wan_ip = ["203.0.113.2", "203.0.113.10"][i]));
    c.infra = infra;
  });
  for (const addr of ["8.8.8.8", "1.1.1.1", "9.9.9.9"]) {
    const t = await call("POST", "/api/v2/workspaces/demo/ping/custom", sess, { name: `DNS ${addr}`, group: "Other", kind: "ipv4", address: addr, wall: addr === "8.8.8.8" }).catch((e: Error) => {
      if (e.message.includes("custom_ping_duplicate_target")) return null;
      throw e;
    });
    if (!t) continue;
    await fetch(`http://127.0.0.1:${VB_PROM_PORT}/__vb/custom`, { method: "POST", body: JSON.stringify({ addr, id: t.id }) });
  }
}
