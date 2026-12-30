import { expect, test, type Browser, type Route } from "./test";
import { PASSWORD } from "./server";

// System Health: which program reads the switches, compared before a change.
// The answers are made up here; the comparison itself has Go tests and runs
// for real in the installation tests (tools/v2/acceptance).

const iso = (minutes: number) => new Date(Date.UTC(2026, 11, 27, 12, minutes)).toISOString();
const names = ["core-1", "stage-a", "stage-b"];
const device = (i: number, more: object = {}) => ({ name: names[i], address: `192.0.2.${i + 1}`, state: "same", reads: 20, values: 1200, once: 0, missed: 0, ...more });
const report = (more: object = {}) => ({ running: true, from: iso(0), verdict: "same", progress: 100, reads: 60, values: 3600, once: 0, missed: 0, devices: names.map((_, i) => device(i)), ...more });
const status = (more: object = {}) => ({ reader: "exporter", programs: { exporter: true, somnus: true }, agreed: false, reading: { known: true, total: 3, ok: 3, failing: [] }, ...more });

async function open(browser: Browser, user: string, viewport = { width: 1440, height: 900 }) {
  const ctx = await browser.newContext({ locale: "zh-CN", timezoneId: "Asia/Shanghai", viewport });
  const page = await ctx.newPage();
  await page.request.post("/api/v2/auth/login", { data: { username: user, password: PASSWORD } });
  let now: object = status();
  const sent: { method: string; path: string; body: Record<string, unknown> }[] = [];
  await page.route(/\/api\/v2\/system\/snmp-reader/, (r: Route) => {
    const q = r.request();
    if (q.method() !== "GET") {
      const body = q.postDataJSON() as Record<string, unknown>;
      sent.push({ method: q.method(), path: new URL(q.url()).pathname, body });
      if (body.running === true) now = status({ compared: "somnus", comparison: report({ verdict: "waiting", progress: 40, devices: names.map((_, i) => device(i, { state: "waiting" })) }) });
      if (body.reader) now = status({ reader: body.reader, since: iso(9), agreed: true });
    }
    return r.fulfill({ json: { data: now } });
  });
  return { ctx, page, sent, answer: (s: object) => (now = s) };
}

test("the two programs are compared, then a click changes over and another one back", async ({ browser }) => {
  const { ctx, page, sent, answer } = await open(browser, "admin");
  await page.goto("/#/health");
  await expect(page.getByTestId("reader-now")).toHaveText("SNMP Exporter");
  await expect(page.getByTestId("reader-reading")).toHaveText("应答设备 3 / 3");
  await page.getByTestId("reader-compare").click();
  await expect(page.getByTestId("reader-verdict")).toContainText("对比中，已完成 40%");
  await expect(page.getByTestId("reader-compare")).toHaveText("停止对比");

  // The page asks again by itself while it runs.
  answer(status({ agreed: true, compared: "somnus", comparison: report() }));
  await expect(page.getByTestId("reader-verdict")).toContainText("读数一致，可以切换", { timeout: 15_000 });
  await expect(page.getByTestId("reader-figures")).toContainText("3,600");
  // Nothing to look at, so no list until it is asked for.
  await expect(page.getByTestId("reader-devices")).toHaveCount(0);
  await page.getByTestId("reader-all").click();
  await expect(page.getByTestId("reader-devices").locator("tbody tr")).toHaveCount(3);

  await page.getByTestId("reader-use").click();
  await page.getByTestId("ask-yes").click();
  await expect(page.getByTestId("reader-now")).toHaveText("somnus-snmp");
  await page.getByTestId("reader-use").click();
  await page.getByTestId("ask-yes").click();
  await expect(page.getByTestId("reader-now")).toHaveText("SNMP Exporter");
  expect(sent).toEqual([
    { method: "POST", path: "/api/v2/system/snmp-reader/comparison", body: { running: true } },
    { method: "PUT", path: "/api/v2/system/snmp-reader", body: { reader: "somnus", force: false } },
    { method: "PUT", path: "/api/v2/system/snmp-reader", body: { reader: "exporter", force: false } },
  ]);
  await ctx.close();
});

test("a difference is listed with both values, and changing over then has to be insisted on", async ({ browser }) => {
  const { ctx, page, sent, answer } = await open(browser, "admin", { width: 390, height: 844 });
  answer(status({
    compared: "somnus",
    programs: { exporter: true, somnus: false },
    reading: { known: true, total: 3, ok: 2, failing: [{ name: "stage-b", address: "192.0.2.3" }] },
    comparison: report({
      verdict: "differs", once: 1,
      devices: [
        device(0),
        device(1, { state: "differs", differences: [{ metric: "ifOperStatus", port: "10101", stored: [1, 1], read: 2 }, { metric: "ifHCInOctets", port: "10102", stored: [100, 900], read: null }] }),
        device(2, { state: "silent", values: 0, why: "timeout" }),
      ],
    }),
  }));
  await page.goto("/#/health");
  await expect(page.getByTestId("reader-verdict")).toContainText("1 台不一致");
  await expect(page.getByTestId("reader-reading")).toContainText("未应答 1 台：stage-b");
  await expect(page.getByTestId("reader-down-somnus")).toContainText("somnus-snmp 未运行");
  const row = page.getByTestId("reader-device-192.0.2.2");
  await expect(row).toContainText("接口索引 10101 通断：SNMP Exporter 1，somnus-snmp 2");
  await expect(row).toContainText("接口索引 10102 接收字节：SNMP Exporter 100 → 900，somnus-snmp 无数据");
  await expect(page.getByTestId("reader-device-192.0.2.3")).toContainText("均无应答");
  await expect(page.getByTestId("reader-device-192.0.2.1")).toHaveCount(0);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);

  await page.getByTestId("reader-use").click();
  await expect(page.getByTestId("ask")).toContainText("尚未对比一致");
  await page.getByTestId("ask-no").click();
  expect(sent).toEqual([]);
  await page.getByTestId("reader-use").click();
  await page.getByTestId("ask-yes").click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0]!.body).toEqual({ reader: "somnus", force: true });
  await ctx.close();
});

