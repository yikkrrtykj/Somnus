import { expect, test, type Browser, type Page } from "@playwright/test";
import { appendFileSync, mkdirSync } from "node:fs";
import { join } from "node:path";
import { PASSWORD, STAGES, applyStage, seats, signIn, type Stage } from "./harness";
import { VB_PROM_PORT, type Mode } from "./scenario-prom";

// UI-R3 (Issue #199): qualification of the UI-R2 product screens on the
// real binary and the real frontend build (never the design prototype).
// Every capture records measurable facts next to its screenshot: overflow,
// clipped text, full IP coverage, Kiosk boundary and chart proportions.
// Output goes to VB_OUT (outside the repository).

const OUT = process.env.VB_OUT ?? "/tmp/monitor-visual-baseline";
const SHOTS = join(OUT, "ui-r3");
const FACTS = join(OUT, "ui-r3.jsonl");
mkdirSync(SHOTS, { recursive: true });

const SIZES = {
  "1440x900": { width: 1440, height: 900 },
  "1080p": { width: 1920, height: 1080 },
  "1440p": { width: 2560, height: 1440 },
  "4k": { width: 3840, height: 2160 },
  mobile: { width: 390, height: 844 },
} as const;
type Size = keyof typeof SIZES;
type Lang = "zh-CN" | "en-US";
const ONLY = process.env.UIR3_ONLY ?? "";
const SIZE_LIST = (process.env.UIR3_SIZES?.split(",") ?? Object.keys(SIZES)) as Size[];

async function csrf(page: Page): Promise<string> {
  return (await page.evaluate(() => sessionStorage.getItem("monitor.csrf"))) ?? "";
}

async function open(browser: Browser, size: Size, lang: Lang, user = "admin") {
  const ctx = await browser.newContext({ locale: lang, viewport: SIZES[size], deviceScaleFactor: 1, timezoneId: "Asia/Shanghai" });
  const page = await ctx.newPage();
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message.slice(0, 300)));
  page.on("console", (m) => {
    if (m.type() === "error") errors.push(m.text().slice(0, 300));
  });
  await page.goto("/#/infra");
  await page.locator('input[name="username"]').fill(user);
  await page.locator('input[name="password"]').fill(PASSWORD);
  const prefs = page.waitForResponse((r) => r.url().endsWith("/api/v2/me/preferences") && r.request().method() === "GET");
  await page.getByTestId("login-submit").click();
  await prefs;
  await page.request.put("/api/v2/me/preferences", { data: { language: lang, current_workspace: "demo" }, headers: { "X-CSRF-Token": await csrf(page) } });
  await page.reload();
  await expect(page.getByTestId("language-select")).toContainText(lang === "zh-CN" ? "中文" : "English", { timeout: 15_000 });
  // The unauthenticated probe before sign-in answers 401 by design.
  errors.length = 0;
  return { ctx, page, errors };
}

async function kioskToken(page: Page): Promise<string> {
  const r = await page.request.post(`/api/v2/workspaces/demo/kiosk-credentials`, { data: { ttl_seconds: 3600 }, headers: { "X-CSRF-Token": await csrf(page) } });
  return ((await r.json()) as { data: { token: string } }).data.token;
}

async function setMode(m: Mode) {
  await fetch(`http://127.0.0.1:${VB_PROM_PORT}/__vb/mode`, { method: "POST", body: JSON.stringify({ mode: m }) });
}

