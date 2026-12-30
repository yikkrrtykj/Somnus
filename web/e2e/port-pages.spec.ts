import { expect, test, type Page } from "./test";
import { counted, interruptions, portSeries, shortNames, shortPort, stayAt, troubles, type Stay } from "../src/live/ports";
import { flatten, outages, smoke, smokeStep, type HistorySeries } from "../src/live/history";
import { FW, GUARDS, mockPorts, OB, PC_PORT } from "./port-mocks";
import { PASSWORD } from "./server";

// Looking up what is on a switch port, the page of a switch, the traffic
// limits, mutes and the search. The routes answer from port-mocks.ts; what
// the server makes of a real switch is tested in Go.

const at = (s: number) => new Date(1_700_000_000_000 + s * 1000).toISOString();
const line = (v: (number | null)[]) => v.flatMap((x, i) => (x === null ? [] : [{ t: at(i * 30), v: x }]));

test("counters: a restart counts from zero, packets of a gap stand at its end", () => {
  expect(counted([5, 5, 9, null, 12, 2])).toEqual([null, 0, 4, null, 3, 2]);
});

test("port history: one bad period, with its packets and the interruption", () => {
  const s = portSeries({
    start: at(0),
    end: at(300),
    step_seconds: 30,
    series: [
      { name: "in", points: line(Array(11).fill(1e6)) },
      { name: "in_errors", points: line([0, 0, 0, 7, 20, 20, 25, 25, 25, 25, 25]) },
      { name: "out_errors", points: line(Array(11).fill(3)) },
      { name: "out_discards", points: line(Array(11).fill(1)) },
      { name: "status", points: line([1, 1, 1, 1, 2, 2, 1, 1, null, 1, 1]) },
    ],
  });
  const bad = troubles(s);
  expect(bad).toHaveLength(1);
  expect(bad[0]).toMatchObject({ errors: 25, discards: 0, downs: 1, from: s.from + 60, to: s.from + 180 });
  expect(interruptions(s).n).toBe(1);
  expect(shortPort("GigabitEthernet1/0/12")).toBe("Gi1/0/12");
  expect(shortNames("OB-01 GigabitEthernet1/0/12")).toBe("OB-01 Gi1/0/12");
});

test("port history: no figure is made up without a link, and nothing is lost over it", () => {
  const s = portSeries({
    start: at(0),
    end: at(150),
    step_seconds: 30,
    series: [
      { name: "in", points: line([1e6, null, null, null, null, 2e6]) },
      { name: "in_errors", points: line([3, null, null, null, 5, 5]) },
      { name: "status", points: line([1, 2, 2, null, 2, 1]) },
    ],
  });
  expect(s.in).toEqual([1e6, null, null, null, null, 2e6]);
  expect(s.off).toEqual([false, true, true, false, true, false]);
  expect(s.inErrors).toEqual([null, null, null, null, 2, 0]);
});

const probes = (rtt: (number | null)[], every = 2): HistorySeries => ({
  key: "k", name: "n", job: "j", group: "g",
  segments: [{ generation: 0, address: "a", from: at(0), to: at(rtt.length * every), mode: "raw", stats: {} as never, points: rtt.map((v, i) => ({ at: at(i * every), valid: true, ok: v !== null, rtt_ms: v })) }],
});

