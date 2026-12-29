import { expect, test, type Page, type Route } from "./test";
import { plain } from "../src/live/incidents";
import { PASSWORD } from "./server";

// The timeline and the reports: what the page shows of the server's answers,
// that only who runs the event writes or saves, and that a saved report is a
// page of its own. The rules the reports are made by are tested in Go.

const t0 = Math.floor(Date.now() / 1000) - 3600;
const iso = (s: number) => new Date((t0 + s) * 1000).toISOString();

const fault = { id: "event-01", subject: "FOH-24P", category: "infra", since: iso(0), until: iso(95), alerts: ["event-01", "event-02"], outage: true, seconds: 95 };
const entry = (at: number, at_kind: string, precision_s: number, kind: string, subject: string, more = {}) => ({ at: iso(at), at_kind, precision_s, kind, source: "x", subject, ...more });
const timeline = {
  start: iso(-3600), end: iso(3600), total: 8, gaps_known: true, faults: [fault], missing: ["switch_log_cut"],
  gaps: [{ from: iso(600), to: iso(900), reason: "monitor_stopped", precision_s: 15 }],
  entries: [
    entry(600, "found", 15, "gap", "", { until: iso(900), text: "monitor_stopped" }),
    entry(95, "probed", 5, "alert_ended", "FOH-24P", { category: "infra", text: "recovered", ref: "event-01", fault: "event-01" }),
    entry(0, "probed", 5, "alert", "FOH-24P", { category: "infra", ref: "event-01", fault: "event-01" }),
    entry(-1, "probed", 5, "alert", "电信-1000M", { category: "infra", line: true, ref: "event-02" }),
    entry(-2, "received", 1, "port", "core-1", { port: "TenGigabitEthernet1/1/1", to: "down", device_id: "dev_1" }),
    entry(-600, "received", 1, "port", "stage-1", { port: "GigabitEthernet1/0/3", to: "down", device_id: "dev_2", seat: true }),
    entry(-601, "received", 1, "port", "stage-1", { port: "GigabitEthernet1/0/4", to: "down", device_id: "dev_2", seat: true }),
    entry(-900, "found", 60, "ha_active", "FW-2", { from: "FW-1", to: "FW-2" }),
  ],
};
const words = (title: string, action: string) => ({
  title,
  info: { rows: [["故障对象", "FOH-24P", "填写人", "oper"]] },
  sections: [
    { title: "一、概述", lines: ["FOH-24P 断开，持续 1 分 35 秒。"] },
    { title: "二、故障经过", lines: [], tables: [{ title: "表 1  告警记录", head: ["对象", "开始时间"], rows: [["FOH-24P", "14:03:05"]] }, { title: "表 2  原因与处置", rows: [["处置措施", action]] }], plots: [{ chart: "alerts", title: "图 1  断开时段", names: ["FOH-24P"] }, { chart: "curve-0", title: "图 2  FOH-24P Ping 延迟", names: ["延迟"] }] },
  ],
});
const axis = { from: iso(-300), to: iso(300), offset_s: 28800, ticks: [{ at: 0, label: "14:00" }, { at: 0.5, label: "14:05" }, { at: 1, label: "14:10" }] };
const charts = [
  { id: "alerts", kind: "strips", ...axis, strips: [[{ a: 0.5, b: 0.66, kind: "down" }]] },
  { id: "curve-0", kind: "lines", ...axis, unit: "ms", step_s: 100, top: 5, marks: [0, 5], values: [[1, 2, 1, null, null, 1]], down: [{ a: 0.5, b: 0.66, kind: "down" }] },
];
const report = (action = "未记录") => ({ id: "", kind: "fault", ref: "event-01", rev: 0, subject: "FOH-24P", created_by: "", created_at: "", report: { fault, alerts: [{ address: "10.10.10.31" }], start: iso(-300), end: iso(395) }, charts, text: { "zh-CN": words("网络故障报告", action), "en-US": words("Network fault report", action) }, notes: action === "未记录" ? [] : [{ cause: "", action, remark: "", by: "oper", at: iso(500), rev: 1 }] });
const saved = { id: "report-01", kind: "fault", ref: "event-01", rev: 1, subject: "FOH-24P", created_by: "oper", created_at: iso(600) };

