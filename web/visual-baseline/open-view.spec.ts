import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";
import { PASSWORD, STAGES, applyStage, signIn } from "./harness";

// What a visitor sees, where the pages ask for an account, and the same
// signed in; on a desktop and on a phone. A short run of its own:
// "Run workflow" with only = "open view".
const DIR = join(process.env.VB_OUT ?? "/tmp/monitor-visual-baseline", "shots", "open-view");
mkdirSync(DIR, { recursive: true });

test("open view: without an account, signing in, signed in", async ({ browser }) => {
  await applyStage(await signIn(), STAGES[0]!);
  await new Promise((r) => setTimeout(r, 20_000));
  for (const [size, viewport] of [["desktop", { width: 1440, height: 900 }], ["1080p", { width: 1920, height: 1080 }], ["phone", { width: 390, height: 844 }]] as const) {
    const ctx = await browser.newContext({ locale: "zh-CN", viewport, deviceScaleFactor: size === "phone" ? 2 : 1, timezoneId: "Asia/Shanghai" });
    const page = await ctx.newPage();
    const shot = async (p: Page, name: string, route?: string) => {
      if (route) await p.goto(route);
      await p.waitForTimeout(2500);
      expect(await p.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), `${name} ${size}: runs off to the side`).toBe(true);
      await p.screenshot({ path: join(DIR, `${name}__${size}.png`) });
    };
    await page.goto("/");
    await page.getByTestId("workspace-select").click();
    await page.getByTestId("workspace-select-demo").click();
    for (const [name, route] of [["infra", "/#/infra"], ["ping", "/#/ping"], ["diag", "/#/diag"], ["alerts", "/#/diag?tool=alerts"], ["dhcp", "/#/diag?tool=dhcp"], ["health", "/#/health"]] as const) await shot(page, `visitor-${name}`, route);
    if (size !== "phone") {
      await page.goto("/#/infra");
      await page.getByTestId("top-screens").click();
      await shot(page, "visitor-screens-menu");
      await page.keyboard.press("Escape");
    }
    await shot(page, "sign-in", "/#/admin");
    const wall = await ctx.newPage();
    for (const kind of ["event", "infra", "ping"]) await shot(wall, `screen-${kind}`, `/${kind}?ws=demo`);
    await wall.close();
    await page.locator('input[name="username"]').fill("admin");
    await page.locator('input[name="password"]').fill(PASSWORD);
    await page.getByTestId("login-submit").click();
    await expect(page.getByTestId("config-page")).toBeVisible();
    await shot(page, "signed-in-admin");
    await shot(page, "signed-in-infra", "/#/infra");
    await ctx.close();
  }
});
