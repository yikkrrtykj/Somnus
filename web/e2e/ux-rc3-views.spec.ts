import { expect, test, type Browser, type Page } from "@playwright/test";
import { PASSWORD } from "./server";

// RC.3 visual baseline P2/P3 fixes (Issue #191) in the real product: the
// Go binary, SQLite and the embedded build (the demo Workspace configured
// by the earlier specs).

async function signedIn(browser: Browser, viewport = { width: 1440, height: 900 }, locale = "zh-CN"): Promise<{ page: Page; close: () => Promise<void> }> {
  const ctx = await browser.newContext({ locale, viewport });
  const page = await ctx.newPage();
  await page.goto("/#/admin");
  await page.locator('input[name="username"]').fill("admin");
  await page.locator('input[name="password"]').fill(PASSWORD);
  await page.getByTestId("login-submit").click();
  await expect(page.getByTestId("logout")).toBeVisible();
  await page.goto("/#/infra");
  return { page, close: () => ctx.close() };
}

async function csrf(page: Page): Promise<string> {
  return (await page.evaluate(() => sessionStorage.getItem("monitor.csrf"))) ?? "";
}

async function setPrefs(page: Page, prefs: Record<string, string>) {
  const r = await page.request.put("/api/v2/me/preferences", { data: prefs, headers: { "X-CSRF-Token": await csrf(page) } });
  expect(r.ok()).toBe(true);
}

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
  await page.goto("/ping");
  await expect(page.getByTestId("ping-state")).toHaveAttribute("data-status", "unconfigured");

  await setPrefs(page, { current_workspace: "demo" });
  await page.goto("/event?ws=demo");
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
  await page.goto("/ping?ws=demo");
  await expect(page.getByTestId("view-ping")).toBeVisible();
  expect(await page.evaluate(() => getComputedStyle(document.documentElement).fontSize)).toBe("32px");
  await page.goto("/#/event");
  await expect(page.getByTestId("view-event")).toBeVisible();
  expect(await page.evaluate(() => getComputedStyle(document.documentElement).fontSize)).toBe("16px");
  await close();
});

test("watching needs no account: every page and screen opens; the configuration and private tools ask, and go on in place after signing in", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1920, height: 1080 } });
  const page = await ctx.newPage();
  await page.goto("/");
  await expect(page).toHaveTitle("Somnus");
  await expect(page.getByTestId("brand")).toContainText("Somnus");
  await expect(page.getByTestId("logout")).toHaveCount(0);
  await page.getByTestId("workspace-select").click();
  await page.getByTestId("workspace-select-demo").click();
  await expect(page.getByTestId("view-infra")).toBeVisible();
  for (const [view, id] of [["ping", "view-ping"], ["topology", "view-topology"], ["diag", "view-diagnostics"], ["health", "view-health"]] as const) {
    await page.getByTestId(`top-${view}`).click();
    await expect(page.getByTestId(id)).toBeVisible();
    await expect(page.getByTestId("login-submit")).toHaveCount(0);
    await expect(page.locator("body")).not.toContainText(/(addr|mac)-[0-9a-f]{12}/);
  }
  await page.goto("/#/diag?tool=alerts");
  await expect(page.getByTestId("alerts-panel")).toBeVisible();
  await expect(page.getByTestId("notify-test")).toHaveCount(0);
  for (const tool of ["dhcp", "iperf", "logs"]) {
    await page.goto(`/#/diag?tool=${tool}`);
    await expect(page.getByTestId("login-submit")).toBeVisible();
  }
  // The addresses of the lines are for everybody, a MAC is not; the server's word.
  const live = JSON.stringify(await (await page.request.get("/api/v2/workspaces/demo/live")).json());
  expect(live).toContain("203.0.113.1");
  expect(live).not.toMatch(/\b(?:[0-9a-f]{2}:){5}[0-9a-f]{2}\b/i);
  await page.goto("/#/ping");
  await expect(page.getByTestId("view-ping")).toContainText("203.0.113.1", { timeout: 15_000 });
  await page.goto("/#/diag?tool=logs");
  await expect(page.getByTestId("login-submit")).toBeVisible();
  expect((await page.request.get("/api/v2/workspaces/demo/config")).status()).toBe(401);

  await page.getByTestId("top-admin").click();
  // The form of the tool before has gone, too.
  await expect(page.getByTestId("view-diagnostics")).toHaveCount(0);
  await page.locator('input[name="username"]').fill("oper");
  await page.locator('input[name="password"]').fill(PASSWORD);
  await page.getByTestId("login-submit").click();
  await expect(page.getByTestId("config-page")).toBeVisible();
  await expect(page.getByTestId("signed-in")).toBeVisible();
  await page.getByTestId("top-ping").click();
  await expect(page.getByTestId("view-ping")).toContainText("203.0.113.1", { timeout: 15_000 });
  await page.getByTestId("logout").click();
  await expect(page.getByTestId("logout")).toHaveCount(0);
  await expect(page.getByTestId("view-ping")).toBeVisible();
  await expect(page.getByTestId("view-ping")).toContainText("203.0.113.1");
  await ctx.close();
});