test("latency: a late answer is smoke, a slow switch moves the line, every loss is kept", () => {
  const t0 = 1_700_000_000;
  // 15 minutes, every 2 s: one answer of 130 ms, one lost, and slow at the end.
  const rtt: (number | null)[] = Array(450).fill(2);
  rtt[101] = 130;
  rtt[202] = null;
  for (let i = 400; i < 450; i++) rtt[i] = 40;
  const s = smoke(probes(rtt), [t0, t0 + 900]);
  expect(s.step).toBe(10);
  const at130 = s.hi.indexOf(130);
  expect(s.mid[at130]).toBe(2);
  expect(s.lo[at130]).toBe(2);
  expect(s.mid[s.mid.length - 2]).toBe(40);
  expect(s.loss.filter((x) => x)).toEqual([0.2]);
  // Few probes to a step: every probe itself, and the median as the line.
  const short = smoke(probes([2, 130, 3]), [t0, t0 + 300]);
  expect(short).toMatchObject({ step: 0, mid: [3, 3, 3], own: [2, 130, 3], hi: [] });
  // A switch that answers pings every 10 ms: the readings jump, the line does
  // not, and slow for good it follows within the minute.
  const beat = [...Array(120)].map((_, i) => (i * 7919) % 100 / 10);
  for (const span of [240, 900]) {
    const b = smoke(probes(beat), [t0, t0 + span]);
    const line = b.mid.filter((x): x is number => x !== null);
    expect(line.length).toBeGreaterThan(10);
    expect(Math.max(...line) - Math.min(...line)).toBeLessThan(2);
  }
  const slow = smoke(probes([...Array(60).fill(2), ...Array(30).fill(60), null]), [t0, t0 + 182]);
  expect([slow.mid[62], slow.mid[80], slow.mid[89], slow.mid[90]]).toEqual([2, 60, 60, null]);
  expect(slow.own[60]).toBe(60);
  // Dense pings: a lost one of ten is a low bar that is gone ten seconds on.
  const dense = probes(Array(12).fill(2));
  dense.segments[0]?.points?.forEach((p, i) => (p.loss = i === 3 ? 0.1 : 0));
  const l = smoke(dense, [t0, t0 + 300]).loss;
  // Three probes without an answer are an outage, the dense pings around its
  // ends or not.
  const cut = probes([2, 2, null, null, null, 2, null, 2]);
  cut.segments[0]?.points?.forEach((p, i) => (p.loss = [0, 0, 0.6, 1, 0.8, 0, 0.1, 0][i]));
  expect(outages(flatten(cut))).toEqual([{ from: t0 + 4, to: t0 + 8, n: 3 }]);
  expect(l.map((x) => Math.round((x ?? 0) * 1000))).toEqual([0, 0, 0, 25, 20, 20, 20, 20, 0, 0, 0, 0]);
  expect(smokeStep(3600, 2)).toBe(30);
  expect(smokeStep(900, 5)).toBe(0);
  // Nothing was read for a while: the line has a gap.
  const gap = probes(Array(450).fill(2));
  gap.segments[0]!.points!.splice(100, 100);
  expect(smoke(gap, [t0, t0 + 900]).mid.filter((x) => x === null)).toHaveLength(1);
});

test("the port of the asked time wins over the newest one", () => {
  const stay = (port_id: string, from: number, to: number, current = false) => ({ port_id, from: at(from), to: at(to), current }) as Stay;
  const list = [stay("now", 5000, 9000, true), stay("then", 0, 4000)];
  const t0 = 1_700_000_000;
  expect(stayAt(list, [t0 + 1000, t0 + 2000])).toMatchObject({ inside: true, stay: { port_id: "then" } });
  expect(stayAt(list, [t0 + 6000, t0 + 7000])).toMatchObject({ inside: true, stay: { port_id: "now" } });
  expect(stayAt(list, [t0 - 9000, t0 - 8000])?.inside).toBe(false);
});

async function signedIn(page: Page) {
  await page.goto("/#/admin");
  await page.locator('input[name="username"]').fill("admin");
  await page.locator('input[name="password"]').fill(PASSWORD);
  const prefs = page.waitForResponse((r) => r.url().endsWith("/api/v2/me/preferences") && r.request().method() === "GET");
  await page.getByTestId("login-submit").click();
  await prefs;
  await expect(page.getByTestId("config-page")).toBeVisible();
}

