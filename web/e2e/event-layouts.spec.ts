import { expect, test, type Page } from "./test";
import { STATE } from "../src/lib/palette";
import { grid, trendStep } from "../src/live/trendAxis";
import { LAYOUTS } from "../src/live/layouts";
import { PASSWORD } from "./server";

// Every event layout with every seat taken and answering: each seat is
// probed every 2 s at its own moment, as on site. The stage and the
// measurements are put into the answers of the real service.

const PERIOD = 2;
// Probed up to 1.8 s apart from each other.
const phase = (team: number, seat: number) => (((team * 7 + seat * 3) % 10) / 10) * PERIOD;
const LOST = { team: 3, seat: 2 }; // did not answer for a while
const NEW = { team: 6, seat: 2 }; // plugged in 20 s ago
const is = (x: { team: number; seat: number }, team: number, seat: number) => x.team === team && x.seat === seat;

type Point = [number, number | null, number | null];
function points(team: number, seat: number, end: number, windowS: number): Point[] {
  const out: Point[] = [];
  for (let t = Math.floor((end - windowS) / PERIOD) * PERIOD + phase(team, seat); t <= end; t += PERIOD) {
    if (is(NEW, team, seat) && end - t > 20) continue;
    if (is(LOST, team, seat) && end - t > 16 && end - t < 30) out.push([t, null, 1]);
    else out.push([t, seat + 1 + (Math.round(t) % 7) / 10, 0]);
  }
  return out;
}

const CASES = LAYOUTS.flatMap((l) => (l.teamSizes ?? [l.teamSize]).map((size) => ({ id: l.id, groups: l.groups, size })));

test("seats probed at different moments: whole lines on every layout, no empty step", () => {
  expect(CASES.map((c) => `${c.id}/${c.size}`)).toEqual(expect.arrayContaining(["tournament-6/3", "tournament-6/4", "tournament-64-2layer/4", "tournament-64-233/4", "tournament-64-332/4"]));
  for (const c of CASES)
    // Whenever the screen asks.
    for (let end = 1_800_000_000; end < 1_800_000_004; end += 0.7) {
      const seats = c.groups.flat().flatMap((team) => Array.from({ length: c.size }, (_, i) => ({ team, seat: i + 1, key: `${team}-${i + 1}`, status: "ok", points: points(team, i + 1, end, 60) })));
      const step = trendStep(undefined, seats.map((s) => s.points.map((p) => p[0])));
      expect(step).toBe(PERIOD);
      const g = grid(seats, step, end, 60);
      for (const s of seats) {
        const line = g.at.get(s.key);
        expect(line?.missing.some(Boolean), `${c.id} ${s.key} at ${end}`).toBe(false);
        const drawn = line?.v.flatMap((v, i) => (v === null ? [] : [i])) ?? [];
        const gaps = drawn.slice(1).filter((x, i) => x - (drawn[i] ?? 0) > 1).length;
        expect(gaps, `${c.id} ${s.key} at ${end}`).toBe(is(LOST, s.team, s.seat) ? 1 : 0);
        expect(line?.loss.some(Boolean)).toBe(is(LOST, s.team, s.seat));
      }
    }
});

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type Any = any;

async function mock(page: Page, c: (typeof CASES)[number], edit?: (tournament: Any) => void) {
  const reads: number[] = [];
  const answer = (url: string, change: (data: Any) => void) =>
    page.route(url, async (route) => {
      const r = await route.fetch();
      const j = (await r.json()) as Any;
      change(j.data);
      await route.fulfill({ response: r, json: j });
    });
  await page.route("**/api/v2/workspaces/demo/stream*", (r) => r.abort());
  await answer("**/api/v2/workspaces/demo/projections/bigscreen", (d) => Object.assign(d, { stage_layout: c.id, stage_groups: c.groups, team_size: c.size, team_names: {} }));
  await answer("**/api/v2/workspaces/demo/live*", (d) => {
    for (const s of Object.values(d.domains) as Any[]) if (s.valid_until) s.valid_until = new Date(Date.now() + 600_000).toISOString();
    const teams = c.groups.flat().map((team) => ({ team, list: Array.from({ length: c.size }, (_, i) => i + 1) }));
    Object.assign(d.domains.tournament.body, {
      layout: c.id,
      source: "ok",
      teams: teams.map(({ team, list }) => ({
        team,
        seats: list.map((seat) => ({ seat, status: is(LOST, team, seat) ? "loss" : "online", latency_level: "good", rtt_ms: 123.4, rtt_mean_ms: 123.4, loss: is(LOST, team, seat) ? 0.23 : 0 })),
      })),
    });
    edit?.(d.domains.tournament.body);
    // The longest address there is.
    if (d.domains.players?.body) d.domains.players.body.teams = teams.map(({ team, list }) => ({ team, seats: list.map((seat) => ({ seat, status: "online", entries: [{ address: `192.168.1${team + 10}.2${seat}4`, status: "online" }] })) }));
  });
  await page.route("**/projections/tournament/trend?*", async (route) => {
    const end = Date.now() / 1000;
    reads.push(end);
    expect(new URL(route.request().url()).searchParams.get("range")).toBe("1m");
    const seats = c.groups.flat().flatMap((team) => Array.from({ length: c.size }, (_, i) => ({ team, seat: i + 1, status: "ok", points: points(team, i + 1, end, 60) })));
    await route.fulfill({ json: { data: { start: new Date((end - 60) * 1000).toISOString(), end: new Date(end * 1000).toISOString(), range: "1m", players_version: 1, mode: "raw", seats, unavailable: 0 } } });
  });
  return reads;
}