async function mock(page: Page) {
  const did: string[] = [];
  let action = "未记录";
  await page.route(/\/api\/v2\/workspaces\/[^/]+\/(timeline|faults|reports|day-reports)/, async (r: Route) => {
    const q = r.request();
    const path = new URL(q.url()).pathname.replace(/^.*\/workspaces\/[^/]+/, "");
    const json = (data: unknown) => r.fulfill({ json: { data } });
    if (q.method() !== "GET") did.push(`${q.method()} ${path} ${q.postData() ?? ""}`.trim());
    if (path === "/timeline") return json(timeline);
    if (path.endsWith("/note")) {
      action = q.postDataJSON().action;
      return json({ cause: "", action, remark: "", by: "oper", at: iso(500), rev: 1 });
    }
    if (path === "/faults/event-01/report") return json(report(action));
    if (path === "/reports") return json(q.method() === "GET" ? { reports: did.some((x) => x.startsWith("POST /reports")) ? [saved] : [] } : saved);
    if (path === "/reports/report-01") return json({ ...report(action), ...saved });
    if (path === "/reports/report-00") return json({ ...saved, id: "report-00", report: {}, text: { "zh-CN": { title: "故障报告 FOH-24P", sections: [{ title: "实际处置", lines: ["换跳线"] }] } } });
    return r.fallback();
  });
  return did;
}

async function signIn(page: Page) {
  await page.goto("/#/admin");
  await page.locator('input[name="username"]').fill("oper");
  await page.locator('input[name="password"]').fill(PASSWORD);
  await page.getByTestId("login-submit").click();
  await expect(page.getByTestId("logout")).toBeVisible();
}

test("a report as text keeps every line", () => {
  expect(plain({ title: "T", sections: [{ title: "A", lines: ["1", "2"] }, { title: "B", lines: ["3"] }] })).toBe("T\n\nA\n1\n2\n\nB\n3");
  expect(plain({ title: "T", info: { rows: [["a", "b"]] }, sections: [{ title: "A", lines: ["1"], tables: [{ title: "S", head: ["x", "y"], rows: [["2", "3"]] }] }] })).toBe("T\na\tb\n\nA\n1\nS\nx\ty\n2\t3");
});

test("timeline, fault report, note, and the saved report as a page", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1440, height: 900 } });
  const page = await ctx.newPage();
  const did = await mock(page);
  await signIn(page);
  await page.goto("/#/diag?tool=alerts");
  await page.getByTestId("alerts-view-timeline").click();
  await expect(page.getByTestId("timeline-row")).toHaveCount(6);
  // What each time is, and how far off it may be.
  await expect(page.locator('[data-testid="timeline-row"][data-kind="port"]')).toContainText("收到 · 误差 1秒");
  await expect(page.locator('[data-testid="timeline-row"][data-kind="port"]')).toContainText("Te1/1/1 · 断开");
  await expect(page.locator('[data-testid="timeline-row"][data-kind="ha_active"]')).toContainText("发现 · 误差 60秒");
  // An Internet line is no device.
  await expect(page.getByTestId("timeline-row").filter({ hasText: "电信-1000M" })).toContainText("外网线路断开");
  await expect(page.getByTestId("timeline-row").filter({ hasText: "FOH-24P" }).last()).toContainText("设备掉线");
  // A gap is no outage, and what was cut is told.
  await expect(page.getByTestId("timeline-gap")).toContainText("监控服务停止");
  await expect(page.getByTestId("timeline-gap")).toContainText("不代表设备断开");
  await expect(page.getByTestId("timeline-notes")).toContainText("仅含最近部分");
  await expect(page.getByTestId("timeline-package")).toHaveAttribute("href", /\/timeline\/package\?start=/);
  // Phones pulled after a round are folded away, not lost.
  await expect(page.getByTestId("timeline-seats")).toContainText("2 条");
  await page.getByTestId("timeline-seats").click();
  await expect(page.getByTestId("timeline-row")).toHaveCount(8);
  await page.getByTestId("timeline-seats").click();
  await page.getByTestId("timeline-filter").fill("gi1/0/3");
  await expect(page.getByTestId("timeline-row")).toHaveCount(1);
  await page.getByTestId("timeline-filter").fill("te1/1/1");
  await expect(page.getByTestId("timeline-row")).toHaveCount(1);
  await page.getByTestId("timeline-48h").click();
  await expect(page).toHaveURL(/hours=48/);

  await page.getByTestId("fault-report").click();
  await expect(page.getByTestId("report")).toContainText("网络故障报告");
  await expect(page.getByTestId("report")).toContainText("未记录");
  await expect(page.getByTestId("report-word")).toHaveCount(0); // not before it is saved
  await page.getByTestId("note-action").fill("换跳线");
  await page.getByTestId("note-save").click();
  await expect(page.getByTestId("report")).toContainText("换跳线");
  expect(did).toEqual([`PUT /faults/event-01/note ${JSON.stringify({ cause: "", action: "换跳线", remark: "" })}`]);

  // Saved, it opens as a document, which goes nowhere by itself.
  await page.getByTestId("report-save").click();
  await expect(page).toHaveURL(/#\/report\?.*id=report-01/);
  await expect(page.getByTestId("report").locator("h1")).toHaveText("网络故障报告");
  await expect(page.getByTestId("report-chart")).toHaveCount(2);
  await expect(page.getByTestId("report-table")).toHaveCount(3);
  await expect(page.getByTestId("report-word")).toHaveAttribute("href", /\/reports\/report-01\/word\?lang=zh-CN/);
  expect(did.slice(1)).toEqual([`POST /reports ${JSON.stringify({ kind: "fault", ref: "event-01" })}`]);
  await page.getByTestId("report-back").click();
  await expect(page.getByTestId("saved-report")).toHaveCount(1);
  // One saved by 2.2.8 has lines only.
  await page.goto("/#/report?ws=demo&id=report-00");
  await expect(page.getByTestId("report")).toContainText("换跳线");
  await ctx.close();
});

