import { readFileSync } from "node:fs";
import { expect, test } from "@playwright/test";
import { ApiError } from "../src/lib/api";
import { dhcpCooldownUntil, secondsLeft } from "../src/lib/cooldown";
import { ACCENT, DOWN, INK, STATE, UP } from "../src/lib/palette";
import { movedTo, screenAt, screenHref, screenWorkspace } from "../src/lib/screen";
import { liveSelection } from "../src/lib/select";
import { bare, dash } from "../src/live/infra";
import { COL_GAP, layeredPositions, tierOf } from "../src/live/topoLayout";
import { siteTraffic, slowestFirst, trafficRows, wallRoom, worstFirst } from "../src/live/wall";
import { screenScale } from "../src/proto/scale";

// RC.3 visual baseline P2/P3 fixes (Issue #191) on their pure decisions
// (no browser); the views are checked in ux-rc3-views.spec.ts and by the
// visual baseline.

test("UX-13 big screen: ?ws wins, else the one it shows, else the one this browser watched last, else the first; nothing while loading", () => {
  const list = [{ id: "blank" }, { id: "demo" }];
  expect(screenWorkspace("x", undefined, undefined, null)).toBe("x");
  expect(screenWorkspace(null, list, undefined, "demo")).toBe("demo");
  expect(screenWorkspace(null, list, "blank", "demo")).toBe("blank");
  expect(screenWorkspace(null, list, "gone", null)).toBe("blank");
  expect(screenWorkspace(null, undefined, undefined, "demo")).toBeUndefined();
  // The server is away for a moment: what is shown stays.
  expect(screenWorkspace(null, undefined, "demo", null)).toBe("demo");
  expect(screenWorkspace(null, [], undefined, "demo")).toBeUndefined();
});

test("UX-14 Ping compare: keys that no longer exist neither count toward the limit nor disable the cards", () => {
  const have = ["a", "b", "c", "d", "e"];
  expect(liveSelection("x,y,z,w", have, 4)).toEqual({ selected: [], dropped: 4 });
  expect(liveSelection("x,a,y,b", have, 4)).toEqual({ selected: ["a", "b"], dropped: 2 });
  expect(liveSelection("a,b,c,d,e", have, 4)).toEqual({ selected: ["a", "b", "c", "d"], dropped: 0 });
  expect(liveSelection("a,a,,b", have, 4)).toEqual({ selected: ["a", "b"], dropped: 0 });
  expect(liveSelection(null, have, 4)).toEqual({ selected: [], dropped: 0 });
});

test("UX-10 DHCP cooldown: from a 429 or a cached rate-limited view, counted from when it arrived", () => {
  const e429 = new ApiError(429, "rate_limited", "dhcp_rate_limited", null, { retry_after_seconds: 24 });
  expect(dhcpCooldownUntil(e429, 1_000, undefined, 0)).toBe(25_000);
  expect(dhcpCooldownUntil(new ApiError(429, "rate_limited", undefined, null), 0, undefined, 0)).toBe(30_000);
  expect(dhcpCooldownUntil(new ApiError(503, "unavailable", undefined, null), 0, undefined, 0)).toBeNull();
  expect(dhcpCooldownUntil(null, 0, { rate_limited: true, retry_after_seconds: 10 }, 5_000)).toBe(15_000);
  expect(dhcpCooldownUntil(null, 0, { rate_limited: false }, 5_000)).toBeNull();
  expect(dhcpCooldownUntil(e429, 1_000, { rate_limited: true, retry_after_seconds: 40 }, 0)).toBe(40_000);
  expect(secondsLeft(25_000, 1_500)).toBe(24);
  expect(secondsLeft(25_000, 30_000)).toBe(0);
  expect(secondsLeft(null, 0)).toBe(0);
});

test("UX-11 topology: rows by network role, linked devices between rows, unlinked devices in their own last row", () => {
  const n = (id: string, kind: string, role: string) => ({ id, kind, role, name: id });
  const nodes = [n("edge-x", "router", "other"), n("fw-a", "firewall", "firewall"), n("core-1", "switch", "core"), n("stage-a", "switch", "stage"), n("stage-b", "switch", "stage"), n("lonely", "switch", "access")];
  const e = (a: string, b: string) => ({ a: { device_id: a }, b: { device_id: b } });
  const pos = layeredPositions(nodes, [e("edge-x", "fw-a"), e("fw-a", "core-1"), e("core-1", "stage-a"), e("core-1", "stage-b")]);
  const y = (id: string) => pos.get(id)?.y ?? NaN;
  expect(y("edge-x")).toBeLessThan(y("fw-a"));
  expect(y("fw-a")).toBeLessThan(y("core-1"));
  expect(y("core-1")).toBeLessThan(y("stage-a"));
  expect(y("stage-a")).toBe(y("stage-b"));
  // The device without a link is not on any linked row.
  expect(y("lonely")).toBeGreaterThan(y("stage-a"));
  // A row is centred and spaced.
  expect(Math.abs((pos.get("stage-a")?.x ?? 0) - (pos.get("stage-b")?.x ?? 0))).toBe(COL_GAP);
  expect(pos.get("core-1")?.x).toBe(0);
  // Deterministic.
  expect([...layeredPositions(nodes, [e("core-1", "stage-a")]).entries()]).toEqual([...layeredPositions(nodes, [e("core-1", "stage-a")]).entries()]);
  expect(tierOf({ kind: "server", role: "server" })).toBeGreaterThan(tierOf({ kind: "switch", role: "access" }));
});