test("a computer is slow: from the search to its port, the errors and a traffic limit", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1440, height: 900 } });
  await mockPorts(ctx);
  const page = await ctx.newPage();
  await page.goto("/#/infra");
  await page.getByTestId("top-search").click();
  await page.getByTestId("search-q").fill("10.10.30.57");
  await expect(page.getByTestId("search-stays")).toContainText("OB-01 Gi1/0/12");
  await page.keyboard.press("Enter");
  await expect(page.getByTestId("port-history")).toHaveAttribute("data-port", PC_PORT);
  await expect(page.getByTestId("port-title")).toContainText("10.10.30.57");
  await page.getByTestId("time-w3600").click();
  await expect(page.getByTestId("port-troubles")).toHaveAttribute("data-n", "1");
  await expect(page.getByTestId("port-total-errors")).not.toContainText("—");
  await expect(page.getByTestId("port-total-cut")).toContainText("1 次");
  // A burst is not lost in the means, however long the time shown.
  for (const span of ["w3600", "w10800"]) {
    await page.getByTestId(`time-${span}`).click();
    await expect(page.getByTestId("port-top-in")).toContainText("940");
  }
  await page.getByTestId("time-w3600").click();
  // What the errors were, what they come from and what to do.
  const errors = page.getByTestId("port-trouble-errors");
  await expect(errors).toHaveAttribute("data-course", "lasting");
  await expect(errors).toContainText("接收错包");
  await expect(errors).toContainText("校验错误");
  await expect(errors).toContainText("可能原因：网线、光纤或光模块不良");
  await expect(page.getByTestId("port-trouble-verdict")).toContainText("持续增加，请更换网线、光纤或光模块");
  // A visitor sees the limit and cannot change it.
  await expect(page.getByTestId("port-limit-view")).toContainText("150");
  await expect(page.getByTestId("port-limit-save")).toHaveCount(0);

  await signedIn(page);
  await page.goto(`/#/diag?tool=port&port=${PC_PORT}`);
  await expect(page.getByTestId("port-limit-out")).toHaveValue("150");
  await expect(page.getByTestId("port-limit-save")).toBeDisabled();
  await page.getByTestId("port-limit-in").fill("-3");
  await expect(page.getByTestId("port-limit-save")).toBeDisabled();
  await page.getByTestId("port-limit-in").fill("80");
  await page.route(`**/ports/${PC_PORT}/limit`, (r) => r.fulfill({ json: { data: {} } }));
  const [sent] = await Promise.all([page.waitForRequest((r) => r.method() === "PUT" && r.url().endsWith("/limit")), page.getByTestId("port-limit-save").click()]);
  expect(sent.postDataJSON()).toEqual({ in_mbps: 80, out_mbps: 150 });
  await ctx.close();
});

test("the latency chart of a switch always shows its loss, and keeps its height under the mouse", async ({ browser }) => {
  for (const viewport of [{ width: 1920, height: 1080 }, { width: 1366, height: 768 }, { width: 390, height: 844 }]) {
    const ctx = await browser.newContext({ locale: "zh-CN", viewport });
    await mockPorts(ctx);
    const page = await ctx.newPage();
    await page.goto(`/#/device?id=${OB}`);
    const chart = page.getByTestId("device-rtt");
    const legend = chart.locator(".u-legend");
    await expect(legend).toBeVisible();
    const height = (await chart.boundingBox())!.height;
    await chart.locator(".u-over").hover({ position: { x: 90, y: 40 } });
    await expect(legend.locator("tr").nth(1)).toContainText("ms");
    expect((await chart.boundingBox())!.height).toBe(height);
    // Every entry, the loss first of all, stands inside the legend.
    const cut = await legend.evaluate((el) => {
      const box = el.getBoundingClientRect();
      return [...el.querySelectorAll("tr")].map((tr) => tr.getBoundingClientRect()).filter((r) => r.right > box.right + 1 || r.bottom > box.bottom + 1 || r.height === 0).length;
    });
    expect(cut).toBe(0);
    await expect(legend.locator("tr.u-loss")).toHaveText(/丢包.*\d+%/);
    await ctx.close();
  }
});

test("the page of a switch: ports with errors first, its hardware and the way to a port", async ({ browser }) => {
  for (const viewport of [{ width: 1920, height: 1080 }, { width: 390, height: 844 }]) {
    const ctx = await browser.newContext({ locale: "zh-CN", viewport });
    await mockPorts(ctx);
    const page = await ctx.newPage();
    await page.goto(`/#/device?id=${OB}`);
    await expect(page.getByTestId("device-name")).toHaveText("OB-01");
    const first = page.getByTestId("device-port").first();
    await expect(first).toHaveAttribute("data-port", "GigabitEthernet1/0/12");
    await expect(first).toContainText("1,264");
    // A single error is told, not alarmed at: the port keeps its place.
    await expect(page.getByTestId("device-port").nth(1)).not.toHaveAttribute("data-port", "GigabitEthernet1/0/7");
    await expect(page.getByTestId("device-hardware")).toContainText("41 °C");
    await expect(page.getByTestId("device-hardware")).not.toContainText("°C /");
    await expect(page.getByTestId("device-hardware").locator('[data-state="failed"]')).toHaveText(/Fan 2.*故障/);
    await expect(page.getByTestId("device-port").filter({ hasText: "AP-OB" })).toContainText("11.8 W");
    // The tables scroll in themselves; the page never runs off to the side.
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await first.getByRole("link").first().click();
    await expect(page.getByTestId("port-history")).toHaveAttribute("data-port", PC_PORT);
    await ctx.close();
  }
});

