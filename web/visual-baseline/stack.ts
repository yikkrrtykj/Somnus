import { execFileSync, spawn, type ChildProcess } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { startFakeProm, registered, relabel } from "./fakeprom.ts";
import { scenarios, type Env, type Scenario } from "./scenarios.ts";

// Visual baseline only (Refs #191): starts the real monitor binary (with
// the embedded web/dist/app build) on a fresh SQLite database in VB_DIR,
// the synthetic Prometheus (fakeprom.ts) and two fake Cisco IOS switches
// (tools/v2/visual-baseline/fakeios), seeds three synthetic events through
// `monitor load-fixture` and applies their configurations through the real
// draft → pre-flight → Apply transaction. It keeps running until SIGTERM.
//
//   VB_DIR=/tmp/vb node --experimental-strip-types web/visual-baseline/stack.ts

export const PORT = 18291;
export const PROM_PORT = 18292;
export const BASE = `http://127.0.0.1:${PORT}`;
export const PASSWORD = "visual baseline horse battery";
export const USERS: [string, string, string][] = [
  ["admin", "admin", ""],
  ["oper", "operator", "pmgc"],
  ["referee", "viewer", "pmgc"],
];

const repo = resolve(fileURLToPath(new URL(".", import.meta.url)), "..", "..");
const dir = resolve(process.env.VB_DIR ?? join(repo, ".visual-baseline"));
const procs: ChildProcess[] = [];

function run(bin: string, args: string[], cfg: string, input?: string): string {
  return execFileSync(bin, [...args.slice(0, 1), "-config", cfg, ...args.slice(1)], { cwd: repo, input, encoding: "utf8", stdio: ["pipe", "pipe", "pipe"] });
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

export async function signIn(user = "admin"): Promise<Session> {
  const login = await fetch(`${BASE}/api/v2/auth/login`, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ username: user, password: PASSWORD }) });
  if (!login.ok) throw new Error(`login ${user}: ${login.status}`);
  const cookie = (login.headers.get("set-cookie") ?? "").split(";")[0] ?? "";
  const csrf = ((await login.json()) as { data: { csrf_token: string } }).data.csrf_token;
  return { cookie, csrf };
}

export async function applyConfig(sess: Session, ws: string, edit: (c: Json) => void): Promise<Json> {
  const path = `/api/v2/workspaces/${ws}/config`;
  const active = await call("GET", path, sess);
  const config = structuredClone(active.config) as Json;
  edit(config);
  const revision = (active.revision as { revision: number }).revision;
  const d = await call("POST", `${path}/drafts`, sess, { expected_version: 0, base_revision: revision, body: config });
  const pf = await call("POST", `${path}/drafts/${d.id as string}/preflight`, sess);
  if (!pf.ok) throw new Error(`${ws} pre-flight failed: ${JSON.stringify(pf).slice(0, 3000)}`);
  const applied = await call("POST", `${path}/apply`, sess, { draft_id: d.id, preflight_id: pf.id, expected_revision: revision, request_key: `vb-${Date.now()}-${Math.random()}` });
  const opId = (applied.operation as { id: string }).id;
  const deadline = Date.now() + 60_000;
  for (;;) {
    const op = await call("GET", `${path}/operations/${opId}`, sess);
    if (op.state === "applied") return op;
    if (op.state === "failed" || op.state === "recovered" || Date.now() > deadline) throw new Error(`${ws} apply: ${JSON.stringify(op).slice(0, 2000)}`);
    await new Promise((r) => setTimeout(r, 300));
  }
}

async function waitHTTP(url: string, ms = 30_000) {
  const deadline = Date.now() + ms;
  for (;;) {
    try {
      if ((await fetch(url)).ok) return;
    } catch {
      /* not yet */
    }
    if (Date.now() > deadline) throw new Error(`${url} did not start`);
    await new Promise((r) => setTimeout(r, 200));
  }
}

function startIOS(bin: string, name: string, ssh: number, telnet: number, players: number): string {
  const key = join(dir, `${name}.pub`);
  const p = spawn(bin, ["-ssh", `127.0.0.1:${ssh}`, "-telnet", `127.0.0.1:${telnet}`, "-players", String(players), "-hostkey-out", key], { stdio: ["ignore", "inherit", "inherit"] });
  procs.push(p);
  return key;
}

