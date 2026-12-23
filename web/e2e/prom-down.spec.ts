import { expect, test, type Browser } from "@playwright/test";
import { setFakePromMode } from "./fakeprom";
import { PASSWORD } from "./server";

// UX-03 / UX-04 (RC.3 visual baseline): with Prometheus unreachable the
// event screen no longer shows a green "live" badge and System Health no
// longer reads "all normal"; both recover when Prometheus answers again.

async function open(browser: Browser, hash: string) {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1920, height: 1080 } });
  const page = await ctx.newPage();
  await page.goto("/#/admin");
  await page.locator('input[name="username"]').fill("admin");
  await page.locator('input[name="password"]').fill(PASSWORD);
  const prefs = page.waitForResponse((r) => r.url().endsWith("/api/v2/me/preferences") && r.request().method() === "GET");
  await page.getByTestId("login-submit").click();
  await prefs;
  await expect(page.getByTestId("logout")).toBeVisible();
  await page.goto(hash);
  return { ctx, page };
}

test("Prometheus down: the event screen says the source is disconnected and System Health reports it", async ({ browser }) => {
  test.setTimeout(240_000);
  const { ctx, page } = await open(browser, "/#/event");
  try {
    await expect(page.getByTestId("tournament-screen")).toBeVisible();
    await expect(page.getByTestId("screen-source")).toHaveAttribute("data-source", "ok", { timeout: 60_000 });

    await setFakePromMode("down");
    const badge = page.getByTestId("screen-source");
    await expect(badge).toHaveAttribute("data-source", "error", { timeout: 60_000 });
    // The stored language preference may be either one.
    await expect(badge).toHaveText(/^(数据源断开|Source disconnected)$/);

    await page.goto("/#/health");
    await expect(page.getByTestId("health-comp-prometheus")).toHaveAttribute("data-state", "down", { timeout: 60_000 });
    await expect(page.getByTestId("health-comp-prometheus")).toHaveAttribute("data-reason", /query_failed:/);
    await expect(page.getByTestId("health-prometheus")).toHaveAttribute("data-state", "critical");
    await expect(page.getByTestId("health-comp-ping")).toHaveAttribute("data-state", "degraded");
    // Words on the page, the code only in the tooltip; the worst first.
    await expect(page.getByTestId("health-comp-prometheus")).not.toContainText("query_failed");
    await expect(page.getByTestId("health-components").locator("tbody tr").first()).not.toHaveAttribute("data-state", "ok");
  } finally {
    await setFakePromMode("normal");
  }
  // Recovery: the next refresh after Prometheus answers clears both.
  await expect(page.getByTestId("health-comp-prometheus")).toHaveAttribute("data-state", "ok", { timeout: 60_000 });
  await page.goto("/#/event");
  await expect(page.getByTestId("screen-source")).toHaveAttribute("data-source", "ok", { timeout: 60_000 });
  await ctx.close();
});