test("the page of one firewall of a pair: its own ports, ping, CPU and memory", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1920, height: 1080 } });
  await mockPorts(ctx);
  const page = await ctx.newPage();
  const asked: string[] = [];
  page.on("request", (r) => /\/metrics\//.test(r.url()) && asked.push(new URL(r.url()).pathname.split("/").pop() ?? ""));
  await page.goto(`/#/device?id=${FW}`);
  await expect(page.getByTestId("device-name")).toHaveText("FW-1");
  await expect(page.getByTestId("device-role")).toHaveText("主机");
  await expect(page.getByTestId("device-facts")).toContainText("10.10.10.251");
  await expect(page.getByTestId("device-port")).toHaveCount(2);
  await expect(page.getByTestId("device-port").first()).toContainText("312");
  await expect(page.getByTestId("device-cpu")).toContainText("6%");
  await expect(page.getByTestId("device-mem")).toContainText("21%");
  await expect(page.getByTestId("device-cpu").locator("canvas")).toBeVisible();
  expect(asked).toEqual(expect.arrayContaining(["firewall_unit_cpu", "firewall_unit_memory"]));
  expect(asked.filter((x) => x.startsWith("switch_"))).toEqual([]);
  await ctx.close();
});

test("a WatchGuard: its own CPU and memory, and memory it does not tell is no zero", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1440, height: 900 } });
  await mockPorts(ctx);
  const page = await ctx.newPage();
  const asked: string[] = [];
  page.on("request", (r) => /\/metrics\//.test(r.url()) && asked.push(new URL(r.url()).pathname.split("/").pop() ?? ""));
  await page.goto(`/#/device?id=${GUARDS[0]}`);
  await expect(page.getByTestId("device-name")).toHaveText("WG-1");
  await expect(page.getByTestId("device-cpu")).toContainText("18%");
  await expect(page.getByTestId("device-mem")).toContainText("50%");
  await expect(page.getByTestId("device-cpu").locator("canvas")).toBeVisible();
  await expect(page.getByTestId("device-mem").locator("canvas")).toBeVisible();
  expect([...new Set(asked)].sort()).toEqual(["watchguard_cpu", "watchguard_memory"]);
  await page.goto(`/#/device?id=${GUARDS[1]}`);
  await expect(page.getByTestId("device-name")).toHaveText("WG-2");
  await expect(page.getByTestId("device-cpu")).toContainText("18%");
  await expect(page.getByTestId("device-mem")).toContainText("设备不提供");
  await expect(page.getByTestId("device-mem")).not.toContainText("0%");
  await ctx.close();
});

