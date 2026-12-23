import { readFileSync } from "node:fs";
import { expect, test } from "@playwright/test";
import { ApiError } from "../src/lib/api";
import { dhcpCooldownUntil, secondsLeft } from "../src/lib/cooldown";
import { oldAddress } from "../src/lib/oldAddress";
import { kioskFailure, kioskRetryDelay, kioskScreen, screenAddress, withoutTokens } from "../src/lib/kiosk";
import { ACCENT, DOWN, INK, STATE, UP } from "../src/lib/palette";
import { screenWorkspace } from "../src/lib/screen";
import { liveSelection } from "../src/lib/select";
import { COL_GAP, layeredPositions, tierOf } from "../src/live/topoLayout";
import { siteTraffic, trafficColumns, worstFirst } from "../src/live/wall";
import { screenScale } from "../src/proto/scale";

// RC.3 visual baseline P2/P3 fixes (Issue #191) on their pure decisions
// (no browser); the views are checked in ux-rc3-views.spec.ts and by the
// visual baseline.

test("UX-15 Kiosk: a refused credential is final, a busy or unreachable server retries with back-off", () => {
  expect(kioskFailure(null)).toBeNull();
  expect(kioskFailure(new ApiError(401, "unauthenticated", undefined, null))).toBe("invalid");
  expect(kioskFailure(new ApiError(403, "forbidden", undefined, null))).toBe("invalid");
  expect(kioskFailure(new ApiError(404, "not_found", undefined, null))).toBe("invalid");
  expect(kioskFailure(new ApiError(429, "rate_limited", undefined, null))).toBe("busy");
  expect(kioskFailure(new ApiError(0, "network", undefined, null))).toBe("offline");
  expect(kioskFailure(new ApiError(503, "unavailable", undefined, null))).toBe("offline");
  expect([0, 1, 2, 3, 4, 9].map(kioskRetryDelay)).toEqual([5_000, 10_000, 20_000, 40_000, 60_000, 60_000]);
});

test("UX-13 fullscreen screen: ?ws wins, else the operator's current Workspace, else the first; nothing while loading", () => {
  const list = [{ id: "blank" }, { id: "demo" }];
  expect(screenWorkspace("x", undefined, undefined, false)).toBe("x");
  expect(screenWorkspace(null, list, "demo", true)).toBe("demo");
  expect(screenWorkspace(null, list, "gone", true)).toBe("blank");
  expect(screenWorkspace(null, list, undefined, true)).toBe("blank");
  expect(screenWorkspace(null, list, "demo", false)).toBeUndefined();
  expect(screenWorkspace(null, undefined, "demo", true)).toBeUndefined();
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
  expect([0, 1, 2, 4, 5, 8, 9, 10, 12].map(trafficColumns)).toEqual([1, 1, 2, 4, 4, 4, 5, 5, 6]);
  const dir = (bps: number) => ({ bps, sample_at: null, validity: "valid", points: null });
  const it = { rx: dir(1), tx: dir(2) };
  expect(siteTraffic("vlan", it)).toEqual({ down: it.tx, up: it.rx });
  expect(siteTraffic("tunnel", it)).toEqual({ down: it.rx, up: it.tx });
});

test("canvas colours are the values of the stylesheet", () => {
  const css = readFileSync("tailwind.config.js", "utf8");
  for (const [state, colour] of Object.entries(STATE)) if (state !== "normal") expect(css, state).toContain(`${state}: "${colour}"`);
  for (const colour of [ACCENT, DOWN, UP, INK.page, INK.raised, INK.line, INK.text, INK.soft, INK.quiet, INK.faint]) expect(css).toContain(`"${colour}"`);
});

test("Screen addresses: short enough to type, and each opens only its own screens", () => {
  expect(screenAddress("/s/482613")).toEqual({ code: "482613", screen: null });
  expect(screenAddress("/s/482613/ping/")).toEqual({ code: "482613", screen: "ping" });
  // Typed as it is read out.
  expect(screenAddress("/s/482-613")).toEqual({ code: "482613", screen: null });
  expect(screenAddress("/s/482613/admin")).toEqual({ code: "482613", screen: null });
  for (const p of ["/", "/s", "/screen/ping", "/tournament-6"]) expect(screenAddress(p)).toBeNull();
  expect(kioskScreen("ping", ["infra", "ping"])).toBe("ping");
  expect(kioskScreen("tournament", ["infra"])).toBe("infra");
  expect(kioskScreen(null, ["infra", "ping"])).toBeNull();
  expect(kioskScreen(null, ["tournament"])).toBe("tournament");
  expect(kioskScreen("ping", undefined)).toBe("tournament");
  expect(withoutTokens("addr-0123456789ab")).toBe("");
  expect(withoutTokens("192.0.2.1")).toBe("192.0.2.1");
});

test("an address of the previous system leads to the page that took its place", () => {
  expect(oldAddress("/")).toBeNull();
  expect(oldAddress("/index.html")).toBeNull();
  for (const p of ["/tournament-64-2layer", "/tournament-6/", "/match-5v5"]) expect(oldAddress(p)).toBe("/#/screen/tournament");
  expect(oldAddress("/infra")).toBe("/#/screen/infra");
  expect(oldAddress("/control")).toBe("/");
});
