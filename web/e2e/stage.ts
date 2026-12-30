import { expect, type Page } from "@playwright/test";
import { LAYOUTS } from "../src/live/layouts";

// The event screen with every seat taken: the stage and the measurements are
// put into the answers of the real service.

export const PERIOD = 2;
// Probed up to 1.8 s apart from each other.
const phase = (team: number, seat: number) => (((team * 7 + seat * 3) % 10) / 10) * PERIOD;
export const LOST = { team: 3, seat: 2 }; // did not answer for a while
export const NEW = { team: 6, seat: 2 }; // plugged in 20 s ago
export const is = (x: { team: number; seat: number }, team: number, seat: number) => x.team === team && x.seat === seat;

type Point = [number, number | null, number | null];
export function points(team: number, seat: number, end: number, windowS: number): Point[] {
  const out: Point[] = [];
  for (let t = Math.floor((end - windowS) / PERIOD) * PERIOD + phase(team, seat); t <= end; t += PERIOD) {
    if (is(NEW, team, seat) && end - t > 20) continue;
    if (is(LOST, team, seat) && end - t > 16 && end - t < 30) out.push([t, null, 1]);
    else out.push([t, seat + 1 + (Math.round(t) % 7) / 10, 0]);
  }
  return out;
}

export const CASES = LAYOUTS.flatMap((l) => (l.teamSizes ?? [l.teamSize]).map((size) => ({ id: l.id, groups: l.groups, size })));

// eslint-disable-next-line @typescript-eslint/no-explicit-any
export type Any = any;

export async function mock(page: Page, c: (typeof CASES)[number], edit?: (tournament: Any) => void) {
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

// Every way a seat is offline: team 1 has a cable out and a phone that does
// not answer, the switch of team 2 is down.
export function offline(tournament: Any, since: string): void {
  for (const team of tournament.teams)
    for (const s of team.seats) {
      const cause = team.team === 2 ? "switch" : team.team === 1 && s.seat === 1 ? "cable" : team.team === 1 && s.seat === 2 ? "silent" : undefined;
      if (cause) Object.assign(s, { status: cause === "silent" ? "offline_expired" : "offline", latency_level: "offline", rtt_ms: null, loss: 1, cause, since });
    }
}

// What does not fit, or lies on something else. In a small window a chart may
// be lower than on the big screen (small). within: the box a screen is drawn
// in when it is not the window.
export function faults(page: Page, { phone = false, small = false, within = "" }: { phone?: boolean; small?: boolean; within?: string }): Promise<string[]> {
  return page.evaluate(
    ({ phone, small, within }) => {
      const out: string[] = [];
      const name = (e: Element) => e.getAttribute("data-testid") ?? e.className;
      const doc = document.documentElement;
      if (doc.scrollWidth > window.innerWidth) out.push(`wider than the window: ${doc.scrollWidth}`);
      const room = within ? document.querySelector(within) : null;
      if (within && !room) return ["nothing drawn"];
      const area = room?.getBoundingClientRect();
      if (!phone && !room && doc.scrollHeight > window.innerHeight) out.push(`higher than the window: ${doc.scrollHeight}`);
      const cards = [...(room ?? document).querySelectorAll("section[data-team]")];
      if (!cards.length) out.push("no teams");
      const boxes = cards.map((e) => e.getBoundingClientRect());
      cards.forEach((card, i) => {
        const box = card.getBoundingClientRect();
        if (area && (box.bottom > area.bottom + 1 || box.right > area.right + 1)) out.push(`${name(card)}: outside the preview by ${Math.round(Math.max(box.bottom - area.bottom, box.right - area.right))}`);
        for (const b of boxes.slice(i + 1)) if (box.left < b.right - 1 && b.left < box.right - 1 && box.top < b.bottom - 1 && b.top < box.bottom - 1) out.push(`${name(card)}: over another team`);
        const rows = [...card.querySelectorAll("li")].map((e) => e.getBoundingClientRect());
        const charts = [...card.querySelectorAll("canvas")].map((e) => e.getBoundingClientRect());
        const over = Math.round(Math.max(...[...rows, ...charts].map((r) => Math.max(r.bottom - box.bottom, r.right - box.right))));
        if (over > 1) out.push(`${name(card)}: outside its card by ${over}`);
        for (const r of charts) if (!small && (r.height < 60 || r.width < 150)) out.push(`${name(card)}: chart ${Math.round(r.width)}x${Math.round(r.height)}`);
        rows.forEach((r, n) => {
          const next = rows[n + 1];
          if (next && next.top < r.bottom - 1) out.push(`${name(card)}: rows over each other by ${Math.round(r.bottom - next.top)}`);
        });
        // Rows and charts one below the other.
        const texts = [...card.querySelectorAll("li > div:first-child")].map((e) => e.getBoundingClientRect());
        for (const a of texts) for (const r of charts) if (a.top < r.bottom - 1 && r.top < a.bottom - 1) out.push(`${name(card)}: chart over a seat`);
      });
      const kinds = ["-name", "-online", "-ip", "-rtt", "-avg", "-loss", "-since"].map((k) => `section[data-team] [data-testid$=${k}]`).join(",");
      for (const e of (room ?? document).querySelectorAll<HTMLElement>(kinds))
        if (e.scrollWidth > e.clientWidth + 1 || e.offsetHeight > 1.9 * parseFloat(getComputedStyle(e).fontSize) || e.getBoundingClientRect().right > (e.closest("section")?.getBoundingClientRect().right ?? 0) + 1) out.push(`cut or wrapped: ${name(e)} ${e.textContent}`);
      return [...new Set(out)].slice(0, 12);
    },
    { phone, small, within },
  );
}
