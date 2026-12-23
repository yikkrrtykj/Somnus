import { expect, test, type Page } from "@playwright/test";
import { PASSWORD } from "./server";
import { openModule, readJSON, save } from "./config-nav";

// V2.0-E E3: Feishu channel form (write-only secrets), pre-flight/apply,
// the alerts panel and the shadow-mode hard ban (the E2E server runs with
// the default shadow_mode true: nothing can leave the process).

async function signIn(page: Page) {
  await page.goto("/#/admin?mod=feishu");
  await page.locator('input[name="username"]').fill("oper");
  await page.locator('input[name="password"]').fill(PASSWORD);
  const prefs = page.waitForResponse((r) => r.url().endsWith("/api/v2/me/preferences") && r.request().method() === "GET");
  await page.getByTestId("login-submit").click();
  await prefs;
  await expect(page.getByTestId("config-page")).toBeVisible();
}

test("Feishu channel form, alerts panel and shadow-mode test notification", async ({ browser }) => {
  test.setTimeout(180_000);
  const token = "E2E-WRITEONLY-HOOK-1234";
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1440, height: 900 } });
  const page = await ctx.newPage();
  try {
    await signIn(page);
    await page.getByTestId("cfg-feishu").check();
    // Without a webhook the app sends the alerts, and the page says so.
    await page.getByTestId("cfg-bot").check();
    await page.getByTestId("cfg-bot.chat").fill("赛事网络");
    await expect(page.getByTestId("cfg-by-app")).toContainText("赛事网络");
    await page.getByTestId("cfg-webhook").fill(token);
    await expect(page.getByTestId("cfg-by-app")).toHaveCount(0);
    await page.getByTestId("cfg-bot").uncheck();
    await page.getByTestId("cfg-sign").fill("E2E-SIGN-SECRET");
    await expect(page.getByTestId("cfg-category.player_ping")).not.toBeChecked();
    await expect(page.getByTestId("cfg-category.infra")).toBeChecked();
    await expect(page.getByTestId("cfg-category.isp_bandwidth")).toBeChecked();
    // Turning player Ping on saves the list with every category it knew,
    // and keeps the V1-parity categories on.
    await page.getByTestId("cfg-category.player_ping").check();
    await expect(page.getByTestId("cfg-category.device_resource")).toBeChecked();
    await expect(page.getByTestId("cfg-category.network")).toBeChecked();
    const typed = await readJSON(page);
    expect(typed).toContain('"known_categories"');
    expect(typed).not.toContain(token);
    await save(page);
    // Saved: the body carries only {"$secret":{"set":true}}, the box is empty.
    const saved = await readJSON(page);
    expect(saved).not.toContain(token);
    expect(saved).toContain('"set": true');
    await openModule(page, "feishu");
    await expect(page.getByTestId("cfg-webhook")).toHaveValue("");

    await page.goto("/#/diag?tool=alerts");
    await expect(page.getByTestId("alerts-panel")).toBeVisible();
    await expect(page.getByTestId("alerts-shadow")).toBeVisible();
    await page.getByTestId("notify-test").click();
    await expect(page.getByTestId("notify-test-result")).toHaveAttribute("data-state", "suppressed_shadow");
    await expect(page.locator('[data-testid^="delivery-"][data-state="suppressed_shadow"]').first()).toBeVisible();
    await expect(page.locator('[data-testid^="delivery-"][data-state="sent"]')).toHaveCount(0);
    // UX-01: the delivery time is today's date (the API stamp is RFC 3339;
    // reading Date.parse milliseconds as seconds showed a date months off).
    const sent = page.locator('[data-testid^="delivery-"][data-state="suppressed_shadow"]').first();
    const id = (await sent.getAttribute("data-testid"))?.slice("delivery-".length);
    const today = await page.evaluate(() => new Date().toLocaleString("zh-CN", { month: "2-digit", day: "2-digit" }));
    await expect(page.getByTestId(`delivery-${id}-time`)).toContainText(today);
    const html = await page.content();
    expect(html).not.toContain(token);

    // A viewer sees the panel without the test action.
    const viewer = await browser.newContext({ locale: "en-US" });
    const vp = await viewer.newPage();
    await vp.goto("/#/admin");
    await vp.locator('input[name="username"]').fill("view");
    await vp.locator('input[name="password"]').fill(PASSWORD);
    await vp.getByTestId("login-submit").click();
    await expect(vp.getByTestId("logout")).toBeVisible();
    await vp.goto("/#/diag?tool=alerts");
    await expect(vp.getByTestId("alerts-panel")).toBeVisible();
    await expect(vp.getByTestId("alerts-shadow")).toContainText("Shadow mode");
    await expect(vp.getByTestId("notify-test")).toHaveCount(0);
    await viewer.close();
  } finally {
    await page.goto("/#/admin?mod=feishu");
    await page.reload();
    await expect(page.getByTestId("cfg-feishu")).toBeVisible();
    if (await page.getByTestId("cfg-feishu").isChecked()) {
      await page.getByTestId("cfg-feishu").uncheck();
      await save(page);
    }
    await ctx.close();
  }
});
