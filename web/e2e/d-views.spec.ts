import { expect, test, type Browser, type Page } from "@playwright/test";
import { mkdirSync } from "node:fs";
import { BASE, PASSWORD } from "./server";
import { DEVICE_TARGETS, STATIC_SEATS, draft, setStage, signInAdmin } from "./monitor";

// V2.0-D product acceptance on the real chain: the Go binary, its SQLite
// store, the deterministic fake Prometheus (fakeprom.ts: fixed per-address
// Ping profiles on wall-clock timestamps) and the demo SNMP inventory.
// No fixture or scenario exists in the product; every value asserted here
// went through the runtimes, the live snapshot and the views. With
// E2E_SCREENSHOTS=<dir> the bilingual multi-resolution screenshots are
// written there (never committed).
//
// Deterministic data (fakeprom PROFILES): seats 1-1, 1-2, 2-3 good; 1-3
// lossy (every 3rd probe lost, so its status alternates); 2-1 down; 2-2
// slow (95 ms). Devices: core-1, fw-1, stage-a, ISP-A good; stage-b slow;
// log-server down. Every other seat has no discovered player.

const SHOTS = process.env.E2E_SCREENSHOTS;
if (SHOTS) mkdirSync(SHOTS, { recursive: true });

const SIZES = {
  "1080p": { width: 1920, height: 1080 },
  "1440p": { width: 2560, height: 1440 },
  "4k": { width: 3840, height: 2160 },
  mobile: { width: 390, height: 844 },
} as const;
type Size = keyof typeof SIZES;

const key = (name: string) => {
  const d = DEVICE_TARGETS.find((x) => x.name === name);
  if (!d) throw new Error(name);
  return `${d.job}:${d.address}`;
};

const teamSize = (layout: string) => (layout === "match-5v5" ? 5 : layout === "tournament-6" ? 3 : 4);

// A seat of the layout with no discovered player (players are 1-1..2-3).
const undiscoveredSeat = (layout: string) => (teamSize(layout) >= 4 ? "1-4" : "3-1");

async function nodes(page: Page): Promise<{ id: string; name: string; kind: string }[]> {
  const live = await (await page.request.get("/api/v2/workspaces/demo/live")).json();
  return live.data.domains.topology.body.nodes;
}

// V1 team order per layout (librenms+grafana/bigscreen/pages.js).
const V1_LAYOUTS: Record<string, number[][]> = {
  "match-5v5": [[1, 2]],
  // tournament-6: V1 id and order; 3 players per team (Owner, 2026-12).
  "tournament-6": [[1, 2, 3], [4, 5, 6]],
  "tournament-64-2layer": [[9, 10, 11, 12, 13, 14, 15, 16], [1, 2, 3, 4, 5, 6, 7, 8]],
  "tournament-64-233": [[11, 12, 13, 14, 15, 16], [5, 6, 7, 8, 9, 10], [1, 2, 3, 4]],
  "tournament-64-332": [[13, 14, 15, 16], [7, 8, 9, 10, 11, 12], [1, 2, 3, 4, 5, 6]],
};

async function open(browser: Browser, size: Size, lang: "zh-CN" | "en-US", user = "admin") {
  const ctx = await browser.newContext({ locale: lang, viewport: SIZES[size], deviceScaleFactor: 1 });
  const page = await ctx.newPage();
  await page.goto("/#/infra");
  await page.locator('input[name="username"]').fill(user);
  await page.locator('input[name="password"]').fill(PASSWORD);
  // Wait for the stored preference: it can switch the language after the
  // first render (an earlier test may have stored the other language).
  const prefs = page.waitForResponse((r) => r.url().endsWith("/api/v2/me/preferences") && r.request().method() === "GET");
  await page.getByTestId("login-submit").click();
  await prefs;
  await expect(page.getByTestId("language-select")).toBeVisible();
  // The stored preference may be another language and applies after the
  // first render: set this one until it sticks.
  const want = lang === "zh-CN" ? "中文" : "English";
  await expect(async () => {
    if (!((await page.getByTestId("language-select").textContent()) ?? "").includes(want)) {
      await page.getByTestId("language-select").click();
      await page.getByTestId(`language-select-${lang}`).click();
    }
    await expect(page.getByTestId("language-select")).toContainText(want, { timeout: 1000 });
    await page.waitForTimeout(300);
    await expect(page.getByTestId("language-select")).toContainText(want, { timeout: 100 });
  }).toPass({ timeout: 10_000 });
  return { ctx, page };
}

async function shot(page: Page, name: string, fullPage = false) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage });
}

async function noOverflow(page: Page, vertical: boolean) {
  const m = await page.evaluate(() => ({
    sw: document.documentElement.scrollWidth,
    sh: document.documentElement.scrollHeight,
    w: window.innerWidth,
    h: window.innerHeight,
    // The outermost elements that stick out on the right, for diagnosis.
    wide: [...document.querySelectorAll("body *")]
      .filter((e) => e.getBoundingClientRect().right > window.innerWidth + 1 && !(e.parentElement && e.parentElement.getBoundingClientRect().right > window.innerWidth + 1))
      .slice(0, 5)
      .map((e) => `${e.tagName.toLowerCase()}[${e.getAttribute("data-testid") ?? e.className}] ${Math.round(e.getBoundingClientRect().right)}`),
  }));
  expect(m.sw, `horizontal scroll at ${page.url()}: ${m.wide.join("; ")}`).toBeLessThanOrEqual(m.w);
  if (vertical) expect(m.sh, "vertical overflow").toBeLessThanOrEqual(m.h);
}

// Text that does not fit is clipped (scrollWidth > clientWidth) in nav
// buttons and panel titles.
async function noTruncation(page: Page, selector: string) {
  const clipped = await page.$$eval(selector, (els) => els.filter((e) => e.scrollWidth > e.clientWidth + 1).map((e) => e.textContent));
  expect(clipped, "truncated text").toEqual([]);
}

test("top navigation replaces the left navigation; views, language and URL state are kept", async ({ browser }) => {
  const { ctx, page } = await open(browser, "1080p", "zh-CN");
  for (const v of ["infra", "event", "ping", "topology", "diag", "admin", "health"]) await expect(page.getByTestId(`top-${v}`)).toBeVisible();
  await expect(page.locator("aside nav, nav[aria-orientation=vertical]")).toHaveCount(0);
  // Ping selection and a history range survive a language switch.
  await page.getByTestId("top-ping").click();
  await page.getByTestId(`ping-card-${key("core-1")}`).click();
  await page.getByTestId(`ping-card-${key("fw-1")}`).click();
  await page.getByTestId("time-w3600").click();
  await page.getByTestId("time-history").click();
  await expect(page.getByTestId("time-picker")).toHaveAttribute("data-mode", "history");
  const url = page.url();
  await page.getByTestId("language-select").click();
  await page.getByTestId("language-select-en-US").click();
  await expect(page.getByTestId("top-ping")).toHaveText(/Ping/);
  await expect(page.getByTestId("top-infra")).toHaveText(/Infra/);
  expect(page.url()).toBe(url);
  await expect(page.getByTestId("time-picker")).toHaveAttribute("data-mode", "history");
  await expect(page.getByTestId("ping-stats").locator("tbody tr")).toHaveCount(2);
  await noTruncation(page, "header nav button");
  await page.getByTestId("time-back-live").click();
  await expect(page.getByTestId("time-picker")).toHaveAttribute("data-mode", "live");
  await ctx.close();
});

