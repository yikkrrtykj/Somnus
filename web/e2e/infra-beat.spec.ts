import { expect, test, type Page } from "./test";
import { course, wanTop } from "../src/live/infra";
import { lastMinutes, SPARK, SPARK_S } from "../src/live/history";
import { heard, serverNow } from "../src/lib/clock";

// The infrastructure screen: a number and its curve are of the same reading and
// change together, every latency is that of the last minute, and what a page
// shows does not depend on the clock of the PC in front of it.

const at = (s: number) => new Date(s * 1000).toISOString();

test("the traffic curve ends with the reading beside it and changes with nothing else", () => {
  const T = 1_800_000_000; // a whole multiple of 30
  const dir = (bps: number, sample: number, end: number) => ({ bps, sample_at: at(sample), points: Array.from({ length: 31 }, (_, i) => ({ t: at(end - 900 + i * 30), bps: i })) });
  const c = course(dir(500, T + 29, T), dir(70, T + 29, T));
  expect(c.t.at(-1)).toBe(T + 29);
  expect(c.values.map((v) => v.at(-1))).toEqual([500, 70]);
  // Three seconds on, the server has a step more and no new reading.
  const same = course({ ...dir(500, T + 29, T + 30), points: [...dir(500, T + 29, T).points.slice(1), { t: at(T + 30), bps: 500 }] }, { ...dir(70, T + 29, T), points: [...dir(70, T + 29, T).points.slice(1), { t: at(T + 30), bps: 70 }] });
  expect(same).toEqual(c);
  // A firewall is read every 10 s, and every read is a point.
  const fine = { bps: 900, sample_at: at(T + 9), points: Array.from({ length: 91 }, (_, i) => ({ t: at(T - 900 + i * 10), bps: i })) };
  const f = course(fine, { ...fine, bps: 90 });
  expect(f.t.length).toBe(91);
  expect(f.t.slice(-2)).toEqual([T, T + 9]);
  // Without a reading the course is what it was.
  expect(course({ bps: null, sample_at: null, points: [{ t: at(T), bps: 1 }] }, { bps: null, sample_at: null, points: null })).toEqual({ t: [T], values: [[1], [null]] });
});

test("the traffic chart of a line ends at the bandwidth set for it", () => {
  const line = (down_bps: number | null, up_bps: number | null) => ({ capacity: { down_bps, up_bps } });
  expect(wanTop([line(5e8, 1e8)], [[3e8, null], [2e8]])).toBe(5e8);
  expect(wanTop([line(1e8, 5e8)], [[3e7]])).toBe(5e8);
  expect(wanTop([line(null, 1e8)], [[3e7]])).toBe(1e8);
  // More traffic than was set is not cut off.
  expect(wanTop([line(5e8, 1e8)], [[1e8, 6e8], []])).toBeCloseTo(6.3e8);
  // Without a bandwidth it scales by itself, also when only one of several has none.
  expect(wanTop([line(null, null)], [[1e8]])).toBeUndefined();
  expect(wanTop([line(1e9, null), line(null, null)], [[1e8]])).toBeUndefined();
  expect(wanTop([line(1e9, null), line(5e8, null)], [[1e8]])).toBe(1e9);
  expect(wanTop([], [])).toBeUndefined();
});

test("the course of a switch goes on from the history with the readings pushed since", () => {
  const T = 1_800_000_000;
  const past = { t: [T - 30, T - 20, T - 10], rtt: [1, 2, 3], loss: [0, 0.2, 0], dead: [false, false, false] };
  const c = lastMinutes(past, [{ t: T - 10, rtt: 99 }, { t: T - 2, rtt: null }, { t: T, rtt: 7 }], T);
  expect(c.rtt).toHaveLength(SPARK);
  // The last step is the one the newest reading is in; what the history has is
  // not counted twice, and an unanswered probe is a loss.
  expect(c.rtt.slice(-3)).toEqual([[1, 2], [3], [7]]);
  expect(c.lost.slice(-3)).toEqual([true, true, false]);
  // What was read later than the number is not drawn yet.
  expect(lastMinutes({ ...past, t: [T - 30, T - 20, T + SPARK_S] }, [], T).rtt.at(-1)).toEqual([]);
});