// Why something failed and what was done is not for everybody on the network;
// what happened is.
test("without a login there is a timeline but no report", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "en-US", viewport: { width: 390, height: 844 } });
  const page = await ctx.newPage();
  const asked: string[] = [];
  page.on("request", (r) => void (/\/(faults|reports|day-reports)(\/|$)/.test(new URL(r.url()).pathname) && asked.push(r.url())));
  await mock(page);
  await page.goto("/#/diag?tool=alerts&view=timeline");
  await expect(page.getByTestId("byline")).toBeVisible();
  await expect(page.getByTestId("timeline-row")).toHaveCount(6);
  await expect(page.getByTestId("timeline-package")).toHaveCount(0);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  for (const to of ["/#/diag?tool=alerts&view=reports&fault=event-01", "/#/report?ws=demo&id=report-01"]) {
    await page.goto(to);
    await expect(page.getByTestId("sign-in")).toBeVisible();
    await expect(page.getByTestId("report")).toHaveCount(0);
  }
  expect(asked).toEqual([]);
  // Signed in, the page that was asked for is there.
  await page.locator('input[name="username"]').fill("view");
  await page.locator('input[name="password"]').fill(PASSWORD);
  await page.getByTestId("login-submit").click();
  await expect(page.getByTestId("report-chart")).toHaveCount(2);
  // The page itself is no wider than the phone.
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  await expect(page.getByTestId("byline")).toBeHidden(); // it would lie on the text
  await page.goto("/#/diag?tool=alerts&view=reports&fault=event-01");
  await expect(page.getByTestId("report")).toContainText("Network fault report");
  for (const id of ["report-save", "report-note"]) await expect(page.getByTestId(id)).toHaveCount(0);
  await ctx.close();
});

// Opened by http://<address> a page has no navigator.clipboard.
test("a report is copied without a secure page", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN" });
  const page = await ctx.newPage();
  await mock(page);
  await page.addInitScript(() => {
    Object.defineProperty(Navigator.prototype, "clipboard", { get: () => undefined });
    document.addEventListener("copy", () => (document.title = (document.activeElement as HTMLTextAreaElement).value));
  });
  await signIn(page);
  await page.goto("/#/report?ws=demo&id=report-01");
  await page.getByTestId("report-copy").click();
  await expect(page.getByTestId("report-copy")).toHaveText("已复制");
  expect(await page.title()).toContain("网络故障报告");
  await page.evaluate(() => (document.execCommand = () => false));
  await page.getByTestId("report-copy").click();
  await expect(page.getByTestId("report-copy")).toContainText("复制失败");
  await ctx.close();
});

// The server's own answers, without a mock.
test("the server makes a timeline and a day report", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1440, height: 900 } });
  const page = await ctx.newPage();
  await signIn(page);
  await page.goto("/#/diag?tool=alerts&view=timeline");
  await expect(page.getByTestId("timeline-total")).toBeVisible();
  await expect(page.getByTestId("error")).toHaveCount(0);
  await page.getByTestId("alerts-view-reports").click();
  await expect(page.getByTestId("report")).toContainText("网络运行日报");
  await expect(page.getByTestId("report-section").first()).toContainText("监控数据完整度");
  await page.getByTestId("report-save").click();
  await expect(page).toHaveURL(/#\/report\?.*id=rp-/);
  await expect(page.getByTestId("report")).toContainText("网络运行日报");
  const href = await page.getByTestId("report-word").getAttribute("href");
  const file = await page.request.get(href ?? "");
  expect(file.status()).toBe(200);
  expect(file.headers()["content-type"]).toContain("wordprocessingml");
  expect((await file.body()).subarray(0, 2).toString()).toBe("PK");
  await ctx.close();
});
