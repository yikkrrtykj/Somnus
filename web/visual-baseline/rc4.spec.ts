import { expect, test, type Browser, type Locator, type Page } from "@playwright/test";
import { appendFileSync, mkdirSync } from "node:fs";
import { join } from "node:path";
import { DEVICE_TARGETS, INFRA, PASSWORD, STAGES, applyConfig, applyDhcp, call, seats, signIn, type Session, type Stage } from "./harness";
import { VB_PROM_PORT } from "./scenario-prom";

// RC.4 K3 (Issue #201): the named high-resolution captures of the RC.4
// event operations, taken on the real binary and the real frontend build
// with the scenario Prometheus and the simulated Cisco switch. Every file is
// a PNG at device scale 2 under VB_OUT/rc4; rc4.jsonl records what each one
// shows. Synthetic data only: no capture is evidence of a real site.

const OUT = process.env.VB_OUT ?? "/tmp/monitor-visual-baseline";
const SHOTS = join(OUT, "rc4");
const FACTS = join(OUT, "rc4.jsonl");
mkdirSync(SHOTS, { recursive: true });
const ONLY = process.env.RC4_ONLY ?? "";

type Lang = "zh-CN" | "en-US";
const HD = { width: 1920, height: 1080 };

function record(entry: Record<string, unknown>) {
  appendFileSync(FACTS, JSON.stringify(entry) + "\n");
}

async function csrf(page: Page): Promise<string> {
  return (await page.evaluate(() => sessionStorage.getItem("monitor.csrf"))) ?? "";
}

async function open(browser: Browser, lang: Lang = "zh-CN", viewport = HD) {
  const ctx = await browser.newContext({ locale: lang, viewport, deviceScaleFactor: 2, timezoneId: "Asia/Shanghai" });
  const page = await ctx.newPage();
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message.slice(0, 300)));
  await page.goto("/#/infra");
  await page.locator('input[name="username"]').fill("admin");
  await page.locator('input[name="password"]').fill(PASSWORD);
  const prefs = page.waitForResponse((r) => r.url().endsWith("/api/v2/me/preferences") && r.request().method() === "GET");
  await page.getByTestId("login-submit").click();
  await prefs;
  await page.request.put("/api/v2/me/preferences", { data: { language: lang, current_workspace: "demo" }, headers: { "X-CSRF-Token": await csrf(page) } });
  await page.reload();
  await expect(page.getByTestId("language-select")).toContainText(lang === "zh-CN" ? "中文" : "English", { timeout: 15_000 });
  return { ctx, page, errors };
}

async function shot(target: Page | Locator, file: string, facts: Record<string, unknown> = {}) {
  await target.screenshot({ path: join(SHOTS, file) });
  record({ file, ...facts });
}

async function overflow(page: Page) {
  return await page.evaluate(() => ({
    overflowX: Math.max(0, document.documentElement.scrollWidth - window.innerWidth),
    overflowY: Math.max(0, document.documentElement.scrollHeight - window.innerHeight),
  }));
}

async function drop(body: Record<string, unknown>) {
  await fetch(`http://127.0.0.1:${VB_PROM_PORT}/__vb/drop`, { method: "POST", body: JSON.stringify(body) });
}

// ISP lines on the firewall (ifIndex 3..7) and their gateways.
const LINES = ["ISP-A", "ISP-B", "ISP-C", "ISP-D", "ISP-E"].map((name, i) => ({
  name,
  metric_target: "192.0.2.2",
  metric_ifindex: 3 + i,
  gateway: ["203.0.113.1", "203.0.113.9", "203.0.113.17", "203.0.113.25", "203.0.113.33"][i] as string,
}));
const CAP = [
  [1000, 500],
  [500, 100],
  [1000, 1000],
  [300, 100],
  [200, 50],
];
const SERVERS = [
  { name: "上海 Shanghai", address: "198.51.100.10" },
  { name: "广州 Guangzhou", address: "198.51.100.11" },
  { name: "新加坡 Singapore", address: "198.51.100.12" },
  { name: "成都 Chengdu", address: "198.51.100.13" },
  { name: "东京 Tokyo", address: "198.51.100.14" },
];