test("top bar entries: open alerts, pre-match check and fullscreen screens, on a laptop and a phone", async ({ browser }) => {
  const { ctx, page } = await open(browser, "1080p", "zh-CN");
  // Below 1800 px the entries move to a second row; nothing sticks out.
  for (const width of [1920, 1440, 1280]) {
    await page.setViewportSize({ width, height: 900 });
    for (const id of ["top-alerts", "top-precheck", "top-screens"]) await expect(page.getByTestId(id)).toBeVisible();
    // The charts follow a smaller window one frame later (ResizeObserver).
    await expect(() => noOverflow(page, false)).toPass({ timeout: 5_000 });
  }
  await page.getByTestId("top-screens").click();
  for (const kind of ["tournament", "infra", "ping"]) await expect(page.getByTestId(`top-screen-${kind}`)).toHaveAttribute("href", `#/screen/${kind}?ws=demo`);
  const [screen] = await Promise.all([ctx.waitForEvent("page"), page.getByTestId("top-screen-infra").click()]);
  await expect(screen.getByTestId("screen-infra")).toBeVisible();
  await screen.close();
  await expect(page.getByTestId("top-screen-infra")).toHaveCount(0);
  await page.getByTestId("top-alerts").click();
  await expect(page.getByTestId("view-diagnostics")).toHaveAttribute("data-tool", "alerts");
  await page.getByTestId("top-precheck").click();
  await expect(page.getByTestId("precheck")).toBeVisible();
  await ctx.close();
  const m = await open(browser, "mobile", "zh-CN");
  await expect(m.page.getByTestId("top-alerts")).toBeVisible();
  await expect(m.page.getByTestId("top-precheck")).toHaveCount(0);
  await m.page.getByTestId("nav-menu").click();
  await m.page.getByTestId("top-screens").click();
  await expect(m.page.getByTestId("top-screen-tournament")).toBeVisible();
  await noOverflow(m.page, false);
  await m.page.getByTestId("top-precheck").click();
  await expect(m.page.getByTestId("precheck")).toBeVisible();
  await m.ctx.close();
});

test("Infra on real data: configured lines without a traffic source are unknown (never zero), device Ping from the runtime, HA and gateways", async ({ browser }) => {
  const { ctx, page } = await open(browser, "1080p", "zh-CN");
  await page.goto("/#/diag?tool=infra");
  await expect(page.getByTestId("view-infra")).toHaveAttribute("data-status", "valid");
  for (const id of ["manual:ISP-A", "manual:ISP-B"]) {
    // Unbound line (no WAN interface identity): no samples, not zero.
    await expect(page.getByTestId(`wan-${id}-rx`)).toContainText("—");
    await expect(page.getByTestId(`wan-${id}-zero`)).toHaveCount(0);
    await expect(page.getByTestId(`wan-${id}-chart`)).toHaveAttribute("data-failed", "true");
    await expect(page.getByTestId(`wan-${id}-chart-failed`)).toContainText("未绑定");
  }
  // V1 overview: device Ping (measured) and uptime (no SNMP uptime source
  // in this chain: shown as unknown, not invented).
  await expect(page.getByTestId(`device-${key("core-1")}-rtt`)).toContainText("ms");
  await expect(page.getByTestId(`device-${key("core-1")}`)).toHaveAttribute("data-state", "normal");
  await expect(page.getByTestId(`device-${key("stage-b")}`)).toHaveAttribute("data-state", "degraded");
  await expect(page.getByTestId(`device-${key("stage-b")}-rtt`)).toContainText("95");
  await expect(page.getByTestId(`device-${key("log-server")}`)).toHaveAttribute("data-state", "critical");
  await expect(page.getByTestId(`device-${key("log-server")}-rtt`)).toContainText("—");
  // One device state reads the same on every page.
  await expect(page.getByTestId(`device-${key("stage-b")}`)).toContainText("变慢");
  await expect(page.getByTestId(`device-${key("log-server")}`)).toContainText("不通");
  await page.goto("/#/ping?view=table");
  await expect(page.getByTestId(`ping-row-${key("stage-b")}`)).toContainText("变慢");
  await expect(page.getByTestId(`ping-row-${key("log-server")}`)).toContainText("不通");
  await page.goto("/#/infra");
  await expect(page.getByTestId(`device-${key("core-1")}-uptime`)).toContainText("—");
  // HA pair from the plan. UX-17: the VIP's ICMP reachability comes from
  // its own probe (the same series as the Ping view: fw-1, good), even
  // without a firewall_vip gateway entry; the units have no samples in
  // this chain and stay unknown (never healthy).
  await expect(page.getByTestId("fw-unit-fw-a")).toBeVisible();
  await expect(page.getByTestId("fw-unit-fw-b")).toBeVisible();
  await expect(page.getByTestId("fw-vip-state")).toHaveAttribute("data-state", "normal");
  await expect(page.getByTestId("fw-unit-fw-a").getByTestId("fw-unit-fw-a-reach")).toHaveAttribute("data-state", "unknown");
  await expect(page.getByTestId("remote-ob-off")).toBeVisible();
  await expect(page.getByTestId("gw-icmp:core|192.0.2.1")).toContainText("ms");
  // The summary is not healthy while a key domain is unknown (D-R02).
  await expect(page.getByTestId("infra-health")).not.toHaveAttribute("data-state", "normal");
  // D-F01 WAN history: unbound lines have no attributed generation, so the
  // whole range is gaps (never zero traffic). UI-R2 (O6): the history is
  // opened on demand, below the live lines.
  await expect(page.getByTestId("wan-history")).toHaveCount(0);
  await page.getByTestId("wan-history-toggle").click();
  await expect(page.getByTestId("wan-history-charts")).toBeVisible();
  for (const id of ["manual:ISP-A", "manual:ISP-B"]) {
    await expect(page.getByTestId(`wan-history-pick-${id}`)).toHaveAttribute("aria-pressed", "true");
    await expect(page.getByTestId(`wan-history-line-${id}`)).not.toHaveAttribute("data-gaps", "0");
  }
  const hist = await page.request.get("/api/v2/workspaces/demo/infra/wan/history?line=manual:ISP-A&range=15m");
  expect(hist.status()).toBe(200);
  const hb = (await hist.json()).data;
  expect(hb.lines[0].in_points).toBe(0);
  expect(hb.lines[0].points.every((p: { in_bps: number | null }) => p.in_bps === null)).toBe(true);
  await page.getByTestId("wan-history-pick-manual:ISP-B").click();
  await expect(page.getByTestId("wan-history-line-manual:ISP-B")).toHaveCount(0);
  await shot(page, "infra-1080p-zh-CN", true);
  await ctx.close();
});

