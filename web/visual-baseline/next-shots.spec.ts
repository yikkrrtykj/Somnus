import { expect, test, type Page } from "@playwright/test";
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { PASSWORD, STAGES, applyConfig, applyStage, call, signIn } from "./harness";

const OUT = process.env.VB_OUT ?? "/tmp/monitor-visual-baseline";
mkdirSync(OUT, { recursive: true });

const FOUND = [
  { name: "vswitchif1", up: true },
  { name: "MGT0", up: true },
  { name: "HA0", up: true },
  { name: "ethernet0/0", alias: "telcom-100M", address: "198.51.100.234", up: true },
  { name: "ethernet0/1", up: false },
  { name: "ethernet0/2", alias: "unicom-100M", address: "203.0.113.60", up: true },
  { name: "ethernet0/4", alias: "telcom-1000M", up: true },
];

async function measure(page: Page, id: string) {
  console.log(`${id}: ${JSON.stringify(await page.getByTestId(id).evaluate((e) => ({ page: [document.documentElement.scrollWidth, innerWidth], cut: [...e.querySelectorAll("span,p,input,button")].filter((x) => x.scrollWidth > x.clientWidth + 1 && x.clientWidth > 0 && getComputedStyle(x).display !== "inline").map((x) => `${x.tagName} ${x.textContent || (x as HTMLInputElement).value} ${x.scrollWidth}>${x.clientWidth}`), text: (e as HTMLElement).innerText })))}`);
}

// Pictures for PR #378: the lines of the firewall, a refused number, and
// deleting an event.
test("PR 378 pictures", async ({ browser }) => {
  await applyStage(await signIn(), STAGES[0]!);
  await applyConfig(await signIn(), (c) => {
    const infra = structuredClone(c.infra ?? {}) as { firewall?: { vip?: string }; isp: Record<string, unknown> };
    infra.isp = { auto_discovery: true, discovery_targets: [infra.firewall?.vip], lines: [{ name: "telcom-100M", interface: "ethernet0/0" }, { name: "unicom-100M", interface: "ethernet0/2" }], capacity: ["telcom-100M", "unicom-100M"].map((isp) => ({ isp, down_mbps: 100, up_mbps: 100, source: "contract" })) };
    c.infra = infra;
  });
  const sess = await signIn();
  await call("PUT", "/api/v2/me/preferences", sess, { language: "zh-CN", current_workspace: "demo" });
  await call("POST", "/api/v2/workspaces", sess, { id: "event-20261223", name: "微博之夜彩排" });
  const ctx = await browser.newContext({ baseURL: "http://127.0.0.1:18291", locale: "zh-CN", viewport: { width: 1440, height: 1000 } });
  const page = await ctx.newPage();
  await page.route(/\/workspaces\/demo\/stream/, (r) => r.abort());
  await page.route(/\/workspaces\/demo\/live/, async (r) => {
    const res = await r.fetch();
    const json = await res.json();
    const s = json.data?.domains?.infra?.body?.snapshot;
    if (s) {
      s.discovery = [{ target: "x", status: "ok", lines: [], interfaces: FOUND }];
      const line = (name: string, ip: string, gw: string) => ({ ...(s.wan.lines[0] ?? {}), id: name, name, metric_name: name, metric_target: "x", wan_ip: ip, gateway: gw, state: "current" });
      s.wan.lines = [line("telcom-100M", "198.51.100.234", "198.51.100.233"), line("unicom-100M", "203.0.113.60", "203.0.113.1")];
    }
    await r.fulfill({ response: res, json });
  });
  await page.goto("/#/admin?mod=wan");
  await page.locator('input[name="username"]').fill("admin");
  await page.locator('input[name="password"]').fill(PASSWORD);
  await page.getByTestId("login-submit").click();
  const lines = page.getByTestId("cfg-sec-lines");
  await expect(page.getByTestId("cfg-line-auto")).toHaveCount(1, { timeout: 60_000 });
  await expect(page.getByTestId("config-status")).toHaveAttribute("data-state", "clean");
  await measure(page, "cfg-sec-lines");
  await lines.screenshot({ path: join(OUT, "lines-auto.png") });
  await page.getByTestId("cfg-line.2.down_mbps").focus();
  await page.keyboard.type("1000");
  await page.getByTestId("cfg-line.0.up_mbps").fill("-2");
  await measure(page, "cfg-sec-lines");
  await lines.screenshot({ path: join(OUT, "lines-number.png") });
  await page.setViewportSize({ width: 390, height: 844 });
  await measure(page, "cfg-sec-lines");
  await lines.screenshot({ path: join(OUT, "lines-phone.png") });
  await page.setViewportSize({ width: 1440, height: 1000 });
  page.once("dialog", (d) => void d.accept());
  await page.getByTestId("config-drop").click();
  await page.goto("/#/admin?mod=workspaces");
  await page.getByTestId("ws-delete-event-20261223").click();
  await page.getByTestId("ws-delete-name").fill("微博之夜彩排");
  await expect(page.getByTestId("ws-delete-confirm")).toBeEnabled();
  await measure(page, "control-workspaces");
  await page.getByTestId("control-workspaces").screenshot({ path: join(OUT, "event-delete.png") });
  await page.getByTestId("ws-delete-cancel").click();
  await ctx.close();
});
