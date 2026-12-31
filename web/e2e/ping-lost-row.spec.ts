import { expect, test, type Page } from "./test";

// The most pings lost in a row lately: told beside the loss once the target
// answers again, and nowhere on a card that has nothing to tell.

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type Any = any;

async function site(page: Page) {
  await page.route("**/api/workspaces/demo/stream*", (r) => r.abort());
  await page.route("**/api/workspaces/demo/live*", async (route) => {
    const r = await route.fetch();
    const j = (await r.json()) as Any;
    const now = new Date().toISOString();
    for (const d of Object.values(j.data.domains) as Any[]) if (d.valid_until) d.valid_until = new Date(Date.now() + 600_000).toISOString();
    const targets = j.data.domains.ping.body.targets as Any[];
    const like = targets.find((x) => x.group === "core");
    const add = (id: string, more: Any) => ({ ...like, id, key: `infra-dist-ping|${id}`, group: "distribution", name: `WUTAI-SW-${id}`, address: "192.168.100.254", device_id: "", state: "up", rtt_ms: 123.4, sample_at: now, loss: 0.12, ...more });
    targets.push(add("five", { most_lost: 5 }), add("long", { most_lost: 104, state: "degraded" }), add("one", { most_lost: 1 }), add("none", {}), add("down", { most_lost: 40, state: "down", rtt_ms: null, loss: 1 }));
    await route.fulfill({ response: r, json: j });
  });
}

for (const [lang, five] of [["zh-CN", "最多连丢 5 个"], ["en-US", "5 lost in a row"]] as const)
  test(`the most lost in a row, on cards and in the table (${lang})`, async ({ browser }) => {
    for (const width of [1920, 1440, 390]) {
      const ctx = await browser.newContext({ locale: lang, viewport: { width, height: 900 } });
      const page = await ctx.newPage();
      await site(page);
      await page.goto("/#/ping");
      const told = (id: string) => page.getByTestId(`ping-card-${id}`).getByTestId("most-lost");
      await expect(told("five")).toHaveText(five);
      await expect(told("long")).toContainText("104");
      for (const id of ["one", "none", "down"]) {
        await expect(page.getByTestId(`ping-card-${id}`)).toBeVisible();
        await expect(told(id)).toHaveCount(0);
      }
      // It takes no line of its own.
      const line = (id: string) => page.getByTestId(`ping-card-${id}-rtt`).evaluate((e) => (e.parentElement as HTMLElement).getBoundingClientRect().height);
      expect(await line("five"), `${width}`).toBe(await line("none"));
      if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/ping-${width}-${lang}.png` });
      if (width > 1000) {
        await page.goto("/#/ping?view=table");
        await expect(page.getByTestId("ping-row-five").getByTestId("most-lost")).toHaveText(five);
        await expect(page.getByTestId("ping-row-one").getByTestId("most-lost")).toHaveCount(0);
        expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
        if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/table-${width}-${lang}.png` });
      }
      await ctx.close();
    }
  });
