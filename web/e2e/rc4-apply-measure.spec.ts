import { createHash } from "node:crypto";
import { spawn } from "node:child_process";
import { existsSync, readFileSync, readdirSync, statSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { expect, test, type Browser, type Page } from "@playwright/test";
import { STATE } from "./global-setup";
import { BASE, PASSWORD } from "./server";
import { INFRA, call, draft, signInAdmin, type Session } from "./monitor";

// RC.4 H5: configuration takes effect fast and only where it must. Each
// scenario runs against the real binary and records what happened: API
// time, time until the operation is applied, time until an open event page
// and a Kiosk show it, the modules, the server PID, the player target files,
// SSE reconnects, the players' published generation and sample continuity,
// and another Workspace. The measurements go to RC4_MEASURE (JSON lines)
// when set. Runs last among the RC.4 specs: it restarts the server once.

const OUT = process.env.RC4_MEASURE;
const API = "/api/v2/workspaces/demo/config";
type Row = Record<string, unknown>;
const rows: Row[] = [];

function server(): { pid: number; dir: string } {
  return JSON.parse(readFileSync(STATE, "utf8")) as { pid: number; dir: string };
}
function alive(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}
// Content digest of every published player target file.
function targets(): string {
  const dir = join(server().dir, "targets", "players");
  if (!existsSync(dir)) return "none";
  const h = createHash("sha256");
  // Only the published files: a dot file is the binary's write in flight
  // (tmp + rename), and one renamed away between the listing and the read
  // is not a target file either.
  for (const f of readdirSync(dir).sort()) {
    if (f.startsWith(".")) continue;
    const p = join(dir, f);
    try {
      if (statSync(p).isFile()) h.update(f).update(readFileSync(p));
    } catch (e) {
      if ((e as NodeJS.ErrnoException).code !== "ENOENT") throw e;
    }
  }
  return h.digest("hex").slice(0, 16);
}
async function liveDomain(sess: Session, d: string): Promise<{ version: number; config_generation: number; computed_at: string }> {
  const l = await call("GET", "/api/v2/workspaces/demo/live", sess);
  return (l.domains as Record<string, { version: number; config_generation: number; computed_at: string }>)[d] ?? { version: 0, config_generation: 0, computed_at: "" };
}
async function waitOp(sess: Session, id: string): Promise<{ state: string; modules: string[]; ms: number }> {
  const t0 = Date.now();
  for (;;) {
    const op = await call("GET", `${API}/operations/${id}`, sess);
    if (["applied", "failed", "recovered", "recovery_failed"].includes(op.state as string)) return { state: op.state as string, modules: op.modules as string[], ms: Date.now() - t0 };
    if (Date.now() - t0 > 60_000) throw new Error(`operation ${id} still ${op.state as string}`);
    await new Promise((r) => setTimeout(r, 100));
  }
}
async function display(sess: Session, change: Row): Promise<{ status: number; body: Row; ms: number }> {
  const active = await call("GET", API, sess);
  const t0 = Date.now();
  const r = await fetch(`${BASE}${API}/display`, {
    method: "POST",
    headers: { "Content-Type": "application/json", Cookie: sess.cookie, "X-CSRF-Token": sess.csrf },
    body: JSON.stringify({ expected_revision: (active.revision as { revision: number }).revision, request_key: `m-${Date.now()}-${Math.random()}`, ...change }),
  });
  const j = (await r.json()) as { data?: Row; error?: Row };
  return { status: r.status, body: j.data ?? j.error ?? {}, ms: Date.now() - t0 };
}
async function apply(sess: Session, edit: Parameters<typeof draft>[1]): Promise<{ apiMs: number; opId: string }> {
  const t0 = Date.now();
  const { draftId, preflight, revision } = await draft(sess, edit);
  if (!preflight.ok) throw new Error(`pre-flight: ${JSON.stringify(preflight)}`);
  const res = await call("POST", `${API}/apply`, sess, { draft_id: draftId, preflight_id: preflight.id, expected_revision: revision, request_key: `m-${Date.now()}` });
  return { apiMs: Date.now() - t0, opId: (res.operation as { id: string }).id };
}

// A screen that counts its event-stream connections and errors.
async function screen(browser: Browser, url: string, user?: string): Promise<Page> {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1920, height: 1080 } });
  await ctx.addInitScript(() => {
    const W = window as unknown as { EventSource: typeof EventSource; __es: { open: number; error: number } };
    const Orig = W.EventSource;
    W.__es = { open: 0, error: 0 };
    W.EventSource = class extends Orig {
      constructor(u: string | URL, i?: EventSourceInit) {
        super(u, i);
        W.__es.open++;
        this.addEventListener("error", () => W.__es.error++);
      }
    } as typeof EventSource;
  });
  const p = await ctx.newPage();
  if (user) {
    await p.goto("/#/infra");
    await p.locator('input[name="username"]').fill(user);
    await p.locator('input[name="password"]').fill(PASSWORD);
    await p.getByTestId("login-submit").click();
    await expect(p.getByTestId("language-select")).toBeVisible();
  }
  await p.goto(url);
  await expect(p.getByTestId("tournament-screen")).toBeVisible({ timeout: 30_000 });
  return p;
}
const es = (p: Page) => p.evaluate(() => (window as unknown as { __es: { open: number; error: number } }).__es);
async function until(p: Page, check: () => Promise<boolean>, timeout = 15_000): Promise<number> {
  const t0 = Date.now();
  while (!(await check())) {
    if (Date.now() - t0 > timeout) return -1;
    await p.waitForTimeout(50);
  }
  return Date.now() - t0;
}