function infra(isps: number, servers: number) {
  const lines = LINES.slice(0, isps);
  return {
    ...INFRA,
    isp: {
      lines: lines.map((l, i) => ({ ...l, role: i === 0 ? "active" : "standby" })),
      capacity: lines.map((l, i) => ({ isp: l.name, down_mbps: CAP[i]?.[0], up_mbps: CAP[i]?.[1], source: "contract" })),
    },
    gateways: [
      { name: "core-gw", kind: "core", address: "192.0.2.1" },
      ...lines.map((l) => ({ name: `${l.name.toLowerCase()}-gw`, kind: "isp_gateway", address: l.gateway })),
      ...SERVERS.slice(0, servers).map((s) => ({ name: s.name, kind: "server", address: s.address })),
    ],
  };
}

async function stage(sess: Session, st: Stage, isps: number, servers: number, edit?: (static_: string[]) => string[], grace = 300) {
  await applyConfig(sess, (c) => {
    c.bigscreen = { ...(c.bigscreen ?? {}), layout: st.layout, stage_groups: st.groups };
    c.infra = infra(isps, servers);
    c.monitor = {
      ...(c.monitor ?? {}),
      targets: DEVICE_TARGETS.filter((d) => d.job !== "infra-isp-ping"),
      topology: { enabled: true },
      players: { ...((c.monitor?.players as Record<string, unknown>) ?? {}), offline_grace_seconds: grace, enabled: true, layout: st.layout, team_order: st.groups.flat(), static: edit ? edit(seats(st)) : seats(st) },
    };
  });
}

async function display(sess: Session, change: Record<string, unknown>) {
  const active = await call("GET", "/api/v2/workspaces/demo/config", sess);
  const rev = (active.revision as { revision: number }).revision;
  const res = await call("POST", "/api/v2/workspaces/demo/config/display", sess, { expected_revision: rev, request_key: `rc4-vb-${Date.now()}`, ...change });
  const op = res.operation as { id: string } | null;
  if (!op) return;
  for (let i = 0; i < 100; i++) {
    const o = await call("GET", `/api/v2/workspaces/demo/config/operations/${op.id}`, sess);
    if (o.state === "applied") return;
    await new Promise((r) => setTimeout(r, 300));
  }
}

async function eventScreen(page: Page, route = "/#/event") {
  await page.goto(route);
  await expect(page.getByTestId("tournament-screen")).toHaveAttribute("data-seats", "valid", { timeout: 60_000 });
  await page.waitForTimeout(3000);
}

const byId = (id: string) => STAGES.find((s) => s.id === id) as Stage;
const want = (id: string) => !ONLY || ONLY.split(",").includes(id);

test.describe.configure({ mode: "serial" });

