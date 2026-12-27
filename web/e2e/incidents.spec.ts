import { expect, test, type Page, type Route } from "@playwright/test";
import { plain } from "../src/live/incidents";
import { PASSWORD } from "./server";

// The timeline and the reports: what the page shows of the server's answers,
// that only who runs the event writes, saves or sends, and that nothing is
// sent without a yes. The rules the reports are made by are tested in Go.

const t0 = Math.floor(Date.now() / 1000) - 3600;
const iso = (s: number) => new Date((t0 + s) * 1000).toISOString();

const fault = { id: "event-01", subject: "FOH-24P", category: "infra", since: iso(0), until: iso(95), alerts: ["event-01", "event-02"], outage: true, seconds: 95 };
const entry = (at: number, at_kind: string, precision_s: number, kind: string, subject: string, more = {}) => ({ at: iso(at), at_kind, precision_s, kind, source: "x", subject, ...more });
const timeline = {
  start: iso(-3600), end: iso(3600), total: 6, gaps_known: true, faults: [fault], missing: ["switch_log_cut"],
  gaps: [{ from: iso(600), to: iso(900), reason: "monitor_stopped", precision_s: 15 }],
  entries: [
    entry(600, "found", 15, "gap", "", { until: iso(900), text: "monitor_stopped" }),
    entry(95, "probed", 5, "alert_ended", "FOH-24P", { category: "infra", text: "recovered", ref: "event-01", fault: "event-01" }),
    entry(0, "probed", 5, "alert", "FOH-24P", { category: "infra", ref: "event-01", fault: "event-01" }),
    entry(-1, "probed", 5, "alert", "电信-1000M", { category: "infra", line: true, ref: "event-02" }),
    entry(-2, "received", 1, "port", "core-1", { port: "TenGigabitEthernet1/1/1", to: "down", device_id: "dev_1" }),
    entry(-900, "found", 60, "ha_active", "FW-2", { from: "FW-1", to: "FW-2" }),
  ],
};
const words = (title: string, action: string) => ({ title, sections: [{ title: "疑似原因", lines: ["FOH-24P：疑似链路或供电中断"] }, { title: "实际处置", lines: [action] }] });
const report = (action = "未记录") => ({ id: "", kind: "fault", ref: "event-01", rev: 0, subject: "FOH-24P", created_by: "", created_at: "", report: { fault, alerts: [{ address: "10.10.10.31" }], start: iso(-300), end: iso(395) }, text: { "zh-CN": words("故障报告 FOH-24P", action), "en-US": words("Fault report FOH-24P", action) }, notes: action === "未记录" ? [] : [{ cause: "", action, remark: "", by: "oper", at: iso(500), rev: 1 }] });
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
    if (path === "/reports/report-01/send") return json({ id: "d1", event_id: null, kind: "report", channel: "feishu", state: "sent", attempts: 1, next_attempt_at: null, last_error: null, created_by: "oper", created_at: iso(700), updated_at: iso(700) });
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
  expect(plain({ title: "T", sections: [{ title: "A", lines: ["1", "2"] }, { title: "B", lines: ["3"] }] })).toBe("T\n\nA\n- 1\n- 2\n\nB\n- 3");
});

test("timeline, fault report, note, save and send", async ({ browser }) => {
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
  await page.getByTestId("timeline-filter").fill("te1/1/1");
  await expect(page.getByTestId("timeline-row")).toHaveCount(1);
  await page.getByTestId("timeline-48h").click();
  await expect(page).toHaveURL(/hours=48/);

  await page.getByTestId("fault-report").click();
  await expect(page.getByTestId("report")).toContainText("故障报告 FOH-24P");
  await expect(page.getByTestId("report")).toContainText("未记录");
  await expect(page.getByTestId("report-send")).toHaveCount(0); // not before it is saved
  await page.getByTestId("note-action").fill("换跳线");
  await page.getByTestId("note-save").click();
  await expect(page.getByTestId("report")).toContainText("换跳线");
  expect(did).toEqual([`PUT /faults/event-01/note ${JSON.stringify({ cause: "", action: "换跳线", remark: "" })}`]);

  await page.getByTestId("report-save").click();
  await expect(page).toHaveURL(/report=report-01/);
  await expect(page.getByTestId("saved-report")).toHaveCount(1);
  // The first answer is no.
  await page.getByTestId("report-send").click();
  await page.getByTestId("ask-no").click();
  expect(did).toHaveLength(2);
  await page.getByTestId("report-send").click();
  await page.getByTestId("ask-yes").click();
  await expect(page.getByTestId("report-sent")).toHaveAttribute("data-state", "sent");
  expect(did.slice(1)).toEqual([`POST /reports ${JSON.stringify({ kind: "fault", ref: "event-01" })}`, "POST /reports/report-01/send"]);
  await ctx.close();
});

test("without a login the reports are read only", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "en-US", viewport: { width: 390, height: 844 } });
  const page = await ctx.newPage();
  await mock(page);
  await page.goto("/#/diag?tool=alerts&view=reports&fault=event-01");
  await expect(page.getByTestId("report")).toContainText("Fault report FOH-24P");
  for (const id of ["report-save", "report-send", "report-note"]) await expect(page.getByTestId(id)).toHaveCount(0);
  await page.goto("/#/diag?tool=alerts&view=timeline");
  await expect(page.getByTestId("timeline-row")).toHaveCount(6);
  await expect(page.getByTestId("timeline-package")).toHaveCount(0);
  // The page itself is no wider than the phone.
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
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
  await expect(page.getByTestId("report")).toContainText("日报");
  await expect(page.getByTestId("report-section").first()).toContainText("数据完整度");
  await page.getByTestId("report-save").click();
  await expect(page).toHaveURL(/report=/);
  await expect(page.getByTestId("saved-report").first()).toBeVisible();
  await ctx.close();
});