test("the clock of the server, from its answers", () => {
  // Nothing heard: that of the PC.
  expect(Math.abs(serverNow() - Date.now())).toBeLessThan(50);
  // Answers say whole seconds and take a while: the furthest one is right.
  heard(1_000_000, 500);
  heard(1_001_000, 1_600);
  heard(1_002_000, 2_510);
  expect(serverNow(3_000)).toBe(1_002_500);
  heard(Number.NaN, 2_600);
  expect(serverNow(3_000)).toBe(1_002_500);
  // Its clock was set back by a minute: after a while that counts.
  for (let s = 3; s < 300; s += 10) heard(1_000_000 + s * 1000 - 60_000, s * 1000);
  expect(serverNow(300_000)).toBe(1_000_000 + 300_000 - 60_000);
});

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type Any = any;
const STEP = 4; // seconds between two snapshots
const beat = () => Math.floor(Date.now() / 1000 / STEP) * STEP;
const median = (t: number) => 2 + (Math.floor(t / STEP) % 7) * 6;

// The demo site with a latency and a traffic that change with every snapshot.
async function site(page: Page, validS: number) {
  const change = (domains: Any) => {
    const now = beat();
    for (const d of Object.values(domains) as Any[]) if (d.valid_until) Object.assign(d, { computed_at: at(now), valid_until: at(now + validS), expired: false });
    for (const p of domains.ping?.body?.targets ?? [])
      if (p.group === "core") Object.assign(p, { state: "up", rtt_ms: 70 + median(now) / 10, rtt_median_ms: median(now), loss: 0, sample_at: at(now) });
    const lines = domains.infra?.body?.snapshot?.wan?.lines ?? [];
    for (const l of lines.slice(0, 1))
      for (const [k, f] of [["in", 1e6], ["out", 3e5]] as const)
        l[k] = { bps: median(now) * f, sample_at: at(now), validity: "valid", points: Array.from({ length: 31 }, (_, i) => ({ t: at(Math.floor(now / 30) * 30 - 900 + i * 30), bps: (10 + (i % 5)) * f })) };
    return now;
  };
  // Every answer within a beat is the same snapshot, as the server's are: the
  // demo server probes the other switches meanwhile.
  let last: { beat: number; answer: Promise<Any> } | undefined;
  const snapshot = () => {
    if (last?.beat !== beat())
      last = {
        beat: beat(),
        answer: page.request.get("/api/v2/workspaces/demo/live").then(async (r) => {
          const j = (await r.json()) as Any;
          return { j, now: change(j.data.domains) };
        }),
      };
    return last.answer;
  };
  await page.route("**/api/v2/workspaces/demo/live*", async (route) => route.fulfill({ json: (await snapshot()).j }));
  // No stream: the page asks, and gets what is new.
  await page.route("**/api/v2/workspaces/demo/stream*", async (route) => {
    const { j, now } = await snapshot();
    const events = ["ping", "infra"].map((domain) => `event: domain\ndata: ${JSON.stringify({ domain, seq: now, state: { ...j.data.domains[domain], version: now } })}\n\n`).join("");
    await route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: `retry: 400\n\n${events}` });
  });
}

test("infrastructure screen: a number changes with its curve, and the latency is that of the last minute", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1920, height: 1080 }, deviceScaleFactor: 1 });
  const page = await ctx.newPage();
  await site(page, 600);
  await page.goto("/#/infra");
  const table = page.getByTestId("wall-switch-table");
  await expect(table).toBeVisible();
  await expect(table.locator("thead")).toContainText("1 分钟延迟 ms");
  await expect(page.getByTestId("wall-gateways").locator("thead")).toContainText("1 分钟延迟 ms");
  await expect(table).not.toContainText(/7\d\.\d/);
  await page.waitForTimeout(3_000); // the history has been read
  const log = await page.evaluate(async () => {
    const row = [...document.querySelectorAll('[data-testid="wall-switch-table"] tbody tr')].find((r) => /\d\.\d/.test(r.children[1]?.textContent ?? "") && r.getAttribute("data-state") === "normal")!;
    const cell = document.querySelector('[data-testid="wall-traffic"] section[data-state="normal"]')!;
    const cv = cell.querySelector("canvas") as HTMLCanvasElement;
    const look = () => ({ rtt: row.children[1]?.textContent, course: row.querySelector("svg")?.innerHTML, bps: cell.querySelector('[data-testid$="-down"]')?.textContent, curve: cv.toDataURL() });
    const out: { of: string; number: boolean; curve: boolean }[] = [];
    let last = look();
    const until = performance.now() + 14_000;
    while (performance.now() < until) {
      await new Promise((ok) => setTimeout(ok, 50));
      const now = look();
      if (now.rtt !== last.rtt || now.course !== last.course) out.push({ of: "latency", number: now.rtt !== last.rtt, curve: now.course !== last.course });
      if (now.bps !== last.bps || now.curve !== last.curve) out.push({ of: "traffic", number: now.bps !== last.bps, curve: now.curve !== last.curve });
      last = now;
    }
    return out;
  });
  for (const of of ["latency", "traffic"]) expect(log.filter((x) => x.of === of).length, JSON.stringify(log)).toBeGreaterThanOrEqual(2);
  // A probe like those before it leaves the line of the latency as it is; the
  // line never moves without the number.
  for (const e of log) expect(e, JSON.stringify(log)).toMatchObject(e.of === "traffic" ? { number: true, curve: true } : { number: true });
  expect(log.filter((x) => x.of === "latency" && x.curve).length, JSON.stringify(log)).toBeGreaterThanOrEqual(2);
  await ctx.close();
});