test("the console opens on the infrastructure screen under its menu, without entry cards; a phone lists the switches before the traffic", async ({ browser }) => {
  const { ctx, page } = await open(browser, "1080p", "zh-CN");
  await page.goto("/");
  await expect(page.getByTestId("view-infra")).toHaveAttribute("data-status", "valid");
  await expect(page.getByTestId("top-infra")).toHaveAttribute("aria-current", "page");
  await expect(page.getByTestId("wall-switches")).toBeVisible();
  await expect(page.getByTestId("wall-gateways")).toContainText("log-server");
  // The screen shows its own fixed 15 minutes.
  await expect(page.getByTestId("time-picker")).toHaveCount(0);
  await noOverflow(page, false);
  await shot(page, "infra-landing-1080p-zh-CN");
  await ctx.close();
  const m = await open(browser, "mobile", "zh-CN");
  await m.page.goto("/#/infra");
  const list = await m.page.getByTestId("wall-switches").boundingBox();
  const traffic = await m.page.getByTestId("wall-traffic").boundingBox();
  expect(list && traffic && list.y < traffic.y).toBe(true);
  // The names keep their room next to the numbers.
  const row = m.page.getByTestId("wall-gateways").locator("tbody tr", { hasText: "log-server" }).locator("td").first();
  expect(await row.locator("span.truncate").evaluate((e) => e.scrollWidth <= e.clientWidth + 1)).toBe(true);
  await noOverflow(m.page, false);
  await shot(m.page, "infra-landing-mobile-zh-CN", true);
  await m.ctx.close();
});

test("lines and devices in the diagnostics: faults first in their list, a phone folds the normal devices", async ({ browser }) => {
  const { ctx, page } = await open(browser, "1080p", "zh-CN");
  await page.goto("/#/diag?tool=infra");
  await expect(page.getByTestId("diag-tab-infra")).toHaveAttribute("aria-selected", "true");
  await expect(page.getByTestId("view-infra")).toHaveAttribute("data-status", "valid");
  // In its list the slow switch stands before the normal one.
  const order = await page.getByTestId("infra-access").locator("[data-testid^=device-][data-state]").evaluateAll((els) => els.map((e) => e.getAttribute("data-state")));
  expect(order[0]).toBe("degraded");
  // The rest of a device opens on a click.
  const uptime = page.getByTestId(`device-${key("core-1")}-uptime`);
  await expect(uptime).toBeHidden();
  await page.getByTestId(`device-${key("core-1")}`).locator("summary").click();
  await expect(uptime).toBeVisible();
  await page.getByTestId("diag-tab-dhcp").click();
  await expect(page.getByTestId("view-infra")).toHaveCount(0);
  await ctx.close();
  const m = await open(browser, "mobile", "zh-CN");
  await m.page.goto("/#/diag?tool=infra");
  await expect(m.page.getByTestId(`device-${key("log-server")}`)).toBeVisible();
  await expect(m.page.getByTestId(`device-${key("core-1")}`)).toBeHidden();
  await m.page.getByTestId("infra-show-normal").click();
  await expect(m.page.getByTestId(`device-${key("core-1")}`)).toBeVisible();
  await noOverflow(m.page, false);
  await m.ctx.close();
});

test("Ping: V1 groups and 5/4/1 columns, compare at most 4, real states, lost vs measured", async ({ browser }) => {
  for (const [size, cols] of [["1080p", 5], ["mobile", 1]] as const) {
    const { ctx, page } = await open(browser, size, "en-US");
    await page.goto("/#/ping");
    await expect(page.getByTestId("view-ping")).toHaveAttribute("data-status", "valid");
    const tpl = await page.locator(".ping-wall").first().evaluate((e) => getComputedStyle(e).gridTemplateColumns.split(" ").length);
    expect(tpl).toBe(cols);
    await noOverflow(page, false);
    if (size === "1080p") {
      for (const g of ["Core", "FW", "ISP", "Stage", "Server"]) await expect(page.getByTestId(`ping-section-${g}`)).toBeVisible();
      // Players are on the event view, not on the Ping wall.
      await expect(page.locator("[data-testid^=ping-card-player-ping]")).toHaveCount(0);
      await expect(page.getByTestId(`ping-card-${key("log-server")}`)).toHaveAttribute("data-reading", "lost");
      await expect(page.getByTestId(`ping-card-${key("log-server")}`)).toHaveAttribute("data-state", "critical");
      await expect(page.getByTestId(`ping-card-${key("stage-b")}`)).toHaveAttribute("data-state", "degraded");
      await expect(page.getByTestId(`ping-card-${key("core-1")}`)).toHaveAttribute("data-reading", "ok");
      // Loss over the V1 60 s window, from samples at the job interval.
      await expect(page.getByTestId(`ping-card-${key("core-1")}`)).toContainText("0.0%");
      // log-server is not an inventory device: its samples count from its
      // authorization window (the Apply), so loss stays unknown until 80%
      // of the 60 s window is covered — then it is measured, not invented.
      await expect(page.getByTestId(`ping-card-${key("log-server")}`)).toContainText("100.0%", { timeout: 75_000 });
      for (const n of ["core-1", "fw-1", "stage-a", "stage-b"]) await page.getByTestId(`ping-card-${key(n)}`).click();
      await expect(page.getByTestId("ping-stats").locator("tbody tr")).toHaveCount(4);
      // A fifth target cannot join the comparison (V1 maxCompared = 4).
      await expect(page.getByTestId(`ping-card-${key("ISP-A")}`)).toBeDisabled();
      // D-F01: the V1 CSV export of the compared targets over the range.
      const href = await page.getByTestId("ping-export-csv").getAttribute("href");
      expect(href).toContain("/ping/history.csv?target=");
      const csv = await page.request.get(href ?? "");
      expect(csv.status()).toBe(200);
      expect(csv.headers()["content-type"]).toContain("text/csv");
      await expect(page.getByTestId("ping-custom-empty")).toBeVisible();
      await shot(page, "ping-1080p-en-US", true);
    }
    await ctx.close();
  }
  const { ctx, page } = await open(browser, "1440p", "en-US");
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto("/#/ping");
  expect(await page.locator(".ping-wall").first().evaluate((e) => getComputedStyle(e).gridTemplateColumns.split(" ").length)).toBe(4);
  await ctx.close();
});

test("tournament screens on every V1 layout (applied, D-R01): team order, real seat states, trends, D-R02 counts, one screen at 1080p/1440p/4K", async ({ browser }) => {
  test.setTimeout(600_000);
  const sess = await signInAdmin();
  const original = (await (await fetch(`${BASE}/api/v2/workspaces/demo`, { headers: { Cookie: sess.cookie } })).json()).data as { stage_layout: string; stage_groups: number[][] };
  test.info().attach("original stage", { body: JSON.stringify(original) });
  try {
    await tournamentLayouts(browser, sess);
  } finally {
    await setStage(sess, original.stage_layout, original.stage_groups);
  }
});

