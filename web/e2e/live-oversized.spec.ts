import { expect, test, type Page } from "./test";

// The server does not send an event over its size limit, it only says so. The
// page then reads the snapshot itself, and not once for every such event.

const LIVE = "**/api/v2/workspaces/demo/live*";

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
