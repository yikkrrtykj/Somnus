import { expect, test, type Browser, type Page } from "@playwright/test";
import { PASSWORD } from "./server";

// RC.3 visual baseline P2/P3 fixes (Issue #191) in the real product: the
// Go binary, SQLite and the embedded build (the demo Workspace configured
// by the earlier specs).

async function signedIn(browser: Browser, viewport = { width: 1440, height: 900 }, locale = "zh-CN"): Promise<{ page: Page; close: () => Promise<void> }> {
  const ctx = await browser.newContext({ locale, viewport });
  const page = await ctx.newPage();
  await page.goto("/#/infra");
  await page.locator('input[name="username"]').fill("admin");
  await page.locator('input[name="password"]').fill(PASSWORD);
  await page.getByTestId("login-submit").click();
  await expect(page.getByTestId("logout")).toBeVisible();
  return { page, close: () => ctx.close() };
}

async function csrf(page: Page): Promise<string> {
  return (await page.evaluate(() => sessionStorage.getItem("monitor.csrf"))) ?? "";
}

async function setPrefs(page: Page, prefs: Record<string, string>) {
  const r = await page.request.put("/api/v2/me/preferences", { data: prefs, headers: { "X-CSRF-Token": await csrf(page) } });
  expect(r.ok()).toBe(true);
}

test("UX-15: an invalid Kiosk link shows a readable notice, never an endless loading screen", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1920, height: 1080 } });
  const page = await ctx.newPage();
  await page.goto("/#kiosk=not-a-valid-kiosk-token");
  await expect(page.getByTestId("kiosk-notice")).toHaveAttribute("data-failure", "invalid");
  await expect(page.getByTestId("kiosk-notice")).toContainText("大屏链接无效或已过期");
  await expect(page.getByText("加载中")).toHaveCount(0);
  await ctx.close();
});

