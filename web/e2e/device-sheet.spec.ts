import { expect, test, type Browser, type Page } from "./test";

// A row of the infrastructure page is looked at beside it: on the console
// only, the screen on the wall has nothing to press.

async function open(browser: Browser, width: number, height: number, url = "/#/infra?lang=zh-CN"): Promise<{ page: Page; close: () => Promise<void> }> {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width, height } });
  const page = await ctx.newPage();
  await page.goto(url);
  await expect(page.getByTestId("view-infra")).toHaveAttribute("data-status", "valid");
  return { page, close: () => ctx.close() };
}

const sheet = (page: Page) => page.getByTestId("device-sheet");
const row = (page: Page, name: string) => page.getByTestId("wall-switches").locator("li, tbody tr").filter({ hasText: name }).first();

for (const [width, height] of [[1920, 1080], [390, 844]] as const)
  test(`a switch is looked at beside the page and left again (${width})`, async ({ browser }) => {
    const { page, close } = await open(browser, width, height);
    const main = async () => page.getByTestId("view-infra").boundingBox();
    const before = await main();
    await row(page, "core-1").getByText("core-1").click();
    await expect(sheet(page)).toContainText("core-1");
    await expect(sheet(page)).toContainText("192.0.2.1");
    // The page behind it keeps its place, and nothing sticks out.
    expect((await main())?.width).toBe(before?.width);
    expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
    // Its head is not under the top bar.
    const top = await sheet(page).evaluate((e) => {
      const b = e.getBoundingClientRect();
      return e.contains(document.elementFromPoint(b.left + b.width / 2, b.top + 4));
    });
    expect(top).toBe(true);
    await page.keyboard.press("Escape");
    await expect(sheet(page)).toHaveCount(0);
    await expect(page).toHaveURL(/#\/infra(\?lang=zh-CN)?$/);

    // Back closes it too, as on a phone; the cross as well.
    await row(page, "core-1").getByText("core-1").click();
    await expect(sheet(page)).toBeVisible();
    await page.goBack();
    await expect(sheet(page)).toHaveCount(0);
    await expect(page.getByTestId("view-infra")).toBeVisible();
    await row(page, "core-1").getByText("core-1").click();
    await page.getByTestId("sheet-close").click();
    await expect(sheet(page)).toHaveCount(0);
    await close();
  });

test("the next row takes the place of the first; the whole page of a device is one click on, and back is the sheet", async ({ browser }) => {
  const { page, close } = await open(browser, 1920, 1080);
  await row(page, "core-1").click({ position: { x: 300, y: 10 } });
  await expect(sheet(page)).toContainText("core-1");
  await row(page, "stage-b").click({ position: { x: 300, y: 10 } });
  await expect(sheet(page)).toHaveCount(1);
  await expect(sheet(page)).toContainText("stage-b");
  await expect(sheet(page)).toContainText("延迟高");
  // The same row again puts it away.
  await row(page, "stage-b").click({ position: { x: 300, y: 10 } });
  await expect(sheet(page)).toHaveCount(0);
  await row(page, "core-1").click({ position: { x: 300, y: 10 } });
  const to = await page.getByTestId("sheet-open").getAttribute("href");
  await page.getByTestId("sheet-open").click();
  await expect(page).toHaveURL(new RegExp(`${(to ?? "-").split("?")[0]?.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}`));
  await expect(page.getByTestId("view-infra")).toHaveCount(0);
  await page.goBack();
  await expect(sheet(page)).toContainText("core-1");
  await close();
});

test("the screen on the wall has nothing to press", async ({ browser }) => {
  const { page, close } = await open(browser, 1920, 1080, "/infra?ws=demo");
  await expect(page.getByTestId("wall-switches").locator("a, button")).toHaveCount(0);
  await expect(page.getByTestId("wall-gateways").locator("a, button")).toHaveCount(0);
  await expect(page.locator("[class*=cursor-pointer]")).toHaveCount(0);
  await row(page, "core-1").click({ position: { x: 300, y: 10 } });
  await expect(sheet(page)).toHaveCount(0);
  // An address copied from the console opens none there either.
  await page.goto("/infra?ws=demo#/infra?open=infra-core-ping%7C192.0.2.1");
  await expect(page.getByTestId("wall-switches")).toBeVisible();
  await expect(sheet(page)).toHaveCount(0);
  await close();
});