async function tournamentLayouts(browser: Browser, sess: Awaited<ReturnType<typeof signInAdmin>>) {
  for (const [id, rows] of Object.entries(V1_LAYOUTS)) {
    await setStage(sess, id, rows);
    for (const lang of ["zh-CN", "en-US"] as const) {
      for (const size of ["1080p", "1440p", "4k"] as const) {
        if (lang === "en-US" && size !== "1080p") continue;
        const { ctx, page } = await open(browser, size, lang);
        await page.goto(`/#/screen/tournament?lang=${lang}`);
        const screen = page.getByTestId("tournament-screen");
        await expect(screen).toHaveAttribute("data-layout", id);
        await expect(screen).toHaveAttribute("data-seats", "valid");
        await expect(page.getByTestId("time-picker")).toHaveCount(0);
        for (const [ri, row] of rows.entries()) {
          await expect
            .poll(() => page.getByTestId(`screen-row-${ri}`).locator("[data-team]").evaluateAll((els) => els.map((e) => Number(e.getAttribute("data-team")))))
            .toEqual(row);
        }
        const teams = rows.flat().length;
        await expect(page.locator("li[data-testid^=seat-]")).toHaveCount(teams * teamSize(id));
        await expect(screen.locator("[data-team] canvas")).toHaveCount(id === "match-5v5" ? 10 : teams);
        // Real states from the fake Prometheus profiles. Right after the
        // layout Apply the seat runtime rebinds; until its next Ping cycle
        // the seats are honestly stale (never healthy).
        await expect(page.getByTestId("seat-1-1")).toHaveAttribute("data-state", "normal", { timeout: 45_000 });
        await expect(page.getByTestId("seat-1-1")).toHaveAttribute("data-trend", "ok", { timeout: 45_000 });
        // RC.4: a seat never successfully probed is grey (offline_expired,
        // V1 red grace), not red; red needs a recent trusted success.
        await expect(page.getByTestId("seat-2-1")).toHaveAttribute("data-state", "unknown");
        await expect(page.getByTestId("seat-2-1")).toHaveAttribute("data-status", "offline_expired");
        await expect(page.getByTestId("seat-2-2")).toHaveAttribute("data-status", "latency");
        await expect(page.getByTestId("seat-1-1-ip")).toHaveText(STATIC_SEATS["1-1"] ?? "");
        // D-R02: a seat without a player is never counted as healthy.
        const undiscovered = page.getByTestId(`seat-${undiscoveredSeat(id)}`);
        await expect(undiscovered).toBeVisible();
        await expect(undiscovered).not.toHaveAttribute("data-state", "normal");
        const normal = Number(await screen.getAttribute("data-normal"));
        expect(normal).toBeGreaterThanOrEqual(3);
        expect(normal).toBeLessThanOrEqual(4);
        // RC.4 D2: the online count is the unique reachable seats of the
        // layout (1-1, 1-2, 2-2 high latency, 2-3; 2-1 never answers) out
        // of every seat of the layout.
        await expect(page.getByTestId("screen-online")).toHaveAttribute("data-total", String(teams * teamSize(id)));
        const online = Number(await page.getByTestId("screen-online").getAttribute("data-online"));
        expect(online).toBeGreaterThanOrEqual(4);
        expect(online).toBeLessThanOrEqual(5);
        // RC.4 D5: one fixed 0-10 ms axis.
        await expect(screen).toHaveAttribute("data-ymax", "10");
        // UX-03 / RC.4 D1: with Prometheus answering there is no notice.
        await expect(page.getByTestId("screen-source")).toHaveAttribute("data-source", "ok");
        await expect(page.getByTestId("screen-source")).toBeHidden();
        // RC.4 D1: no navigation, Workspace switcher or product title.
        await expect(page.getByTestId("workspace-select")).toHaveCount(0);
        await expect(page.getByTestId("top-infra")).toHaveCount(0);
        // UX-05: the seat text scales with the screen (it was capped at 18px).
        const seatPx = await page.getByTestId("seat-1-1").locator("a, div").first().evaluate((e) => parseFloat(getComputedStyle(e).fontSize));
        if (size === "4k") expect(seatPx).toBeGreaterThan(24);
        if (size === "1080p") expect(seatPx).toBeGreaterThanOrEqual(13);
        await expect(screen.getByTestId("infra-device-ping")).toHaveCount(0);
        await noOverflow(page, true);
        await noTruncation(page, "[data-testid=screen-title], [data-testid$=-ip]");
        await shot(page, `screen-tournament-${id}-${size}-${lang}`);
        await ctx.close();
      }
    }
  }
  // Anomalies keep their position; a seat opens its latency analysis with
  // the disconnections of the range (seat 2-1 is down).
  const { ctx, page } = await open(browser, "1080p", "zh-CN");
  await page.goto("/#/event");
  await expect(page.getByTestId("seat-2-1-ip")).toHaveText(STATIC_SEATS["2-1"] ?? "");
  await page.getByTestId("seat-2-1-link").click();
  await expect(page.getByTestId("view-diagnostics")).toBeVisible();
  await expect(page.getByTestId("diag-team")).toHaveValue("2");
  await expect(page.getByTestId("diag-seat")).toHaveValue("1");
  await expect(page.getByTestId("diag-address")).toContainText(STATIC_SEATS["2-1"] ?? "");
  await expect(page.getByTestId("diag-chart")).toHaveAttribute("data-failed", "false");
  await expect(page.getByTestId("diag-chart").locator("canvas")).toHaveCount(1);
  await expect(page.getByTestId("diag-outages").locator("li").first()).toBeVisible();
  await expect(page.getByTestId("diag-stats")).toContainText("100.0%");
  // A healthy seat: no disconnection in the range.
  await page.goto("/#/diag?team=1&seat=1");
  await expect(page.getByTestId("diag-address")).toContainText(STATIC_SEATS["1-1"] ?? "");
  await expect(page.getByTestId("diag-no-outages")).toBeVisible();
  // D-F01: real DHCP / iPerf panels. The E2E stack configures no DHCP
  // server and leaves iPerf off: honest states, never simulated data.
  // UI-R2 (O8): each tool has its own tab.
  await page.getByTestId("diag-tab-dhcp").click();
  await expect(page.getByTestId("dhcp-state")).toHaveAttribute("data-state", "unconfigured");
  await expect(page.getByTestId("dhcp-unconfigured")).toBeVisible();
  await expect(page.getByTestId("dhcp-pools")).toHaveCount(0);
  await page.getByTestId("diag-tab-iperf").click();
  await expect(page.getByTestId("iperf-disabled")).toBeVisible();
  await expect(page.getByTestId("iperf-start")).toHaveCount(0);
  // V2.1: device logs from V2's own syslog intake. The E2E stack sends no
  // switch logs: an honest empty list (or intake off), with the search an
  // Admin may use.
  await page.getByTestId("diag-tab-logs").click();
  await expect(page.getByTestId("diag-logs")).toBeVisible();
  await expect(page.getByTestId("logs-empty").or(page.getByTestId("logs-off"))).toBeVisible();
  await expect(page.getByTestId("logs-search")).toBeVisible();
  await expect(page.getByTestId("logs-row")).toHaveCount(0);
  await ctx.close();
}

