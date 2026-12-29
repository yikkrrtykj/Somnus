import { expect, test, type Page } from "./test";
import { wallRoom } from "../src/live/wall";
import { consoleScale } from "../src/proto/scale";
import { PASSWORD } from "./server";

// The console in the windows people have: a MacBook with its browser bars, a
// 27-inch display, a 4K display at 100%.

test("a low window gets lower curves, never fewer rows; a normal window stays as it was", () => {
  const full = wallRoom(2, 2, 10, true);
  expect(wallRoom(2, 2, 10, true, 1080)).toEqual(full);
  const low = wallRoom(2, 2, 10, true, 700);
  expect(low.chart).toBeLessThan(full.chart);
  expect(low.chart).toBeGreaterThanOrEqual(112);
  expect(low.row).toBeGreaterThanOrEqual(29);
});

test("only a 4K display makes the console larger", () => {
  expect([[1280, 640], [1440, 790], [1920, 950], [2560, 1300]].map(([w, h]) => consoleScale(w!, h!))).toEqual([1, 1, 1, 1]);
  expect(consoleScale(3840, 2160)).toBe(1.5);
});

async function signIn(page: Page) {
  await page.goto("/#/admin");
  await page.locator('input[name="username"]').fill("admin");
  await page.locator('input[name="password"]').fill(PASSWORD);
  await page.getByTestId("login-submit").click();
  await expect(page.getByTestId("logout")).toBeVisible();
}

// A known fault: this English name (config.field.grace) does not fit its box
// and ends in dots. Once it is shorter, it is taken out of here.
const KNOWN_CUT = ["Grey after … seconds offline"];

for (const [name, width, height] of [
  ["MacBook", 1280, 640],
  ["MacBook Pro", 1512, 860],
  ["4K", 3840, 2000],
] as const)
  test(`every configuration page and the first page fit a ${name} window (${width}x${height})`, async ({ browser }) => {
    const ctx = await browser.newContext({ viewport: { width, height } });
    const page = await ctx.newPage();
    await signIn(page);
    for (const lang of ["zh-CN", "en-US"]) {
      for (const mod of ["event", "wan", "switches", "wireless", "feishu"]) {
        await page.goto(`/#/admin?mod=${mod}&lang=${lang}`);
        await expect(page.getByTestId("language-select")).toContainText(lang === "zh-CN" ? "中文" : "English");
        await expect(page.getByTestId("cfg-form").or(page.getByTestId("config-form"))).toBeVisible();
        const off = await page.evaluate(() => ({
          wide: document.documentElement.scrollWidth - window.innerWidth,
          // The name above a box that does not fit it.
          cut: [...document.querySelectorAll("[data-testid=config-form] label > span.truncate")].filter((e) => e.scrollWidth > e.clientWidth + 1).map((e) => e.textContent),
        }));
        expect(off.wide, `${mod} ${lang} scrolls sideways`).toBeLessThanOrEqual(0);
        expect(off.cut.filter((name) => !KNOWN_CUT.includes(name ?? "")), `${mod} ${lang}`).toEqual([]);
        // The maker's line in the corner lies under the button, not on it.
        const button = await page.getByTestId("config-save").boundingBox();
        const line = await page.getByTestId("byline").boundingBox();
        expect(button && line && button.y + button.height <= line.y + 1, `${mod} ${lang}`).toBe(true);
      }
      await page.goto(`/#/infra?lang=${lang}`);
      await expect(page.getByTestId("view-infra")).toHaveAttribute("data-status", "valid");
      // The lists begin on the first page.
      await expect(page.getByTestId("wall-switches").locator("[data-state]").first()).toBeInViewport({ ratio: 1 });
      expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
    }
    await ctx.close();
  });

test("lists and boxes to tick look the same in every browser", async ({ page }) => {
  await signIn(page);
  await page.goto("/#/admin?mod=feishu");
  await expect(page.getByTestId("config-form")).toBeVisible();
  const own = await page.evaluate(() => [...document.querySelectorAll("select, input[type=checkbox]")].map((e) => getComputedStyle(e).appearance));
  expect(own.length).toBeGreaterThan(3);
  expect(new Set(own)).toEqual(new Set(["none"]));
});

test("topology: the chosen device stays in the picture beside its panel", async ({ browser }) => {
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 700 } });
  const page = await ctx.newPage();
  await page.goto("/#/topology");
  const canvas = page.getByTestId("topo-canvas");
  await expect(canvas).toBeVisible();
  await page.getByTestId("topo-locate").fill("core-1");
  await page.getByTestId("topo-locate").press("Enter");
  await expect(page.getByTestId("inspector-title")).toHaveText("core-1");
  await page.waitForTimeout(400);
  // The blue ring of what is chosen is drawn within the picture.
  const seen = await canvas.evaluate((el) => {
    let n = 0;
    for (const c of el.querySelectorAll("canvas")) {
      const d = c.getContext("2d")!.getImageData(0, 0, c.width, c.height).data;
      for (let i = 0; i < d.length; i += 4) if (d[i] === 111 && d[i + 1] === 168 && d[i + 2] === 220 && d[i + 3] === 255) n++;
    }
    return n;
  });
  expect(seen).toBeGreaterThan(50);
  await ctx.close();
});
