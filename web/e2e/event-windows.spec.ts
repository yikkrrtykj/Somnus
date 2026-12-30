import { expect, test } from "./test";
import { PASSWORD } from "./server";
import { CASES, faults, mock, offline } from "./stage";

// The event screen as those who run the event see it: signed in, below the
// menu and with the addresses, and in the configuration before it is applied;
// in the windows people have.

const WINDOWS = [
  { width: 1920, height: 970 },
  { width: 1512, height: 860 },
  { width: 1366, height: 650 },
  { width: 1280, height: 640 },
  { width: 700, height: 900 },
  { width: 390, height: 844 },
];

for (const lang of ["zh-CN", "en-US"] as const) {
  test(`signed in: every layout fits every window (${lang})`, async ({ browser }) => {
    test.setTimeout(240_000);
    const ctx = await browser.newContext({ locale: lang, viewport: WINDOWS[0]!, deviceScaleFactor: 1 });
    expect((await ctx.request.post("/api/v2/auth/login", { data: { username: "admin", password: PASSWORD } })).ok()).toBe(true);
    const since = new Date(Date.now() - 34 * 60_000 - 25_000).toISOString();
    const found: string[] = [];
    for (const c of CASES) {
      const page = await ctx.newPage();
      await mock(page, c, (t) => offline(t, since));
      await page.goto(`/#/event?lang=${lang}`);
      await expect(page.getByTestId("tournament-screen")).toHaveAttribute("data-layout", c.id);
      await expect(page.getByTestId("seat-1-3-ip")).toBeVisible();
      for (const size of WINDOWS) {
        await page.setViewportSize(size);
        await page.waitForTimeout(500);
        for (const f of await faults(page, { phone: size.width < 768, small: true })) found.push(`${c.id}/${c.size} ${size.width}x${size.height}: ${f}`);
      }
      await page.close();
    }
    expect(found).toEqual([]);
    await ctx.close();
  });

  test(`the preview in the configuration shows the whole screen, on every layout and in every window (${lang})`, async ({ browser }) => {
    test.setTimeout(240_000);
    const ctx = await browser.newContext({ locale: lang, viewport: WINDOWS[0]!, deviceScaleFactor: 1 });
    expect((await ctx.request.post("/api/v2/auth/login", { data: { username: "admin", password: PASSWORD } })).ok()).toBe(true);
    const found: string[] = [];
    for (const c of CASES) {
      const page = await ctx.newPage();
      await page.goto(`/#/admin?mod=event&lang=${lang}`);
      await page.getByTestId("cfg-layout").selectOption(c.id);
      if (await page.getByTestId("cfg-size").count()) await page.getByTestId("cfg-size").selectOption(String(c.size));
      const preview = page.getByTestId("cfg-preview");
      await preview.locator("summary").click();
      await expect(preview.getByTestId("tournament-screen")).toHaveAttribute("data-layout", c.id);
      for (const size of WINDOWS) {
        await page.setViewportSize(size);
        await page.waitForTimeout(400);
        // A whole 16:9 screen, except on a phone.
        const whole = page.getByTestId("stage-preview");
        await expect(whole).toHaveCount(size.width < 768 ? 0 : 1);
        const box = size.width < 768 ? null : await whole.boundingBox();
        if (box) expect(Math.abs(box.width / box.height - 16 / 9), `${size.width}`).toBeLessThan(0.02);
        for (const f of await faults(page, { phone: size.width < 768, small: true, within: "[data-testid=cfg-preview]" })) found.push(`${c.id}/${c.size} ${size.width}x${size.height}: ${f}`);
      }
      await page.close();
    }
    expect(found).toEqual([]);
    await ctx.close();
  });
}