test("the big screens at their fixed addresses, without an account; addresses handed out before lead there", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1920, height: 1080 } });
  const page = await ctx.newPage();
  for (const kind of ["event", "infra", "ping"]) {
    await page.goto(`/${kind}?ws=demo`);
    await expect(page.getByTestId(`screen-${kind}`)).toBeVisible();
    await expect(page.getByTestId("top-infra")).toHaveCount(0);
    await expect(page.locator("body")).not.toContainText(/(addr|mac)-[0-9a-f]{12}/);
  }
  for (const [old, kind] of [["/tournament-64-2layer", "event"], ["/s/482613", "event"], ["/s/482613/ping", "ping"], ["/#/screen/infra?ws=demo", "infra"]] as const) {
    await page.goto(old);
    await expect(page.getByTestId(`screen-${kind}`)).toBeVisible();
    expect(new URL(page.url()).pathname).toBe(`/${kind}`);
  }
  await ctx.close();
});

test("the event screen on a phone, upright and sideways", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 390, height: 844 } });
  const phone = await ctx.newPage();
  await phone.goto("/event?ws=demo");
  const seat = phone.locator("li[data-testid^=seat-]").first();
  for (const size of [{ width: 390, height: 844 }, { width: 844, height: 390 }]) {
    await phone.setViewportSize(size);
    await expect(seat).toBeVisible();
    // Readable without zooming, and nothing runs off to the side.
    expect(await seat.evaluate((e) => parseFloat(getComputedStyle(e).fontSize))).toBeGreaterThanOrEqual(11);
    expect(await phone.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  }
  await ctx.close();
});

// A referee from abroad: the address asks for English, a seat leads to its
// last hour and one step back, on a laptop and a phone, without an account.
for (const size of [{ width: 1920, height: 1080 }, { width: 390, height: 844 }])
  test(`a referee opens /event/en, looks at a seat and goes back (${size.width}x${size.height})`, async ({ browser }) => {
    const ctx = await browser.newContext({ locale: "zh-CN", viewport: size });
    const page = await ctx.newPage();
    const console_: string[] = [];
    page.on("pageerror", (e) => console_.push(e.message));
    await page.goto("/event/en?ws=demo");
    await expect(page.getByTestId("screen-online")).toContainText("Online");
    const seat = page.getByTestId("seat-1-1-link");
    if (size.width < 500) expect((await seat.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(40);
    await seat.click();
    await expect(page.getByTestId("screen-seat")).toBeVisible();
    await expect(page.getByTestId("screen-back")).toHaveText("Back to the screen");
    await expect(page.getByTestId("diag-team")).toHaveValue("1");
    await expect(page.getByTestId("diag-seat")).toHaveValue("1");
    await expect(page.getByTestId("time-w3600")).toHaveClass(/bg-bg-3/);
    await expect(page.getByTestId("diag-chart").locator("canvas")).toHaveCount(1);
    // Nothing of the console: no menu, no other tools, no files.
    for (const id of ["top-bar", "diag-tab-dhcp", "diag-export-csv", "diag-ip"]) await expect(page.getByTestId(id)).toHaveCount(0);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await page.reload();
    await expect(page.getByTestId("screen-back")).toHaveText("Back to the screen");
    await expect(page.getByTestId("diag-chart").locator("canvas")).toHaveCount(1);
    await page.getByTestId("screen-back").click();
    await expect(page.getByTestId("tournament-screen")).toHaveAttribute("data-wall", "true");
    await expect(page.getByTestId("screen-online")).toContainText("Online");
    await expect(page.getByTestId("seat-1-1")).toBeVisible();
    expect(page.url()).toMatch(/\/event\/en\?ws=demo$/);
    // The browser's own way back leads to the seat, and on to the screen.
    await page.goBack();
    await expect(page.getByTestId("screen-seat")).toBeVisible();
    // Another page of this browser keeps its language.
    const other = await ctx.newPage();
    await other.goto("/#/event");
    await expect(other.getByTestId("screen-online")).toContainText("在线");
    // The same inside the console.
    await other.goto("/#/event/en");
    await expect(other.getByTestId("screen-online")).toContainText("Online");
    await other.getByTestId("seat-1-1-link").click();
    await expect(other.getByTestId("diag-tab-latency")).toHaveText("Latency history");
    await other.reload();
    await expect(other.getByTestId("diag-back")).toHaveText("Back to the screen");
    await other.getByTestId("diag-back").click();
    await expect(other).toHaveURL(/#\/event\/en$/);
    await expect(other.getByTestId("screen-online")).toContainText("Online");
    await other.goto("/#/event");
    await expect(other.getByTestId("screen-online")).toContainText("在线");
    expect(console_).toEqual([]);
    await ctx.close();
  });

test("a chosen language wins over the one the address asked for, and the account keeps its own", async ({ browser }) => {
  const { page, close } = await signedIn(browser);
  await setPrefs(page, { language: "zh-CN" });
  await page.goto("/#/ping/en");
  await expect(page.getByTestId("top-topology")).toHaveText("Topology");
  expect((await (await page.request.get("/api/v2/me/preferences")).json()).data.language).toBe("zh-CN");
  await page.getByTestId("top-topology").click();
  await expect(page).toHaveURL(/#\/topology\?lang=en$/);
  await expect(page.getByTestId("top-topology")).toHaveText("Topology");
  await page.getByTestId("language-select").click();
  await page.getByTestId("language-select-zh-CN").click();
  await expect(page.getByTestId("top-topology")).toHaveText("拓扑");
  await expect(page).toHaveURL(/#\/topology$/);
  await close();
});