// Facts of the event screen as drawn.
async function screenFacts(page: Page) {
  return await page.evaluate(() => {
    const vw = window.innerWidth;
    const vh = window.innerHeight;
    const clipped = [...document.querySelectorAll("[data-testid=tournament-screen] :is(a, span, h1, h3, div)")]
      .filter((e) => {
        const s = getComputedStyle(e);
        // Screen-reader-only text (e.g. the quiet "normal" team state) is not drawn.
        if (e.closest(".sr-only")) return false;
        return e.children.length === 0 && e.scrollWidth > e.clientWidth + 1 && e.clientWidth > 0 && (s.overflow.includes("hidden") || s.textOverflow === "ellipsis");
      })
      .map((e) => (e.textContent ?? "").trim().slice(0, 40));
    const ips = [...document.querySelectorAll("[data-testid$=-ip]")] as HTMLElement[];
    const ipVisible = ips.filter((e) => e.offsetParent !== null && e.scrollWidth <= e.clientWidth + 1 && /^\d+\.\d+\.\d+\.\d+$/.test(e.textContent ?? "")).length;
    const canvases = [...document.querySelectorAll("[data-testid=tournament-screen] [data-testid^=team-] canvas")] as HTMLCanvasElement[];
    const chartH = canvases.map((c) => Math.round(c.getBoundingClientRect().height));
    const teams = [...document.querySelectorAll("[data-testid^=team-]:not([data-testid$=-chart])")] as HTMLElement[];
    // Content bottom: the lowest drawn chart or seat row (not the card frame).
    let contentBottom = 0;
    for (const el of document.querySelectorAll("[data-testid=tournament-screen] canvas, [data-testid=tournament-screen] li")) contentBottom = Math.max(contentBottom, el.getBoundingClientRect().bottom);
    const seatText = (document.querySelector("[data-testid$=-rtt]") as HTMLElement | null) ?? null;
    const overlaps: string[] = [];
    // A seat row never overlaps a chart.
    const rows = [...document.querySelectorAll("[data-testid=tournament-screen] li a, [data-testid=tournament-screen] li > div > div")]
      .filter((e) => !e.querySelector("canvas"))
      .map((e) => e.getBoundingClientRect());
    for (const c of canvases) {
      const r = c.getBoundingClientRect();
      for (const s of rows) if (s.bottom > r.top + 1 && s.top < r.bottom - 1 && s.right > r.left + 1 && s.left < r.right - 1) overlaps.push(`${Math.round(r.top)}`);
    }
    const links = document.querySelectorAll("[data-testid=tournament-screen] a").length;
    return {
      vw,
      vh,
      overflowX: Math.max(0, document.documentElement.scrollWidth - vw),
      overflowY: Math.max(0, document.documentElement.scrollHeight - vh),
      clipped: clipped.slice(0, 10),
      ips: ips.length,
      ipVisible,
      chartH: { n: chartH.length, min: Math.min(...chartH), max: Math.max(...chartH) },
      teams: teams.length,
      contentBottomPct: Math.round((contentBottom / vh) * 100),
      seatFontPx: seatText ? parseFloat(getComputedStyle(seatText).fontSize) : 0,
      overlaps: overlaps.length,
      links,
      ymax: document.querySelector("[data-testid=tournament-screen]")?.getAttribute("data-ymax"),
      step: document.querySelector("[data-testid=tournament-screen]")?.getAttribute("data-step"),
    };
  });
}

function record(entry: Record<string, unknown>) {
  appendFileSync(FACTS, JSON.stringify(entry) + "\n");
}

test.describe.configure({ mode: "serial" });

