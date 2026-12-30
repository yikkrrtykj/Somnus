import { expect, test, type Page } from "./test";
import { PASSWORD } from "./server";

// The lines and game servers above the seats of the event screen, and the
// seats below: every curve stays in its own cell and the seats fill their
// card, with few or many lines and servers, on the usual screens.

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type Any = any;
const iso = (s: number) => new Date(s * 1000).toISOString();

async function site(page: Page, lines: number, servers: number) {
  const now = Math.floor(Date.now() / 1000);
  const points = (n: number, step: number) => Array.from({ length: n }, (_, i) => [now - (n - 1 - i) * step, 5 + (i % 7), 0]);
  const rate = (v: number) => Array.from({ length: 30 }, (_, i) => [now - (29 - i) * 30, v * (1 + (i % 5) / 10)]);
  const state = (body: Any) => ({ available: true, version: 1, config_generation: 1, computed_at: iso(now), valid_until: iso(now + 600), expired: false, body });
  const wan = {
    lines: Array.from({ length: lines }, (_, i) => ({ name: `telecom-${i + 1}-1000M`, state: "ok", probe: "up", has_probe: true, rx_bps: 4e8, tx_bps: 9e7, rx_trend: rate(4e8), tx_trend: rate(9e7), probe_rtt_ms: 123.4, probe_rtt_mean_ms: 123.4, probe_loss: 0.23, probe_newest: points(20, 2), rx_utilization: 0.4, tx_utilization: 0.1 })),
    servers: Array.from({ length: servers }, (_, i) => ({ name: `game-server-${i + 1}`, state: "up", rtt_ms: 123.4, rtt_mean_ms: 123.4, loss: 0.23, newest: points(20, 2) })),
    total_rx_bps: null, total_tx_bps: null, complete: false, built_at: iso(now), infra_health: { total: 0, normal: 0, down: 0, unknown: 0 }, probe_slots_id: "slots-1", source: "ok",
  };
  const tournament = {
    version: 1, computed_at: iso(now), valid_until: iso(now + 600), layout: "match-5v5", team_size: 5, rows: [[1, 2]], counts: {}, source: "ok",
    teams: [1, 2].map((team) => ({ team, seats: [1, 2, 3, 4, 5].map((seat) => ({ seat, status: "online", latency_level: "good", rtt_ms: 123.4, rtt_mean_ms: 123.4, loss: 0 })) })),
  };
  await page.route("**/api/v2/workspaces/demo/stream*", (r) => r.abort());
  await page.route("**/api/v2/workspaces/demo/projections/bigscreen", async (route) => {
    const r = await route.fetch();
    const j = (await r.json()) as Any;
    Object.assign(j.data, { stage_layout: "match-5v5", stage_groups: [[1, 2]], team_size: 5, team_names: {} });
    await route.fulfill({ response: r, json: j });
  });
  await page.route("**/api/v2/workspaces/demo/live*", async (route) => {
    const r = await route.fetch();
    const j = (await r.json()) as Any;
    j.data.domains = { ...j.data.domains, event_wan: state(wan), tournament: state(tournament) };
    await route.fulfill({ response: r, json: j });
  });
  await page.route("**/projections/event/trend?*", (route) => {
    const one = (slot: number) => ({ slot, status: "ok", points: points(450, 2) });
    return route.fulfill({ json: { data: { start: iso(now - 900), end: iso(now), range: "15m", infra_version: 1, probe_slots_id: "slots-1", mode: "raw", lines: wan.lines.map((_, i) => one(i)), servers: wan.servers.map((_, i) => one(i)), computed_at: iso(now), compute_ms: 1 } } });
  });
}

const SIZES = [[1920, 1080], [1512, 860], [1366, 768], [390, 844], [360, 740]] as const;
for (const [lines, servers] of [[2, 1], [2, 8], [4, 3], [4, 8]] as const)
  test(`event screen with ${lines} lines and ${servers} servers: every curve in its own cell, the seats fill their card`, async ({ browser }) => {
    const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1920, height: 1080 }, deviceScaleFactor: 1 });
    const page = await ctx.newPage();
    expect((await page.request.post("/api/v2/auth/login", { data: { username: "admin", password: PASSWORD } })).ok()).toBe(true);
    await site(page, lines, servers);
    await page.goto("/event?ws=demo");
    await expect(page.locator('[data-testid^="screen-wan-"] canvas')).toHaveCount(lines * 2);
    await expect(page.locator('[data-testid^="screen-server-"][data-state] canvas')).toHaveCount(servers);
    const faults: string[] = [];
    for (const [width, height] of SIZES) {
      await page.setViewportSize({ width, height });
      await page.waitForTimeout(700);
      faults.push(
        ...(await page.evaluate((size) => {
          const out: string[] = [];
          const box = (e: Element) => e.getBoundingClientRect();
          const cells = [...document.querySelectorAll("[data-testid^=screen-wan-][data-probe], [data-testid^=screen-server-][data-state]")];
          for (const cell of cells) {
            const c = box(cell);
            const id = cell.getAttribute("data-testid");
            if (c.right > window.innerWidth) out.push(`${size} ${id}: ${Math.round(c.right - window.innerWidth)} px outside the screen`);
            const curves = [...cell.querySelectorAll("canvas")].map(box);
            for (const r of curves) if (r.left < c.left - 1 || r.right > c.right + 1 || r.bottom > c.bottom + 1) out.push(`${size} ${id}: curve ${Math.round(r.width)}x${Math.round(r.height)} is ${Math.round(Math.max(c.left - r.left, r.right - c.right, r.bottom - c.bottom))} px outside its cell of ${Math.round(c.width)} px`);
            const name = cell.querySelector("span[title]");
            if (!name || box(name).width < 40) out.push(`${size} ${id}: no room for its name`);
            for (const [i, a] of curves.entries()) for (const b of curves.slice(i + 1)) if (a.left < b.right - 1 && b.left < a.right - 1 && a.top < b.bottom - 1 && b.top < a.bottom - 1) out.push(`${size} ${id}: its curves overlap`);
            for (const e of cell.querySelectorAll("[data-testid$=-rtt], [data-testid$=-mean], [data-testid$=-loss]")) {
              const t = box(e);
              if (t.right > c.right + 1 || curves.some((r) => t.left < r.right - 1 && r.left < t.right - 1 && t.top < r.bottom - 1 && r.top < t.bottom - 1)) out.push(`${size} ${e.getAttribute("data-testid")}: under the curve or outside its cell`);
            }
          }
          // The rows spread over the whole card: no empty half.
          for (const card of document.querySelectorAll("section[data-team]")) {
            const c = box(card);
            const head = box(card.querySelector("header")!).bottom;
            const rows = [...card.querySelectorAll("li")].map(box);
            const empty = Math.max((rows[0]?.top ?? c.bottom) - head, c.bottom - (rows.at(-1)?.bottom ?? head));
            if (empty > (c.bottom - head) * 0.12) out.push(`${size} ${card.getAttribute("data-testid")}: ${Math.round(empty)} px of ${Math.round(c.bottom - head)} empty above or below the seats`);
          }
          return out;
        }, `${width}x${height}`)),
      );
    }
    expect(faults).toEqual([]);
    await ctx.close();
  });
