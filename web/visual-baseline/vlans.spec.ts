import { expect, test } from "@playwright/test";
import { mockPorts } from "../e2e/port-mocks";
import { MANY_VLANS, PASSWORD, STAGES, applyConfig, applyStage, applyWayOut, call, signIn } from "./harness";

// The infrastructure screen with two Internet lines and any number of
// business VLANs. "Run workflow" with only = "VLAN layout".
test("VLAN layout", async ({ browser }) => {
  await applyStage(await signIn(), STAGES[0]!);
  await applyConfig(await signIn(), (c) => {
    const m = c.monitor as { targets: { job: string; address: string; name: string }[] };
    m.targets = [...m.targets, ...["OB-02", "Hall-01", "Hall-02", "Media-01", "Media-02", "OB-01"].map((name, i) => ({ job: "infra-dist-ping", address: `198.51.100.${10 + i}`, name }))];
  });
  await applyWayOut(await signIn());
  await call("PUT", "/api/v2/me/preferences", await signIn(), { language: "zh-CN", current_workspace: "demo" });
  // The console opens the event of the account.
  const login = await browser.newContext({ locale: "zh-CN" });
  const form = await login.newPage();
  await form.goto("/#/admin");
  await form.locator('input[name="username"]').fill("admin");
  await form.locator('input[name="password"]').fill(PASSWORD);
  await form.getByTestId("login-submit").click();
  await expect(form.getByTestId("logout")).toHaveCount(1);
  const storageState = await login.storageState();
  await login.close();
  const wrong: string[] = [];
  for (const n of [0, 2, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 20]) {
    await applyConfig(await signIn(), (c) => {
      c.infra = { ...(c.infra ?? {}), business_vlans: MANY_VLANS.slice(0, n) };
    });
    for (const [route, width, height] of [["/infra?ws=demo", 1920, 1080], ["/#/infra", 1920, 1080], ["/#/infra", 1366, 768], ["/#/infra", 390, 844]] as const) {
      const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width, height }, storageState });
      await mockPorts(ctx, "198.51.100.15");
      const page = await ctx.newPage();
      page.setDefaultTimeout(30_000);
      await page.goto(route);
      await expect(page.getByTestId("wall-traffic").locator("section")).toHaveCount(2 + n, { timeout: 30_000 });
      await expect(page.getByTestId("wall-switches")).toBeVisible();
      await expect(page.getByTestId("wall-gateways")).toBeVisible();
      await page.waitForTimeout(1500);
      const got = await page.evaluate(() => {
        const box = (e: Element) => e.getBoundingClientRect();
        const all = box(document.querySelector("[data-testid=wall-traffic]")!);
        return {
          // By row: the number of cells, and what is empty at its right end.
          rows: [...document.querySelectorAll("[data-testid=wall-traffic-row]")].map((r) => [r.children.length, Math.round(all.right - Math.max(...[...r.children].map((c) => box(c).right)))]),
          lists: Math.round(Math.max(...["wall-switches", "wall-gateways"].map((id) => box(document.querySelector(`[data-testid=${id}]`)!).bottom))),
          share: Math.round((all.height / innerHeight) * 100),
          row: Math.round(box(document.querySelector("[data-testid=wall-switch-table] tbody tr") ?? document.body).height),
          high: document.documentElement.scrollHeight,
          wide: document.documentElement.scrollWidth,
          cut: [...document.querySelectorAll("[data-testid=wall-traffic] section")].filter((s) => s.scrollWidth > s.clientWidth + 1).length,
        };
      });
      console.log(`${n} VLANs ${route} ${width}x${height}: ${JSON.stringify(got)}`);
      const say = (s: string) => wrong.push(`${n} VLANs, ${route} ${width}: ${s}`);
      if (got.rows.some(([, gap]) => (gap ?? 0) > 1)) say("a row is not full");
      if (got.wide > width) say("runs off to the side");
      if (got.cut) say(`${got.cut} cells with cut text`);
      if (width === 1920 && got.lists > height) say(`the lists end ${got.lists - height} px below the edge`);
      if (width === 1920 && n && height - got.lists > 60) say(`${height - got.lists} px empty below the lists`);
      await ctx.close();
    }
  }
  expect(wrong).toEqual([]);
});
