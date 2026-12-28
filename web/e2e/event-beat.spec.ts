import { expect, test, type Page } from "./test";
import { inStep, type TournamentProjection, type TrendProjection } from "../src/live/tournament";
import { grid, upToNewest, type Point } from "../src/live/trendAxis";

// On site the numbers of the event screen moved at one moment and the curves
// beside them at another. A number and its curve come from one answer now.

const iso = (ms: number) => new Date(ms).toISOString();
const T0 = 1_800_000_000_000;
const reading = (at: number, rtt: number): TournamentProjection => ({
  version: at / 1000,
  computed_at: iso(at),
  valid_until: iso(at + 10_000),
  layout: "match-5v5",
  team_size: 5,
  rows: [[1, 2]],
  teams: [{ team: 1, seats: [{ seat: 1, status: "online", latency_level: "good", rtt_ms: rtt, loss: 0 }] }],
  counts: {},
});
const curves = (p?: TournamentProjection) => ({ start: "", end: "", range: "1m", players_version: 1, mode: "raw", seats: [], unavailable: 0, projection: p }) as TrendProjection;

test("the readings wait for their curves, and go on alone when none come", () => {
  const view = (p: TournamentProjection) => ({ status: "valid" as const, body: p });
  const old = reading(T0, 1);
  const next = reading(T0 + 2_000, 2);
  // Pushed before their curves are read: the picture stays whole.
  expect(inStep(view(next), curves(old), T0 + 2_100).body).toBe(old);
  // Then both.
  expect(inStep(view(next), curves(next), T0 + 2_200).body).toBe(next);
  // A page that lives on reads: the newer readings are those of the curves.
  expect(inStep(view(old), curves(next), T0 + 2_200).body).toBe(next);
  // No history, or none for a while: the numbers do not stand still.
  expect(inStep(view(next), undefined, T0 + 2_100).body).toBe(next);
  expect(inStep(view(next), curves(), T0 + 2_100).body).toBe(next);
  const later = reading(T0 + 6_000, 3);
  expect(inStep(view(later), curves(old), T0 + 6_100).body).toBe(later);
  // Another stage, no right to read, readings past their time.
  expect(inStep(view({ ...next, layout: "tournament-6" }), curves(old), T0).body?.layout).toBe("tournament-6");
  expect(inStep({ status: "denied" }, curves(old), T0).status).toBe("denied");
  expect(inStep(view(old), curves(old), T0 + 11_000).status).toBe("stale");
});

test("a gateway's curve ends with the probe its number is from", () => {
  const read: Point[] = [[100, 1, 0], [101, 1, 0], [102, 1, 0]];
  expect(upToNewest(read, undefined)).toBe(read);
  expect(upToNewest(read, [[101, 1, 0], [102, 1, 0], [103, 4, 0], [104, null, 1]]).map((p) => p[0])).toEqual([100, 101, 102, 103, 104]);
  // The history was read later than the number.
  expect(upToNewest(read, [[100, 1, 0], [101, 1, 0]]).map((p) => p[0])).toEqual([100, 101]);
});

test("the newest probe stands in the last step, whenever it was sent within it", () => {
  for (const late of [0, 0.3, 1, 1.9]) {
    const end = T0 / 1000 + late;
    const points: Point[] = Array.from({ length: 30 }, (_, i) => [T0 / 1000 - 58 + i * 2, i, 0]);
    const g = grid([{ key: "a", status: "ok", points }], 2, end, 60);
    expect(g.at.get("a")?.v.at(-1), `${late} s after it`).toBe(29);
    // The next one is overdue: its step is empty.
    expect(grid([{ key: "a", status: "ok", points }], 2, end + 2, 60).at.get("a")?.v.slice(-2)).toEqual([29, null]);
  }
});

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type Any = any;

// New readings every second, those of a seat every two; the history takes a
// while to answer. As on site, the stream brings the readings.
async function site(page: Page, validS = 600) {
  const seen = { pushes: 0, cut: false };
  const layout = { stage_layout: "match-5v5", stage_groups: [[1, 2]], team_size: 5, team_names: {} };
  const rtt = (at: number, seat: number) => 1 + (Math.floor((at + seat) / 2) % 8);
  const project = (at: number) => ({
    ...reading(at * 1000, 0),
    valid_until: iso((at + validS) * 1000),
    version: at,
    source: "ok",
    teams: [1, 2].map((team) => ({ team, seats: [1, 2, 3, 4, 5].map((seat) => ({ seat, status: "online", latency_level: "good", rtt_ms: rtt(at, seat), rtt_mean_ms: 2, loss: 0 })) })),
  });
  const now = () => Math.floor(Date.now() / 1000);
  const state = (at: number) => ({ available: true, version: at, config_generation: 1, computed_at: iso(at * 1000), valid_until: iso((at + validS) * 1000), expired: false, body: project(at) });
  await page.route("**/api/v2/workspaces/demo/projections/bigscreen", async (route) => {
    const r = await route.fetch();
    const j = (await r.json()) as Any;
    Object.assign(j.data, layout);
    await route.fulfill({ response: r, json: j });
  });
  await page.route("**/api/v2/workspaces/demo/live*", async (route) => {
    if (seen.cut) return route.abort();
    const r = await route.fetch();
    const j = (await r.json()) as Any;
    j.data.domains = { ...j.data.domains, tournament: state(now()) };
    delete j.data.domains.event_wan;
    await route.fulfill({ response: r, json: j });
  });
  await page.route("**/api/v2/workspaces/demo/stream*", async (route) => {
    if (seen.cut) return route.abort();
    const at = now();
    seen.pushes++;
    await route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: `retry: 400\n\nevent: domain\ndata: ${JSON.stringify({ domain: "tournament", seq: at, state: state(at) })}\n\n` });
  });
  await page.route("**/projections/event/trend?*", (r) => r.fulfill({ status: 503, json: {} }));
  await page.route("**/projections/tournament/trend?*", async (route) => {
    if (seen.cut) return route.abort();
    const at = now();
    await new Promise((r) => setTimeout(r, 350));
    const seats = [1, 2].flatMap((team) => [1, 2, 3, 4, 5].map((seat) => ({ team, seat, status: "ok", points: Array.from({ length: 30 }, (_, i) => at - 58 + i * 2).map((t) => [t, rtt(t, seat), 0]) })));
    await route.fulfill({ json: { data: { start: iso((at - 60) * 1000), end: iso(at * 1000), range: "1m", players_version: at, mode: "raw", seats, unavailable: 0, projection: project(at) } } });
  });
  return seen;
}