test("fullscreen infra / Ping scale: 1 up to 1080p, grows with the display, bounded", () => {
  expect(screenScale(390, 844)).toBe(1);
  expect(screenScale(1920, 1080)).toBe(1);
  expect(screenScale(2560, 1440)).toBe(1.33);
  expect(screenScale(3840, 2160)).toBe(2);
  expect(screenScale(7680, 4320)).toBe(2.5);
  expect(screenScale(3840, 1080)).toBe(1);
});

test("infrastructure screen: down first, then slow, without data, normal with a finding; VLAN directions are the clients'", () => {
  const row = (id: string, state: "normal" | "degraded" | "critical" | "unknown", note?: string) => ({ id, state, note });
  expect(worstFirst([row("a", "normal"), row("b", "unknown"), row("c", "degraded"), row("d", "critical"), row("e", "normal", "CPU 95%"), row("f", "critical")]).map((r) => r.id)).toEqual(["d", "f", "c", "b", "e", "a"]);
  // A gateway that never answered a ping is no fault: it stands last.
  expect(worstFirst([{ ...row("a", "unknown"), noPing: true }, row("b", "normal")]).map((r) => r.id)).toEqual(["b", "a"]);
  const dir = (bps: number) => ({ bps, sample_at: null, validity: "valid", points: null });
  const it = { rx: dir(1), tx: dir(2) };
  expect(siteTraffic("vlan", it)).toEqual({ down: it.tx, up: it.rx });
  expect(siteTraffic("tunnel", it)).toEqual({ down: it.rx, up: it.tx });
});

test("infrastructure screen: the way out by latency, down on top, no reading below, never answering last", () => {
  const row = (key: string, median: number | null, state: "normal" | "degraded" | "critical" | "unknown" = "normal", noPing = false) => ({ key, median, state, noPing });
  const keys = (rows: ReturnType<typeof row>[], prev?: string[]) => slowestFirst(rows, prev).map((r) => r.key).join(" ");
  const rows = [row("fw", 0.4), row("wan-a", 0.6), row("gw-a", 3.1), row("dns", 8.2), row("wan-b", null, "unknown", true), row("gw-b", 61, "degraded")];
  expect(keys(rows)).toBe("gw-b dns gw-a wan-a fw wan-b");
  expect(keys([...rows, row("fw-2", null, "critical"), row("fw-1", null, "unknown")])).toBe("fw-2 gw-b dns gw-a wan-a fw fw-1 wan-b");
  // About as fast: they stay as they stood. Clearly slower: it moves up.
  const pair = (a: number, b: number) => [row("a", a), row("b", b)];
  expect(keys(pair(2.0, 2.1), ["a", "b"])).toBe("a b");
  expect(keys(pair(2.0, 2.1), ["b", "a"])).toBe("b a");
  expect(keys(pair(2.0, 2.3), ["a", "b"])).toBe("b a");
  // A new one takes its place at once.
  expect(keys([...pair(2.0, 2.1), row("c", 2.05)], ["a", "b"])).toBe("b c a");
});

test("infrastructure screen: about half for the traffic, the rest for the lists", () => {
  // Nine switches, two Internet lines and 5, 8, 13, 15, 20 VLANs.
  const of = (vlans: number) => {
    const { rows, curves } = trafficRows(2, vlans);
    const { chart, row, room } = wallRoom(rows.length, curves, 10, true);
    expect(room).toBeGreaterThanOrEqual(10);
    return [Math.round(((rows.length * 58 + (rows.length - 1) * 8 + curves * chart) / 1080) * 100), row];
  };
  expect([5, 8, 13, 15, 20].map(of)).toEqual([[47, 42], [47, 42], [51, 38], [51, 38], [56, 32]]);
});