test("alerts: the period, the limits and a mute", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1920, height: 1080 } });
  await mockPorts(ctx);
  const page = await ctx.newPage();
  await signedIn(page);
  await page.goto("/#/diag?tool=alerts");
  await expect(page.getByTestId("alerts-table")).toBeVisible();
  await expect(page.getByTestId("alerts-summary")).toHaveAttribute("data-open", "2");
  await expect(page.getByTestId("alerts-lane").first()).toBeVisible();
  await expect(page.locator('[data-testid="alert-record"][data-kind="moved"]')).toContainText("10.10.30.58");
  await expect(page.locator('[data-testid="alert-record"][data-kind="ap_channel"]')).toContainText("5G 44 → 153");
  // One that began after the list was read: the number and the list agree.
  await page.route(/\/alerts\?limit=50$/, async (r) => {
    const now = new Date().toISOString();
    await r.fulfill({ json: { data: { events: [{ id: "ev-new", workspace_id: "w", category: "infra", subject: "stage-new", phase: "firing", problem_since: now, detail: {} }, { id: "ev-ap", workspace_id: "w", category: "ap_icmp", subject: "AP-Hall-3", phase: "resolved", problem_since: now, resolved_at: now, resolution: "recovered", detail: {} }], status: { shadow_mode: false, sending: "on", stats: { sent: 0, failed: 0, suppressed: 0, fired: 0, resolved: 0 } } } } });
  });
  await expect(page.getByTestId("alert-ev-new")).toHaveAttribute("data-open", "1", { timeout: 15_000 });
  await expect(page.getByTestId("alert-ev-ap")).toHaveAttribute("data-open", "0");
  await page.unroute(/\/alerts\?limit=50$/);
  await page.getByTestId("alerts-filter").fill("live-stream");
  await expect(page.getByTestId("alert-ev-traffic")).toBeVisible();
  await expect(page.getByTestId("alert-ev-ap")).toHaveCount(0);
  await expect(page.getByTestId("port-limit-row")).toHaveCount(2);
  await page.route("**/alert-mutes", (r) => (r.request().method() === "POST" ? r.fulfill({ json: { data: {} } }) : r.fallback()));
  await page.getByTestId("mute-scope").selectOption("ap_icmp");
  await page.getByTestId("mute-reason").fill("布场");
  const [sent] = await Promise.all([page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/alert-mutes")), page.getByTestId("mute-add").click()]);
  expect(sent.postDataJSON()).toEqual({ scope: "category", value: "ap_icmp", label: "", reason: "布场", minutes: 120 });
  await ctx.close();
});

test("wireless: access points with their load, weak signals first", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1440, height: 900 } });
  await mockPorts(ctx);
  const page = await ctx.newPage();
  await page.goto("/#/diag?tool=wifi");
  await expect(page.getByTestId("ap")).toHaveCount(5);
  await expect(page.locator('[data-testid="ap"][data-online="0"]')).toContainText("AP-Hall-3");
  await expect(page.getByTestId("wifi-here").locator("tbody tr").first()).toContainText("judge-iPad");
  await ctx.close();
});

test("a service on a pinged address: TCP and HTTP on the Ping page", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1440, height: 900 } });
  const page = await ctx.newPage();
  await signedIn(page);
  await page.goto("/#/ping?group=custom");
  const bodies: unknown[] = [];
  await page.route("**/ping/custom", (r) => {
    bodies.push(r.request().postDataJSON());
    return r.fulfill({ status: 201, json: { data: {} } });
  });
  const add = async (mode: string, address: string, port?: string) => {
    await page.getByTestId("ping-add").click();
    await page.getByTestId("ping-custom-name").fill("推流");
    await page.getByTestId("ping-custom-check").selectOption(mode);
    await page.getByTestId("ping-custom-address").fill(address);
    if (mode === "tcp") await page.getByTestId("ping-custom-wall").check();
    if (port !== undefined) await page.getByTestId("ping-custom-port").fill(port);
  };
  await add("tcp", "10.10.10.5", "99999");
  await expect(page.getByTestId("ping-custom-save")).toBeDisabled();
  await page.getByTestId("ping-custom-port").fill("1935");
  await page.getByTestId("ping-custom-save").click();
  await expect(page.getByTestId("ping-custom-form")).toHaveCount(0);
  await add("http", "https://live.example.com:8443/status?token=1");
  await expect(page.getByTestId("ping-custom-save")).toBeDisabled();
  await page.getByTestId("ping-custom-address").fill("https://live.example.com:8443/status");
  await page.getByTestId("ping-custom-save").click();
  await expect(page.getByTestId("ping-custom-form")).toHaveCount(0);
  expect(bodies).toEqual([
    { name: "推流", group: "Other", kind: "ipv4", address: "10.10.10.5", check: { probe: "tcp", port: 1935, path: "" }, wall: true },
    { name: "推流", group: "Other", kind: "dns", address: "live.example.com", check: { probe: "https", port: 8443, path: "/status" }, private_cidrs: [] },
  ]);
  await ctx.close();
});
