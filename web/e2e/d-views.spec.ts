import { expect, test, type Browser, type Page } from "./test";
import { mkdirSync } from "node:fs";
import { BASE, PASSWORD } from "./server";
import { topBarFaults } from "./top-bar";
import { DEVICE_TARGETS, STATIC_SEATS, draft, setStage, signInAdmin } from "./monitor";
import { openModule, revision, save } from "./config-nav";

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
  await page.goto("/#/admin");
  await page.locator('input[name="username"]').fill(user);
  await page.locator('input[name="password"]').fill(PASSWORD);
  // Wait for the stored preference: it can switch the language after the
  // first render (an earlier test may have stored the other language).
  const prefs = page.waitForResponse((r) => r.url().endsWith("/api/v2/me/preferences") && r.request().method() === "GET");
  await page.getByTestId("login-submit").click();
  await prefs;
  await expect(page.getByTestId("logout")).toBeVisible();
  await page.goto("/#/infra");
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

test("top bar: the open alerts, on a laptop and a phone", async ({ browser }) => {
  const { ctx, page } = await open(browser, "1080p", "zh-CN");
  // One line of controls at every width; nothing sticks out.
  for (const width of [1920, 1440, 1280]) {
    await page.setViewportSize({ width, height: 900 });
    await expect(page.getByTestId("top-alerts")).toBeVisible();
    // The charts follow a smaller window one frame later (ResizeObserver).
    await expect(() => noOverflow(page, false)).toPass({ timeout: 5_000 });
    expect(await topBarFaults(page)).toEqual([]);
  }
  await page.getByTestId("top-alerts").click();
  await expect(page.getByTestId("view-diagnostics")).toHaveAttribute("data-tool", "alerts");
  await ctx.close();
  const m = await open(browser, "mobile", "zh-CN");
  await expect(m.page.getByTestId("top-alerts")).toBeVisible();
  expect(await topBarFaults(m.page)).toEqual([]);
  await m.page.getByTestId("nav-menu").click();
  await expect(m.page.getByTestId("top-ping")).toBeVisible();
  await noOverflow(m.page, false);
  await m.ctx.close();
});

// The red of the open alerts reaches past the count, however long it is.
for (const [lang, word] of [["zh-CN", "告警"], ["en-US", "Alerts"]] as const)
  test(`top bar: the red of the open alerts holds the count (${lang})`, async ({ browser }) => {
    const { ctx, page } = await open(browser, "1080p", lang);
    for (const [n, told] of [[1, "1"], [2, "2"], [50, "50+"]] as const) {
      await page.unroute("**/workspaces/*/alerts?*");
      await page.route("**/workspaces/*/alerts?*", (r) =>
        r.fulfill({ json: { data: { events: Array.from({ length: n }, (_, i) => ({ id: `e${i}`, key: `k${i}`, category: "infra", subject: "sw", detail: {}, problem_since: new Date().toISOString(), opened_at: new Date().toISOString(), resolved_at: null, resolution: null, acked_at: null, delivery: "" })) } } }),
      );
      await page.goto("/#/ping");
      await page.reload();
      const button = page.getByTestId("top-alerts");
      await expect(button).toHaveText(`${word}${told}`);
      const m = await button.evaluate((el) => {
        const box = el.getBoundingClientRect();
        const text = document.createRange();
        text.selectNodeContents(el);
        const parts = [...text.getClientRects()];
        const css = getComputedStyle(el);
        return { left: Math.min(...parts.map((r) => r.left)) - box.left, right: box.right - Math.max(...parts.map((r) => r.right)), top: Math.min(...parts.map((r) => r.top)) - box.top, bottom: box.bottom - Math.max(...parts.map((r) => r.bottom)), width: box.width, red: css.backgroundColor };
      });
      console.log(`alerts ${lang} ${told}: ${JSON.stringify(m)}`);
      expect(m.red).not.toBe("rgba(0, 0, 0, 0)");
      for (const side of [m.left, m.right]) expect(side, `${told}: ${JSON.stringify(m)}`).toBeGreaterThanOrEqual(6);
      for (const side of [m.top, m.bottom]) expect(side, `${told}: ${JSON.stringify(m)}`).toBeGreaterThanOrEqual(2);
    }
    await ctx.close();
  });