test("RC.4 event layouts, ISP lines, game servers, team names", async ({ browser }) => {
  const sess = await signIn();
  await display(sess, { team_names: {} });

  // 01 5v5 with two ISP lines and two servers; 07 the fixed 0–10 ms axis
  // (one seat above it); 08 red (dropped two minutes ago) and 09 grey
  // (dropped ten minutes ago, past the 300 s grace).
  if (want("5v5")) {
    const st = byId("match-5v5");
    // Real time order on running targets, with the grace set to 90 s for
    // the capture (default 300 s): 2-4 stops answering, 100 s later 1-3
    // stops, 25 s after that both are photographed: 1-3 is within the grace
    // (red), 2-4 past it (grey).
    await drop({ clear: true });
    await stage(sess, st, 2, 2, undefined, 90);
    await new Promise((r) => setTimeout(r, 30_000));
    await drop({ addr: "10.99.2.4" });
    await new Promise((r) => setTimeout(r, 100_000));
    await drop({ addr: "10.99.1.3" });
    await new Promise((r) => setTimeout(r, 15_000));
    for (const lang of ["zh-CN", "en-US"] as Lang[]) {
      const c = await open(browser, lang);
      await eventScreen(c.page);
      if (lang === "zh-CN") {
        const tr = await call("GET", "/api/v2/workspaces/demo/projections/event/trend?range=15m", sess);
        const brief = (xs: unknown) => (xs as { slot: number; status: string; points: unknown[] }[]).map((x) => `${x.slot}:${x.status}:${x.points.length}`);
        record({ file: "event-trend", step: tr.step_seconds, mode: tr.mode, lines: brief(tr.lines), servers: brief(tr.servers) });
      }
      await shot(c.page, `01-5v5__${lang}.png`, { layout: st.layout, isps: 2, servers: 2, ...(await overflow(c.page)), errors: c.errors });
      if (lang === "zh-CN") {
        const ymax = await c.page.getByTestId("tournament-screen").getAttribute("data-ymax");
        await shot(c.page.locator("[data-team='2']"), "07-fixed-axis-0-10ms__zh-CN.png", { ymax, note: "seat 2-2 answers in 95 ms: drawn clipped at 10 ms with its real value marked" });
        const red = c.page.getByTestId("seat-1-3");
        await shot(red, "08-recent-offline-red__zh-CN.png", { status: await red.getAttribute("data-status"), grace_s: 90, dropped_ago_s: "≈20" });
        const grey = c.page.getByTestId("seat-2-4");
        await shot(grey, "09-offline-expired-grey__zh-CN.png", { status: await grey.getAttribute("data-status"), grace_s: 90, dropped_ago_s: "≈120" });
        expect(await red.getAttribute("data-status")).toBe("offline");
        expect(await grey.getAttribute("data-status")).toBe("offline_expired");
      }
      await c.ctx.close();
    }
    // 10 IP change: seat 1-1 moves to a new address (same seat, new identity).
    await drop({ clear: true });
    await stage(sess, st, 2, 2, (list) => list.map((x) => (x.startsWith("1-1=") ? "1-1=10.99.1.101" : x)));
    await new Promise((r) => setTimeout(r, 12_000));
    const c = await open(browser);
    await eventScreen(c.page);
    const seat = c.page.getByTestId("seat-1-1");
    await expect(seat).toContainText("10.99.1.101");
    await shot(c.page.locator("[data-team='1']"), "10-ip-change__zh-CN.png", { seat: "1-1", from: "10.99.1.1", to: "10.99.1.101", text: (await seat.innerText()).replace(/\s+/g, " ") });
    await c.ctx.close();
  }

  // 02 six teams with three servers.
  if (want("six")) {
    await drop({ clear: true });
    await drop({ addr: "10.99.4.2", ago_seconds: 90 });
    await stage(sess, byId("tournament-6"), 2, 3);
    await new Promise((r) => setTimeout(r, 12_000));
    const c = await open(browser);
    await eventScreen(c.page);
    await shot(c.page, "02-six-teams__zh-CN.png", { layout: "tournament-6", isps: 2, servers: 3, ...(await overflow(c.page)) });
    await c.ctx.close();
  }

  // 03–05 the 64-player layouts with three ISP lines and five servers;
  // 06 the top band of that screen; 11 default numbers; 12 names; 15 Kiosk.
  if (want("64")) {
    await drop({ clear: true });
    await drop({ addr: "10.99.5.2", ago_seconds: 100 });
    for (const [i, id] of (["large-64-2layer", "large-64", "large-64-332"] as const).entries()) {
      const st = byId(id);
      await stage(sess, st, 3, 5);
      await new Promise((r) => setTimeout(r, 12_000));
      const c = await open(browser);
      await eventScreen(c.page);
      const n = ["03-64-2layer", "04-64-233", "05-64-332"][i] as string;
      {
        // Facts: per seat the sample span and the gaps (> 3 steps) the screen draws as missing.
        const tr = await call("GET", "/api/v2/workspaces/demo/projections/tournament/trend?range=15m", sess);
        const step = Number(tr.step_seconds ?? 2);
        const seatsF = (tr.seats as { team: number; seat: number; status: string; points: [string | number, number | null, number | null][] }[]).filter((x) => x.team === 9 || x.team === 1);
        const gaps = seatsF.map((x) => {
          const ts = x.points.map((p) => (typeof p[0] === "number" ? p[0] : Date.parse(p[0]) / 1000));
          const g: number[] = [];
          for (let k = 1; k < ts.length; k++) if ((ts[k] as number) - (ts[k - 1] as number) > 3 * step) g.push(Math.round((ts[k] as number) - (ts[k - 1] as number)));
          return `${x.team}-${x.seat}:${x.status}:${ts.length}:gaps=${g.join("/")}:nulls=${x.points.filter((p) => p[1] === null).length}`;
        });
        record({ file: `${n}-trend`, step, mode: tr.mode, seats: gaps });
      }
      await shot(c.page, `${n}__zh-CN.png`, { layout: st.layout, isps: 3, servers: 5, ...(await overflow(c.page)) });
      if (id === "large-64") {
        await shot(c.page, "11-default-team-numbers__zh-CN.png", { layout: st.layout, names: "none" });
        await shot(c.page.getByTestId("screen-band"), "06-3isp-5servers__zh-CN.png", { isps: 3, servers: 5, lines: await c.page.locator("[data-testid=screen-band] [data-testid$=-rx]").count() });
        const names: Record<string, string> = {};
        for (let t = 1; t <= 16; t++) names[String(t)] = ["Nova Esports", "Team Falcons", "龙之队", "Alpha Seven", "Phoenix Rising", "Storm Riders", "Blue Harbor", "Red Lantern", "North Star", "极光战队", "Iron Wolves", "Silent Arrow", "Golden Tiger", "Sky Line", "Night Owls", "Eastern Wind Gaming Club"][t - 1] as string;
        await display(sess, { team_names: names });
        await c.page.waitForTimeout(4000);
        await shot(c.page, "12-team-names__zh-CN.png", { layout: st.layout, names: 16, note: "synthetic names, not a real event" });
        // Kiosk: names are public display data; no address, no link.
        const token = ((await (await c.page.request.post("/api/v2/workspaces/demo/kiosk-credentials", { data: { ttl_seconds: 3600 }, headers: { "X-CSRF-Token": await csrf(c.page) } })).json()) as { data: { token: string } }).data.token;
        const k = await browser.newContext({ locale: "zh-CN", viewport: HD, deviceScaleFactor: 2, timezoneId: "Asia/Shanghai" });
        const kp = await k.newPage();
        await eventScreen(kp, `/#kiosk=${token}`);
        const html = await kp.content();
        await shot(kp, "15-kiosk__zh-CN.png", { ipInHtml: /10\.99\.\d+\.\d+/.test(html), links: await kp.locator("[data-testid=tournament-screen] a").count(), ...(await overflow(kp)) });
        expect(/10\.99\.\d+\.\d+/.test(html)).toBe(false);
        await k.close();
        await display(sess, { team_names: {} });
      }
      await c.ctx.close();
    }
    // Five ISP lines: the top band adapts, no line hidden.
    await stage(sess, byId("large-64"), 5, 5);
    await new Promise((r) => setTimeout(r, 12_000));
    const c = await open(browser);
    await eventScreen(c.page);
    await shot(c.page, "06b-5isp-5servers__zh-CN.png", { isps: 5, servers: 5, lines: await c.page.locator("[data-testid=screen-band] [data-testid$=-rx]").count(), ...(await overflow(c.page)) });
    await c.ctx.close();
  }
});