test("event view is read-only for referees: it shows the applied layout; fullscreen and Kiosk follow; no layout or order controls", async ({ browser }) => {
  const { ctx, page } = await open(browser, "1080p", "zh-CN");
  const detail = await (await page.request.get("/api/v2/workspaces/demo")).json();
  const configured: string = detail.data.stage_layout;
  expect(Object.keys(V1_LAYOUTS)).toContain(configured);
  await page.goto("/#/event");
  await expect(page.getByTestId("view-event")).toHaveAttribute("data-configured", configured);
  await expect(page.getByTestId("tournament-screen")).toHaveAttribute("data-layout", configured);
  // RC.4 D1: the header holds the way back and the event name only.
  await expect(page.getByTestId("screen-title")).toHaveText(detail.data.workspace.name);
  await expect(page.getByTestId("screen-exit")).toBeVisible();
  for (const id of ["event-mode-live", "event-mode-precheck", "workspace-select", "screen-clock", "open-screen-tournament"]) await expect(page.getByTestId(id)).toHaveCount(0);
  // No configuration on the referees' page, even for an administrator.
  for (const id of ["event-edit-order", "event-change-layout", "team-order-editor", "event-preview"]) await expect(page.getByTestId(id)).toHaveCount(0);
  await expect(page.locator("[data-testid^=layout-]")).toHaveCount(0);
  // D-F04: the event view keeps the WAN panel and shows no switch Ping or
  // uptime tiles; navigation stays on top (no permanent left rail).
  await expect(page.getByTestId("screen-traffic")).toBeVisible();
  await expect(page.locator("[data-testid^=device-]")).toHaveCount(0);
  await expect(page.locator("aside nav, [data-testid=side-nav]")).toHaveCount(0);
  // D-R01: a URL cannot override the applied stage.
  await page.goto("/#/screen/tournament?ws=demo&layout=match-5v5");
  await expect(page.getByTestId("tournament-screen")).toHaveAttribute("data-layout", configured);
  await ctx.close();
  // A viewer sees the event layout and has no 本场布局 tab in 管理.
  const v = await open(browser, "1080p", "zh-CN", "view");
  await v.page.goto("/#/event");
  await expect(v.page.getByTestId("view-event")).toHaveAttribute("data-configured", /.+/);
  await expect(v.page.getByTestId("seat-1-1")).toHaveAttribute("data-state", "normal");
  await v.page.goto("/#/admin?tab=stage");
  await expect(v.page.getByTestId("nav-stage")).toHaveCount(0);
  await expect(v.page.getByTestId("stage-setup")).toHaveCount(0);
  await v.ctx.close();
});

test("pre-match check on real discovery: ready seats, offline seat with its reason, undiscovered seats never ready", async ({ browser }) => {
  const { ctx, page } = await open(browser, "1080p", "zh-CN");
  const layout = (await (await page.request.get("/api/v2/workspaces/demo")).json()).data.stage_layout as string;
  const total = V1_LAYOUTS[layout].flat().length * teamSize(layout);
  // RC.4 D1: the pre-check is no tab of the event page any more; its old
  // deep link still opens it.
  await page.goto("/#/event?mode=precheck");
  const board = page.getByTestId("precheck");
  await expect(board).toHaveAttribute("data-total", String(total));
  await expect(board).toHaveAttribute("data-status", "valid");
  await expect(board).toHaveAttribute("data-discovery", "static_only");
  for (const s of ["1-1", "1-2", "2-2", "2-3"]) await expect(page.getByTestId(`precheck-seat-${s}`)).toHaveAttribute("data-readiness", "ready");
  await expect(page.getByTestId("precheck-seat-2-1")).toHaveAttribute("data-readiness", "no_ping");
  await expect(page.getByTestId("precheck-problem-2-1")).toContainText(STATIC_SEATS["2-1"] ?? "");
  // Seats without a discovered player cannot be confirmed (D-R02).
  await expect(page.getByTestId(`precheck-seat-${undiscoveredSeat(layout)}`)).toHaveAttribute("data-readiness", "unknown");
  const ready = Number(await board.getAttribute("data-ready"));
  expect(ready).toBeGreaterThanOrEqual(4);
  expect(ready).toBeLessThanOrEqual(5);
  await expect(page.getByTestId("precheck-verdict")).toContainText("未就绪");
  // Static discovery cannot verify link state: said so.
  await expect(page.getByTestId("precheck-unverified")).toBeVisible();
  // D-F05 readiness chain: every layout seat is expected; an undiscovered
  // seat stops at "discovered"; probed seats reach a valid sample (loss
  // needs 80 % of the 300 s window, so "real loss" may still be missing);
  // static entries are never a verified port; no source fault here.
  await expect(page.getByTestId("precheck-stage-expected")).toHaveAttribute("data-n", String(total));
  await expect(page.getByTestId(`precheck-seat-${undiscoveredSeat(layout)}`)).toHaveAttribute("data-stage", "discovered");
  for (const s of ["1-1", "2-1"]) {
    await expect(page.getByTestId(`precheck-seat-${s}`)).toHaveAttribute("data-stage", /^(real_loss|complete)$/);
    await expect(page.getByTestId(`precheck-seat-${s}`)).toHaveAttribute("data-unverified", "true");
    await expect(page.getByTestId(`precheck-seat-${s}`)).toHaveAttribute("data-source-fault", "false");
  }
  expect(Number(await page.getByTestId("precheck-stage-valid_sample").getAttribute("data-n"))).toBeGreaterThanOrEqual(5);
  await expect(page.getByTestId("precheck-flag-source_fault")).toHaveAttribute("data-n", "0");
  await expect(page.getByTestId(`precheck-problem-stage-${undiscoveredSeat(layout)}`)).toContainText("已发现座位");
  // Teams in the stage order of the event layout.
  const order = await page.getByTestId("precheck-row-0").locator("[data-testid^=precheck-team-]").evaluateAll((els) => els.map((e) => Number(e.getAttribute("data-testid")?.split("-")[2])));
  expect(order).toEqual(V1_LAYOUTS[layout][0]);
  await noOverflow(page, false);
  await shot(page, "event-precheck");
  await page.getByTestId("screen-exit").click();
  await expect(page.getByTestId("tournament-screen")).toBeVisible();
  await ctx.close();
  // A viewer (referee account without configuration rights) has the check too.
  const v = await open(browser, "1080p", "en-US", "view");
  await v.page.goto("/#/event?mode=precheck");
  await expect(v.page.getByTestId("precheck-summary")).toContainText("Connected");
  await expect(v.page.getByTestId("precheck-seat-2-1")).toHaveAttribute("data-readiness", "no_ping");
  await v.ctx.close();
});

test("D-R03: a draft whose seat runtime layout differs from the event layout fails pre-flight and cannot be applied", async ({ request }) => {
  const sess = await signInAdmin();
  const current = (await (await request.get("/api/v2/workspaces/demo", { headers: { Cookie: sess.cookie } })).json()).data.stage_layout as string;
  const other = current === "tournament-6" ? "match-5v5" : "tournament-6";
  const { draftId, preflight, revision } = await draft(sess, (c) => {
    c.bigscreen = { ...(c.bigscreen ?? {}), layout: other, stage_groups: V1_LAYOUTS[other] };
  });
  expect(preflight.ok).toBe(false);
  expect(JSON.stringify(preflight)).toContain("players_stage_mismatch");
  const r = await request.post("/api/v2/workspaces/demo/config/apply", {
    headers: { Cookie: sess.cookie, "X-CSRF-Token": sess.csrf },
    data: { draft_id: draftId, preflight_id: preflight.id, expected_revision: revision, request_key: `e2e-dr03-${Date.now()}` },
  });
  expect(r.ok()).toBe(false);
  // Nothing changed: the event layout is the one before.
  const after = (await (await request.get("/api/v2/workspaces/demo", { headers: { Cookie: sess.cookie } })).json()).data.stage_layout;
  expect(after).toBe(current);
});

