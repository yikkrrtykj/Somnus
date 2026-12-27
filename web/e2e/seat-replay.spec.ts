import { expect, test, type Page } from "@playwright/test";
import { flatten, type HistorySeries } from "../src/live/history";
import { counted } from "../src/live/seatReplay";
import { STATIC_SEATS } from "./monitor";
import { mockReplay, replay, T0 } from "./replay-mocks";
import { PASSWORD } from "./server";

const login = (page: Page) => page.request.post("/api/v2/auth/login", { data: { username: "admin", password: PASSWORD } });

test("a seat is looked back at: what was wrong, the way out, the phone that was there", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", timezoneId: "Asia/Shanghai" });
  const asked = await mockReplay(ctx);
  const page = await ctx.newPage();
  await page.goto("/#/diag?tool=replay&team=1&seat=2");
  await expect(page.getByTestId("seat-replay")).toContainText("选择座位和时间");
  expect(asked).toHaveLength(0);
  const at = new Date(T0 * 1000 + 8 * 3600_000).toISOString().slice(0, 16);
  await page.getByTestId("replay-at").fill(at);
  await page.getByTestId("replay-go").click();
  await expect(page.getByTestId("replay-title")).toContainText("2 号位");
  expect(new URLSearchParams(asked[0]).get("at")).toBe(replay.at);
  await expect(page.getByTestId("replay-finding")).toHaveCount(3);
  await expect(page.getByTestId("replay-finding").first()).toContainText("无应答 8 秒");
  await expect(page.getByTestId("replay-device")).toHaveAttribute("data-ip", "10.10.100.23");

  // The seat's port is wrong, the rest of the way is not; of the player only
  // the loss is marked, not the latency.
  const row = (id: string) => page.locator(`[data-testid=replay-row][data-id="${id}"]`);
  await expect(row("player|port_stage1_3")).toHaveAttribute("data-bad", "critical");
  await expect(row(replay.hops[1]!.id)).toHaveAttribute("data-bad", "");
  await expect(row("player").getByText("5.8 ms", { exact: true })).not.toHaveClass(/critical/);
  await expect(row("player").getByText(/38%/)).toHaveClass(/critical/);
  await expect(page.getByTestId("replay-chart").first()).toBeVisible();
  // A finding opens the curve of where it was.
  await page.locator("[data-testid=replay-finding][data-kind=errors]").click();
  await expect(row("player|port_stage1_3")).toHaveAttribute("aria-pressed", "true");
  await expect(page.getByTestId("replay-course")).toContainText("Gi1/0/3");
  // A port that came up is no fault, whatever severity the switch gives it.
  await expect(page.getByTestId("replay-log").first().locator("span").last()).not.toHaveClass(/critical/);

  // The phone of the time after: another moment.
  await page.getByTestId("replay-other").first().click();
  await expect.poll(() => asked.length).toBe(2);
  expect(Date.parse(new URLSearchParams(asked[1]).get("at") ?? "") / 1000).toBe(T0 + 1010 + 60);
  await page.getByTestId("replay-earlier").click();
  await expect.poll(() => Date.parse(new URLSearchParams(asked[2]).get("at") ?? "") / 1000).toBe(T0 + 1010);
  await ctx.close();
});

test("the curve has no loss while the phone is unplugged", () => {
  const point = (s: number, ok: boolean) => ({ at: new Date((T0 + s) * 1000).toISOString(), ok, valid: true, rtt_ms: ok ? 4 : null });
  const hist = { segments: [{ mode: "raw", points: [point(0, true), point(2, false), point(4, false), point(6, false), point(8, true)] }] } as unknown as HistorySeries;
  const off = [{ from: point(4, false).at, to: point(6, false).at }];
  expect(flatten(counted(hist, off)).loss).toEqual([0, 1, null, null, 0]);
  expect(counted(hist, undefined)).toBe(hist);
});