test("RC.4 console: names, order, servers, event name, DHCP, topology, Infra, Ping, Health", async ({ browser }) => {
  const sess = await signIn();
  await drop({ clear: true });
  await stage(sess, byId("large-64"), 3, 5);
  await applyDhcp(sess, "cisco_telnet");
  const c = await open(browser);

  if (want("stage")) {
    await c.page.goto("/#/admin?tab=stage");
    await expect(c.page.getByTestId("stage-setup")).toBeVisible();
    await c.page.waitForTimeout(1500);
    await shot(c.page.getByTestId("event-name-editor"), "22-event-name__zh-CN.png");
    await c.page.getByTestId("team-names-paste").fill("1,Nova Esports\n02\tTeam Falcons\n3,龙之队\n17,越界\n4,=cmd|' /C calc'!A0");
    await c.page.getByTestId("team-names-parse").click();
    await c.page.waitForTimeout(500);
    await shot(c.page.getByTestId("team-names"), "13-team-names-import__zh-CN.png", { note: "preview with an out-of-range number and a formula-like name; nothing written" });
    await shot(c.page.getByTestId("team-order-editor"), "14-physical-order__zh-CN.png");
    await shot(c.page, "13b-stage-page__zh-CN.png", { ...(await overflow(c.page)) });
  }
  if (want("servers")) {
    await c.page.goto("/#/admin?tab=config&mod=switches");
    await expect(c.page.getByTestId("form-servers")).toBeVisible({ timeout: 15_000 });
    await c.page.getByTestId("form-servers").scrollIntoViewIfNeeded();
    await shot(c.page.getByTestId("form-servers"), "21-game-servers-config__zh-CN.png", { servers: 5 });
  }
  if (want("dhcp")) {
    await c.page.goto("/#/diag?tool=dhcp");
    // The pools come from the periodic read; the leases (one device read,
    // then the 30 s device cooldown) fill the address map.
    await expect(c.page.getByTestId("dhcp-pools")).toBeVisible({ timeout: 30_000 });
    await c.page.waitForTimeout(31_000); // per-device cooldown of the pool read
    await expect(c.page.getByTestId("dhcp-leases")).toBeEnabled({ timeout: 15_000 });
    await c.page.getByTestId("dhcp-leases").click();
    await expect(c.page.getByTestId("dhcp-detail-leases")).toBeVisible({ timeout: 30_000 });
    await c.page.waitForTimeout(800);
    const map = await c.page.getByTestId("dhcp-address-map").getAttribute("data-cells");
    await shot(c.page, "16-dhcp-overview__zh-CN.png", { ...(await overflow(c.page)), cells: map, note: "simulated Cisco IOS output (V1 fixture), not a real switch" });
    const second = c.page.locator("[data-testid^=dhcp-pool-open-]").nth(1);
    if (await second.count()) await second.click();
    await expect(c.page.getByTestId("dhcp-pool-detail")).toBeVisible();
    await c.page.waitForTimeout(800);
    await shot(c.page, "17-dhcp-pool-detail__zh-CN.png", { pool: await c.page.getByTestId("dhcp-pool-detail").getAttribute("data-pool"), cells: await c.page.getByTestId("dhcp-address-map").getAttribute("data-cells") });
  }
  for (const [id, file, route, ready] of [
    ["topo", "18-business-topology__zh-CN.png", "/#/topology", "topo-legend"],
    ["infra", "19-infra__zh-CN.png", "/#/infra", "view-infra"],
    ["ping", "20-ping__zh-CN.png", "/#/ping", "view-ping"],
    ["health", "23-system-health__zh-CN.png", "/#/health", "view-health"],
  ] as const) {
    if (!want(id)) continue;
    await c.page.goto(route);
    await expect(c.page.getByTestId(ready)).toBeVisible({ timeout: 30_000 });
    await c.page.waitForTimeout(4000);
    await shot(c.page, file, { route, ...(await overflow(c.page)) });
  }
  await c.ctx.close();
});

