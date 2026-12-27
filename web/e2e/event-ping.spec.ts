import { expect, test, type Page } from "@playwright/test";

// The Ping target chosen for the big screens is on the event screen as well,
// beside the lines and the game servers and like them: its number and its
// curve change together, and the screen keeps its shape with or without the
// others. What the server puts there is tested in Go.

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type Any = any;
const iso = (s: number) => new Date(s * 1000).toISOString();
const rtt = (t: number) => 20 + (Math.floor(t / 6) % 7) * 4;
const STEP = 6; // seconds between two snapshots

async function site(page: Page, o: { line: boolean; server: boolean; name: string }) {
  const beat = () => Math.floor(Date.now() / 1000 / STEP) * STEP;
  const newest = (at: number) => Array.from({ length: 20 }, (_, i) => at - 38 + i * 2).map((t) => [t, rtt(t), 0]);
  const body = (at: number) => ({
    lines: o.line ? [{ name: "电信-1000M", state: "ok", probe: "up", has_probe: true, rx_bps: 4e8, tx_bps: 9e7, rx_trend: [], tx_trend: [], probe_rtt_ms: 2.1, probe_rtt_mean_ms: 2.2, probe_loss: 0, probe_newest: newest(at), rx_utilization: 0.4, tx_utilization: 0.1 }] : [],
    servers: [...(o.server ? [{ name: "GS-1", state: "up", rtt_ms: 5, rtt_mean_ms: 5, loss: 0, newest: newest(at) }] : []), { name: o.name, state: "up", rtt_ms: rtt(at), rtt_mean_ms: 30, loss: 0.004, newest: newest(at) }],
    total_rx_bps: null, total_tx_bps: null, complete: false, built_at: iso(at), infra_health: { total: 0, normal: 0, down: 0, unknown: 0 }, probe_slots_id: "slots-1", source: "ok",
  });
  // The seats' average gets wider and narrower between two snapshots: that
  // must not move the lines and servers beside it.
  const seatsAt = () => Math.floor((Date.now() / 1000 + 3) / STEP);
  const seats = () => {
    const n = seatsAt();
    const projection = {
      version: n, computed_at: iso(Date.now() / 1000), valid_until: iso(Date.now() / 1000 + 600), layout: "match-5v5", team_size: 5, rows: [[1, 2]], counts: {}, source: "ok",
      teams: [1, 2].map((team) => ({ team, seats: [1, 2, 3, 4, 5].map((seat) => ({ seat, status: "online", latency_level: "good", rtt_ms: n % 2 ? 1.5 : 188.8, rtt_mean_ms: 2, loss: 0 })) })),
    };
    return { available: true, version: n, config_generation: 1, computed_at: projection.computed_at, valid_until: projection.valid_until, expired: false, body: projection };
  };
  const state = (at: number) => ({ available: true, version: at, config_generation: 1, computed_at: iso(at), valid_until: iso(at + 600), expired: false, body: body(at) });
  await page.route("**/api/v2/workspaces/demo/projections/bigscreen", async (route) => {
    const r = await route.fetch();
    const j = (await r.json()) as Any;
    Object.assign(j.data, { stage_layout: "match-5v5", stage_groups: [[1, 2]], team_size: 5, team_names: {} });
    await route.fulfill({ response: r, json: j });
  });
  await page.route("**/api/v2/workspaces/demo/live*", async (route) => {
    const r = await route.fetch();
    const j = (await r.json()) as Any;
    j.data.domains = { ...j.data.domains, event_wan: state(beat()), tournament: seats() };
    await route.fulfill({ response: r, json: j });
  });
  await page.route("**/api/v2/workspaces/demo/stream*", (route) => {
    const at = beat();
    return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: `retry: 400\n\nevent: domain\ndata: ${JSON.stringify({ domain: "event_wan", seq: at, state: state(at) })}\n\nevent: domain\ndata: ${JSON.stringify({ domain: "tournament", seq: seatsAt(), state: seats() })}\n\n` });
  });
  await page.route("**/projections/tournament/trend?*", (r) => r.fulfill({ status: 503, json: {} }));
  await page.route("**/projections/event/trend?*", (route) => {
    const at = beat();
    const one = (slot: number) => ({ slot, status: "ok", points: Array.from({ length: 500 }, (_, i) => at - 998 + i * 2).map((t) => [t, rtt(t), 0]) });
    return route.fulfill({ json: { data: { start: iso(at - 900), end: iso(at), range: "15m", infra_version: at, probe_slots_id: "slots-1", mode: "raw", lines: o.line ? [one(0)] : [], servers: o.server ? [one(0), one(1)] : [one(0)], computed_at: iso(at), compute_ms: 1 } } });
  });
}