test("a comparison that agreed is told to be made again when the devices changed since", async ({ browser }) => {
  const { ctx, page, sent, answer } = await open(browser, "admin", { width: 390, height: 844 });
  const last = { reader: "somnus", from: iso(0), to: iso(10), verdict: "same", devices: 3, values: 3600, once: 0, missed: 0 };
  const stale = { reason: "changed", devices: [{ name: "stage-c", address: "192.0.2.4" }, { name: "stage-d", address: "192.0.2.5" }] };
  answer(status({ stale, compared: "somnus", comparison: report({ running: false, to: iso(10) }), last }));
  await page.goto("/#/health");
  const verdict = page.getByTestId("reader-verdict");
  await expect(verdict).toHaveText("对比后有 2 台新增或更改：stage-c、stage-d，需重新对比");
  await expect(verdict).not.toContainText("可以切换");
  await page.getByTestId("reader-use").click();
  await expect(page.getByTestId("ask")).toContainText("对比结论已失效");
  await page.getByTestId("ask-no").click();
  expect(sent).toEqual([]);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  // The same after a restart of the service, which keeps the result only.
  answer(status({ stale, last }));
  await page.reload();
  await expect(page.getByTestId("reader-last")).toContainText("一致");
  await expect(page.getByTestId("reader-stale")).toHaveText("对比后有 2 台新增或更改：stage-c、stage-d，需重新对比");
  answer(status({ stale: { reason: "old" }, last }));
  await page.reload();
  await expect(page.getByTestId("reader-stale")).toHaveText("对比已超过 48 小时，需重新对比");
  // Insisting still works.
  await page.getByTestId("reader-use").click();
  await page.getByTestId("ask-yes").click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0]!.body).toEqual({ reader: "somnus", force: true });
  await ctx.close();
});

test("what Somnus itself reads is compared as well, and changes over on its own where the ports did before", async ({ browser }) => {
  const { ctx, page, sent, answer } = await open(browser, "admin", { width: 390, height: 844 });
  answer(status({
    reader: "somnus", partly: true, since: iso(0), compared: "somnus",
    comparison: report({
      verdict: "differs", once: 3,
      devices: [device(0, { state: "differs", differences: [
        { metric: "interfaces.oper_status", port: "10101", stored: [1, 1], read: 2 },
        { metric: "arp.mac", port: "10.0.0.9 100", stored: ["02:00:00:00:00:01"], read: null },
        { metric: "sections.status", port: "lldp", stored: ["complete"], read: "timeout" },
        { metric: "system.serial", stored: ["FOC1"], read: "" },
      ] })],
    }),
  }));
  await page.goto("/#/health");
  await expect(page.getByTestId("reader-now")).toHaveText("somnus-snmp");
  await expect(page.getByTestId("reader-rest")).toContainText("其余由 Somnus 读取");
  const row = page.getByTestId("reader-device-192.0.2.1");
  await expect(row).toContainText("接口 10101 通断：Somnus 1，somnus-snmp 2");
  await expect(row).toContainText("ARP 表 10.0.0.9 100 MAC：Somnus 02:00:00:00:00:01，somnus-snmp 无数据");
  await expect(row).toContainText("读取状态 LLDP 邻居：Somnus complete，somnus-snmp timeout");
  await expect(row).toContainText("设备 序列号：Somnus FOC1，somnus-snmp 空");
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  await expect(page.getByTestId("reader-use")).toHaveText("切换到 somnus-snmp");
  await page.getByTestId("reader-back").click();
  await page.getByTestId("ask-yes").click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0]!.body).toEqual({ reader: "exporter", force: false });
  await expect(page.getByTestId("reader-back")).toHaveCount(0);
  await ctx.close();
});

test("only an administrator sees and asks it", async ({ browser }) => {
  const { ctx, page } = await open(browser, "oper");
  let asked = 0;
  page.on("request", (r) => (asked += r.url().includes("/system/snmp-reader") ? 1 : 0));
  await page.goto("/#/health");
  await expect(page.getByTestId("health-components")).toBeVisible();
  await expect(page.getByTestId("snmp-reader")).toHaveCount(0);
  expect(asked).toBe(0);
  await ctx.close();
  // This test server runs without the packaged programs: no choice to show.
  const real = await browser.newContext({ locale: "zh-CN" });
  const p = await real.newPage();
  await p.request.post("/api/v2/auth/login", { data: { username: "admin", password: PASSWORD } });
  expect((await p.request.get("/api/v2/system/snmp-reader")).status()).toBe(404);
  await real.close();
});