// How long a switch runs, to the hour, on one line and whole, in the table of
// a few switches and in the short list of many, on a screen and a phone.
for (const [lang, told] of [["zh-CN", "128天23小时"], ["en-US", "128d 23h"]] as const)
  test(`infrastructure page: the uptime of a switch has its hours (${lang})`, async ({ browser }) => {
    for (const size of ["1080p", "mobile"] as const)
      for (const more of [0, 40]) {
        const { ctx, page } = await open(browser, size, lang);
        await page.route("**/api/v2/workspaces/demo/stream*", (r) => r.abort());
        await page.route("**/api/v2/workspaces/demo/live*", async (route) => {
          const r = await route.fetch();
          // eslint-disable-next-line @typescript-eslint/no-explicit-any
          const j = (await r.json()) as any;
          for (const d of Object.values(j.data.domains) as { valid_until?: string }[]) if (d.valid_until) d.valid_until = new Date(Date.now() + 600_000).toISOString();
          const targets = j.data.domains.ping.body.targets as { id: string; key: string; name: string; address: string; group: string; device_id?: string; state: string }[];
          const core = targets.find((x) => x.group === "core");
          if (core) for (let i = 1; i <= more; i++) targets.push({ ...core, id: `sw${i}`, key: `infra-dist-ping|10.9.0.${i}`, group: "distribution", name: `WUTAI-SW-${i}`, address: `10.9.0.${i}`, device_id: "", state: "up" });
          const ok = (value: number) => ({ value, state: "ok" });
          j.data.domains.infra.body.snapshot.resources = targets
            .filter((x) => ["core", "distribution", "stage"].includes(x.group))
            .map((x) => ({ id: `res-${x.address}`, name: x.name, address: x.address, device_id: "", cpu_percent: ok(17), memory_used_fraction: ok(0.4), uptime_seconds: ok(128 * 86400 + 23 * 3600 + 900), error_ports: ok(0), discard_ports: ok(0) }));
          await route.fulfill({ response: r, json: j });
        });
        await page.goto("/#/infra");
        await page.reload();
        const where = `${size}, ${more} more`;
        const up = page.getByTestId("wall-switches").locator("[data-testid^=device-][data-testid$=-uptime]:visible");
        await expect(up.first(), where).toContainText(told);
        await page.waitForTimeout(500);
        const faults = await up.evaluateAll((els) =>
          els.flatMap((e) => {
            const text = document.createRange();
            text.selectNodeContents(e);
            const [t, box] = [text.getBoundingClientRect(), e.getBoundingClientRect()];
            const row = (e.closest("[data-state]") ?? e).getBoundingClientRect();
            const name = e.closest("[data-state]")?.querySelector(".truncate");
            const bad = [
              t.height > 1.9 * parseFloat(getComputedStyle(e).fontSize) ? "wrapped" : "",
              t.left < box.left - 1 || t.right > row.right + 1 ? "outside" : "",
              name && name.scrollWidth > name.clientWidth + 1 ? `name cut: ${name.textContent}` : "",
            ].filter(Boolean);
            return bad.length ? [`${e.textContent}: ${bad.join(", ")}`] : [];
          }),
        );
        expect(faults, where).toEqual([]);
        await noOverflow(page, false);
        await shot(page, `infra-uptime-${more}-${size}-${lang}`);
        await ctx.close();
      }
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
    await expect(page.getByTestId(`wan-${id}-chart-failed`)).toContainText("防火墙未匹配此线路");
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
  await page.goto("/#/diag?tool=infra");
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
  // Gateways only: a server has its Ping page and its alerts.
  await expect(page.getByTestId("wall-gateways")).toContainText("fw-1");
  await expect(page.getByTestId("view-infra")).not.toContainText("log-server");
  // Every row says its state in a word.
  const words = await page.getByTestId("way-state").allTextContents();
  expect(words.length).toBeGreaterThan(1);
  for (const w of words) expect(w).toMatch(/^(正常|延迟高|丢包|断线|不回 Ping|无数据)$/);
  // The screen shows its own fixed 15 minutes.
  await expect(page.getByTestId("time-picker")).toHaveCount(0);
  await noOverflow(page, false);
  await shot(page, "infra-landing-1080p-zh-CN");
  // A gateway leads to its latency on the Ping page.
  await page.getByTestId("wall-gateways").locator("tbody tr[data-testid^=gw-]").first().getByTestId("way-state").click();
  await expect(page.getByTestId("ping-compare-rtt")).toBeInViewport({ ratio: 0.9 });
  await expect(page.getByTestId("ping-stats").locator("tbody tr")).toHaveCount(1);
  await expect(page.getByTestId("ping-stats")).toContainText("ISP 网关");
  await ctx.close();
  const m = await open(browser, "mobile", "zh-CN");
  await m.page.goto("/#/infra");
  const list = await m.page.getByTestId("wall-switches").boundingBox();
  const traffic = await m.page.getByTestId("wall-traffic").boundingBox();
  expect(list && traffic && list.y < traffic.y).toBe(true);
  // The names keep their room next to the numbers.
  const row = m.page.getByTestId("wall-gateways").locator("tbody tr", { hasText: "fw-1" }).locator("td").first();
  expect(await row.locator(".truncate").first().evaluate((e) => e.scrollWidth <= e.clientWidth + 1)).toBe(true);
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
      // Only problems, and a search by name or address.
      await page.getByTestId("ping-only-bad").check();
      await expect(page.getByTestId(`ping-card-${key("log-server")}`)).toBeVisible();
      await expect(page.getByTestId(`ping-card-${key("core-1")}`)).toHaveCount(0);
      await page.getByTestId("ping-search").fill("no such device");
      await expect(page.getByTestId("ping-none-found")).toBeVisible();
      await page.getByTestId("ping-only-bad").uncheck();
      await page.getByTestId("ping-search").fill("CORE-1");
      await expect(page.getByTestId(`ping-card-${key("core-1")}`)).toBeVisible();
      await expect(page.getByTestId(`ping-card-${key("log-server")}`)).toHaveCount(0);
      await page.getByTestId("ping-search").fill("");
      // The chart of a device is on the screen as soon as it is picked, and
      // the others can still be reached.
      await page.getByTestId(`ping-card-${key("core-1")}`).click();
      await expect(page.getByTestId("ping-compare-rtt")).toBeInViewport({ ratio: 0.9 });
      for (const n of ["fw-1", "stage-a", "stage-b"]) await page.getByTestId(`ping-card-${key(n)}`).click();
      await expect(page.getByTestId("ping-stats").locator("tbody tr")).toHaveCount(4);
      // Beside the name what it is and its address, in the table and under
      // the charts; every name of the legend is there to read.
      await expect(page.getByTestId("ping-stats").locator("tbody tr").first()).toContainText(/core-1\s*Core\s*\d+\.\d+\.\d+\.\d+/);
      const names = page.getByTestId("ping-compare-rtt").locator(".u-legend tr:not(:first-child)");
      await expect(names.first()).toContainText(/core-1 Core \d+\.\d+\.\d+\.\d+/);
      const box = await page.getByTestId("ping-compare-rtt").boundingBox();
      for (const b of await names.evaluateAll((els) => els.map((e) => e.getBoundingClientRect().toJSON()))) expect(b.right <= (box?.x ?? 0) + (box?.width ?? 0) + 1 && b.bottom <= (box?.y ?? 0) + (box?.height ?? 0) + 1).toBe(true);
      // A fifth target cannot join the comparison (V1 maxCompared = 4).
      await expect(page.getByTestId(`ping-card-${key("ISP-A")}`)).toBeDisabled();
      // D-F01: the V1 CSV export of the compared targets over the range.
      const href = await page.getByTestId("ping-export-csv").getAttribute("href");
      expect(href).toContain("/ping/history.csv?target=");
      const csv = await page.request.get(href ?? "");
      expect(csv.status()).toBe(200);
      expect(csv.headers()["content-type"]).toContain("text/csv");
      await expect(page.getByTestId("ping-compare")).toBeVisible();
      await shot(page, "ping-1080p-en-US", true);
    }
    await ctx.close();
  }
  const { ctx, page } = await open(browser, "1440p", "en-US");
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto("/#/ping");
  await expect(page.getByTestId("view-ping")).toBeVisible();
  // The comparison is there only while something is selected.
  await expect(page.getByTestId("ping-compare")).toHaveCount(0);
  expect(await page.locator(".ping-wall").first().evaluate((e) => getComputedStyle(e).gridTemplateColumns.split(" ").length)).toBe(4);
  await ctx.close();
});

