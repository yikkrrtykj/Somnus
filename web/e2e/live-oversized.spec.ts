import { expect, test, type Page } from "./test";

// The server does not send an event over its size limit, it only says so. The
// page then reads the snapshot itself, and not once for every such event.

const LIVE = "**/api/workspaces/demo/live*";

// A stream of this test's own in place of the browser's.
async function ownStream(page: Page) {
  await page.addInitScript(() => {
    class Stream extends EventTarget {
      static OPEN = 1;
      static CLOSED = 2;
      readyState = 1;
      onopen: (() => void) | null = null;
      onerror: (() => void) | null = null;
      constructor() {
        super();
        (window as unknown as { stream: Stream }).stream = this;
        setTimeout(() => this.onopen?.(), 0);
      }
      close() {
        this.readyState = 2;
      }
    }
    (window as unknown as { EventSource: unknown }).EventSource = Stream;
  });
  return ownReads(page);
}

async function ownReads(page: Page) {
  const reads: number[] = [];
  await page.route(LIVE, async (route) => {
    reads.push(Date.now());
    const res = await route.fetch();
    const body = (await res.json()) as { data: { seq: number; event_id: string; domains: Record<string, unknown> } };
    // The answers are of one stream, each with a newer list of game servers.
    const n = reads.length;
    const now = Date.now();
    const servers = [{ name: `server-${n}`, state: "up", rtt_ms: 5, rtt_mean_ms: 5, loss: 0, newest: [] }];
    body.data.event_id = `e-w-1-${n}`;
    body.data.seq = n;
    body.data.domains.event_wan = {
      available: true, version: 1000 + n, config_generation: 1, expired: false, computed_at: new Date(now).toISOString(), valid_until: new Date(now + 600_000).toISOString(),
      body: { lines: [], servers, total_rx_bps: null, total_tx_bps: null, complete: false, built_at: new Date(now).toISOString(), infra_health: { total: 0, normal: 0, down: 0, unknown: 0 }, probe_slots_id: "s", source: "ok" },
    };
    await route.fulfill({ response: res, json: body });
  });
  return reads;
}

const say = (page: Page, event: string, data: unknown, times = 1) =>
  page.evaluate(
    ([event, data, times]) => {
      const s = (window as unknown as { stream: EventTarget }).stream;
      for (let i = 0; i < (times as number); i++) s.dispatchEvent(new MessageEvent(event as string, { data: JSON.stringify(data) }));
    },
    [event, data, times] as const,
  );

test("an event that is too large makes the page read the snapshot, a few times at most", async ({ page }) => {
  const reads = await ownStream(page);
  await page.goto("/event");
  await expect(page.getByText("server-1")).toBeVisible();
  // A snapshot follows any other resync by itself.
  await say(page, "resync", { reason: "queue_overflow" });
  await page.waitForTimeout(6_000);
  expect(reads).toHaveLength(1);

  // Newer events of other parts do not make the answer an old one.
  await say(page, "domain", { domain: "tournament", seq: 900, state: { available: false, version: 0, config_generation: 1, expired: false } });
  await say(page, "resync", { reason: "event_too_large" });
  await expect(page.getByText("server-2")).toBeVisible({ timeout: 6_000 });

  // While they keep coming, one read in five seconds; the last is not lost.
  for (let i = 0; i < 12; i++) {
    await say(page, "resync", { reason: "event_too_large" }, 20);
    await page.waitForTimeout(500);
  }
  await expect(page.getByText(/server-[34]/)).toBeVisible();
  await page.waitForTimeout(6_000);
  expect(reads.length).toBeGreaterThanOrEqual(3);
  expect(reads.length).toBeLessThanOrEqual(5);
  for (let i = 2; i < reads.length; i++) expect(reads[i] - reads[i - 1]).toBeGreaterThan(4_500);
});

// What was asked for before the right to read ended does not come back.
for (const ask of ["reread", "first read"] as const)
  test(`an answer that arrives after the stream was revoked is not shown (${ask})`, async ({ page }) => {
    const reads = await ownStream(page);
    let answer = () => undefined as void;
    const held = new Promise<void>((r) => (answer = r as () => void));
    let waiting = 0;
    const hold = async () => {
      await page.route(LIVE, async (route) => {
        waiting++;
        await held;
        await route.fallback();
      });
    };
    if (ask === "first read") await hold();
    await page.goto("/event");
    if (ask === "reread") {
      await expect(page.getByText("server-1")).toBeVisible();
      await hold();
      await say(page, "resync", { reason: "event_too_large" });
    }
    await expect.poll(() => waiting, { timeout: 8_000 }).toBe(1);
    await say(page, "revoked", {});
    await expect(page.getByText(/server-\d/)).toHaveCount(0);
    answer();
    await page.waitForTimeout(1_500);
    await expect(page.getByText(/server-\d/)).toHaveCount(0);
    expect(reads.length).toBeLessThanOrEqual(2);
  });

