import { expect, test, type Page } from "@playwright/test";
import { PASSWORD } from "./server";

// V2.0-E E3: Feishu channel form (write-only secrets), pre-flight/apply,
// the alerts panel and the shadow-mode hard ban (the E2E server runs with
// the default shadow_mode true: nothing can leave the process).

// UI-R2-F: the JSON editor is the Advanced JSON module; reading it switches
// there and back (the draft text is kept across modules).
async function draftText(page: Page, back: string): Promise<string> {
  await page.getByTestId("config-mod-json").click();
  const v = await page.getByTestId("draft-body").inputValue();
  await page.getByTestId(`config-mod-${back}`).click();
  return v;
}

async function signIn(page: Page) {
  await page.goto("/#/admin?tab=config&mod=feishu");
  await page.locator('input[name="username"]').fill("oper");
  await page.locator('input[name="password"]').fill(PASSWORD);
  const prefs = page.waitForResponse((r) => r.url().endsWith("/api/v2/me/preferences") && r.request().method() === "GET");
  await page.getByTestId("login-submit").click();
  await prefs;
  await expect(page.getByTestId("config-page")).toBeVisible();
}

async function applyDraft(page: Page) {
  await page.getByTestId("save-draft").click();
  await expect(page.getByTestId("draft-dirty")).toHaveCount(0);
  await page.getByTestId("run-preflight").click();
  await expect(page.getByTestId("preflight-result")).toHaveAttribute("data-ok", "true");
  await page.getByTestId("apply").click();
  await expect(page.getByTestId("tracked-operation")).toHaveAttribute("data-state", "applied");
}

test("Feishu channel form, alerts panel and shadow-mode test notification", async ({ browser }) => {
  test.setTimeout(180_000);
  const token = "E2E-WRITEONLY-HOOK-1234";
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1440, height: 900 } });
  const page = await ctx.newPage();
  try {
    await signIn(page);
    await page.getByTestId("new-draft").click();
    await expect(page.getByTestId("config-notify-section")).toBeVisible();
    await page.getByTestId("notify-enabled").check();
    await page.getByTestId("notify-webhook").fill(token);
    await page.getByTestId("notify-sign").fill("E2E-SIGN-SECRET");
    await expect(page.getByTestId("notify-category-player_ping")).not.toBeChecked();
    await expect(page.getByTestId("notify-category-infra")).toBeChecked();
    await expect(page.getByTestId("notify-category-isp_bandwidth")).toBeChecked();
    // Turning player Ping on saves the list with every category it knew,
    // and keeps the V1-parity categories on.
    await page.getByTestId("notify-category-player_ping").check();
    await expect(page.getByTestId("notify-category-device_resource")).toBeChecked();
    await expect(page.getByTestId("notify-category-network")).toBeChecked();
    expect(await draftText(page, "feishu")).toContain('"known_categories"');
    expect(await draftText(page, "feishu")).not.toContain(token);
    await page.getByTestId("save-draft").click();
    await expect(page.getByTestId("draft-dirty")).toHaveCount(0);
    // Saved: the body carries only {"$secret":{"set":true}}, the input is cleared.
    expect(await draftText(page, "feishu")).not.toContain(token);
    expect(await draftText(page, "feishu")).toContain('"set": true');
    await expect(page.getByTestId("notify-webhook")).toHaveValue("");
    await applyDraft(page);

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
    await vp.goto("/#/diag?tool=alerts");
    await vp.locator('input[name="username"]').fill("view");
    await vp.locator('input[name="password"]').fill(PASSWORD);
    await vp.getByTestId("login-submit").click();
    await expect(vp.getByTestId("alerts-panel")).toBeVisible();
    await expect(vp.getByTestId("alerts-shadow")).toContainText("Shadow mode");
    await expect(vp.getByTestId("notify-test")).toHaveCount(0);
    await viewer.close();
  } finally {
    await page.goto("/#/admin?tab=config&mod=feishu");
    if ((await page.getByTestId("new-draft").count()) > 0) {
      await page.getByTestId("new-draft").click();
      await page.getByTestId("notify-enabled").uncheck();
      await applyDraft(page);
    }
    await ctx.close();
  }
});