// What the charts of one team show: the share of grey (no data) and whether
// there is red (loss).
function painted(page: Page) {
  const red = [1, 3, 5].map((i) => parseInt(STATE.critical.slice(i, i + 2), 16)) as [number, number, number];
  return page.locator("section[data-team]").evaluateAll(
    (els, [r, g, b]) =>
      els.map((el) => {
        let grey = 0;
        let lost = 0;
        let all = 0;
        for (const cv of el.querySelectorAll("canvas")) {
          const px = cv.getContext("2d")?.getImageData(0, 0, cv.width, cv.height).data ?? new Uint8ClampedArray();
          all += px.length / 4;
          for (let i = 0; i < px.length; i += 4) {
            const near = (x: number, y: number) => Math.abs((px[i + x] ?? 0) - y) <= 6;
            if (near(0, 140) && near(1, 140) && near(2, 140) && near(3, 89)) grey++;
            if (near(0, r) && near(1, g) && near(2, b) && near(3, 255)) lost++;
          }
        }
        return { team: Number(el.getAttribute("data-team")), grey: all ? grey / all : 1, lost };
      }),
    red,
  );
}

// What does not fit, or lies on something else.
function faults(page: Page, phone: boolean) {
  return page.evaluate((phone) => {
    const out: string[] = [];
    const name = (e: Element) => e.getAttribute("data-testid") ?? e.className;
    const doc = document.documentElement;
    if (doc.scrollWidth > window.innerWidth) out.push(`wider than the screen: ${doc.scrollWidth}`);
    if (!phone && doc.scrollHeight > window.innerHeight) out.push(`higher than the screen: ${doc.scrollHeight}`);
    for (const card of document.querySelectorAll("section[data-team]")) {
      const box = card.getBoundingClientRect();
      const rows = [...card.querySelectorAll("li")].map((e) => e.getBoundingClientRect());
      const charts = [...card.querySelectorAll("canvas")].map((e) => e.getBoundingClientRect());
      for (const r of [...rows, ...charts]) if (r.bottom > box.bottom + 1 || r.right > box.right + 1) out.push(`${name(card)}: outside its card by ${Math.round(Math.max(r.bottom - box.bottom, r.right - box.right))}`);
      for (const r of charts) if (r.height < 60 || r.width < 150) out.push(`${name(card)}: chart ${Math.round(r.width)}x${Math.round(r.height)}`);
      // Rows and charts one below the other.
      const texts = [...card.querySelectorAll("[data-testid$=-link]")].map((e) => e.getBoundingClientRect());
      for (const a of texts) for (const r of charts) if (a.top < r.bottom - 1 && r.top < a.bottom - 1) out.push(`${name(card)}: chart over a seat`);
    }
    for (const e of document.querySelectorAll("section[data-team] [data-testid$=-ip], section[data-team] [data-testid$=-rtt], section[data-team] [data-testid$=-avg], section[data-team] [data-testid$=-loss], section[data-team] [data-testid$=-since]"))
      if (e.scrollWidth > e.clientWidth + 1 || e.getBoundingClientRect().height > 2.2 * parseFloat(getComputedStyle(e).fontSize)) out.push(`cut or wrapped: ${name(e)} ${e.textContent}`);
    return out.slice(0, 12);
  }, phone);
}