for (const minutes of [10, -10])
  test(`a PC whose clock is ${minutes} minutes off shows current data as current`, async ({ browser }) => {
    const ctx = await browser.newContext({ viewport: { width: 1920, height: 1080 } });
    await ctx.addInitScript((off) => {
      const real = Date.now.bind(Date);
      Date.now = () => real() + off;
    }, minutes * 60_000);
    const page = await ctx.newPage();
    await site(page, 15);
    await page.goto("/#/infra");
    await expect(page.getByTestId("wall-switch-table")).toBeVisible();
    for (let i = 0; i < 12; i++) {
      await expect(page.getByTestId("wall-notice-stale")).toHaveCount(0);
      await page.waitForTimeout(1_000);
    }
    // And one that stopped is still told.
    await page.unroute("**/api/v2/workspaces/demo/live*");
    await page.unroute("**/api/v2/workspaces/demo/stream*");
    await page.route("**/api/v2/workspaces/demo/live*", (r) => r.abort());
    await page.route("**/api/v2/workspaces/demo/stream*", (r) => r.abort());
    await expect(page.getByTestId("wall-notice-stale")).toBeVisible({ timeout: 30_000 });
    await ctx.close();
  });

test("a VLAN whose switch is out of reach says so, on the screen and in the details", async ({ browser }) => {
  const now = Math.floor(Date.now() / 30_000) * 30;
  const dir = (reason: string) => ({ bps: null, sample_at: null, validity: "stale", reason, points: Array.from({ length: 31 }, (_, i) => ({ t: at(now - 900 + i * 30), bps: i < 20 ? 1e6 + i * 1e4 : null })) });
  const vlan = (n: number, reason: string) => ({ id: `v${n}`, name: `V${n}`, interface: `Vlan${n}`, interface_status: "unknown", traffic_presence: "unknown", traffic_validity: "stale", rx: dir("no_recent_sample"), tx: dir("no_recent_sample"), reason });
  const says = {
    "zh-CN": { v50: "核心未连线", v70: "交换机未连线", v100: "最近无数据", v101: "等待下次采集" },
    "en-US": { v50: "Core switch offline", v70: "Switch offline", v100: "No recent sample", v101: "Waiting for the next read" },
  };
  for (const [locale, want] of Object.entries(says)) {
    const ctx = await browser.newContext({ locale, viewport: { width: 1920, height: 1080 } });
    const page = await ctx.newPage();
    await page.route("**/api/v2/workspaces/demo/stream*", (r) => r.abort());
    await page.route("**/api/v2/workspaces/demo/live*", async (route) => {
      const j = (await (await route.fetch()).json()) as Any;
      j.data.domains.infra.body.snapshot.business_vlans = { state: "ready", items: [vlan(50, "core_offline"), vlan(70, "switch_offline"), vlan(100, "no_recent_sample"), vlan(101, "awaiting_next_read")] };
      await route.fulfill({ json: j });
    });
    await page.goto("/#/infra");
    for (const [id, text] of Object.entries(want)) {
      const note = page.getByTestId(`vlan-${id}-chart-failed`);
      await expect(note).toHaveText(text);
      // Only waiting is no failure.
      if (id === "v101") await expect(note).toHaveAttribute("data-waiting", "true");
      else await expect(note).not.toHaveAttribute("data-waiting");
    }
    await page.goto("/#/diag?tool=infra");
    for (const [id, text] of Object.entries(want)) await expect(page.getByTestId("infra-vlans").getByTestId(`vlan-${id}`)).toContainText(text);
    await ctx.close();
  }
});