// RC.4 R02: the DHCP workbench when the switch gives less than everything.
// The simulated switch drops one input per case (selected by login name);
// the product must show unknown, never free or 0. Telnet, 1920x1080.
test("RC.4 R02 DHCP unknown states", async ({ browser }) => {
  if (!want("dhcp-unknown")) return;
  test.setTimeout(15 * 60_000);
  const sess = await signIn();
  const c = await open(browser);
  const facts = async () => ({
    summary_unknown: await c.page.getByTestId("dhcp-summary").getAttribute("data-unknown"),
    cells: (await c.page.getByTestId("dhcp-address-map").count()) ? await c.page.getByTestId("dhcp-address-map").getAttribute("data-cells") : null,
    ...(await overflow(c.page)),
  });
  for (const [mode, file, leases, note] of [
    ["", "24a-dhcp-leases-not-read__zh-CN.png", false, "pools read, leases not read yet: no address is shown as free"],
    ["noexcl", "24b-dhcp-exclusion-unsupported__zh-CN.png", true, "exclusion command unsupported: excluded addresses unknown, unread cells unknown"],
    ["noconflict", "24c-dhcp-conflict-failed__zh-CN.png", true, "conflict command unsupported: conflict count unknown"],
    ["arpfail", "24d-dhcp-arp-failed__zh-CN.png", true, "session dropped on the ARP read: leases kept, ARP missing, no cell free"],
    ["partial", "24e-dhcp-partial-pool__zh-CN.png", true, "first pool without its leased count: utilization, free and summary unknown"],
  ] as const) {
    await c.page.waitForTimeout(31_000); // per-device cooldown of the previous read
    await applyDhcp(sess, "cisco_telnet", undefined, mode ? `admin+${mode}` : "admin");
    await c.page.goto("/#/diag?tool=dhcp");
    await c.page.reload();
    await expect(c.page.getByTestId("dhcp-summary")).toBeVisible({ timeout: 45_000 });
    if (leases) {
      await c.page.waitForTimeout(31_000);
      await expect(c.page.getByTestId("dhcp-leases")).toBeEnabled({ timeout: 15_000 });
      await c.page.getByTestId("dhcp-leases").click();
      await expect(c.page.getByTestId("dhcp-detail-leases")).toBeVisible({ timeout: 30_000 });
    }
    await c.page.waitForTimeout(800);
    await shot(c.page, file, { mode: mode || "normal", note, ...(await facts()) });
  }
  expect(c.errors).toEqual([]);
  await c.ctx.close();
});