const DESK = { width: 1920, height: 1080 };
const PHONE = { width: 390, height: 844 };
for (const c of [
  { title: "/event with a line and a server", path: "/event?ws=demo", viewport: DESK, line: true, server: true, name: "阿里 DNS", shown: "阿里 DNS" },
  { title: "/event alone, no name", path: "/event?ws=demo", viewport: DESK, line: false, server: false, name: "", shown: "外网" },
  { title: "/event/en with a line", path: "/event/en?ws=demo", viewport: DESK, line: true, server: false, name: "", shown: "Internet" },
  { title: "/event on a phone", path: "/event?ws=demo", viewport: PHONE, line: true, server: true, name: "阿里 DNS", shown: "阿里 DNS" },
])
  test(`the chosen ping: ${c.title}`, async ({ browser }) => {
    const ctx = await browser.newContext({ viewport: c.viewport, deviceScaleFactor: 1 });
    const page = await ctx.newPage();
    await site(page, c);
    await page.goto(c.path);
    const i = c.server ? 1 : 0;
    const row = page.getByTestId(`screen-server-${i}`);
    await expect(row).toContainText(c.shown);
    await expect(row).toContainText("0.4%");
    await expect(page.locator('[data-testid^="screen-server-"][data-state]')).toHaveCount(i + 1);
    await expect(page.getByTestId("screen-traffic")).toHaveCount(c.line ? 1 : 0);
    await expect(row.locator("canvas")).toBeVisible();
    // Nothing lies outside the screen, nor over the seats.
    const [r, seats] = await Promise.all([row.boundingBox(), page.getByTestId("screen-row-0").boundingBox()]);
    expect((r?.x ?? 0) + (r?.width ?? 1e9)).toBeLessThanOrEqual(c.viewport.width);
    expect((r?.y ?? 0) + (r?.height ?? 1e9)).toBeLessThanOrEqual((seats?.y ?? 0) + 1);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(c.viewport.width);
    // The figures of the rows stand in the same columns.
    if (c.server)
      for (const cell of ["rtt", "mean", "loss", "chart"]) {
        const [a, b] = await Promise.all([0, 1].map((n) => page.getByTestId(`screen-server-${n}-${cell}`).boundingBox()));
        expect(Math.abs((a?.x ?? 0) + (a?.width ?? 0) - (b?.x ?? 1e9) - (b?.width ?? 0)), cell).toBeLessThan(1);
      }
    // The number and the curve change in one step.
    await page.waitForTimeout(1_000);
    const { out: log, seen, widths } = await page.evaluate(async (n) => {
      const cv = document.querySelector(`[data-testid="screen-server-${n}"] canvas`) as HTMLCanvasElement;
      const num = document.querySelector(`[data-testid="screen-server-${n}-rtt"]`);
      const avg = document.querySelector('[data-testid="screen-avg-value"]');
      const seen = new Set<string>();
      const widths = new Set<number>();
      const pic = () => cv.toDataURL();
      let last = { n: num?.textContent, c: pic() };
      const out: { n: boolean; c: boolean }[] = [];
      const until = performance.now() + 16_000;
      while (performance.now() < until) {
        await new Promise((ok) => setTimeout(ok, 100));
        const now = { n: num?.textContent, c: pic() };
        if (now.n !== last.n || now.c !== last.c) out.push({ n: now.n !== last.n, c: now.c !== last.c });
        last = now;
        seen.add(avg?.textContent ?? "");
        widths.add(cv.width);
      }
      return { out, seen: [...seen], widths: [...widths] };
    }, i);
    expect(seen.length, `averages shown: ${seen}`).toBeGreaterThanOrEqual(2);
    expect(widths, "the curve keeps its width").toHaveLength(1);
    expect(log.length, JSON.stringify(log)).toBeGreaterThanOrEqual(2);
    for (const e of log) expect(e, JSON.stringify(log)).toEqual({ n: true, c: true });
    await ctx.close();
  });