async function main() {
  mkdirSync(dir, { recursive: true });
  const all: Scenario[] = scenarios();
  await startFakeProm(PROM_PORT);
  console.log(`fake Prometheus: ${registered()} synthetic series`);

  const bin = join(dir, "monitor");
  const ios = join(dir, "fakeios");
  if (!process.env.VB_SKIP_BUILD || !existsSync(bin)) {
    execFileSync("go", ["build", "-o", bin, "./cmd/monitor"], { cwd: repo, stdio: "inherit" });
    execFileSync("go", ["build", "-o", ios, "./tools/v2/visual-baseline/fakeios"], { cwd: repo, stdio: "inherit" });
  }
  const largeKey = startIOS(ios, "ios-large", 18322, 18323, 64);
  const smallKey = startIOS(ios, "ios-small", 18324, 18325, 10);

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
      prometheus_url: `http://127.0.0.1:${PROM_PORT}`,
      infra_enabled: true,
      infra_file: join(dir, "infra.json"),
      monitor_enabled: true,
      monitor_file: join(dir, "monitor.json"),
      monitor_player_target_dir: join(targets, "players"),
      monitor_custom_target_dir: join(targets, "custom"),
    }),
  );
  const fresh = !existsSync(join(dir, "data"));
  if (fresh) {
    run(bin, ["migrate"], cfg);
    for (const s of all) {
      const f = join(dir, `fixture-${s.id}.json`);
      writeFileSync(f, JSON.stringify(s.fixture, null, 1));
      run(bin, ["load-fixture", "-file", f], cfg);
    }
    // An event that exists but has no configuration yet (未配置).
    const blank = join(dir, "fixture-blank.json");
    writeFileSync(blank, JSON.stringify({ quality: "synthetic", workspace: { id: "blank", name: "New Event (unconfigured)", settings: { event_name: "New Event (unconfigured)", stage_layout: "match-5v5", stage_groups: [[1, 2]] } }, devices: [], links: [], runs: [] }));
    run(bin, ["load-fixture", "-file", blank], cfg);
    for (const [name, role, ws] of USERS) {
      run(bin, ["user-create", "-username", name], cfg, PASSWORD + "\n");
      run(bin, ["user-grant", "-username", name, "-role", role, ...(ws ? ["-workspace", ws] : [])], cfg);
    }
    // One management address seen with two hostnames: an identity review
    // that is not confirmed (设备身份未确认).
    const now = Date.now();
    for (const [i, host] of ["PLAYER-SW-5", "PLAYER-SW-5-RMA"].entries()) {
      const f = join(dir, `obs-${i}.json`);
      writeFileSync(f, JSON.stringify({ workspace_id: "pmgc", collector: "visual-baseline", quality: "complete", observation: { observed_at: new Date(now - (2 - i) * 60_000).toISOString(), source: "snmp", management_address: "172.16.64.39", hostname: host, boot_epoch: `rma-${i}`, kind: "switch", role: "access" } }));
      run(bin, ["observe", "-file", f], cfg);
    }
  }
  const server = spawn(bin, ["serve", "-config", cfg], { cwd: repo, stdio: ["ignore", "inherit", "inherit"] });
  procs.push(server);
  await waitHTTP(`${BASE}/healthz`);
  for (let i = 0; i < 50 && !(existsSync(largeKey) && existsSync(smallKey)); i++) await new Promise((r) => setTimeout(r, 100));
  const env: Env = {
    ios: { ssh: 18322, telnet: 18323, hostKey: readFileSync(largeKey, "utf8").trim() },
    iosSmall: { ssh: 18324, telnet: 18325, hostKey: readFileSync(smallKey, "utf8").trim() },
  };
  // custom-ping ids assigned by the product, kept so a restart on the same
  // directory relabels the synthetic series the same way.
  const idsFile = join(dir, "custom-ids.json");
  const ids: [string, string, string][] = fresh || !existsSync(idsFile) ? [] : JSON.parse(readFileSync(idsFile, "utf8"));
  for (const [job, addr, id] of ids) relabel(job, addr, { instance: id, custom_id: id });
  if (fresh) {
    const sess = await signIn();
    for (const s of all) {
      await applyConfig(sess, s.id, (c) => s.config(c, env));
      console.log(`applied ${s.id}`);
      for (const t of s.custom) {
        const made = await call("POST", `/api/v2/workspaces/${s.id}/ping/custom`, sess, { name: t.name, group: "Server", kind: "ipv4", address: t.address, enabled: true });
        const id = String((made as { id?: string }).id ?? (made as { target?: { id?: string } }).target?.id ?? "");
        if (!id || relabel(t.job, t.address, { instance: id, custom_id: id }) === 0) throw new Error(`custom target ${t.name}: no id to relabel (${JSON.stringify(made)})`);
        ids.push([t.job, t.address, id]);
      }
    }
  }
  writeFileSync(idsFile, JSON.stringify(ids));
  writeFileSync(join(dir, "state.json"), JSON.stringify({ base: BASE, prom: `http://127.0.0.1:${PROM_PORT}`, password: PASSWORD, pid: process.pid, scenarios: all.map((s) => ({ id: s.id, name: s.name, layout: s.layout, teams: s.teams, seats: s.seats, players: s.players, undiscovered: s.undiscovered })) }, null, 1));
  console.log("visual-baseline stack ready");
}

function stop() {
  for (const p of procs) p.kill("SIGTERM");
  process.exit(0);
}
process.on("SIGTERM", stop);
process.on("SIGINT", stop);

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main().catch((e) => {
    console.error(e);
    stop();
  });
}
