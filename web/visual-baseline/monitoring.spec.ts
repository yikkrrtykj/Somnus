import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";
import { mockPorts, OB } from "../e2e/port-mocks";
import { topBarFaults } from "../e2e/top-bar";
import { BUSINESS_VLANS, PASSWORD, STAGES, applyConfig, applyStage, applyWayOut, call, signIn } from "./harness";

// The port, device, alert and wireless pages with a made-up site, the
// infrastructure page, the search and the Ping form.
// "Run workflow" with only = "monitoring pages".
const DIR = join(process.env.VB_OUT ?? "/tmp/monitor-visual-baseline", "shots", "monitoring");
mkdirSync(DIR, { recursive: true });

test("monitoring pages", async ({ browser }) => {
  await applyStage(await signIn(), STAGES[0]!);
  await applyConfig(await signIn(), (c) => {
    c.infra = { ...(c.infra ?? {}), business_vlans: BUSINESS_VLANS };
    const m = c.monitor as { targets: { job: string; address: string; name: string }[] };
    m.targets = [...m.targets, ...["OB-02", "Hall-01", "Hall-02", "Media-01", "Media-02", "OB-01"].map((name, i) => ({ job: "infra-dist-ping", address: `198.51.100.${10 + i}`, name }))];
  });
  await applyWayOut(await signIn());
  await call("PUT", "/api/v2/me/preferences", await signIn(), { language: "zh-CN", current_workspace: "demo" });
  await new Promise((r) => setTimeout(r, 25_000));
  for (const [size, viewport] of [["1080p", { width: 1920, height: 1080 }], ["desktop", { width: 1440, height: 900 }], ["phone", { width: 390, height: 844 }]] as const) {
    const ctx = await browser.newContext({ locale: "zh-CN", viewport, deviceScaleFactor: size === "phone" ? 2 : 1, timezoneId: "Asia/Shanghai" });
    await mockPorts(ctx, "198.51.100.15");
    const page = await ctx.newPage();
    page.setDefaultTimeout(15_000);
    const wrong: string[] = [];
    const shot = async (name: string, route?: string, p: Page = page) => {
      if (route) await p.goto(route);
      await p.waitForTimeout(2500);
      await p.screenshot({ path: join(DIR, `${name}__${size}.png`), fullPage: true });
      if (!(await p.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth))) wrong.push(`${name} ${size}: runs off to the side`);
    };
    page.on("pageerror", (e) => wrong.push(`${size}: ${e.message}`));
    await page.goto("/#/admin");
    await page.locator('input[name="username"]').fill("admin");
    await page.locator('input[name="password"]').fill(PASSWORD);
    await page.getByTestId("login-submit").click();
    await expect(page.getByTestId("logout").or(page.getByTestId("config-page")).first()).toBeVisible();
    await page.goto("/#/infra");
    // Two lines and four VLANs at the top; the way out on the right, no server.
    await expect(page.getByTestId("wall-traffic").locator("section")).toHaveCount(6);
    await expect(page.getByTestId("view-infra")).not.toContainText("log-server");
    // The slowest on top, what never answered last, and no DNS but the one chosen.
    const way = page.getByTestId("wall-gateways").locator("tbody tr");
    await expect(way.first()).toContainText("DNS 8.8.8.8");
    await expect(way.last()).toContainText("ISP-B 外网口");
    await expect(way.last()).toContainText("不回 Ping");
    await expect(page.getByTestId("wall-gateways")).toContainText("ISP-A 外网口");
    await expect(page.getByTestId("wall-gateways")).not.toContainText("1.1.1.1");
    await shot("infra");
    expect.soft(await topBarFaults(page)).toEqual([]);
    await page.goto("/#/diag?tool=port&q=10.10.30.57");
    if (size !== "phone") await page.getByTestId("time-w3600").click();
    await shot("port");
    await shot("device", `/#/device?id=${OB}`);
    await shot("alerts", "/#/diag?tool=alerts");
    await shot("wifi", "/#/diag?tool=wifi");
    // A switch that now and then answers after a hundred milliseconds.
    await shot("ping-smoke", `/#/ping?sel=${encodeURIComponent("infra-dist-ping|198.51.100.15")}`);
    if (size !== "phone") {
      await page.getByTestId("ping-compare-rtt").locator(".u-over").hover({ position: { x: 200, y: 60 } });
      await page.getByTestId("ping-compare").screenshot({ path: join(DIR, `ping-smoke-close__${size}.png`) });
    }
    await page.goto("/#/ping?group=custom");
    if (size !== "phone") {
      await page.getByTestId("ping-add").click();
      await page.getByTestId("ping-custom-check").selectOption("tcp");
      await shot("ping-form");
      await page.getByTestId("top-search").click();
      await page.getByTestId("search-q").fill("ob-01");
      await shot("search");
      await page.keyboard.press("Escape");
      const wall = await ctx.newPage();
      await shot("wall", "/infra?ws=demo", wall);
      // One screenful, and its rows are of one height.
      const fit = await wall.evaluate(() => ({
        page: document.documentElement.scrollHeight,
        window: window.innerHeight,
        rows: [...new Set([...document.querySelectorAll("[data-testid=view-infra] tbody tr")].map((r) => Math.round(r.getBoundingClientRect().height)))],
      }));
      console.log(`wall ${size}: ${JSON.stringify(fit)}`);
      if (size === "1080p" && fit.page > fit.window) wrong.push(`wall: ${fit.page - fit.window} px below the edge`);
      await wall.close();
    }
    expect.soft(wrong).toEqual([]);
    await ctx.close();
  }
});
