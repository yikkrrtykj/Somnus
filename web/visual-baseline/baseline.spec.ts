import { expect, test, type Browser, type BrowserContext, type Page } from "@playwright/test";
import { appendFileSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { STATE } from "./global-setup";
import { BASE, PASSWORD, STAGES, applyDhcp, applyStage, signIn, type Stage } from "./harness";
import { VB_PROM_PORT, type Mode } from "./scenario-prom";

// RC.3 full visual baseline (Issue #191). Photographs every main page of
// the real product (Go binary + SQLite + embedded React build) across the
// event scenarios (64-player, 5v5, six teams), the five layouts, normal /
// abnormal / unconfigured / stale data, Cisco Telnet and SSH DHCP, roles,
// languages and resolutions. It asserts nothing about the product: every
// capture is recorded in manifest.jsonl with its measured layout facts
// (horizontal overflow, clipped text, console errors); a capture that
// cannot be made is recorded as failed, never skipped silently.

const OUT = process.env.VB_OUT ?? "/tmp/monitor-visual-baseline";
const SHOTS = join(OUT, "shots");
const MANIFEST = join(OUT, "manifest.jsonl");
mkdirSync(SHOTS, { recursive: true });

const SIZES = {
  "1080p": { width: 1920, height: 1080 },
  "1440p": { width: 2560, height: 1440 },
  "4k": { width: 3840, height: 2160 },
  mobile: { width: 390, height: 844 },
} as const;
type Size = keyof typeof SIZES;
type Lang = "zh-CN" | "en-US";
// Quick runs (VB_QUICK=1) keep only 1080p Chinese.
const QUICK = !!process.env.VB_QUICK;

interface Ctx {
  ctx: BrowserContext;
  page: Page;
  size: Size;
  lang: Lang;
  user: string;
  console: string[];
}

async function csrf(page: Page): Promise<string> {
  return (await page.evaluate(() => sessionStorage.getItem("monitor.csrf"))) ?? "";
}

async function open(browser: Browser, size: Size, lang: Lang, user = "admin", ws = "demo"): Promise<Ctx> {
  const ctx = await browser.newContext({ locale: lang, viewport: SIZES[size], deviceScaleFactor: 1, timezoneId: "Asia/Shanghai" });
  const page = await ctx.newPage();
  const consoleErrors: string[] = [];
  page.on("console", (m) => {
    if (m.type() === "error") consoleErrors.push(m.text().slice(0, 300));
  });
  page.on("pageerror", (e) => consoleErrors.push(`pageerror: ${e.message.slice(0, 300)}`));
  page.on("dialog", (d) => void d.accept());
  await page.goto("/#/infra");
  await page.locator('input[name="username"]').fill(user);
  await page.locator('input[name="password"]').fill(PASSWORD);
  const prefs = page.waitForResponse((r) => r.url().endsWith("/api/v2/me/preferences") && r.request().method() === "GET");
  await page.getByTestId("login-submit").click();
  await prefs;
  await page.request.put("/api/v2/me/preferences", { data: { language: lang, current_workspace: ws }, headers: { "X-CSRF-Token": await csrf(page) } });
  await page.reload();
  await expect(page.getByTestId("language-select")).toContainText(lang === "zh-CN" ? "中文" : "English", { timeout: 15_000 });
  return { ctx, page, size, lang, user, console: consoleErrors };
}

interface Facts {
  overflowX: number;
  scrollH: number;
  clipped: string[];
}

async function facts(page: Page): Promise<Facts> {
  return await page.evaluate(() => {
    const clipped = [...document.querySelectorAll("button, a, th, td, h1, h2, h3, span, p, label")]
      .filter((e) => {
        const s = getComputedStyle(e);
        return e.scrollWidth > e.clientWidth + 1 && e.clientWidth > 0 && (s.overflow.includes("hidden") || s.textOverflow === "ellipsis" || s.overflowX === "hidden");
      })
      .slice(0, 12)
      .map((e) => (e.textContent ?? "").trim().slice(0, 60))
      .filter(Boolean);
    return { overflowX: Math.max(0, document.documentElement.scrollWidth - window.innerWidth), scrollH: document.documentElement.scrollHeight, clipped };
  });
}

let seq = 0;
// When the event stage (and with it the infra plan) was last applied: the
// warm-up captures wait for 16 minutes of history after it.
let lastStageApply = Date.now();
const stage = async (st: Stage) => {
  await applyStage(await signIn(), st);
  lastStageApply = Date.now();
};
async function shot(c: Ctx, scenario: string, view: string, opts: { route?: string; wait?: number; full?: boolean; note?: string; ready?: (p: Page) => Promise<void> } = {}) {
  const file = `${scenario}/${view}__${c.size}__${c.lang}__${c.user}.png`;
  mkdirSync(join(SHOTS, scenario), { recursive: true });
  const entry: Record<string, unknown> = { seq: ++seq, scenario, view, size: c.size, lang: c.lang, user: c.user, file, route: opts.route ?? null, note: opts.note ?? null, at: new Date().toISOString() };
  const before = c.console.length;
  try {
    if (opts.route) await c.page.goto(opts.route);
    if (opts.ready) await opts.ready(c.page);
    await c.page.waitForTimeout(opts.wait ?? 1800);
    Object.assign(entry, await facts(c.page));
    entry.url = c.page.url().replace(BASE, "");
    await c.page.screenshot({ path: join(SHOTS, file), fullPage: opts.full ?? true, timeout: 60_000 });
    entry.ok = true;
  } catch (e) {
    entry.ok = false;
    entry.error = String(e).slice(0, 400);
  }
  entry.console = c.console.slice(before);
  appendFileSync(MANIFEST, JSON.stringify(entry) + "\n");
}

async function setMode(m: Mode) {
  await fetch(`http://127.0.0.1:${VB_PROM_PORT}/__vb/mode`, { method: "POST", body: JSON.stringify({ mode: m }) });
}

async function kioskToken(page: Page, ws = "demo"): Promise<string> {
  const r = await page.request.post(`/api/v2/workspaces/${ws}/kiosk-credentials`, { data: { ttl_seconds: 3600 }, headers: { "X-CSRF-Token": await csrf(page) } });
  return ((await r.json()) as { data: { token: string } }).data.token;
}

const MAIN_VIEWS: [string, string][] = [
  ["event-live", "/#/event"],
  ["event-precheck", "/#/event?mode=precheck"],
  ["infra", "/#/infra"],
  ["diag-infra", "/#/diag?tool=infra"],
  ["ping", "/#/ping"],
  ["topology", "/#/topology"],
  ["diag", "/#/diag"],
  ["admin-stage", "/#/admin?tab=stage"],
  ["admin-config", "/#/admin?tab=config"],
  ["health", "/#/health"],
];

const ALL_VIEWS: [string, string][] = [
  ...MAIN_VIEWS,
  ["ping-compare", `/#/ping?sel=${encodeURIComponent("infra-core-ping|192.0.2.1,infra-dist-ping|192.0.2.46,infra-isp-ping|203.0.113.9,infra-srv-ping|192.0.2.60")}`],
  // A bookmarked selection whose keys no longer exist (evidence for the report).
  ["ping-compare-stale-sel", "/#/ping?sel=infra-core-ping:192.0.2.1,infra-dist-ping:192.0.2.46,infra-isp-ping:203.0.113.9,infra-srv-ping:192.0.2.60"],
  ["diag-seat", "/#/diag?team=2&seat=1"],
  ["admin-identity", "/#/admin?tab=identity"],
  ["admin-workspaces", "/#/admin?tab=workspaces"],
  ["admin-import", "/#/admin?tab=import"],
  ["admin-settings", "/#/admin?tab=settings"],
  ["screen-tournament", "/#/screen/tournament?ws=demo"],
  ["screen-infra", "/#/screen/infra?ws=demo"],
  ["screen-ping", "/#/screen/ping?ws=demo"],
  // Without ?ws the screen opens the first Workspace, not the current one (evidence for the report).
  ["screen-tournament-no-ws", "/#/screen/tournament"],
];

async function topologyWithNode(c: Ctx, scenario: string) {
  const live = (await (await c.page.request.get("/api/v2/workspaces/demo/live")).json()) as { data: { domains: { topology: { body: { nodes: { id: string; name: string }[] } } } } };
  const core = live.data.domains.topology.body.nodes.find((n) => n.name === "core-1");
  await shot(c, scenario, "topology-node", { route: `/#/topology?node=${core?.id ?? ""}` });
}

test.describe.configure({ mode: "serial" });

test("public pages: login and Kiosk errors", async ({ browser }) => {
  for (const lang of ["zh-CN", "en-US"] as Lang[]) {
    for (const size of (QUICK ? ["1080p"] : ["1080p", "mobile"]) as Size[]) {
      const ctx = await browser.newContext({ locale: lang, viewport: SIZES[size], deviceScaleFactor: 1, timezoneId: "Asia/Shanghai" });
      const page = await ctx.newPage();
      const c: Ctx = { ctx, page, size, lang, user: "anon", console: [] };
      await shot(c, "public", "login", { route: "/#/infra" });
      await page.locator('input[name="username"]').fill("admin");
      await page.locator('input[name="password"]').fill("wrong password");
      await page.getByTestId("login-submit").click();
      await shot(c, "public", "login-failed", { wait: 1500 });
      await ctx.close();
      // A fresh browser (no form state): an invalid or expired Kiosk link.
      const kctx = await browser.newContext({ locale: lang, viewport: SIZES[size], deviceScaleFactor: 1, timezoneId: "Asia/Shanghai" });
      const kc: Ctx = { ctx: kctx, page: await kctx.newPage(), size, lang, user: "anon", console: [] };
      await shot(kc, "public", "kiosk-invalid-token", { route: "/#kiosk=invalid-token-vb", note: "Invalid or expired Kiosk credential" });
      await kctx.close();
    }
  }
});

test("large 64-player event (tournament-64-233): every page, both languages, all resolutions, roles", async ({ browser }) => {
  const scenario = "large-64";
  await stage(STAGES[0]!);
  await setMode("normal");
  await new Promise((r) => setTimeout(r, 15_000));
  for (const lang of ["zh-CN", "en-US"] as Lang[]) {
    const c = await open(browser, "1080p", lang);
    for (const [view, route] of ALL_VIEWS) await shot(c, scenario, view, { route, full: !view.startsWith("screen-") });
    await topologyWithNode(c, scenario);
    const token = await kioskToken(c.page);
    const k = await browser.newContext({ locale: lang, viewport: SIZES["1080p"], deviceScaleFactor: 1, timezoneId: "Asia/Shanghai" });
    const kc: Ctx = { ctx: k, page: await k.newPage(), size: "1080p", lang, user: "kiosk", console: [] };
    await shot(kc, scenario, "kiosk", { route: `/#kiosk=${token}`, wait: 4000, full: false });
    await k.close();
    await c.ctx.close();
    if (QUICK) break;
  }
  if (QUICK) return;
  for (const size of ["1440p", "4k", "mobile"] as Size[]) {
    for (const lang of (size === "mobile" ? ["zh-CN", "en-US"] : ["zh-CN"]) as Lang[]) {
      const c = await open(browser, size, lang);
      for (const [view, route] of [...MAIN_VIEWS, ["screen-tournament", "/#/screen/tournament?ws=demo"], ["screen-infra", "/#/screen/infra?ws=demo"], ["screen-ping", "/#/screen/ping?ws=demo"]] as [string, string][])
        await shot(c, scenario, view, { route, full: size === "mobile" || !view.startsWith("screen-") });
      if (size === "mobile") await topologyWithNode(c, scenario);
      if (size !== "mobile") {
        const token = await kioskToken(c.page);
        const k = await browser.newContext({ locale: lang, viewport: SIZES[size], deviceScaleFactor: 1, timezoneId: "Asia/Shanghai" });
        const kc: Ctx = { ctx: k, page: await k.newPage(), size, lang, user: "kiosk", console: [] };
        await shot(kc, scenario, "kiosk", { route: `/#kiosk=${token}`, wait: 4000, full: false });
        await k.close();
      }
      await c.ctx.close();
    }
  }
  // Mobile navigation menu open.
  const m = await open(browser, "mobile", "zh-CN");
  await m.page.goto("/#/infra");
  await m.page.getByTestId("nav-menu").click();
  await shot(m, scenario, "nav-menu-open", { full: false });
  await m.ctx.close();
  // Roles: operator and viewer see the same navigation; admin pages differ.
  for (const user of ["oper", "view"]) {
    const c = await open(browser, "1080p", "zh-CN", user);
    for (const [view, route] of [["event-live", "/#/event"], ["admin", "/#/admin"], ["admin-config", "/#/admin?tab=config"], ["admin-stage", "/#/admin?tab=stage"], ["diag", "/#/diag"]] as [string, string][])
      await shot(c, scenario, view, { route });
    await c.ctx.close();
  }
});

test("other layouts: 64 two-layer, 64 3-3-2, 5v5, six teams", async ({ browser }) => {
  for (const st of STAGES.slice(1)) {
    await stage(st);
    await new Promise((r) => setTimeout(r, 12_000));
    for (const lang of (QUICK ? ["zh-CN"] : ["zh-CN", "en-US"]) as Lang[]) {
      const c = await open(browser, "1080p", lang);
      for (const [view, route] of [["event-live", "/#/event"], ["event-precheck", "/#/event?mode=precheck"], ["admin-stage", "/#/admin?tab=stage"], ["screen-tournament", "/#/screen/tournament?ws=demo"], ["diag", "/#/diag?team=1&seat=1"]] as [string, string][])
        await shot(c, st.id, view, { route, full: view !== "screen-tournament" });
      const token = await kioskToken(c.page);
      const k = await browser.newContext({ locale: lang, viewport: SIZES["1080p"], deviceScaleFactor: 1, timezoneId: "Asia/Shanghai" });
      const kc: Ctx = { ctx: k, page: await k.newPage(), size: "1080p", lang, user: "kiosk", console: [] };
      await shot(kc, st.id, "kiosk", { route: `/#kiosk=${token}`, wait: 4000, full: false });
      await k.close();
      await c.ctx.close();
    }
    if (QUICK) continue;
    for (const size of ["4k", "mobile"] as Size[]) {
      const c = await open(browser, size, "zh-CN");
      await shot(c, st.id, "screen-tournament", { route: "/#/screen/tournament?ws=demo", full: size === "mobile" });
      await shot(c, st.id, "event-live", { route: "/#/event" });
      await c.ctx.close();
    }
  }
  await stage(STAGES[0]!);
});

// The DHCP source has a 30 s per-device cooldown (both kinds reach the
// same simulated switch): every device action waits it out first.
const COOLDOWN = 31_000;
async function dhcpPanel(c: Ctx, scenario: string, actions = ["dhcp-refresh", "dhcp-leases", "dhcp-test", "dhcp-probe-hostkey"]) {
  // Opened right after the previous device action: may show the cooldown.
  await shot(c, scenario, "diag-dhcp-first-open", { route: "/#/diag?tool=dhcp" });
  await c.page.waitForTimeout(COOLDOWN);
  await c.page.reload();
  await shot(c, scenario, "diag-dhcp-idle");
  const names: Record<string, string> = { "dhcp-refresh": "diag-dhcp-pools", "dhcp-leases": "diag-dhcp-leases", "dhcp-test": "diag-dhcp-test", "dhcp-probe-hostkey": "diag-dhcp-probe-hostkey" };
  for (const a of actions) {
    if (!(await c.page.getByTestId(a).count())) continue;
    await c.page.waitForTimeout(COOLDOWN);
    await c.page.getByTestId(a).click();
    await shot(c, scenario, names[a] ?? a, { wait: 5000 });
  }
}

async function dhcpForm(c: Ctx, scenario: string, kind: string) {
  await c.page.goto("/#/admin?tab=config&mod=dhcp");
  await c.page.waitForTimeout(1200);
  if (await c.page.getByTestId("new-draft").count()) await c.page.getByTestId("new-draft").click();
  await c.page.getByTestId("dhcp-kind").click();
  await c.page.getByTestId(`dhcp-kind-${kind}`).click();
  await c.page.getByTestId("config-dhcp-section").scrollIntoViewIfNeeded();
  await shot(c, scenario, `config-dhcp-form-${kind}`, { wait: 800 });
}

test("DHCP: Cisco IOS over Telnet and SSH (simulated switch), trusted and untrusted host key, unconfigured", async ({ browser }) => {
  const { hostKey } = JSON.parse(readFileSync(STATE, "utf8")) as { hostKey: string };
  const key = readFileSync(hostKey, "utf8").trim();
  const admin = await signIn();
  const cases: [string, "disabled" | "cisco_telnet" | "cisco_ssh", string | undefined][] = [
    ["dhcp-unconfigured", "disabled", undefined],
    ["dhcp-cisco-telnet", "cisco_telnet", undefined],
    ["dhcp-cisco-ssh", "cisco_ssh", key],
    ["dhcp-cisco-ssh-untrusted", "cisco_ssh", undefined],
  ];
  for (const [scenario, kind, hk] of cases) {
    await applyDhcp(admin, kind, hk);
    for (const lang of (QUICK || scenario === "dhcp-cisco-ssh-untrusted" ? ["zh-CN"] : ["zh-CN", "en-US"]) as Lang[]) {
      const c = await open(browser, "1080p", lang);
      await dhcpPanel(c, scenario, lang === "zh-CN" ? undefined : ["dhcp-refresh"]);
      await c.ctx.close();
    }
  }
  // Mobile DHCP pools (Telnet).
  await applyDhcp(admin, "cisco_telnet");
  const m = await open(browser, "mobile", "zh-CN");
  await dhcpPanel(m, "dhcp-cisco-telnet", ["dhcp-refresh"]);
  await m.ctx.close();
  // The configuration form of each kind (operator, a draft is opened).
  for (const lang of (QUICK ? ["zh-CN"] : ["zh-CN", "en-US"]) as Lang[]) {
    const c = await open(browser, "1080p", lang, "oper");
    for (const kind of ["cisco_telnet", "cisco_ssh", "kea", "disabled"]) await dhcpForm(c, "dhcp-config", kind);
    await c.ctx.close();
  }
  await applyDhcp(admin, "disabled");
});

test("unconfigured Workspace: every page with nothing configured", async ({ browser }) => {
  for (const lang of (QUICK ? ["zh-CN"] : ["zh-CN", "en-US"]) as Lang[]) {
    const c = await open(browser, "1080p", lang, "admin", "blank");
    for (const [view, route] of MAIN_VIEWS) await shot(c, "unconfigured", view, { route });
    await shot(c, "unconfigured", "screen-tournament", { route: "/#/screen/tournament?ws=blank", full: false });
    await shot(c, "unconfigured", "screen-infra", { route: "/#/screen/infra?ws=blank", full: false });
    await c.ctx.close();
  }
  // Restore the operator preference for later runs.
  const c = await open(browser, "1080p", "zh-CN", "admin", "demo");
  await c.ctx.close();
});

test("after warm-up: infra WAN history and Ping trends with 15+ minutes of runtime", async ({ browser }) => {
  const left = lastStageApply + 16 * 60_000 - Date.now();
  if (left > 0 && !QUICK) await new Promise((r) => setTimeout(r, left));
  for (const lang of (QUICK ? ["zh-CN"] : ["zh-CN", "en-US"]) as Lang[]) {
    const c = await open(browser, "1080p", lang);
    for (const [view, route] of [["infra-warm", "/#/diag?tool=infra"], ["ping-warm", "/#/ping"], ["event-live-warm", "/#/event"], ["diag-seat-warm", "/#/diag?team=2&seat=1"], ["ping-compare-warm", ALL_VIEWS.find((v) => v[0] === "ping-compare")![1]]] as [string, string][])
      await shot(c, "large-64", view, { route });
    await c.ctx.close();
  }
});

test("abnormal data: stale samples, no data, Prometheus down", async ({ browser }) => {
  const views: [string, string][] = [
    ["event-live", "/#/event"],
    ["event-precheck", "/#/event?mode=precheck"],
    ["infra", "/#/infra"],
    ["ping", "/#/ping"],
    ["topology", "/#/topology"],
    ["diag", "/#/diag?team=2&seat=1"],
    ["health", "/#/health"],
    ["screen-tournament", "/#/screen/tournament?ws=demo"],
    ["screen-infra", "/#/screen/infra?ws=demo"],
  ];
  for (const m of ["stale", "empty", "down"] as Mode[]) {
    await setMode(m);
    await new Promise((r) => setTimeout(r, 40_000));
    for (const lang of (QUICK || m !== "down" ? ["zh-CN"] : ["zh-CN", "en-US"]) as Lang[]) {
      const c = await open(browser, "1080p", lang);
      for (const [view, route] of views) await shot(c, `prom-${m}`, view, { route, full: !view.startsWith("screen-") });
      await c.ctx.close();
    }
  }
  await setMode("normal");
  writeFileSync(join(OUT, "done.txt"), new Date().toISOString());
});

