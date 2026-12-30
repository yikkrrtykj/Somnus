import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { expect, test } from "@playwright/test";
import { CASES, mock, offline } from "../e2e/stage";
import { PASSWORD, STAGES, applyStage, signIn } from "./harness";

// The event screen where it is seen: on the big screen, signed in under the
// menu, on a phone, and in the configuration before it is applied. A short
// run of its own: "Run workflow" with only = "stage view".
const DIR = join(process.env.VB_OUT ?? "/tmp/monitor-visual-baseline", "shots", "stage-view");
mkdirSync(DIR, { recursive: true });

const WINDOWS = [
  ["1920x970", 1920, 970, 1],
  ["1512x860", 1512, 860, 1],
  ["1366x650", 1366, 650, 1],
  ["1280x640", 1280, 640, 1],
  ["700x900", 700, 900, 1],
  ["phone", 390, 844, 2],
] as const;

test("stage view: big screen, signed in and the preview in the configuration", async ({ browser }) => {
  await applyStage(await signIn(), STAGES[0]!);
  await new Promise((r) => setTimeout(r, 20_000));
  const since = new Date(Date.now() - 34 * 60_000).toISOString();
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1920, height: 1080 }, deviceScaleFactor: 1, timezoneId: "Asia/Shanghai" });
  const page = await ctx.newPage();
  expect((await page.request.post("/api/v2/auth/login", { data: { username: "admin", password: PASSWORD } })).ok()).toBe(true);
  await page.goto("/#/infra");
  await page.getByTestId("workspace-select").click();
  await page.getByTestId("workspace-select-demo").click();
  await page.waitForTimeout(1000);
  const sizes: Record<string, unknown> = {};
  for (const c of CASES) {
    const name = `${c.id}-${c.size}`;
    // As it will look, before it is applied.
    const form = await ctx.newPage();
    await form.goto("/#/admin?mod=event");
    await form.getByTestId("cfg-layout").selectOption(c.id);
    if (await form.getByTestId("cfg-size").count()) await form.getByTestId("cfg-size").selectOption(String(c.size));
    const box = form.getByTestId("cfg-preview");
    await box.locator("summary").click();
    for (const [size, width, height] of WINDOWS) {
      await form.setViewportSize({ width, height });
      await box.scrollIntoViewIfNeeded();
      await form.waitForTimeout(700);
      await box.screenshot({ path: join(DIR, `preview__${name}__${size}.png`) });
      sizes[`${name} ${size}`] = await box.getByTestId("tournament-screen").evaluate((e) => {
        const p = e.parentElement ?? e;
        const r = p.getBoundingClientRect();
        return { box: [Math.round(r.width), Math.round(r.height)], needs: [p.scrollWidth, p.scrollHeight], below: [...e.querySelectorAll("section[data-team]")].map((x) => Math.round(x.getBoundingClientRect().bottom - r.bottom)) };
      });
    }
    await form.close();
    // Measured seats, some of them offline.
    const live = await ctx.newPage();
    await mock(live, c, (t) => offline(t, since));
    await live.goto("/#/event");
    await expect(live.getByTestId("tournament-screen")).toHaveAttribute("data-layout", c.id);
    for (const [size, width, height] of WINDOWS) {
      await live.setViewportSize({ width, height });
      await live.waitForTimeout(800);
      await live.screenshot({ path: join(DIR, `signed-in__${name}__${size}.png`) });
    }
    await live.close();
  }
  writeFileSync(join(DIR, "sizes.json"), JSON.stringify(sizes, null, 1));
  for (const [k, v] of Object.entries(sizes)) console.log(`preview ${k}: ${JSON.stringify(v)}`);
  await ctx.close();
  // What the referees open.
  for (const c of CASES)
    for (const [size, width, height, scale] of [["1080p", 1920, 1080, 2], ["phone", 390, 844, 3]] as const) {
      const visitor = await browser.newContext({ locale: "zh-CN", viewport: { width, height }, deviceScaleFactor: scale, timezoneId: "Asia/Shanghai" });
      const wall = await visitor.newPage();
      await mock(wall, c, (t) => offline(t, since));
      await wall.goto("/event?ws=demo");
      await expect(wall.getByTestId("tournament-screen")).toHaveAttribute("data-layout", c.id);
      await wall.waitForTimeout(2500);
      await wall.screenshot({ path: join(DIR, `screen__${c.id}-${c.size}__${size}.png`), fullPage: size === "phone" });
      await visitor.close();
    }
});