test("Ping: a device is added, changed and deleted on the page itself", async ({ browser }) => {
  const { ctx, page } = await open(browser, "mobile", "zh-CN");
  await page.goto("/#/ping?group=custom");
  await expect(page.getByTestId("ping-add")).toBeVisible();
  await page.getByTestId("ping-add").click();
  await page.getByTestId("ping-custom-name").fill("外网 DNS");
  // Already pinged: said in words, nothing is saved.
  await page.getByTestId("ping-custom-address").fill("192.0.2.60");
  await page.getByTestId("ping-custom-save").click();
  await expect(page.getByTestId("error")).toBeVisible();
  // Whether a name may lead inside is asked for names only.
  await page.getByTestId("ping-custom-address").fill("nas.example.lan");
  await expect(page.getByTestId("ping-custom-inside")).not.toBeChecked();
  await page.getByTestId("ping-custom-address").fill("10.77.0.53");
  await expect(page.getByTestId("ping-custom-inside")).toHaveCount(0);
  await page.getByTestId("ping-custom-save").click();
  await expect(page.getByTestId("ping-custom-form")).toHaveCount(0);
  const edit = page.locator("[data-testid^=ping-custom-edit-]");
  await expect(edit).toHaveCount(1, { timeout: 15_000 });
  await expect(page.getByTestId("ping-section-Custom")).toContainText("10.77.0.53");
  await noOverflow(page, false);
  await edit.click();
  await page.getByTestId("ping-custom-name").fill("DNS 2");
  await page.getByTestId("ping-custom-save").click();
  await expect(page.getByTestId("ping-section-Custom")).toContainText("DNS 2", { timeout: 15_000 });
  // The wall has no buttons.
  const wall = await ctx.newPage();
  await wall.goto("/ping");
  await expect(wall.getByTestId("ping-section-Custom")).toContainText("DNS 2", { timeout: 15_000 });
  await expect(wall.getByTestId("ping-add")).toHaveCount(0);
  await expect(wall.locator("[data-testid^=ping-custom-edit-]")).toHaveCount(0);
  await wall.close();
  await edit.click();
  await page.getByTestId("ping-custom-delete").click();
  await page.getByTestId("ping-custom-delete").click();
  await expect(edit).toHaveCount(0, { timeout: 15_000 });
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
        await page.goto("/#/event");
        const screen = page.getByTestId("tournament-screen");
        await expect(screen).toHaveAttribute("data-layout", id);
        await expect(screen).toHaveAttribute("data-seats", "valid");
        await expect(page.getByTestId("time-picker")).toHaveCount(0);
        // On a slow computer a page of up to 64 seats and up to 4K can be busy
        // drawing for more than 5 s before it answers.
        for (const [ri, row] of rows.entries()) {
          await expect
            .poll(() => page.getByTestId(`screen-row-${ri}`).locator("[data-team]").evaluateAll((els) => els.map((e) => Number(e.getAttribute("data-team")))), { timeout: 15_000 })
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
  // The player's history as a file, and any address instead of a seat.
  const csv = await page.request.get((await page.getByTestId("diag-export-csv").getAttribute("href")) ?? "");
  expect(csv.status()).toBe(200);
  expect(await csv.text()).toContain(STATIC_SEATS["1-1"] ?? "");
  await page.getByTestId("diag-ip").fill("192.0.2.60");
  await page.getByTestId("diag-ip").press("Enter");
  await expect(page.getByTestId("diag-address")).toContainText("192.0.2.60");
  await expect(page.getByTestId("diag-latency")).toContainText("log-server");
  await page.getByTestId("diag-ip").fill("198.51.100.250");
  await page.getByTestId("diag-ip").press("Enter");
  await expect(page.getByTestId("diag-state")).toContainText("198.51.100.250");
  await page.getByTestId("diag-seat").selectOption("1");
  await expect(page.getByTestId("diag-address")).toContainText(STATIC_SEATS["1-1"] ?? "");
  // D-F01: real DHCP / iPerf panels. The E2E stack configures no DHCP
  // server and no iPerf server of its own: honest states, never simulated data.
  // UI-R2 (O8): each tool has its own tab.
  await page.getByTestId("diag-tab-dhcp").click();
  await expect(page.getByTestId("dhcp-state")).toHaveAttribute("data-state", "unconfigured");
  await expect(page.getByTestId("dhcp-unconfigured")).toBeVisible();
  await expect(page.getByTestId("dhcp-pools")).toHaveCount(0);
  await page.getByTestId("diag-tab-iperf").click();
  // The public servers are there without any configuration, and an address
  // may be typed in.
  await expect(page.getByTestId("iperf-server").locator("option")).toHaveCount(24);
  await expect(page.getByTestId("iperf-start")).toBeEnabled();
  await page.getByTestId("iperf-server").selectOption("__custom");
  await expect(page.getByTestId("iperf-start")).toBeDisabled();
  await page.getByTestId("iperf-host").fill("10.1.2.3");
  await page.getByTestId("iperf-ports").fill("5201");
  const refused = page.waitForResponse((r) => r.url().endsWith("/diagnostics/iperf") && r.request().method() === "POST");
  await page.getByTestId("iperf-start").click();
  // An address on site stays refused until it is allowed.
  expect((await refused).status()).toBe(403);
  await expect(page.getByTestId("diag-iperf")).toContainText("内网地址不能测速");
  // V2.1: device logs from V2's own syslog intake. The E2E stack sends no
  // switch logs: an honest empty list (or intake off), with the search an
  // Admin may use.
  await page.getByTestId("diag-tab-logs").click();
  await expect(page.getByTestId("diag-logs")).toBeVisible();
  await expect(page.getByTestId("logs-empty").or(page.getByTestId("logs-off"))).toBeVisible();
  await expect(page.getByTestId("logs-search")).toBeVisible();
  await expect(page.getByTestId("logs-row")).toHaveCount(0);
  // The switch configuration check works in the page alone: a pasted
  // configuration, which holds passwords, is never sent.
  await page.getByTestId("diag-tab-check").click();
  const sent: string[] = [];
  page.on("request", (r) => {
    if (r.postData()) sent.push(r.url());
  });
  await page.getByTestId("check-access").fill("interface GigabitEthernet1/0/1\n switchport access vlan 41\n switchport mode access\n!\nend\n");
  await expect(page.getByTestId("check-found").locator("[data-code=bpduguard]")).toContainText("Gi1/0/1");
  expect(sent).toEqual([]);
  await ctx.close();
}

test("event view is read-only for referees: it shows the applied layout; the big screen follows; no layout or order controls", async ({ browser }) => {
  const { ctx, page } = await open(browser, "1080p", "zh-CN");
  const detail = await (await page.request.get("/api/v2/workspaces/demo")).json();
  const configured: string = detail.data.stage_layout;
  expect(Object.keys(V1_LAYOUTS)).toContain(configured);
  await page.goto("/#/event");
  await expect(page.getByTestId("view-event")).toHaveAttribute("data-configured", configured);
  await expect(page.getByTestId("tournament-screen")).toHaveAttribute("data-layout", configured);
  // RC.4 D1: the header holds the way back and the event name only.
  await expect(page.getByTestId("screen-title")).toHaveText(detail.data.workspace.name);
  await expect(page.getByTestId("screen-exit")).toHaveAttribute("href", "#/infra");
  for (const id of ["event-mode-live", "event-mode-precheck", "top-precheck", "workspace-select", "screen-clock", "open-screen-tournament"]) await expect(page.getByTestId(id)).toHaveCount(0);
  // No configuration on the referees' page, even for an administrator.
  for (const id of ["event-edit-order", "event-change-layout", "team-order-editor", "event-preview"]) await expect(page.getByTestId(id)).toHaveCount(0);
  await expect(page.locator("[data-testid^=layout-]")).toHaveCount(0);
  // D-F04: the event view keeps the WAN panel and shows no switch Ping or
  // uptime tiles; navigation stays on top (no permanent left rail).
  await expect(page.getByTestId("screen-traffic")).toBeVisible();
  await expect(page.locator("[data-testid^=device-]")).toHaveCount(0);
  await expect(page.locator("aside nav, [data-testid=side-nav]")).toHaveCount(0);
  // D-R01: a URL cannot override the applied stage.
  await page.goto("/event?ws=demo&layout=match-5v5");
  await expect(page.getByTestId("tournament-screen")).toHaveAttribute("data-layout", configured);
  await ctx.close();
  // A viewer sees the event layout and has no configuration.
  const v = await open(browser, "1080p", "zh-CN", "view");
  await v.page.goto("/#/event");
  await expect(v.page.getByTestId("view-event")).toHaveAttribute("data-configured", /.+/);
  await expect(v.page.getByTestId("seat-1-1")).toHaveAttribute("data-state", "normal");
  await v.page.goto("/#/admin?mod=event");
  await expect(v.page.getByTestId("control-workspaces")).toBeVisible();
  await expect(v.page.getByTestId("config-page")).toHaveCount(0);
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

test("event layout, positions and team names are set on the event page (all layouts, 5v5 included); event view and the big screen follow", async ({ browser }) => {
  test.setTimeout(180_000);
  const { ctx, page } = await open(browser, "1080p", "zh-CN");
  const original = (await (await page.request.get("/api/v2/workspaces/demo")).json()).data.stage_layout as string;
  const rowOrder = (p: Page, ri: number, scope = "") =>
    p.locator(`${scope} [data-testid=screen-row-${ri}]`).locator("[data-team]").evaluateAll((els) => els.map((e) => Number(e.getAttribute("data-team"))));
  const order = (ri: number) => page.getByTestId(`cfg-order-${ri}`);
  // Two team numbers clicked one after the other change places.
  const swap = async (a: number, b: number) => {
    await page.getByTestId(`cfg-team-${a}`).click();
    await expect(page.getByTestId(`cfg-team-${a}`)).toHaveAttribute("aria-pressed", "true");
    await page.getByTestId(`cfg-team-${b}`).click();
  };
  const setLayout = async (layoutId: string, edit: () => Promise<void>) => {
    await page.goto("/#/admin?mod=event");
    await page.getByTestId("cfg-layout").selectOption(layoutId);
    await edit();
    await shot(page, `admin-event-${layoutId}`);
    if ((await page.getByTestId("config-page").getAttribute("data-dirty")) === "true") await save(page);
  };

  // 5v5 can be the event layout, with the two sides swapped; the preview
  // shows the order before it is saved.
  await setLayout("match-5v5", async () => {
    await swap(1, 2);
    await expect(order(0)).toHaveAttribute("data-order", "2,1");
    await page.getByTestId("cfg-preview").locator("summary").click();
    await expect.poll(() => rowOrder(page, 0, "[data-testid=cfg-preview]")).toEqual([2, 1]);
  });
  let detail = (await (await page.request.get("/api/v2/workspaces/demo")).json()).data;
  expect(detail.stage_layout).toBe("match-5v5");
  expect(detail.stage_groups).toEqual([[2, 1]]);
  await page.goto("/#/event");
  await expect(page.getByTestId("tournament-screen")).toHaveAttribute("data-layout", "match-5v5");
  await expect.poll(() => rowOrder(page, 0)).toEqual([2, 1]);

  // A 64-team arrangement decided on site: rows keep their physical sizes;
  // the order inside them follows, and reset restores the V1 order.
  await setLayout("tournament-64-233", async () => {
    await expect(order(2)).toHaveAttribute("data-order", "1,2,3,4");
    await swap(1, 4);
    await expect(order(2)).toHaveAttribute("data-order", "4,2,3,1");
    await page.getByTestId("cfg-order-reset").click();
    await expect(order(2)).toHaveAttribute("data-order", "1,2,3,4");
    await swap(1, 4);
    await swap(11, 16);
  });
  detail = (await (await page.request.get("/api/v2/workspaces/demo")).json()).data;
  const want = [[16, 12, 13, 14, 15, 11], [5, 6, 7, 8, 9, 10], [4, 2, 3, 1]];
  expect(detail.stage_layout).toBe("tournament-64-233");
  expect(detail.stage_groups).toEqual(want);
  for (const url of ["/#/event", "/event?ws=demo"]) {
    await page.goto(url);
    await expect(page.getByTestId("tournament-screen")).toHaveAttribute("data-layout", "tournament-64-233");
    for (const [ri, row] of want.entries()) await expect.poll(() => rowOrder(page, ri)).toEqual(row);
  }
  await shot(page, "event-referee-233-custom");

  // The page starts from the applied order. Positions and names are saved
  // with the same button; an event screen already open follows without a
  // reload (RC.4 H4).
  await page.goto("/#/admin?mod=event");
  await expect(order(0)).toHaveAttribute("data-order", "16,12,13,14,15,11");
  await expect(page.getByTestId("config-save")).toBeDisabled();
  const rev0 = await revision(page);
  const watcher = await ctx.newPage();
  await watcher.goto("/#/event");
  await expect(watcher.getByTestId("team-16-name")).toHaveText(/TEAM 16/i);
  await swap(5, 6);
  await page.getByTestId("cfg-team.16").fill("Alpha 战队");
  const saved = Date.now();
  await page.getByTestId("config-save").click();
  await expect(watcher.getByTestId("team-16-name")).toHaveText("Alpha 战队", { timeout: 15_000 });
  console.log(`team name reached the open screen in ${Date.now() - saved} ms`);
  await expect(page.getByTestId("config-status")).toHaveAttribute("data-state", "applied", { timeout: 30_000 });
  const moved = [[16, 12, 13, 14, 15, 11], [6, 5, 7, 8, 9, 10], [4, 2, 3, 1]];
  expect((await (await page.request.get("/api/v2/workspaces/demo")).json()).data.stage_groups).toEqual(moved);
  await expect.poll(() => revision(page)).toBeGreaterThan(rev0);
  expect((await (await page.request.get("/api/v2/workspaces/demo/projections/bigscreen")).json()).data.team_names).toEqual({ "16": "Alpha 战队" });
  await expect(watcher.getByTestId("team-16-number")).toBeVisible();
  await expect(watcher.getByTestId("team-12-name")).toHaveText(/TEAM 12/i);
  await expect(watcher.getByTestId("team-12-number")).toHaveCount(0);

  // Pasted names: a wrong line is named and nothing is filled in.
  await page.getByTestId("cfg-paste").click();
  await page.getByTestId("cfg-paste-text").fill("1,Nova\n99,Nobody");
  await expect(page.getByTestId("cfg-paste-bad-2")).toBeVisible();
  await expect(page.getByTestId("cfg-paste-fill")).toBeDisabled();
  await page.getByTestId("cfg-paste-text").fill("1,Nova\n2\tFalcons");
  await page.getByTestId("cfg-paste-fill").click();
  await expect(page.getByTestId("cfg-team.1")).toHaveValue("Nova");
  await expect(page.getByTestId("cfg-team.2")).toHaveValue("Falcons");
  for (const n of [1, 2, 16]) await page.getByTestId(`cfg-team.${n}`).fill("");
  await swap(5, 6);
  await save(page);
  await expect(watcher.getByTestId("team-16-name")).toHaveText(/TEAM 16/i, { timeout: 15_000 });
  expect((await (await page.request.get("/api/v2/workspaces/demo")).json()).data.stage_groups).toEqual(want);
  await watcher.close();

  // Another layout starts from its physical order; dropping the change
  // returns to the applied one.
  await page.getByTestId("cfg-layout").selectOption("tournament-64-332");
  await expect(order(0)).toHaveAttribute("data-order", /^13,/);
  await page.getByTestId("config-drop").click();
  await page.getByTestId("ask-yes").click();
  await expect(page.getByTestId("cfg-layout")).toHaveValue("tournament-64-233");
  await expect(order(0)).toHaveAttribute("data-order", "16,12,13,14,15,11");

  const kctx = await browser.newContext({ locale: "zh-CN" });
  const wall = await kctx.newPage();
  await wall.goto("/event?ws=demo");
  await expect(wall.getByTestId("tournament-screen")).toHaveAttribute("data-layout", "tournament-64-233");
  for (const [ri, row] of want.entries()) await expect.poll(() => rowOrder(wall, ri)).toEqual(row);
  // D-R04: real seat states, but no address and no link on the big screen.
  await expect(wall.getByTestId("seat-2-1")).toHaveAttribute("data-status", "offline_expired", { timeout: 45_000 });
  await expect(wall.locator("[data-testid$=-ip]")).toHaveCount(0);
  await expect(wall.locator("body")).not.toContainText(/\b10\.99\.\d+\.\d+\b/);
  // D-F01: the WAN panel comes from event_wan (names and rates only).
  await expect(wall.getByTestId("screen-traffic")).toBeVisible();
  await expect(wall.getByTestId("screen-wan-0")).toContainText("ISP-");
  await expect(wall.getByTestId("screen-wan-0")).toHaveAttribute("data-state", "unknown");
  await expect(wall.locator("[data-testid^=screen-wan-manual]")).toHaveCount(0);
  await kctx.close();

  // Restore the layout the other tests expect, in its physical order.
  await setLayout(original, async () => {
    if (await page.getByTestId("cfg-order-reset").count()) await page.getByTestId("cfg-order-reset").click();
  });
  await ctx.close();
});

// One test for every size: six windows, their screenshots at up to 4K and the
// watching below do not fit into the time of one test on a slow computer.
for (const lang of ["zh-CN", "en-US"] as const)
  for (const size of ["1080p", "1440p", "4k"] as const)
    test(`infra and Ping fullscreen screens, ${size} ${lang}: no navigation, no overflow`, async ({ browser }) => {
      const { ctx, page } = await open(browser, size, lang);
      for (const kind of ["infra", "ping"]) {
        await page.goto(`/${kind}?ws=demo&lang=${lang}`);
        await expect(page.getByTestId(`screen-${kind}`)).toBeVisible();
        await expect(page.getByTestId("top-infra")).toHaveCount(0);
        await noOverflow(page, false);
        await shot(page, `screen-${kind}-${size}-${lang}`);
      }
      await ctx.close();
    });

test("infra fullscreen screen: LIVE locked, stays valid and does not jump across live updates", async ({ browser }) => {
  const { ctx, page } = await open(browser, "1080p", "zh-CN");
  await page.goto("/infra");
  await expect(page.getByTestId("infra-firewall")).toBeVisible();
  // The rows of the way out change places when their delay does (slowest
  // first, ux-rc3.spec.ts); the panels around them stay where they are.
  const boxes = async () => page.locator("[data-testid^=wan-][data-testid$=-chart], [data-testid=wall-switches], [data-testid=wall-gateways]").evaluateAll((els) => els.map((e) => e.getBoundingClientRect().toJSON()));
  const before = await boxes();
  expect(before.length).toBeGreaterThan(3);
  // Three refresh cycles: the snapshot never lapses into stale between
  // refreshes (infra cadence vs tick jitter) and nothing moves.
  for (let i = 0; i < 12; i++) {
    await expect(page.getByTestId("view-infra")).toHaveAttribute("data-status", "valid");
    await page.waitForTimeout(1000);
  }
  expect(await boxes()).toEqual(before);
  await ctx.close();
});

test("infrastructure screen: the slow switch first among its neighbours, the gateways without the servers, no empty cells for what is not configured", async ({ browser }) => {
  const { ctx, page } = await open(browser, "1080p", "zh-CN");
  await page.goto("/infra?ws=demo");
  const switches = page.getByTestId("wall-switches");
  await expect(switches).toContainText("1 台变慢");
  const order = await switches.locator("[data-testid^=device-][data-state]").evaluateAll((els) => els.map((e) => [e.textContent, e.getAttribute("data-state")]));
  expect(order[0]?.[0]).toContain("stage-b");
  expect(order[0]?.[1]).toBe("degraded");
  await expect(page.getByTestId("wall-down")).toHaveCount(0);
  await expect(page.getByTestId("wall-gateways")).toContainText("fw-1");
  await expect(page.getByTestId("view-infra")).not.toContainText("log-server");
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
  // the HA pair joined by dashed logical links, discovered links solid.
  const canvas = page.getByTestId("topo-canvas");
  await expect(page.getByTestId("topo-legend")).toBeVisible();
  expect(Number(await canvas.getAttribute("data-logical"))).toBeGreaterThanOrEqual(4); // 2 ISP lines × 2 firewall units
  const physical = Number(await canvas.getAttribute("data-physical"));
  await shot(page, "topology-business-1080p-en-US");
  expect(physical).toBeGreaterThan(0);
  // One picture: no view of what was discovered beside it.
  await expect(page.getByRole("tab")).toHaveCount(0);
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
  await page.goto("/#/admin");
  await openModule(page, "workspaces");
  await expect(page.getByTestId("control-workspaces")).toBeVisible();
  await ctx.close();
  // A viewer has no configuration entries (server-enforced roles).
  const v = await open(browser, "1080p", "zh-CN", "view");
  await v.page.goto("/#/admin");
  await expect(v.page.getByTestId("control-workspaces")).toBeVisible();
  await expect(v.page.getByTestId("config-page")).toHaveCount(0);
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
        ["infra", "/#/infra"],
        ["diag-infra", "/#/diag?tool=infra"],
        ["ping", `/#/ping?sel=${key("core-1")},${key("stage-b")}`],
        ["topology", `/#/topology?node=${core?.id ?? ""}`],
        ["diag", "/#/diag?team=2&seat=1"],
        ["admin-event", "/#/admin?mod=event"],
        ["admin-wan", "/#/admin?mod=wan"],
        ["admin-switches", "/#/admin?mod=switches"],
        ["admin-wireless", "/#/admin?mod=wireless"],
        ["admin-feishu", "/#/admin?mod=feishu"],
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
