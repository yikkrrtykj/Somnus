import { expect, test } from "./test";

// How a mocked answer ends when the window closes while it is being changed.
for (const n of [1, 2])
  test(`probe: a window closed while an answer is changed ${n}`, async ({ browser }) => {
    const ctx = await browser.newContext();
    const page = await ctx.newPage();
    let asked = () => {};
    const seen = new Promise<void>((ok) => (asked = ok));
    await page.route("**/api/v2/workspaces/demo/live*", async (route) => {
      const r = await route.fetch();
      asked();
      await new Promise((ok) => setTimeout(ok, 300)); // a slow computer
      await route.fulfill({ response: r, json: await r.json() });
    });
    await page.goto("/event?ws=demo");
    await seen;
    await ctx.close();
    await new Promise((ok) => setTimeout(ok, 1000));
    expect(true).toBe(true);
  });
