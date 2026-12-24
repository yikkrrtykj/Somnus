import { expect, test } from "@playwright/test";
import { topBarFaults } from "../e2e/top-bar";
import { PASSWORD, call, signIn } from "./harness";

// The top bar at the usual window sizes in both languages, now and for a
// past period. "Run workflow" with only = "top bar".
test("top bar", async ({ browser }) => {
  const all: string[] = [];
  for (const language of ["zh-CN", "en-US"]) {
    await call("PUT", "/api/v2/me/preferences", await signIn(), { language, current_workspace: "demo" });
    for (const width of [1280, 1366, 1440, 1600, 1920, 390]) {
      const ctx = await browser.newContext({ locale: language, viewport: { width, height: 900 } });
      const page = await ctx.newPage();
      page.setDefaultTimeout(15_000);
      await page.goto("/#/admin");
      await page.locator('input[name="username"]').fill("admin");
      await page.locator('input[name="password"]').fill(PASSWORD);
      await page.getByTestId("login-submit").click();
      await expect(page.getByTestId("logout")).toBeVisible();
      for (const where of ["infra", "ping", "history"]) {
        await page.goto(where === "infra" ? "/#/infra" : "/#/ping");
        if (where === "history" && width !== 390) await page.getByTestId("time-history").click();
        await page.waitForTimeout(700);
        const faults = await topBarFaults(page);
        console.log(`${language} ${width} ${where}: ${faults.join("; ") || "ok"}`);
        all.push(...faults.map((f) => `${language} ${width} ${where}: ${f}`));
      }
      await ctx.close();
    }
  }
  expect(all).toEqual([]);
});