for (const [name, path, viewport] of [
  ["/event", "/event?ws=demo", { width: 1920, height: 1080 }],
  ["/event/en", "/event/en?ws=demo", { width: 1920, height: 1080 }],
  ["/event on a phone", "/event?ws=demo", { width: 390, height: 844 }],
] as const)
  test(`${name}: a number never changes without its curve, all seats at once`, async ({ browser }) => {
    const ctx = await browser.newContext({ viewport, deviceScaleFactor: 1 });
    const page = await ctx.newPage();
    const seen = await site(page);
    await page.goto(path);
    await expect(page.getByTestId("seat-1-1-rtt")).toContainText("ms");
    await expect(page.locator("section[data-team] canvas")).toHaveCount(10);
    await page.waitForTimeout(2_000);
    const { first, log } = await page.evaluate(async () => {
      const hash = (cv: HTMLCanvasElement) => {
        const px = cv.getContext("2d")?.getImageData(0, 0, cv.width, cv.height).data ?? new Uint8ClampedArray();
        let h = 0;
        for (let i = 0; i < px.length; i += 4) h = (Math.imul(h, 31) + ((px[i] ?? 0) << 8) + (px[i + 3] ?? 0)) | 0;
        return h;
      };
      const seats = [...document.querySelectorAll("li[data-testid^=seat-]")].map((li) => ({ rtt: li.querySelector("[data-testid$=-rtt]"), cv: li.querySelector("canvas") as HTMLCanvasElement }));
      const last = seats.map((s) => ({ n: s.rtt?.textContent, c: hash(s.cv) }));
      const out: { at: number; numbers: number[]; curves: number[] }[] = [];
      // The first change puts the seats in step, on a slow computer later than
      // the two seconds above: it may be of some seats only.
      let first: { numbers: number[]; curves: number[] } | undefined;
      const opened = performance.now() + 10_000;
      let until = 0;
      while (performance.now() < (until || opened)) {
        await new Promise((r) => setTimeout(r, 100));
        const e = { at: Math.round(performance.now()), numbers: [] as number[], curves: [] as number[] };
        seats.forEach((s, i) => {
          const l = last[i];
          if (!l) return;
          const [n, c] = [s.rtt?.textContent, hash(s.cv)];
          if (n !== l.n) e.numbers.push(i);
          if (c !== l.c) e.curves.push(i);
          last[i] = { n, c };
        });
        if (!e.numbers.length && !e.curves.length) continue;
        if (first) out.push(e);
        else [first, until] = [e, performance.now() + 13_000];
      }
      return { first, log: out };
    });
    expect(first?.numbers).toEqual(first?.curves);
    expect(seen.pushes).toBeGreaterThan(8);
    expect(log.length, JSON.stringify(log)).toBeGreaterThanOrEqual(5);
    // Once in two seconds, not with every push.
    expect(log.length, JSON.stringify(log)).toBeLessThanOrEqual(8);
    for (const e of log) {
      expect(e.numbers, JSON.stringify(log)).toHaveLength(10);
      expect(e.curves, JSON.stringify(log)).toHaveLength(10);
    }
    await ctx.close();
  });

test("cut off from the server: the number and its curve stop together and are marked at the same moment", async ({ browser }) => {
  const ctx = await browser.newContext({ viewport: { width: 1920, height: 1080 }, deviceScaleFactor: 1 });
  const page = await ctx.newPage();
  const seen = await site(page, 6);
  await page.goto("/event?ws=demo");
  await expect(page.getByTestId("seat-1-1")).toHaveAttribute("data-state", "normal");
  await expect(page.getByTestId("trend-1-1")).toHaveAttribute("data-failed", "false");
  seen.cut = true;
  const marks = await page.evaluate(async () => {
    const at = (id: string) => document.querySelector(`[data-testid="${id}"]`);
    const out: { ms: number; seat?: string | null; curve?: string | null; note: boolean }[] = [];
    const began = performance.now();
    while (performance.now() - began < 12_000) {
      const e = { seat: at("seat-1-1")?.getAttribute("data-state"), curve: at("trend-1-1")?.getAttribute("data-failed"), note: !!at("screen-seats-status") };
      const l = out.at(-1);
      if (!l || l.seat !== e.seat || l.curve !== e.curve || l.note !== e.note) out.push({ ms: Math.round(performance.now() - began), ...e });
      await new Promise((r) => setTimeout(r, 20));
    }
    return out;
  });
  expect(marks.map(({ seat, curve, note }) => ({ seat, curve, note })), JSON.stringify(marks)).toEqual([
    { seat: "normal", curve: "false", note: false },
    { seat: "unknown", curve: "true", note: true },
  ]);
  // Six seconds after the last reading, not whenever the page looks next.
  expect(marks[1]?.ms).toBeLessThan(7_500);
  await ctx.close();
});
