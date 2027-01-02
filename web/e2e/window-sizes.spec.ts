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
        expect(off.cut, `${mod} ${lang}`).toEqual([]);
        // The maker's line stands above the bar with the button, not on it.
        await expect(page.getByTestId("byline")).toBeHidden();
        const bar = await page.getByTestId("config-change-bar").boundingBox();
        const line = await page.getByTestId("config-byline").boundingBox();
        expect(bar && line && line.y + line.height <= bar.y, `${mod} ${lang}`).toBe(true);
      }
      await page.goto(`/#/infra?lang=${lang}`);
      await expect(page.getByTestId("view-infra")).toHaveAttribute("data-status", "valid");
      // The lists begin on the first page.
      await expect(page.getByTestId("wall-switches").locator("[data-state]").first()).toBeInViewport({ ratio: 1 });
      expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
    }
    await ctx.close();
  });

test("the corners are as round on both screens as on the pages, and grow with the display", async ({ browser }) => {
  for (const [width, height, px] of [
    [1920, 1080, 6],
    [3840, 2160, 12],
  ] as const) {
    const ctx = await browser.newContext({ viewport: { width, height } });
    const page = await ctx.newPage();
    for (const path of ["/infra?ws=demo", "/event?ws=demo"]) {
      await page.goto(path);
      const screen = page.locator("[data-screen]").first();
      await expect(screen).toBeVisible();
      const round = () =>
        screen.evaluate((e) => {
          const box = e.appendChild(Object.assign(document.createElement("i"), { className: "rounded" }));
          const r = parseFloat(getComputedStyle(box).borderTopLeftRadius);
          box.remove();
          return Math.round(r);
        });
      await expect.poll(round, { message: `${path} ${width}` }).toBe(px);
    }
    await ctx.close();
  }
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