test.describe.configure({ mode: "serial" });
test.setTimeout(480_000);

test("RC.4 H5: twelve configuration changes, measured on the real binary", async ({ browser }) => {
  const sess = await signInAdmin();
  // Another Workspace: its configuration must never move.
  await fetch(`${BASE}/api/v2/workspaces`, {
    method: "POST",
    headers: { "Content-Type": "application/json", Cookie: sess.cookie, "X-CSRF-Token": sess.csrf },
    body: JSON.stringify({ id: "other", name: "Other event" }),
  });
  const otherRev = async () => ((await call("GET", "/api/v2/workspaces/other/config", sess).catch(() => ({ revision: { revision: -1 } }))).revision as { revision: number }).revision;
  const other0 = await otherRev();

  const admin = await screen(browser, "/#/event", "admin");
  const issued = await call("POST", "/api/v2/workspaces/demo/kiosk-credentials", sess, { ttl_seconds: 3600 });
  const kiosk = await screen(browser, `/#kiosk=${issued.token as string}`);
  const title = (p: Page) => p.getByTestId("screen-title").innerText({ timeout: 1000 }).catch(() => "");
  const teamTitle = (p: Page, n: number) => p.getByTestId(`team-${n}-name`).innerText({ timeout: 1000 }).catch(() => "");
  const layoutOf = (p: Page) => p.getByTestId("tournament-screen").getAttribute("data-layout");

  const measure = async (name: string, level: string, run: () => Promise<Row>, shows?: (p: Page) => Promise<boolean>) => {
    const pid0 = server().pid;
    const files0 = targets();
    const t0p = await liveDomain(sess, "tournament");
    const es0 = [await es(admin), await es(kiosk)];
    const t0 = Date.now();
    const r = await run();
    const [adminMs, kioskMs] = shows ? await Promise.all([until(admin, () => shows(admin)), until(kiosk, () => shows(kiosk))]) : [null, null];
    await admin.waitForTimeout(2500); // one more player cycle after the change
    const t1p = await liveDomain(sess, "tournament");
    const es1 = [await es(admin), await es(kiosk)];
    const row: Row = {
      scenario: name,
      level,
      ...r,
      screen_ms: adminMs,
      kiosk_ms: kioskMs,
      total_ms: Date.now() - t0,
      pid_same: server().pid === pid0 && alive(pid0),
      target_files_changed: targets() !== files0,
      players_generation: `${t0p.config_generation}→${t1p.config_generation}`,
      players_sampling_continued: t1p.version > t0p.version && t1p.computed_at > t0p.computed_at,
      sse_reconnects: es1[0].open - es0[0].open + (es1[1].open - es0[1].open),
      sse_errors: es1[0].error - es0[0].error + (es1[1].error - es0[1].error),
      other_workspace_revision_same: (await otherRev()) === other0,
    };
    rows.push(row);
    console.log("RC4-H5", JSON.stringify(row));
    return row;
  };
  const viaDisplay = async (change: Row) => {
    const d = await display(sess, change);
    expect(d.status, JSON.stringify(d.body)).toBeLessThan(300);
    const op = d.body.operation as { id: string } | null;
    const w = op ? await waitOp(sess, op.id) : { state: "no change", modules: [], ms: 0 };
    return { api_ms: d.ms, applied_ms: w.ms, state: w.state, modules: w.modules.join("+"), server_level: d.body.level };
  };

  const layout = await layoutOf(admin);
  const firstTeam = Number(await admin.locator("[data-team]").first().getAttribute("data-team"));

  // 1. One team name.
  let r = await measure("1 单个战队名称", "L1", () => viaDisplay({ team_names: { [String(firstTeam)]: "测量战队" } }), async (p) => (await teamTitle(p, firstTeam)) === "测量战队");
  expect(r.target_files_changed).toBe(false);
  // 2. Sixteen names at once.
  const sixteen = Object.fromEntries(Array.from({ length: 16 }, (_, i) => [String(i + 1), `战队 ${i + 1}`]));
  r = await measure("2 批量 16 队名称", "L1", () => viaDisplay({ team_names: sixteen }), async (p) => (await teamTitle(p, firstTeam)) === `战队 ${firstTeam}`);
  expect(r.target_files_changed).toBe(false);
  // 3. Clear them all.
  r = await measure("3 清空全部名称", "L1", () => viaDisplay({ team_names: {} }), async (p) => /TEAM/i.test(await teamTitle(p, firstTeam)));
  expect(r.target_files_changed).toBe(false);
  // 4. Event name (Workspace name).
  const ws = await call("GET", "/api/v2/workspaces/demo", sess);
  const before = (ws.workspace as { name: string }).name;
  r = await measure("4 赛事名称", "L1", async () => {
    const t0 = Date.now();
    await call("PATCH", "/api/v2/workspaces/demo", sess, { expected_generation: (ws.workspace as { lifecycle_generation: number }).lifecycle_generation, name: "测量赛事" });
    return { api_ms: Date.now() - t0, state: "committed", modules: "workspace" };
  }, async (p) => (await title(p)) === "测量赛事");
  expect(r.target_files_changed).toBe(false);
  // 5. Positions within the applied layout.
  const groups = (await call("GET", "/api/v2/workspaces/demo", sess)).stage_groups as number[][];
  const swapped = groups.map((row, i) => (i === 0 ? [...row].reverse() : row));
  r = await measure("5 单纯大屏排列", "L1", () => viaDisplay({ stage_groups: swapped }), async (p) => Number(await p.getByTestId("screen-row-0").locator("[data-team]").first().getAttribute("data-team")) === swapped[0]?.[0]);
  expect(r.target_files_changed).toBe(false);
  expect(String(r.players_generation).split("→")[0]).toBe(String(r.players_generation).split("→")[1]);
  // 6. A layout change is a runtime change (draft, pre-flight, apply).
  const other = layout === "match-5v5" ? "tournament-6" : "match-5v5";
  const otherGroups = other === "match-5v5" ? [[1, 2]] : [[1, 2, 3], [4, 5, 6]];
  r = await measure("6 赛事布局改变", "L2", async () => {
    const a = await apply(sess, (c) => {
      c.bigscreen = { ...(c.bigscreen ?? {}), layout: other, stage_groups: otherGroups };
      c.monitor = { ...(c.monitor ?? {}), players: { ...(c.monitor?.players ?? {}), layout: other, team_order: otherGroups.flat() } };
    });
    const w = await waitOp(sess, a.opId);
    return { api_ms: a.apiMs, applied_ms: w.ms, state: w.state, modules: w.modules.join("+") };
  }, async (p) => (await layoutOf(p)) === other);
  // 7. Add a game server; 8. delete it; 9. change an ISP line.
  const infraEdit = (gateways: unknown[], isp = INFRA.isp) => async () => {
    const a = await apply(sess, (c) => {
      c.infra = { ...INFRA, isp, gateways };
    });
    const w = await waitOp(sess, a.opId);
    return { api_ms: a.apiMs, applied_ms: w.ms, state: w.state, modules: w.modules.join("+") };
  };
  r = await measure("7 添加服务器 IP", "L2", infraEdit([...INFRA.gateways, { name: "GS-M", kind: "server", address: "198.51.100.77" }]), async (p) => (await p.getByTestId("screen-servers").count()) > 0 && (await p.getByTestId("screen-servers").innerText()).includes("GS-M"));
  expect(r.target_files_changed).toBe(false); // infra probes are not player targets
  r = await measure("8 删除服务器 IP", "L2", infraEdit([...INFRA.gateways]), async (p) => !(await p.getByTestId("screen-band").innerText()).includes("GS-M"));
  r = await measure("9 修改 ISP 配置", "L2", infraEdit([...INFRA.gateways], { lines: [{ ...INFRA.isp.lines[0], name: "ISP-A" }, { name: "ISP-B2", role: "standby" }] } as typeof INFRA.isp), async (p) => (await p.getByTestId("screen-band").innerText()).includes("ISP-B2"));
  await infraEdit([...INFRA.gateways])();

  // 10. Concurrent and repeated submissions: one wins, the other is
  // refused (stale revision or operation in progress); a repeated request
  // key returns the same operation.
  const conc = await measure("10 连续及并发提交", "L1", async () => {
    const active = await call("GET", API, sess);
    const rev = (active.revision as { revision: number }).revision;
    const post = (key: string, name: string) =>
      fetch(`${BASE}${API}/display`, {
        method: "POST",
        headers: { "Content-Type": "application/json", Cookie: sess.cookie, "X-CSRF-Token": sess.csrf },
        body: JSON.stringify({ expected_revision: rev, request_key: key, team_names: { "1": name } }),
      });
    const [a, b] = await Promise.all([post("rc4-conc-a-key", "并发A"), post("rc4-conc-b-key", "并发B")]);
    const codes = [a.status, b.status].sort();
    const again = await post("rc4-conc-a-key", "并发A");
    const ja = (await a.json()) as Row;
    const jb = (await b.json()) as Row;
    const won = a.status < 300 ? "rc4-conc-a-key" : "rc4-conc-b-key";
    const wj = (won === "rc4-conc-a-key" ? ja : jb) as { data?: { operation?: { id: string } } };
    if (!wj.data?.operation) throw new Error(`concurrent: ${a.status} ${JSON.stringify(ja)} / ${b.status} ${JSON.stringify(jb)}`);
    const op = wj.data.operation.id;
    const repeat = (await again.json()) as { data?: { operation?: { id: string }; repeated?: boolean }; error?: { reason: string } };
    await waitOp(sess, op);
    const names = ((await call("GET", "/api/v2/workspaces/demo/projections/bigscreen", sess)).team_names as Record<string, string>)["1"];
    return { codes: codes.join(","), winner: won, repeat_same_op: won === "rc4-conc-a-key" ? repeat.data?.operation?.id === op && repeat.data?.repeated === true : repeat.error?.reason ?? "", stored: names };
  });
  expect(String(conc.codes)).toMatch(/^20[02],409$/);
  await viaDisplay({ team_names: {} });

  // 11. The service dies right after a display commit; 12. it restarts:
  // the committed revision is the one served; the operation is finished by
  // the executor after the restart; names and positions are kept.
  const restart = async () => {
    const { pid, dir } = server();
    process.kill(pid, "SIGKILL");
    await until(admin, async () => !alive(pid), 10_000);
    const proc = spawn(join(dir, "monitor"), ["serve", "-config", join(dir, "config.json")], { cwd: join(process.cwd(), ".."), stdio: ["ignore", "inherit", "inherit"], detached: false });
    writeFileSync(STATE, JSON.stringify({ pid: proc.pid, dir }));
    const t0 = Date.now();
    for (;;) {
      try {
        if ((await fetch(`${BASE}/healthz`)).ok) break;
      } catch {
        /* starting */
      }
      if (Date.now() - t0 > 30_000) throw new Error("no restart");
      await new Promise((r2) => setTimeout(r2, 200));
    }
    return Date.now() - t0;
  };
  // The layout changed in scenario 6: name a team that is on screen now.
  const nowFirst = Number(await admin.locator("[data-team]").first().getAttribute("data-team"));
  const seatsValid = (p: Page) => p.getByTestId("screen-seats-status").count().then((n) => n === 0);
  await measure("11 保存过程中服务异常", "L1", async () => {
    const d = await display(sess, { team_names: { [String(nowFirst)]: "崩溃前" } });
    const opId = (d.body.operation as { id: string }).id;
    const startMs = await restart();
    const s2 = await signInAdmin();
    let st = "";
    for (let i = 0; i < 100 && !["applied", "recovered", "failed"].includes(st); i++) {
      st = (await call("GET", `${API}/operations/${opId}`, s2)).state as string;
      await new Promise((r2) => setTimeout(r2, 200));
    }
    const name = ((await call("GET", "/api/v2/workspaces/demo/projections/bigscreen", s2)).team_names as Record<string, string>)[String(nowFirst)];
    return { api_ms: d.ms, restart_ms: startMs, op_after_restart: st, served_name: name, pid_note: "killed by the test" };
  }, async (p) => (await teamTitle(p, nowFirst)) === "崩溃前");
  const sess2 = await signInAdmin();
  const r12 = await (async () => {
    const pid0 = server().pid;
    const files0 = targets();
    const startMs = await restart();
    const s3 = await signInAdmin();
    const bs = await call("GET", "/api/v2/workspaces/demo/projections/bigscreen", s3);
    const okAdmin = await until(admin, async () => (await teamTitle(admin, nowFirst)) === "崩溃前", 30_000);
    const okKiosk = await until(kiosk, async () => (await teamTitle(kiosk, nowFirst)) === "崩溃前", 30_000);
    const row: Row = {
      scenario: "12 服务重启后配置一致",
      level: "L3",
      restart_ms: startMs,
      pid_changed: server().pid !== pid0,
      names_kept: (bs.team_names as Record<string, string>)[String(nowFirst)] === "崩溃前",
      event_name_kept: bs.workspace_name === "测量赛事",
      layout_kept: bs.stage_layout === other,
      screen_recovered_ms: okAdmin,
      kiosk_recovered_ms: okKiosk,
      screen_valid_ms: await until(admin, () => seatsValid(admin), 30_000),
      kiosk_valid_ms: await until(kiosk, () => seatsValid(kiosk), 30_000),
      target_files_same: targets() === files0,
      other_workspace_revision_same: (await otherRev()) === other0,
    };
    rows.push(row);
    console.log("RC4-H5", JSON.stringify(row));
    return row;
  })();
  expect(r12.names_kept).toBe(true);
  expect(r12.event_name_kept).toBe(true);
  expect(r12.screen_recovered_ms as number).toBeGreaterThanOrEqual(0);
  expect(r12.kiosk_recovered_ms as number).toBeGreaterThanOrEqual(0);
  expect(r12.screen_valid_ms as number).toBeGreaterThanOrEqual(0);
  expect(r12.kiosk_valid_ms as number).toBeGreaterThanOrEqual(0);

  // Restore the demo for later specs.
  const s4 = await signInAdmin();
  await viaDisplay({ team_names: {} }).catch(() => undefined);
  const w2 = await call("GET", "/api/v2/workspaces/demo", s4);
  await call("PATCH", "/api/v2/workspaces/demo", s4, { expected_generation: (w2.workspace as { lifecycle_generation: number }).lifecycle_generation, name: before });
  void sess2;
  const back = await apply(s4, (c) => {
    c.bigscreen = { ...(c.bigscreen ?? {}), layout, stage_groups: groups };
    c.monitor = { ...(c.monitor ?? {}), players: { ...(c.monitor?.players ?? {}), layout, team_order: groups.flat() } };
  });
  await waitOp(s4, back.opId);
  if (OUT) writeFileSync(OUT, rows.map((x) => JSON.stringify(x)).join("\n") + "\n");
  for (const x of rows.filter((x) => x.level === "L1" && typeof x.screen_ms === "number")) expect(x.screen_ms as number).toBeGreaterThanOrEqual(0);
  await admin.context().close();
  await kiosk.context().close();
});