test("on a phone nothing lies over the page, and what is unknown is said", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 390, height: 844 } });
  await mockReplay(ctx, () => ({
    ...replay, device: null, devices: [], way: "now", logs: null, findings: [], missing: ["way", "logs_cut"],
    hops: [{ id: "player", kind: "player", name: "", ping: null, reason: "no_data" }, { ...replay.hops[3], ping: { ...replay.hops[3]!.ping, key: "" } }],
    access: { ...replay.access, periods: [null, null, null], bad: ["", "", ""] },
  }));
  const page = await ctx.newPage();
  await page.goto(`/#/diag?tool=replay&team=1&seat=2&at=${T0}`);
  await expect(page.getByTestId("replay-findings")).toContainText("未发现异常");
  await expect(page.getByTestId("replay-missing")).toContainText("当时没有交换机日志");
  await expect(page.getByTestId("replay-empty-seat")).toBeVisible();
  await expect(page.getByTestId("replay-way-now")).toBeVisible();
  await expect(page.getByTestId("replay-logs")).toContainText("登录");
  await page.locator("[data-testid=replay-row][data-kind=core]").click();
  await expect(page.getByTestId("replay-course-private")).toBeVisible();
  await expect(page.getByTestId("byline")).toBeHidden();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  await ctx.close();
});

// The server's own answer: a seat of the demo site, its pings and what hangs
// behind it, also for who is not signed in.
test("the server puts a seat together", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN" });
  const page = await ctx.newPage();
  const at = Math.floor(Date.now() / 1000) - 5;
  const ask = `/api/v2/workspaces/demo/seat-replay?team=1&seat=1&at=${new Date(at * 1000).toISOString()}`;
  let r = (await (await page.request.get(ask)).json()).data;
  await expect.poll(async () => (r = (await (await page.request.get(ask)).json()).data).device?.ip, { timeout: 30_000 }).toBe(STATIC_SEATS["1-1"]);
  expect(r.logs).toBeNull();
  const player = r.hops[0];
  expect(player.kind).toBe("player");
  expect(player.ping.periods[1].probes).toBeGreaterThan(0);
  expect(player.ping.periods[2]).toBeNull();
  const line = r.hops.find((h: { kind: string }) => h.kind === "line");
  expect(line.name).toBe("ISP-A");
  expect(line.ping.key).toContain("infra-isp-ping|");
  // On WiFi, so without a port.
  expect(r.device.network).toBe("wireless");
  expect(r.access).toBeNull();
  // A seat that nobody ever had: said, not zero.
  const none = (await (await page.request.get(ask.replace("seat=1", "seat=5"))).json()).data;
  expect(none.device).toBeNull();
  expect(none.missing).toContain("access");
  expect((await page.request.get(ask.replace(/at=.*/, "at=2020-01-01T00:00:00Z"))).status()).toBe(400);
  await login(page);
  expect((await (await page.request.get(ask)).json()).data.logs).toEqual([]);
  await page.goto("/#/diag");
  await page.getByTestId("diag-replay").click();
  await page.getByTestId("replay-go").click();
  await expect(page.getByTestId("replay-row").first()).toHaveAttribute("data-kind", "player");
  await ctx.close();
});

test("logs are looked up by time", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", timezoneId: "Asia/Shanghai" });
  const page = await ctx.newPage();
  await login(page);
  const asked: URL[] = [];
  await page.route(/\/syslog\?/, (r) => {
    asked.push(new URL(r.request().url()));
    return r.fulfill({ json: { data: { messages: replay.logs, status: { receiver: { listening: "0.0.0.0:514", received: 3, accepted: 3, unknown_source: 0 }, store: { written: 3, dropped: 0, queued: 0 }, tracker_dropped: 0 } } } });
  });
  await page.goto("/#/diag?tool=logs");
  await expect(page.getByTestId("logs-row")).toHaveCount(3);
  expect(asked[0]!.searchParams.get("start")).toBeNull();
  await page.getByTestId("logs-at").fill(new Date(T0 * 1000 + 8 * 3600_000).toISOString().slice(0, 16));
  await page.getByTestId("logs-at-go").click();
  await expect.poll(() => Date.parse(asked.at(-1)!.searchParams.get("start") ?? "") / 1000).toBe(T0 - 300);
  expect(Date.parse(asked.at(-1)!.searchParams.get("end") ?? "") / 1000).toBe(T0 + 300);
  await expect(page).toHaveURL(new RegExp(`at=${T0}`));
  await page.getByTestId("logs-newest").click();
  await expect.poll(() => asked.at(-1)!.searchParams.get("start")).toBeNull();
  await ctx.close();
});
