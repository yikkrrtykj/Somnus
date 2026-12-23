import { expect, test } from "@playwright/test";
import { MAP_LIMIT, activeLease, addressBlocks, addressState, comparePools, sameScope, summaryUnknown } from "../src/live/dhcpMap";

const ALL = { leases: true, excluded: true, conflicts: true, arp: true };
import type { DHCPPool } from "../src/live/diagnostics";

// RC.4 C1 (V1 parity): the pool directory order and the IP address map.
// Pure rules, no browser.

const pool = (name: string, range: string): DHCPPool => ({ name, range, total: 0, leased: 0, excluded: 0, available: 0, utilization: 0, level: "good", excluded_addresses: [], conflicts: [] });

test("pools sort by first address, then name; a pool without a range last", () => {
  const ps = [pool("b", "10.0.2.10 - 10.0.2.20"), pool("none", ""), pool("a", "10.0.1.10 - 10.0.1.20"), pool("c", "10.0.10.1 - 10.0.10.9")];
  expect([...ps].sort(comparePools).map((p) => p.name)).toEqual(["a", "b", "c", "none"]);
});

test("address map: one cell per address, grouped by /24; too large a range is not expanded", () => {
  const b = addressBlocks("10.0.1.250 - 10.0.2.3")!;
  expect(b.map((x) => [x.prefix, x.ips.length])).toEqual([
    ["10.0.1", 6],
    ["10.0.2", 4],
  ]);
  expect(addressBlocks(`10.0.0.0 - 10.0.${MAP_LIMIT / 256}.0`)).toBeNull();
  expect(addressBlocks("")).toBeNull();
});

test("address states: conflict over exclusion over lease over ARP; ARP alone is never a lease", () => {
  const s = { conflicts: new Set(["10.0.0.5"]), excluded: new Set(["10.0.0.1", "10.0.0.2", "10.0.0.5"]), leased: new Set(["10.0.0.2", "10.0.0.10"]), arp: new Set(["10.0.0.1", "10.0.0.11"]), known: ALL };
  expect(addressState("10.0.0.5", s)).toBe("conflict");
  expect(addressState("10.0.0.1", s)).toBe("reserved-used"); // excluded, seen by ARP
  expect(addressState("10.0.0.2", s)).toBe("reserved-used"); // excluded, leased
  expect(addressState("10.0.0.3", { ...s, excluded: new Set(["10.0.0.3"]) })).toBe("excluded");
  expect(addressState("10.0.0.10", s)).toBe("used");
  expect(addressState("10.0.0.11", s)).toBe("arp");
  expect(addressState("10.0.0.12", s)).toBe("pool");
  // Negative control: an excluded address is never shown as leased.
  expect(addressState("10.0.0.2", s)).not.toBe("used");
});

// RC.4 R02: an address is free only when everything was read.
test("unknown: unread leases, exclusions, conflicts or ARP never show free", () => {
  const base = { conflicts: new Set<string>(), excluded: new Set<string>(), leased: new Set<string>(), arp: new Set<string>() };
  expect(addressState("10.0.0.9", { ...base, known: ALL })).toBe("pool"); // control
  for (const k of ["leases", "excluded", "conflicts", "arp"] as const) {
    expect(addressState("10.0.0.9", { ...base, known: { ...ALL, [k]: false } })).toBe("unknown");
  }
  // positive evidence still shows while something else is unknown
  expect(addressState("10.0.0.9", { ...base, leased: new Set(["10.0.0.9"]), known: { ...ALL, arp: false } })).toBe("used");
  // an inactive (expired / selecting) lease is not a lease and not free
  expect(addressState("10.0.0.9", { ...base, inactive: new Set(["10.0.0.9"]), known: ALL })).toBe("inactive");
  expect(activeLease("Active")).toBe(true);
  expect(activeLease(undefined)).toBe(true);
  expect(activeLease("Selecting")).toBe(false);
  expect(activeLease("Expired")).toBe(false);
});

test("summary unknown and read scope", () => {
  expect(summaryUnknown(["available"], "available")).toBe(true);
  expect(summaryUnknown(undefined, "available")).toBe(false);
  expect(sameScope("b-3", "b-3")).toBe(true);
  expect(sameScope("b-3", "b-4")).toBe(false); // leases of an earlier configuration
  expect(sameScope(undefined, "b-3")).toBe(false);
});
