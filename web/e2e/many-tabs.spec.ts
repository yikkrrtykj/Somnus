import { expect, test, type Page } from "./test";

// A browser opens at most six connections to one address (HTTP/1.1), and the
// live stream of a page holds one. Six tabs used to leave none: the seventh
// never loaded, and neither did anything that was clicked in the others.

// setShown makes the page believe that its tab was hidden or shown again: a
// browser under test shows all its tabs at once.
async function setShown(page: Page, shown: boolean) {
  await page.evaluate((s) => {
    Object.defineProperty(document, "visibilityState", { configurable: true, get: () => (s ? "visible" : "hidden") });
    Object.defineProperty(document, "hidden", { configurable: true, get: () => !s });
    document.dispatchEvent(new Event("visibilitychange"));
  }, shown);
}

test("tabs in the background give their connections back", async ({ browser }) => {
  const ctx = await browser.newContext();
  const tabs: Page[] = [];
  for (let i = 0; i < 6; i++) {
    const p = await ctx.newPage();
    const stream = p.waitForResponse((r) => r.url().includes("/stream") && r.ok());
    await p.goto("/ping");
    await stream;
    await expect(p.getByTestId("screen-ping")).toBeVisible();
    tabs.push(p);
  }
  // While all six are watched there is no connection left: this is the limit
  // of the browser that the rest of this test is about.
  const seventh = await ctx.newPage();
  await expect(seventh.goto("/ping", { timeout: 4_000 })).rejects.toThrow(/Timeout/);

  for (const p of tabs) await setShown(p, false);
  await seventh.goto("/ping", { timeout: 30_000 });
  await expect(seventh.getByTestId("screen-ping")).toBeVisible();

  // Looked at again, a tab is live again.
  const first = tabs[0]!;
  const again = first.waitForResponse((r) => r.url().includes("/stream") && r.ok());
  await setShown(first, true);
  await again;
  await ctx.close();
});

// A tab opened in the background (middle click) shows its data once, and has no
// stream until somebody looks at it.
test("a tab opened in the background waits", async ({ browser }) => {
  const ctx = await browser.newContext();
  await ctx.addInitScript(() => {
    let shown = false;
    Object.defineProperty(document, "visibilityState", { configurable: true, get: () => (shown ? "visible" : "hidden") });
    (window as unknown as { show: () => void }).show = () => {
      shown = true;
      document.dispatchEvent(new Event("visibilitychange"));
    };
  });
  const page = await ctx.newPage();
  const streams: string[] = [];
  page.on("request", (r) => {
    if (r.url().includes("/stream")) streams.push(r.url());
  });
  await page.goto("/ping");
  await expect(page.getByTestId("screen-ping")).toBeVisible();
  await page.waitForTimeout(1_500);
  expect(streams).toEqual([]);
  await page.evaluate(() => (window as unknown as { show: () => void }).show());
  await expect.poll(() => streams.length).toBe(1);
  await ctx.close();
});
