import { expect, test, type Page } from "@playwright/test";
import { appendFileSync, mkdirSync } from "node:fs";
import { join } from "node:path";
import { PASSWORD, STAGES, applyDhcp, applyStage, signIn } from "./harness";

// RC.4 R04: one version-neutral measurement of the event screen and the
// DHCP workbench, run unchanged against the RC.3 binary (VB_MONITOR_BIN,
// VB_LABEL=RC.3) and the RC.4 binary, at 1920x1080 in Chinese, logged in.
// Only test IDs both versions have are used. Writes VB_OUT/metrics.jsonl.
// Synthetic data; numbers compare layouts, they are not field evidence.

const OUT = process.env.VB_OUT ?? "/tmp/monitor-visual-baseline";
const LABEL = process.env.VB_LABEL ?? "RC.4";
const ONLY = process.env.VB_METRICS ?? "";
mkdirSync(OUT, { recursive: true });

async function open(page: Page) {
  await page.goto("/#/admin");
  await page.locator('input[name="username"]').fill("admin");
  await page.locator('input[name="password"]').fill(PASSWORD);
  const prefs = page.waitForResponse((r) => r.url().endsWith("/api/v2/me/preferences") && r.request().method() === "GET");
  await page.locator('[data-testid="login-submit"]').click();
  await prefs;
  const csrf = (await page.evaluate(() => sessionStorage.getItem("monitor.csrf"))) ?? "";
  await page.request.put("/api/v2/me/preferences", { data: { language: "zh-CN", current_workspace: "demo" }, headers: { "X-CSRF-Token": csrf } });
  await page.reload();
}

// Share of the first screen covered by content: an 8 px grid of points;
// a point counts when the element under it is text, a chart, an image, a
// form control or a coloured data cell (not an empty container).
async function contentShare(page: Page) {
  return await page.evaluate(() => {
    const W = window.innerWidth,
      H = window.innerHeight;
    let n = 0,
      hit = 0;
    for (let y = 4; y < H; y += 8)
      for (let x = 4; x < W; x += 8) {
        n++;
        const el = document.elementFromPoint(x, y);
        if (!el) continue;
        const tag = el.tagName.toLowerCase();
        const own = [...el.childNodes].some((c) => c.nodeType === 3 && (c.textContent ?? "").trim());
        const media = ["canvas", "svg", "path", "rect", "line", "polyline", "img", "input", "select", "textarea", "button"].includes(tag);
        const cell = /^dhcp-ip-|^seat-|^dhcp-bar-/.test(el.getAttribute("data-testid") ?? "");
        if (own || media || cell) hit++;
      }
    return Math.round((hit / n) * 1000) / 10;
  });
}

function record(entry: Record<string, unknown>) {
  appendFileSync(join(OUT, "metrics.jsonl"), JSON.stringify({ label: LABEL, ...entry }) + "\n");
}

test("R04 metrics: event screen and DHCP, RC.3 vs RC.4", async ({ browser }) => {
  test.setTimeout(20 * 60_000);
  const sess = await signIn();
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1920, height: 1080 }, timezoneId: "Asia/Shanghai" });
  const page = await ctx.newPage();
  await open(page);
  for (const id of ["match-5v5", "tournament-6", "large-64", "large-64-2layer", "large-64-332"]) {
    if (ONLY && !ONLY.split(",").includes(id)) continue;
    const st = STAGES.find((s) => s.id === id)!;
    await applyStage(sess, st);
    await page.goto("/#/event");
    await expect(page.getByTestId("tournament-screen")).toHaveAttribute("data-seats", "valid", { timeout: 60_000 });
    await page.waitForTimeout(4000);
    const m = await page.evaluate(() => {
      const W = window.innerWidth,
        H = window.innerHeight;
      const screen = document.querySelector('[data-testid="tournament-screen"]')!.getBoundingClientRect();
      const rows = [...document.querySelectorAll('[data-testid^="screen-row-"]')].map((e) => e.getBoundingClientRect());
      const top = Math.min(...rows.map((r) => r.top));
      const bottom = Math.max(...rows.map((r) => r.bottom));
      const seats = [...document.querySelectorAll('[data-testid^="seat-"]')].filter((e) => /^seat-\d+-\d+$/.test(e.getAttribute("data-testid") ?? ""));
      const visible = seats.filter((e) => {
        const r = e.getBoundingClientRect();
        return r.height > 0 && r.top >= 0 && r.bottom <= H + 0.5 && r.left >= 0 && r.right <= W + 0.5;
      }).length;
      const clipBottom = Math.min(bottom, H);
      return {
        headerPx: Math.round(top), // viewport top to the first team row (title, counts, ISP / server band)
        screenTop: Math.round(screen.top),
        playerAreaPct: Math.round(((Math.max(0, clipBottom - Math.max(top, 0)) * W) / (W * H)) * 1000) / 10,
        seats: seats.length,
        visibleSeats: visible,
        overflowY: Math.max(0, document.documentElement.scrollHeight - H),
      };
    });
    record({ page: "event", stage: id, layout: st.layout, ...m, contentPct: await contentShare(page) });
  }
  if (!ONLY || ONLY.split(",").includes("dhcp")) {
    await applyDhcp(sess, "cisco_telnet");
    await page.goto("/#/diag?tool=dhcp");
    await expect(page.getByTestId("dhcp-pools")).toBeVisible({ timeout: 45_000 });
    await page.waitForTimeout(31_000);
    await page.getByTestId("dhcp-leases").click();
    await page.waitForTimeout(8_000);
    const d = await page.evaluate(() => ({
      overflowY: Math.max(0, document.documentElement.scrollHeight - window.innerHeight),
      leaseRowsVisible: [...document.querySelectorAll("tr")].filter((r) => {
        const b = r.getBoundingClientRect();
        return b.height > 0 && b.top >= 0 && b.bottom <= window.innerHeight;
      }).length,
      addressCellsVisible: [...document.querySelectorAll('[data-testid^="dhcp-ip-"]')].filter((e) => {
        const b = e.getBoundingClientRect();
        return b.top >= 0 && b.bottom <= window.innerHeight;
      }).length,
    }));
    record({ page: "dhcp", ...d, contentPct: await contentShare(page) });
  }
  await ctx.close();
});