test("event layout and team positions are set in 管理 → 本场布局 (all layouts, 5v5 included): draft → pre-flight → apply; event view, fullscreen and Kiosk follow", async ({ browser }) => {
  const { ctx, page } = await open(browser, "1080p", "zh-CN");
  const original = (await (await page.request.get("/api/v2/workspaces/demo")).json()).data.stage_layout as string;
  const rowOrder = (p: Page, ri: number, scope = "") =>
    p.locator(`${scope} [data-testid=screen-row-${ri}]`).locator("[data-team]").evaluateAll((els) => els.map((e) => Number(e.getAttribute("data-team"))));
  const applyDraft = async () => {
    await expect(page).toHaveURL(/#\/admin\?tab=config&draft=/);
    await expect(page.getByTestId("diff-table")).toContainText("/bigscreen/");
    await page.getByTestId("run-preflight").click();
    await expect(page.getByTestId("preflight-result")).toHaveAttribute("data-ok", "true");
    await page.getByTestId("apply").click();
    await expect(page.getByTestId("tracked-operation")).toHaveAttribute("data-state", "applied", { timeout: 30_000 });
  };
  const setStage = async (layoutId: string, edit: (ed: ReturnType<Page["getByTestId"]>) => Promise<void>) => {
    await page.goto("/#/admin?tab=stage");
    await expect(page.getByTestId("stage-setup")).toBeVisible();
    await page.getByTestId(`stage-layout-${layoutId}`).click();
    const ed = page.getByTestId("team-order-editor");
    await expect(ed).toHaveAttribute("data-layout", layoutId);
    await edit(ed);
    await shot(page, `admin-stage-${layoutId}`);
    // A new layout is a draft (pre-flight, apply); positions within the
    // applied layout are one display apply.
    if (await ed.getByTestId("order-save").count()) {
      await ed.getByTestId("order-save").click();
      await applyDraft();
    } else if (await ed.getByTestId("order-apply").isEnabled()) {
      await ed.getByTestId("order-apply").click();
      await expect(page.getByTestId("display-applied")).toBeVisible({ timeout: 15_000 });
    }
  };

  // 5v5 can be the event layout, with the two sides swapped; the preview
  // in 管理 shows the order before it is saved.
  await setStage("match-5v5", async (ed) => {
    await ed.getByTestId("order-slot-0-0").selectOption("2");
    await expect(ed.getByTestId("order-slot-0-1")).toHaveValue("1"); // swapped, still a permutation
    await expect.poll(() => rowOrder(page, 0, "[data-testid=stage-preview]")).toEqual([2, 1]);
  });
  let detail = (await (await page.request.get("/api/v2/workspaces/demo")).json()).data;
  expect(detail.stage_layout).toBe("match-5v5");
  expect(detail.stage_groups).toEqual([[2, 1]]);
  await page.goto("/#/event");
  await expect(page.getByTestId("tournament-screen")).toHaveAttribute("data-layout", "match-5v5");
  await expect.poll(() => rowOrder(page, 0)).toEqual([2, 1]);

  // A 64-team arrangement decided on site: rows keep their physical sizes;
  // the order inside them follows the draft, and reset restores V1 order.
  await setStage("tournament-64-233", async (ed) => {
    await ed.getByTestId("order-slot-2-0").selectOption("4");
    await ed.getByTestId("order-reset").click();
    await expect(ed.getByTestId("order-slot-2-0")).toHaveValue("1");
    await ed.getByTestId("order-slot-2-0").selectOption("4");
    await ed.getByTestId("order-slot-0-0").selectOption("16");
  });
  detail = (await (await page.request.get("/api/v2/workspaces/demo")).json()).data;
  const want = [[16, 12, 13, 14, 15, 11], [5, 6, 7, 8, 9, 10], [4, 2, 3, 1]];
  expect(detail.stage_layout).toBe("tournament-64-233");
  expect(detail.stage_groups).toEqual(want);
  for (const url of ["/#/event", "/#/screen/tournament?ws=demo"]) {
    await page.goto(url);
    await expect(page.getByTestId("tournament-screen")).toHaveAttribute("data-layout", "tournament-64-233");
    for (const [ri, row] of want.entries()) await expect.poll(() => rowOrder(page, ri)).toEqual(row);
  }
  await shot(page, "event-referee-233-custom");
  // Reopening 管理 → 本场布局 starts from the applied order; another layout
  // starts from its physical order; discarding returns to the applied one.
  await page.goto("/#/admin?tab=stage");
  await expect(page.getByTestId("order-slot-0-0")).toHaveValue("16");
  await expect(page.getByTestId("order-apply")).toBeDisabled();
  await expect(page.getByTestId("order-save")).toHaveCount(0);
  // RC.4 H: positions within the applied layout are a display change: one
  // click, no draft, no pre-flight page; the server classifies it.
  const rev0 = (await (await page.request.get("/api/v2/workspaces/demo/config")).json()).data.revision.revision;
  await page.getByTestId("order-slot-1-0").selectOption("6");
  await page.getByTestId("order-apply").click();
  await expect(page.getByTestId("display-applied")).toBeVisible({ timeout: 15_000 });
  await expect(page).toHaveURL(/#\/admin\?tab=stage/);
  const moved = [[16, 12, 13, 14, 15, 11], [6, 5, 7, 8, 9, 10], [4, 2, 3, 1]];
  await expect.poll(async () => (await (await page.request.get("/api/v2/workspaces/demo")).json()).data.stage_groups).toEqual(moved);
  expect((await (await page.request.get("/api/v2/workspaces/demo/config")).json()).data.revision.revision).toBeGreaterThan(rev0);
  await expect(page.getByTestId("order-apply")).toBeDisabled();
  await page.getByTestId("order-slot-1-0").selectOption("5");
  await page.getByTestId("order-apply").click();
  await expect.poll(async () => (await (await page.request.get("/api/v2/workspaces/demo")).json()).data.stage_groups).toEqual(want);
  // Team names: a name per number, saved the same way; the event screen
  // titles the team with it and keeps the number small.
  // An event screen already open follows without a reload (RC.4 H4).
  const watcher = await ctx.newPage();
  await watcher.goto("/#/event");
  await expect(watcher.getByTestId("team-16-name")).toHaveText(/TEAM 16/i);
  await expect(page.getByTestId("order-apply")).toHaveAttribute("aria-busy", "false"); // the position change is confirmed
  await page.getByTestId("team-name-16").fill("Alpha 战队");
  const saved = Date.now();
  const posted = page.waitForResponse((r) => r.url().endsWith("/config/display")).then(() => Date.now() - saved);
  await page.getByTestId("team-names-save").click();
  await expect(watcher.getByTestId("team-16-name")).toHaveText("Alpha 战队", { timeout: 5_000 });
  console.log(`RC4-H team name reached the open screen in ${Date.now() - saved} ms (display API answered in ${await posted} ms)`);
  await expect(page.getByTestId("display-applied")).toBeVisible();
  expect((await (await page.request.get("/api/v2/workspaces/demo/projections/bigscreen")).json()).data.team_names).toEqual({ "16": "Alpha 战队" });
  await expect(watcher.getByTestId("team-16-number")).toBeVisible();
  await expect(watcher.getByTestId("team-12-name")).toHaveText(/TEAM 12/i);
  await expect(watcher.getByTestId("team-12-number")).toHaveCount(0);
  page.once("dialog", (d) => void d.accept());
  await page.getByTestId("team-names-clear").click();
  await expect(watcher.getByTestId("team-16-name")).toHaveText(/TEAM 16/i, { timeout: 5_000 });
  await expect.poll(async () => (await (await page.request.get("/api/v2/workspaces/demo/projections/bigscreen")).json()).data.team_names).toEqual({});
  await watcher.close();
  await page.getByTestId("stage-layout-tournament-64-332").click();
  await expect(page.getByTestId("order-slot-0-0")).toHaveValue("13");
  await page.getByTestId("order-discard").click();
  await expect(page.getByTestId("team-order-editor")).toHaveAttribute("data-layout", "tournament-64-233");
  await expect(page.getByTestId("order-slot-0-0")).toHaveValue("16");
  // Unsaved positions: leaving the tab asks first.
  await page.getByTestId("order-slot-1-0").selectOption("6");
  page.once("dialog", (d) => void d.dismiss());
  await page.getByTestId("nav-config").click();
  await expect(page.getByTestId("stage-setup")).toBeVisible();
  await page.getByTestId("order-discard").click();
  await expect(page.getByTestId("order-slot-1-0")).toHaveValue("5");
  await page.getByTestId("nav-config").click();
  await expect(page.getByTestId("config-page")).toBeVisible();

  const csrf = await page.evaluate(() => sessionStorage.getItem("monitor.csrf"));
  const issued = await page.request.post("/api/v2/workspaces/demo/kiosk-credentials", { data: { ttl_seconds: 3600 }, headers: { "X-CSRF-Token": csrf ?? "" } });
  const token = (await issued.json()).data.token as string;
  const kctx = await browser.newContext({ locale: "zh-CN" });
  const kiosk = await kctx.newPage();
  await kiosk.goto(`/#kiosk=${token}`);
  await expect(kiosk.getByTestId("tournament-screen")).toHaveAttribute("data-layout", "tournament-64-233");
  for (const [ri, row] of want.entries()) await expect.poll(() => rowOrder(kiosk, ri)).toEqual(row);
  // D-R04: real seat states, but no address and no link on the Kiosk.
  await expect(kiosk.getByTestId("seat-2-1")).toHaveAttribute("data-status", "offline_expired", { timeout: 45_000 });
  await expect(kiosk.locator("[data-testid$=-ip], [data-testid$=-link]")).toHaveCount(0);
  await expect(kiosk.locator("body")).not.toContainText(/\b10\.99\.\d+\.\d+\b/);
  // D-F01: the Kiosk WAN panel comes from event_wan (names and rates only).
  await expect(kiosk.getByTestId("screen-traffic")).toBeVisible();
  await expect(kiosk.getByTestId("screen-wan-0")).toContainText("ISP-");
  await expect(kiosk.getByTestId("screen-wan-0")).toHaveAttribute("data-state", "unknown");
  await expect(kiosk.locator("[data-testid^=screen-wan-manual]")).toHaveCount(0);
  await kctx.close();

  // Restore the layout the other tests expect, in its physical order.
  await setStage(original, async (ed) => {
    await ed.getByTestId("order-reset").click();
  });
  await ctx.close();
});

test("infra and Ping fullscreen screens: no navigation, LIVE locked, no overflow; stays valid and does not jump across live updates", async ({ browser }) => {
  for (const lang of ["zh-CN", "en-US"] as const) {
    for (const size of ["1080p", "1440p", "4k"] as const) {
      const { ctx, page } = await open(browser, size, lang);
      for (const kind of ["infra", "ping"]) {
        await page.goto(`/#/screen/${kind}?lang=${lang}`);
        await expect(page.getByTestId(`screen-${kind}`)).toBeVisible();
        await expect(page.getByTestId("top-infra")).toHaveCount(0);
        await noOverflow(page, false);
        await shot(page, `screen-${kind}-${size}-${lang}`);
      }
      await ctx.close();
    }
  }
  const { ctx, page } = await open(browser, "1080p", "zh-CN");
  await page.goto("/#/screen/infra");
  await expect(page.getByTestId("infra-firewall")).toBeVisible();
  const boxes = async () => page.locator("[data-testid^=wan-][data-testid$=-chart], [data-testid=infra-firewall]").evaluateAll((els) => els.map((e) => e.getBoundingClientRect().toJSON()));
  const before = await boxes();
  expect(before.length).toBeGreaterThan(1);
  // Three refresh cycles: the snapshot never lapses into stale between
  // refreshes (infra cadence vs tick jitter) and nothing moves.
  for (let i = 0; i < 12; i++) {
    await expect(page.getByTestId("view-infra")).toHaveAttribute("data-status", "valid");
    await page.waitForTimeout(1000);
  }
  expect(await boxes()).toEqual(before);
  await ctx.close();
});

test("infrastructure screen: the slow switch first among its neighbours, the server that is down first and red with its address, no empty cells for what is not configured", async ({ browser }) => {
  const { ctx, page } = await open(browser, "1080p", "zh-CN");
  await page.goto("/#/screen/infra?ws=demo");
  const switches = page.getByTestId("wall-switches");
  await expect(switches).toContainText("1 台变慢");
  const order = await switches.locator("[data-testid^=device-][data-state]").evaluateAll((els) => els.map((e) => [e.textContent, e.getAttribute("data-state")]));
  expect(order[0]?.[0]).toContain("stage-b");
  expect(order[0]?.[1]).toBe("degraded");
  await expect(page.getByTestId("wall-down")).toHaveCount(0);
  const first = page.getByTestId("wall-gateways").locator("tbody tr").first();
  await expect(first).toContainText("log-server");
  await expect(first).toContainText("192.0.2.60");
  await expect(first).toHaveAttribute("data-state", "critical");
  // Two lines, no VLAN and no tunnel configured: two cells.
  await expect(page.getByTestId("wall-traffic").locator("section")).toHaveCount(2);
  await noOverflow(page, false);
  await shot(page, "screen-infra-wall-1080p-zh-CN");
  await ctx.close();
});

test("topology on real data: URL-selected Inspector with Ping and ports, port evidence, resize, locate, mobile fullscreen detail", async ({ browser }) => {
  const { ctx, page } = await open(browser, "1080p", "en-US");
  await page.goto("/#/topology");
  // Node statuses come from Ping and expire before the structural refresh
  // (15 s): the view stays valid across both cycles.
  for (let i = 0; i < 16; i++) {
    await expect(page.getByTestId("view-topology")).toHaveAttribute("data-status", "valid");
    await page.waitForTimeout(1000);
  }
  // RC.4 I: the business main chain by default: configured ISP lines and
  // the HA pair joined by dashed logical links, discovered links solid; the
  // discovered graph is one click away.
  const canvas = page.getByTestId("topo-canvas");
  await expect(canvas).toHaveAttribute("data-mode", "business");
  await expect(page.getByTestId("topo-legend")).toBeVisible();
  expect(Number(await canvas.getAttribute("data-logical"))).toBeGreaterThanOrEqual(4); // 2 ISP lines × 2 firewall units
  const physical = Number(await canvas.getAttribute("data-physical"));
  await shot(page, "topology-business-1080p-en-US");
  await page.getByTestId("topo-view-discovered").click();
  await expect(page).toHaveURL(/view=discovered/);
  await expect(canvas).toHaveAttribute("data-mode", "discovered");
  await expect(page.getByTestId("topo-legend")).toHaveCount(0);
  // The business view draws every discovered link between the devices it
  // shows, and no more (no invented cable).
  expect(physical).toBe(Number(await canvas.getAttribute("data-physical")));
  await page.getByTestId("topo-view-business").click();
  await expect(canvas).toHaveAttribute("data-mode", "business");
  const ns = await nodes(page);
  const core = ns.find((n) => n.name === "core-1");
  if (!core) throw new Error("no core-1");
  await page.goto(`/#/topology?node=${core.id}`);
  await expect(page.getByTestId("inspector-switch")).toBeVisible();
  await expect(page.getByTestId("inspector-title")).toHaveText("core-1");
  await expect(page.getByTestId("inspector")).toContainText("192.0.2.1");
  const ports = page.getByTestId("inspector-ports");
  await expect(ports).toBeVisible();
  // A port opens its evidence and live counters (no counter source in this
  // chain: unknown, not zero).
  const live = await (await page.request.get("/api/v2/workspaces/demo/live")).json();
  const edge = live.data.domains.topology.body.edges[0];
  await page.goto(`/#/topology?node=${edge.b.device_id}&port=${edge.b.port_id}`);
  await expect(page.getByTestId("inspector-port")).toBeVisible();
  await expect(page.getByTestId("inspector-port")).toContainText(edge.b.port_name);
  await expect(page.getByTestId("inspector-port-fingerprint")).not.toBeEmpty();
  await expect(page.getByTestId("inspector-port-rx")).toContainText("—");
  const w0 = (await page.getByTestId("inspector").boundingBox())?.width ?? 0;
  const h = await page.getByTestId("inspector-resize").boundingBox();
  if (!h) throw new Error("no handle");
  await page.mouse.move(h.x + h.width / 2, h.y + 40);
  await page.mouse.down();
  await page.mouse.move(h.x - 120, h.y + 40, { steps: 4 });
  await page.mouse.up();
  expect((await page.getByTestId("inspector").boundingBox())?.width ?? 0).toBeGreaterThan(w0 + 60);
  const stageB = ns.find((n) => n.name === "stage-b");
  await page.getByTestId("topo-locate").fill("stage-b");
  await page.getByTestId("topo-locate").press("Enter");
  await expect(page).toHaveURL(new RegExp(`node=${stageB?.id}`));
  await shot(page, "topology-1080p-en-US");
  await page.getByTestId("inspector-close").click();
  await expect(page.getByTestId("inspector")).toHaveCount(0);
  await ctx.close();

  const m = await open(browser, "mobile", "zh-CN");
  await m.page.goto(`/#/topology?node=${core.id}`);
  await expect(m.page.getByTestId("inspector-title")).toHaveText("core-1");
  const box = await m.page.getByTestId("inspector").boundingBox();
  expect(box?.width).toBe(390);
  await shot(m.page, "topology-mobile-zh-CN");
  await m.ctx.close();
});

test("system health on real metrics, N/A for what is not measured; control keeps the configuration UI; viewers have no control", async ({ browser }) => {
  const { ctx, page } = await open(browser, "1080p", "zh-CN");
  await page.goto("/#/health");
  await expect(page.getByTestId("view-health")).toHaveAttribute("data-status", "valid");
  await expect(page.getByTestId("health-snapshotP95")).toContainText("ms");
  await expect(page.getByTestId("health-snapshotP95")).toHaveAttribute("data-state", "normal");
  await expect(page.getByTestId("health-sampleAge")).toHaveAttribute("data-state", "normal");
  await expect(page.getByTestId("health-mem")).not.toContainText("N/A");
  await expect(page.getByTestId("health-comp-ping")).toHaveAttribute("data-state", "ok");
  await expect(page.getByTestId("health-comp-players")).toHaveAttribute("data-state", "ok");
  // UX-04: Prometheus is a component of its own; answering, it is ok.
  await expect(page.getByTestId("health-comp-prometheus")).toHaveAttribute("data-state", "ok");
  await expect(page.getByTestId("health-prometheus")).toHaveAttribute("data-state", "normal");
  for (const id of ["disk", "apPing", "syslog"]) await expect(page.getByTestId(`health-${id}`)).toContainText("N/A");
  await page.goto("/#/admin");
  await expect(page.getByTestId("nav-config")).toBeVisible();
  await expect(page.getByTestId("active-revision")).toBeVisible();
  await page.getByTestId("nav-import").click();
  await expect(page.getByTestId("control-import")).toBeVisible();
  await ctx.close();
  // A viewer has no configuration entries (server-enforced roles).
  const v = await open(browser, "1080p", "zh-CN", "view");
  await v.page.goto("/#/admin");
  await expect(v.page.getByTestId("nav-config")).toHaveCount(0);
  await expect(v.page.getByTestId("nav-import")).toHaveCount(0);
  await v.ctx.close();
});

test("the release bundle carries no fixture or scenario data", async ({ page }) => {
  await page.goto("/");
  const scripts = await page.$$eval("script[src]", (els) => els.map((e) => (e as HTMLScriptElement).src));
  expect(scripts.length).toBeGreaterThan(0);
  for (const src of scripts) {
    const body = await (await page.request.get(src)).text();
    expect(body).not.toMatch(/scenario=|playerLoss|preMatch|sourceDown|FixtureProvider|192\.0\.2\.101/);
  }
});

test("bilingual screenshots of every view at 1080p, 1440p, 4K and mobile", async ({ browser }) => {
  test.skip(!SHOTS, "screenshots only with E2E_SCREENSHOTS");
  test.setTimeout(600_000);
  for (const lang of ["zh-CN", "en-US"] as const) {
    for (const size of ["1080p", "1440p", "4k", "mobile"] as const) {
      const { ctx, page } = await open(browser, size, lang);
      const core = (await nodes(page)).find((n) => n.name === "core-1");
      for (const [name, path] of [
        ["event", "/#/event"],
        ["event-precheck", "/#/event?mode=precheck"],
        ["admin-stage", "/#/admin?tab=stage"],
        ["infra", "/#/infra"],
        ["diag-infra", "/#/diag?tool=infra"],
        ["ping", `/#/ping?sel=${key("core-1")},${key("stage-b")}`],
        ["topology", `/#/topology?node=${core?.id ?? ""}`],
        ["diag", "/#/diag?team=2&seat=1"],
        ["admin", "/#/admin"],
        ["health", "/#/health"],
      ] as const) {
        await page.goto(path);
        await page.waitForTimeout(800);
        await noOverflow(page, false);
        await shot(page, `${name}-${size}-${lang}`, size === "mobile");
      }
      await ctx.close();
    }
  }
});