test("UX-09 / UX-13: an unconfigured Workspace is a neutral next step; a screen link without ?ws follows the current Workspace", async ({ browser }) => {
  const { page, close } = await signedIn(browser);
  const created = await page.request.post("/api/v2/workspaces", { data: { id: "e2e-unconf", name: "E2E Unconfigured" }, headers: { "X-CSRF-Token": await csrf(page) } });
  expect([201, 409]).toContain(created.status());
  const live = await page.request.get("/api/v2/workspaces/e2e-unconf/live");
  expect(live.status()).toBe(503);
  expect((await live.json()).error.reason).toBe("workspace_unconfigured");

  await setPrefs(page, { current_workspace: "e2e-unconf" });
  await page.goto("/#/infra");
  await page.reload();
  await expect(page.getByTestId("infra-state")).toHaveAttribute("data-status", "unconfigured");
  await expect(page.getByTestId("unconfigured-go-config")).toHaveAttribute("href", /^#\/admin\?mod=/);
  await expect(page.getByRole("alert")).toHaveCount(0);
  // Fullscreen without ?ws: the current Workspace (not the first listed).
  await page.goto("/#/screen/ping");
  await expect(page.getByTestId("ping-state")).toHaveAttribute("data-status", "unconfigured");

  await setPrefs(page, { current_workspace: "demo" });
  await page.goto("/#/screen/tournament");
  await page.reload();
  await expect(page.getByTestId("tournament-screen")).not.toHaveAttribute("data-layout", "");
  await close();
});

test("UX-14: a bookmarked comparison of targets that no longer exist disables nothing and offers to clean the link", async ({ browser }) => {
  const { page, close } = await signedIn(browser);
  await page.goto(`/#/ping?sel=${encodeURIComponent("gone-ping|10.0.0.1,gone-ping|10.0.0.2,gone-ping|10.0.0.3,gone-ping|10.0.0.4")}`);
  await expect(page.getByTestId("ping-sel-dropped")).toBeVisible();
  const cards = page.locator('[data-testid^="ping-card-"][data-reading]');
  await expect(cards.first()).toBeEnabled();
  await page.getByTestId("ping-sel-clean").click();
  await expect(page.getByTestId("ping-sel-dropped")).toHaveCount(0);
  expect(page.url()).not.toContain("gone-ping");
  await close();
});

test("UX-06 / UX-07: on a phone every team of the event is reachable and no card covers another", async ({ browser }) => {
  const { page, close } = await signedIn(browser, { width: 390, height: 844 });
  await page.goto("/#/event");
  await expect(page.getByTestId("tournament-screen")).toBeVisible();
  const teams = page.locator('[data-testid^="team-"][data-state]');
  const n = await teams.count();
  expect(n).toBeGreaterThan(1);
  const boxes = [];
  for (let i = 0; i < n; i++) {
    await teams.nth(i).scrollIntoViewIfNeeded();
    await expect(teams.nth(i)).toBeInViewport();
    const b = await teams.nth(i).boundingBox();
    if (!b) throw new Error("team box");
    boxes.push({ ...b, y: b.y + (await page.evaluate(() => window.scrollY)) });
  }
  for (let i = 1; i < boxes.length; i++) {
    const prev = boxes[i - 1];
    const cur = boxes[i];
    if (!prev || !cur) continue;
    expect(cur.y).toBeGreaterThanOrEqual(prev.y + prev.height - 1);
  }
  // The trend sits below the seats, never over them.
  const first = page.locator('[data-testid^="team-"][data-state]').first();
  const id = await first.getAttribute("data-testid");
  const seats = await first.locator("ul").boundingBox();
  const trend = await page.getByTestId(`trend-${id}`).boundingBox();
  expect(seats && trend && trend.y >= seats.y + seats.height - 1).toBe(true);
  await close();
});

test("UX-08: infrastructure roles, HA state and revision times are shown in words, not internal values", async ({ browser }) => {
  const { page, close } = await signedIn(browser);
  await page.goto("/#/diag?tool=infra");
  await expect(page.getByTestId("view-infra")).toHaveAttribute("data-status", /valid|stale/);
  await expect(page.locator("[data-role]").first()).toHaveText(/^(主用|备用|角色未知)$/);
  await expect(page.locator('[data-mode="active_standby"]')).toHaveText("主备");
  await expect(page.getByTestId("fw-redundancy")).not.toContainText("unknown");
  await page.goto("/#/admin?mod=history");
  const created = page.locator('[data-testid^="cfg-rev-"]').first();
  await expect(created).toBeVisible();
  expect(await created.textContent()).not.toMatch(/T\d\d:\d\d:\d\d/);
  await close();
});

test("fullscreen infra and Ping screens grow with a 4K display", async ({ browser }) => {
  const { page, close } = await signedIn(browser, { width: 3840, height: 2160 });
  await page.goto("/#/screen/ping?ws=demo");
  await expect(page.getByTestId("view-ping")).toBeVisible();
  expect(await page.evaluate(() => getComputedStyle(document.documentElement).fontSize)).toBe("32px");
  await page.goto("/#/event");
  await expect(page.getByTestId("view-event")).toBeVisible();
  expect(await page.evaluate(() => getComputedStyle(document.documentElement).fontSize)).toBe("16px");
  await close();
});

test("Screen addresses: made in the console, opened without a login, revoked at once", async ({ browser }) => {
  const { page, close } = await signedIn(browser, { width: 1920, height: 1080 });
  await setPrefs(page, { current_workspace: "demo" });
  await page.reload();
  await page.getByTestId("top-screens").click();
  await page.getByTestId("top-screen-links").click();
  await page.getByTestId("screen-links-pick-tournament").uncheck();
  await page.getByTestId("screen-links-pick-infra").check();
  await page.getByTestId("screen-links-pick-ping").check();
  await page.getByTestId("screen-links-name").fill("机房");
  await page.getByTestId("screen-links-create").click();
  const row = page.getByTestId("screen-links-list").locator("li").filter({ hasText: "机房" });
  const path = /\/s\/\d{6}$/.exec((await row.getByTestId("screen-links-address").innerText()).trim())?.[0] ?? "";
  expect(path).not.toBe("");

  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1920, height: 1080 } });
  const tv = await ctx.newPage();
  await tv.goto(path);
  await tv.getByTestId("kiosk-choice-ping").click();
  await expect(tv.getByTestId("kiosk")).toHaveAttribute("data-screen", "ping");
  await expect(tv.getByTestId("kiosk-screen")).toBeVisible();
  // The second screen on the same computer, and after a restart that lost
  // the session.
  await tv.goto(`${path}/infra`);
  await expect(tv.getByTestId("kiosk")).toHaveAttribute("data-screen", "infra");
  await ctx.clearCookies();
  await tv.reload();
  await expect(tv.getByTestId("kiosk")).toHaveAttribute("data-screen", "infra");
  await expect(tv.getByTestId("kiosk-screen")).toBeVisible();
  await expect(tv.locator("body")).not.toContainText(/addr-[0-9a-f]{12}|\b10\.99\.\d+\.\d+\b/);
  expect((await tv.request.get("/api/v2/workspaces/demo/config")).status()).toBe(403);

  // Who is signed in is asked first.
  await page.goto(`${path}/ping`);
  await expect(page.getByTestId("kiosk-signed-in")).toBeVisible();
  await page.goto("/#/infra");
  await page.getByTestId("top-screens").click();
  await page.getByTestId("top-screen-links").click();
  await row.locator("[data-testid^=screen-links-revoke-]").click();
  await row.locator("[data-testid^=screen-links-revoke-]").click();
  await expect(row).toHaveCount(0);
  await expect(tv.getByTestId("kiosk-notice")).toHaveAttribute("data-failure", "invalid", { timeout: 15_000 });
  await ctx.close();
  await close();
});

test("Screen addresses: a referee's phone, upright and sideways; an address of the previous system", async ({ browser }) => {
  const { page, close } = await signedIn(browser, { width: 1920, height: 1080 });
  await setPrefs(page, { current_workspace: "demo" });
  const issued = await page.request.post("/api/v2/workspaces/demo/kiosk-credentials", { data: { ttl_seconds: 3600, name: "裁判" }, headers: { "X-CSRF-Token": await csrf(page) } });
  const code = (await issued.json()).data.code as string;
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 390, height: 844 } });
  const phone = await ctx.newPage();
  await phone.goto(`/s/${code}`);
  const seat = phone.locator("li[data-testid^=seat-]").first();
  for (const size of [{ width: 390, height: 844 }, { width: 844, height: 390 }]) {
    await phone.setViewportSize(size);
    await expect(seat).toBeVisible();
    // Readable without zooming, and nothing runs off to the side.
    expect(await seat.evaluate((e) => parseFloat(getComputedStyle(e).fontSize))).toBeGreaterThanOrEqual(11);
    expect(await phone.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  }
  await ctx.close();

  // Without an account the old address says what became of it.
  const stranger = await (await browser.newContext({ locale: "zh-CN" })).newPage();
  await stranger.goto("/tournament-64-2layer");
  await expect(stranger.getByTestId("login-old-address")).toBeVisible();
  await stranger.context().close();
  await page.goto("/tournament-64-2layer");
  await expect(page.getByTestId("screen-tournament")).toBeVisible();
  await close();
});