// 2.3.1 and before do not have the addresses this page asks; their own page does.
test("the page is loaded anew once the server went back to an older release", async ({ page }) => {
  await ownStream(page);
  await page.goto("/event");
  await expect(page.getByText("server-1")).toBeVisible();
  const loads: string[] = [];
  page.on("load", () => loads.push(page.url()));
  const end = () =>
    page.evaluate(() => {
      const s = (window as unknown as { stream: { readyState: number; onerror: () => void } }).stream;
      s.readyState = 2;
      s.onerror();
    });
  // An event that is gone is no reason: the list of events still answers.
  await page.route(LIVE, (route) => route.fulfill({ status: 404, json: { error: { code: "not_found", message: "" } } }));
  await end();
  await expect(page.getByText(/server-\d/)).toHaveCount(0, { timeout: 8_000 });
  await page.waitForTimeout(1_000);
  expect(loads).toHaveLength(0);
  await page.unroute(LIVE);
  await ownReads(page);
  await page.reload();
  await expect(page.getByText(/server-\d/)).toBeVisible();
  loads.length = 0;

  await page.route("**/api/**", (route) => route.fulfill({ status: 404, json: { error: { code: "not_found", message: "" } } }));
  await end();
  await expect.poll(() => loads.length, { timeout: 8_000 }).toBe(1);
  // Once, not again and again.
  await page.waitForTimeout(4_000);
  expect(loads).toHaveLength(1);
});

const part = (seq: number, domain: string, available: boolean) => ({ domain, seq, state: { available, version: 0, config_generation: 0, expired: false } });

// The answers to what is asked from now on wait for answer().
async function holdReads(page: Page) {
  let answer = () => undefined as void;
  const held = new Promise<void>((r) => (answer = r as () => void));
  const state = { waiting: 0, answer: () => answer() };
  await page.route(LIVE, async (route) => {
    state.waiting++;
    await held;
    await route.fallback();
  });
  return state;
}

// Newer events of other parts arrive before the answer does: what they say
// nothing of is taken from it, whether it was there before or not.
test("a part that was not there yet shows once its event is too large", async ({ page }) => {
  await ownStream(page);
  await page.goto("/event");
  await expect(page.getByText("server-1")).toBeVisible();
  await say(page, "domain", part(1, "event_wan", false));
  await expect(page.getByText(/server-\d/)).toHaveCount(0);
  const read = await holdReads(page);
  await say(page, "resync", { reason: "event_too_large" });
  await expect.poll(() => read.waiting, { timeout: 8_000 }).toBe(1);
  await say(page, "domain", part(900, "tournament", false));
  read.answer();
  await expect(page.getByText("server-2")).toBeVisible();
});

test("a part that is gone does not come back with an older answer", async ({ page }) => {
  const reads = await ownStream(page);
  await page.goto("/event");
  await expect(page.getByText("server-1")).toBeVisible();
  const read = await holdReads(page);
  await say(page, "resync", { reason: "event_too_large" });
  await expect.poll(() => read.waiting, { timeout: 8_000 }).toBe(1);
  await say(page, "domain", part(900, "event_wan", false));
  await expect(page.getByText(/server-\d/)).toHaveCount(0);
  read.answer();
  await expect.poll(() => reads.length).toBe(2);
  await page.waitForTimeout(1_000);
  await expect(page.getByText(/server-\d/)).toHaveCount(0);
});

// A page whose stream went silent reads the snapshot. The computer sleeps
// while it waits, after the right to read ended. It may have slept through the
// end of the time a read has as well, so that a second one is under way.
for (const under of [1, 2])
  test(`an answer from before a sleep is not shown after the stream was revoked (${under} under way)`, async ({ page }) => {
    await page.addInitScript((frozen) => {
      const now = Date.now.bind(Date);
      const w = window as unknown as { slept: number };
      w.slept = 0;
      Date.now = () => now() + w.slept;
      if (!frozen) return;
      const real = window.setTimeout.bind(window);
      window.setTimeout = ((f: () => void, ms?: number) => real(f, ms === 3_500 ? 600_000 : ms)) as typeof window.setTimeout;
    }, under > 1);
    const sleep = () => page.evaluate(() => void ((window as unknown as { slept: number }).slept += 60_000));
    const reads = await ownStream(page);
    await page.goto("/event");
    await expect(page.getByText("server-1")).toBeVisible();
    const read = await holdReads(page);
    await sleep();
    await expect.poll(() => read.waiting, { timeout: 12_000, intervals: [50] }).toBe(under);
    await say(page, "revoked", {});
    await sleep();
    read.answer();
    await expect.poll(() => reads.length).toBe(1 + under);
    await page.waitForTimeout(1_000);
    await expect(page.getByText(/server-\d/)).toHaveCount(0);
    // Nor is a stream opened again.
    expect(await page.evaluate(() => (window as unknown as { stream: { readyState: number } }).stream.readyState)).toBe(2);
  });