// RC.4 R04: a game server placed under its switch port by trusted
// synthetic evidence (the real collector reads ARP on the stack and FDB on
// the access switch from loopback SNMP agents), and the servers without
// evidence (cloud / remote) left unlinked. 1920x1080.
test("RC.4 R04 topology server evidence", async ({ browser }) => {
  if (!want("topo-evidence")) return;
  test.setTimeout(10 * 60_000);
  const sess = await signIn();
  await stage(sess, byId("large-64"), 3, 5);
  const c = await open(browser);
  await c.page.goto("/#/topology");
  await expect(c.page.getByTestId("topo-canvas")).toBeVisible({ timeout: 30_000 });
  // The first collection cycles (inventory, FDB, ARP) take up to a few minutes.
  await expect(async () => {
    await c.page.reload();
    await expect(c.page.getByTestId("topo-canvas")).toHaveAttribute("data-server-ports", /Gi1\/0\/12/, { timeout: 10_000 });
  }).toPass({ timeout: 6 * 60_000, intervals: [15_000] });
  await c.page.waitForTimeout(3000);
  const facts = {
    server_ports: await c.page.getByTestId("topo-canvas").getAttribute("data-server-ports"),
    unlinked: (await c.page.getByTestId("topo-unlinked").count()) ? await c.page.getByTestId("topo-unlinked").innerText() : "",
    note: "synthetic SNMP fixtures (B1) on loopback agents; ARP 198.51.100.10 -> 00:00:5e:00:53:2a, FDB Gi1/0/12; other servers have no evidence",
    ...(await overflow(c.page)),
  };
  await shot(c.page, "18b-topology-server-under-switch__zh-CN.png", facts);
  // Control: the remote / cloud servers sit in the unlinked row, no edge.
  await shot(c.page.getByTestId("topo-canvas"), "18c-topology-servers-unlinked-control__zh-CN.png", { ...facts, note: "same capture, canvas only: four servers without evidence are not linked" });
  expect(c.errors).toEqual([]);
  await c.ctx.close();
});