for (const st of STAGES) {
  test(`event screen ${st.layout}`, async ({ browser }) => {
    test.skip(!!ONLY && !ONLY.split(",").includes(st.id), "filtered");
    // The previous suite ends with a simulated Prometheus outage: start from
    // a recovered source so the captures show the layout, not the outage.
    await setMode("normal");
    await applyStage(await signIn(), st);
    await new Promise((r) => setTimeout(r, 12_000));
    const bound = seats(st).length;
    for (const size of SIZE_LIST) {
      for (const lang of (size === "1080p" ? ["zh-CN", "en-US"] : ["zh-CN"]) as Lang[]) {
        const c = await open(browser, size, lang);
        for (const [view, route] of [
          ["screen", "/#/screen/tournament?ws=demo"],
          ["event", "/#/event"],
        ] as const) {
          if (view === "event" && size !== "1080p" && size !== "mobile") continue;
          await c.page.goto(route);
          await expect(c.page.getByTestId("tournament-screen")).toHaveAttribute("data-seats", "valid", { timeout: 30_000 });
          if (view === "screen") await expect(c.page.getByTestId("screen-source")).toHaveAttribute("data-source", "ok", { timeout: 90_000 });
          await c.page.waitForTimeout(2500);
          const f = await screenFacts(c.page);
          const file = `${st.id}/${view}__${size}__${lang}.png`;
          mkdirSync(join(SHOTS, st.id), { recursive: true });
          await c.page.screenshot({ path: join(SHOTS, file), fullPage: size === "mobile" || view === "event" });
          record({ stage: st.id, view, size, lang, user: "admin", bound, file, errors: c.errors.splice(0), ...f });
          // Operators always see every bound seat's full address.
          expect(f.ipVisible, `${file}: full IPs`).toBe(bound);
          expect(f.overflowX, `${file}: horizontal overflow`).toBe(0);
          if (view === "screen" && size !== "mobile") expect(f.overflowY, `${file}: fullscreen fits`).toBe(0);
          expect(f.overlaps, `${file}: seat rows over charts`).toBe(0);
          expect(f.clipped, `${file}: clipped text`).toEqual([]);
        }
        await c.ctx.close();
      }
      // Kiosk: no address, no link, no configuration entry.
      if (size === "1080p" || size === "4k") {
        const admin = await open(browser, size, "zh-CN");
        const token = await kioskToken(admin.page);
        await admin.ctx.close();
        const k = await browser.newContext({ locale: "zh-CN", viewport: SIZES[size], deviceScaleFactor: 1, timezoneId: "Asia/Shanghai" });
        const page = await k.newPage();
        await page.goto(`/#kiosk=${token}`);
        await expect(page.getByTestId("tournament-screen")).toHaveAttribute("data-seats", "valid", { timeout: 30_000 });
        await page.waitForTimeout(3000);
        const f = await screenFacts(page);
        const body = await page.content();
        const file = `${st.id}/kiosk__${size}__zh-CN.png`;
        await page.screenshot({ path: join(SHOTS, file) });
        record({ stage: st.id, view: "kiosk", size, lang: "zh-CN", user: "kiosk", bound, file, ...f, ipInHtml: /10\.99\.\d+\.\d+/.test(body) });
        expect(f.ips).toBe(0);
        expect(f.links).toBe(0);
        expect(/10\.99\.\d+\.\d+/.test(body)).toBe(false);
        expect(f.overflowY).toBe(0);
        await k.close();
      }
    }
  });
}

test("event screen: source down, stale and recovery", async ({ browser }) => {
  test.skip(!!ONLY && !ONLY.split(",").includes("states"), "filtered");
  const st = STAGES.find((s) => s.id === "match-5v5") as Stage;
  await applyStage(await signIn(), st);
  await new Promise((r) => setTimeout(r, 12_000));
  const c = await open(browser, "1080p", "zh-CN");
  for (const m of ["down", "stale", "normal"] as Mode[]) {
    await setMode(m);
    await c.page.goto("/#/screen/tournament?ws=demo");
    await c.page.waitForTimeout(m === "normal" ? 20_000 : 25_000);
    const f = await screenFacts(c.page);
    const src = await c.page.getByTestId("screen-source").getAttribute("data-source").catch(() => null);
    const failed = await c.page.locator("[data-failed=true]").count();
    const file = `${st.id}/screen-mode-${m}__1080p__zh-CN.png`;
    await c.page.screenshot({ path: join(SHOTS, file) });
    record({ stage: st.id, view: `mode-${m}`, size: "1080p", lang: "zh-CN", file, source: src, failedCharts: failed, ...f });
  }
  await c.ctx.close();
});
