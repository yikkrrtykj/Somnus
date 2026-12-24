import { chromium, expect, test } from "@playwright/test";
import { execSync, spawn } from "node:child_process";
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { MANY_VLANS, PASSWORD, STAGES, applyConfig, applyStage, applyWayOut, call, signIn } from "./harness";

const OUT = process.env.VB_OUT ?? "/tmp/monitor-visual-baseline";
mkdirSync(OUT, { recursive: true });

// Pictures for PR #378: the screen with VLANs filled in out of order, and
// the open list of purposes as the window system draws it.
test("PR 378 pictures", async () => {
  execSync("sudo apt-get update -qq; sudo apt-get install -y -qq xvfb imagemagick", { stdio: "ignore" });
  const x = spawn("Xvfb", [":77", "-screen", "0", "1920x1080x24"], { stdio: "ignore" });
  await new Promise((r) => setTimeout(r, 2000));
  await applyStage(await signIn(), STAGES[0]!);
  const order = [40, 10, 100, 20, 200, 30, 90, 50];
  const purposes = ["media", "player", "staff", "production", "lops", "ob", "server", "other"];
  await applyConfig(await signIn(), (c) => {
    const m = c.monitor as { targets: { job: string; address: string; name: string }[] };
    m.targets = [...m.targets, ...["OB-02", "Hall-01", "Hall-02", "Media-01", "Media-02", "OB-01"].map((name, i) => ({ job: "infra-dist-ping", address: `198.51.100.${10 + i}`, name }))];
    c.infra = { ...(c.infra ?? {}), business_vlans: order.map((n, i) => ({ ...MANY_VLANS.find((v) => v.vlan === n)!, purpose: purposes[i]! })) };
  });
  await applyWayOut(await signIn());
  await call("PUT", "/api/v2/me/preferences", await signIn(), { language: "zh-CN", current_workspace: "demo" });
  const browser = await chromium.launch({ headless: false, env: { ...process.env, DISPLAY: ":77" } as Record<string, string>, args: ["--window-position=0,0", "--window-size=1920,1080"] });
  const ctx = await browser.newContext({ baseURL: "http://127.0.0.1:18291", locale: "zh-CN", viewport: { width: 1920, height: 1080 } });
  const page = await ctx.newPage();
  await page.goto("/#/admin");
  await page.locator('input[name="username"]').fill("admin");
  await page.locator('input[name="password"]').fill(PASSWORD);
  await page.getByTestId("login-submit").click();
  await expect(page.getByTestId("logout")).toHaveCount(1);
  await page.goto("/#/infra");
  const cells = page.getByTestId("wall-traffic").locator("section");
  await expect(cells).toHaveCount(10, { timeout: 60_000 });
  await page.waitForTimeout(20_000);
  const text = (await cells.allInnerTexts()).map((s) => /Vlan(\d+)/.exec(s)?.[1] ?? "line");
  console.log(`order on the screen: ${text.join(" ")}`);
  await page.screenshot({ path: join(OUT, "wall.png") });
  expect(text).toEqual(["line", "line", "10", "20", "30", "40", "50", "90", "100", "200"]);

  await page.goto("/#/admin?mod=switches");
  const sec = page.getByTestId("cfg-sec-vlans");
  await expect(sec).toBeVisible({ timeout: 30_000 });
  await sec.evaluate((e) => e.scrollIntoView({ block: "start" }));
  await page.waitForTimeout(1500);
  await sec.screenshot({ path: join(OUT, "vlans.png") });
  const selects = sec.locator("select").filter({ has: page.locator('option[value="lops"]') });
  console.log(`purposes: ${JSON.stringify(await selects.evaluateAll((l) => l.map((s) => { const e = s as HTMLSelectElement; return [e.value, e.selectedOptions[0]?.text, e.clientWidth, e.scrollWidth]; })))}`);
  console.log(`room: ${JSON.stringify(await selects.nth(2).evaluate((e) => {
    const c = getComputedStyle(e), g = document.createElement("canvas").getContext("2d")!;
    g.font = c.font;
    return { font: c.font, width: e.clientWidth, left: c.paddingLeft, right: c.paddingRight, texts: [...(e as HTMLSelectElement).options].map((o) => [o.text, Math.ceil(g.measureText(o.text).width)]), height: e.clientHeight, line: c.lineHeight };
  }))}`);
  await selects.nth(2).click();
  await page.waitForTimeout(1500);
  execSync(`import -window root ${join(OUT, "purpose-open.png")}`, { env: { ...process.env, DISPLAY: ":77" } });
  await browser.close();
  x.kill();
});