for (const c of CASES)
  test(`event screen ${c.id} with ${c.size} per team: everything fits, lines without empty steps, new every 2 s`, async ({ browser }) => {
    const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1920, height: 1080 }, deviceScaleFactor: 1 });
    const page = await ctx.newPage();
    expect((await page.request.post("/api/v2/auth/login", { data: { username: "admin", password: PASSWORD } })).ok()).toBe(true);
    const reads = await mock(page, c);
    await page.goto("/#/event");
    const teams = c.groups.flat().length;
    await expect(page.getByTestId("tournament-screen")).toHaveAttribute("data-layout", c.id);
    await expect(page.getByTestId("tournament-screen")).toHaveAttribute("data-step", String(PERIOD));
    await expect(page.getByTestId("screen-online")).toHaveAttribute("data-online", String(teams * c.size));
    await expect(page.locator("section[data-team] canvas")).toHaveCount(c.id === "match-5v5" ? teams * c.size : teams);

    for (const size of [{ width: 1920, height: 1080 }, { width: 390, height: 844 }]) {
      await page.setViewportSize(size);
      const phone = size.width < 500;
      await page.waitForTimeout(500);
      expect(await faults(page, phone), `${size.width}x${size.height}`).toEqual([]);
    }

    await page.setViewportSize({ width: 1920, height: 1080 });
    await page.waitForTimeout(500);
    for (const p of await painted(page)) {
      expect(p.grey, `team ${p.team}: grey`).toBeLessThan(0.005);
      expect(p.lost > 0, `team ${p.team}: loss`).toBe(p.team === LOST.team);
    }
    // The charts go on with every probe.
    const n = reads.length;
    await page.waitForTimeout(7_000);
    expect(reads.length - n).toBeGreaterThanOrEqual(3);
    await ctx.close();
  });

// A switch is down, a cable is out, a phone does not answer: the row says
// which, and for how long, on every layout in both languages.
for (const lang of ["zh-CN", "en-US"] as const)
  test(`event screen: why a seat is offline and since when fits every layout (${lang})`, async ({ browser }) => {
    test.setTimeout(180_000);
    const words = lang === "zh-CN" ? { switch: "交换机断开", cable: "网线断开", silent: "无应答", line: /stage-2 断开，影响 TEAM 02，共 \d+ 个座位/ } : { switch: "Switch down", cable: "Unplugged", silent: "No reply", line: /stage-2 is down: TEAM 02, \d+ seats affected/ };
    for (const c of CASES) {
      const ctx = await browser.newContext({ locale: lang, viewport: { width: 1920, height: 1080 }, deviceScaleFactor: 1 });
      const page = await ctx.newPage();
      expect((await page.request.post("/api/v2/auth/login", { data: { username: "admin", password: PASSWORD } })).ok()).toBe(true);
      const since = new Date(Date.now() - 34 * 60_000 - 25_000).toISOString();
      await mock(page, c, (t) => {
        for (const team of t.teams)
          for (const s of team.seats) {
            const cause = team.team === 2 ? "switch" : team.team === 1 && s.seat === 1 ? "cable" : team.team === 1 && s.seat === 2 ? "silent" : undefined;
            if (cause) Object.assign(s, { status: cause === "silent" ? "offline_expired" : "offline", latency_level: "offline", rtt_ms: null, loss: 1, cause, since });
          }
        t.outages = [{ name: "stage-2", teams: [2], seats: c.size, since }];
      });
      await page.goto(`/#/event?lang=${lang}`);
      await expect(page.getByTestId("tournament-screen")).toHaveAttribute("data-layout", c.id);
      await expect(page.getByTestId("screen-outage")).toContainText(words.line);
      for (const [seat, cause] of [["1-1", "cable"], ["1-2", "silent"], ["2-1", "switch"]] as const) {
        await expect(page.getByTestId(`seat-${seat}-rtt`)).toHaveText(words[cause]);
        await expect(page.getByTestId(`seat-${seat}-since`)).toHaveText(lang === "zh-CN" ? /^3[45] 分 \d+ 秒$/ : /^3[45]m \d+s$/);
      }
      await expect(page.getByTestId("team-2-online")).toHaveText(`0/${c.size}`);
      for (const size of [{ width: 1920, height: 1080 }, { width: 390, height: 844 }]) {
        await page.setViewportSize(size);
        await page.waitForTimeout(500);
        expect(await faults(page, size.width < 500), `${c.id}/${c.size} ${size.width}x${size.height}`).toEqual([]);
      }
      await ctx.close();
    }
  });

// Nothing was measured: how many are online is not known, and not 0.
test("event screen: without readings the counts are not 0", async ({ browser }) => {
  const c = CASES[0]!;
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1920, height: 1080 } });
  const page = await ctx.newPage();
  let some = false;
  await mock(page, c, (t) => {
    t.source = some ? "ok" : "no_samples";
    for (const team of t.teams) for (const s of team.seats) if (!some || s.seat > 1) Object.assign(s, { status: "stale", latency_level: "unknown", rtt_ms: null, rtt_mean_ms: null, loss: null });
  });
  await page.goto("/#/event");
  await expect(page.getByTestId("screen-online-count")).toHaveText(new RegExp(`^— / ${c.groups.flat().length * c.size}$`));
  await expect(page.getByTestId("team-1-online")).toHaveText(`—/${c.size}`);
  some = true;
  await page.reload();
  await expect(page.getByTestId("team-1-online")).toHaveText(`1/${c.size}`);
  await ctx.close();
});