test("canvas colours are the values of the stylesheet", () => {
  const css = readFileSync("tailwind.config.js", "utf8");
  for (const [state, colour] of Object.entries(STATE)) if (state !== "normal") expect(css, state).toContain(`${state}: "${colour}"`);
  for (const colour of [ACCENT, DOWN, UP, INK.page, INK.raised, INK.line, INK.text, INK.soft, INK.quiet, INK.faint]) expect(css).toContain(`"${colour}"`);
});

test("big screens have fixed addresses, short enough to type", () => {
  expect(screenAt("/event")).toBe("event");
  expect(screenAt("/Infra/")).toBe("infra");
  expect(screenAt("/ping")).toBe("ping");
  for (const p of ["/", "/s/482613", "/events", "/ping/x"]) expect(screenAt(p)).toBeNull();
  // The event is named only where there is more than one.
  expect(screenHref("ping", "demo", 1)).toBe("/ping");
  expect(screenHref("ping", "a b", 2)).toBe("/ping?ws=a%20b");
});

test("addresses handed out before lead to what took their place", () => {
  for (const p of ["/", "/index.html", "/event", "/infra", "/ping/"]) expect(movedTo(p, ""), p).toBeNull();
  expect(movedTo("/", "#/admin?mod=event")).toBeNull();
  for (const p of ["/tournament-64-2layer", "/tournament-6/", "/match-5v5"]) expect(movedTo(p, "")).toBe("/event");
  expect(movedTo("/control", "")).toBe("/#/admin");
  expect(movedTo("/dhcp", "")).toBe("/#/diag?tool=dhcp");
  // The login-free links and their 6 digits.
  expect(movedTo("/s/482613", "")).toBe("/event");
  expect(movedTo("/s/482613/ping/", "")).toBe("/ping");
  expect(movedTo("/s/482613/tournament", "")).toBe("/event");
  expect(movedTo("/", "#kiosk=abc")).toBe("/event");
  // The screens inside the console.
  expect(movedTo("/", "#/screen/tournament?ws=demo&lang=en-US")).toBe("/event?ws=demo&lang=en-US");
  expect(movedTo("/", "#/screen/infra")).toBe("/infra");
});

test("what the reader may not see is shown as absent, never as its token", () => {
  expect(dash("addr-0123456789ab")).toBe("—");
  expect(dash("mac-0123456789ab")).toBe("—");
  expect(dash("addr-mac-0123456789ab")).toBe("—");
  expect(dash("192.0.2.1")).toBe("192.0.2.1");
  expect(dash(null)).toBe("—");
  expect(bare("DNS addr-0123456789ab")).toBe("DNS");
  expect(bare("addr-0123456789ab")).toBe("");
  expect(bare("telcom-100M")).toBe("telcom-100M");
});

test("infrastructure screen: traffic rows are full and even for any number of VLANs, the lists keep their room", () => {
  const at = (lines: number, vlans: number) => trafficRows(lines, vlans).rows;
  // Two Internet lines and so many VLANs.
  expect([0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 12, 16, 20].map((v) => at(2, v))).toEqual([[2], [3], [2, 2], [2, 3], [3, 3], [3, 4], [4, 4], [4, 5], [5, 5], [3, 4, 4], [4, 4, 4], [4, 5, 5], [6, 6, 6], [5, 5, 6, 6]]);
  // The lines stay in one row: three lines and two VLANs are three and two.
  expect(at(3, 2)).toEqual([3, 2]);
  // More than twenty-four: the lines on top with their curves, the VLANs without.
  expect(trafficRows(2, 23)).toEqual({ rows: [2, 5, 6, 6, 6], curves: 1 });
  for (let lines = 0; lines <= 6; lines++)
    for (let vlans = 0; vlans <= 32; vlans++) {
      const { rows, curves } = trafficRows(lines, vlans);
      const n = lines + vlans;
      expect(rows.reduce((a, b) => a + b, 0)).toBe(n);
      expect(Math.max(0, ...rows)).toBeLessThanOrEqual(6);
      const same = n > 24 ? rows.slice(curves) : rows;
      if (same.length) expect(Math.max(...same) - Math.min(...same)).toBeLessThanOrEqual(1);
      if (n && lines) expect(rows[0]).toBeGreaterThanOrEqual(Math.min(lines, n > 24 ? 6 : 3));
      // Thirteen switches, or as many rows on the way out.
      for (const console of [false, true]) {
        const { chart, room, row } = wallRoom(rows.length, curves, 14, console);
        if (n <= 18) expect(room).toBeGreaterThanOrEqual(14);
        if (curves) expect(chart).toBeGreaterThanOrEqual(50);
        expect(row).toBeGreaterThanOrEqual(29);
      }
    }
});
