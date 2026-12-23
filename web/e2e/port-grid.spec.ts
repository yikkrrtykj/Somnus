import { readFileSync } from "node:fs";
import { expect, test } from "@playwright/test";
import { AP_GROUP } from "../src/live/infra";
import { portGroups, portSpeed, slowPort } from "../src/live/portGrid";
import type { InspectorPort } from "../src/live/topology";
import { secretAgain } from "../src/pages/configModel";
import type { Obj } from "../src/pages/json";

// Pure rules, no browser.

const port = (name: string, kind = "physical", bps?: number, status = "up"): InspectorPort =>
  ({ id: name, name, kind, state: "present", operational: { status, reason: "" }, live: bps ? { status, capacity_bps: bps, in_bps: null, out_bps: null } : undefined }) as unknown as InspectorPort;

test("the ports of a switch stand as on its front: odd over even, one block per member, the rest apart", () => {
  const ports = [...Array.from({ length: 48 }, (_, i) => port(`GigabitEthernet1/0/${i + 1}`)), port("TenGigabitEthernet1/1/1"), port("GigabitEthernet2/0/1"), port("Vlan10", "logical"), port("Port-channel1", "lag")];
  const g = portGroups(ports);
  expect(g.members.map((m) => m.member)).toEqual([1, 2]);
  const [first, uplink] = g.members[0]!.banks;
  expect(first!.title).toBe("Gi 1/0");
  expect(first!.rows.map((r) => r.slice(0, 3).map((c) => c.number))).toEqual([[1, 3, 5], [2, 4, 6]]);
  expect(uplink!.title).toBe("Te 1/1");
  expect(g.other.map((p) => p.name)).toEqual(["Port-channel1", "Vlan10"]);
});

test("a port with a link says what it runs at, or what it is made for; one without a link has no speed", () => {
  expect(portSpeed(port("GigabitEthernet1/0/1", "physical", 100e6))).toBe(100e6);
  expect(slowPort(port("GigabitEthernet1/0/1", "physical", 100e6))).toBe(true);
  expect(slowPort(port("FastEthernet0/1", "physical", 100e6))).toBe(false);
  expect(portSpeed(port("FastEthernet0/1"))).toBe(100e6);
  expect(portSpeed(port("GigabitEthernet1/0/1"))).toBe(1e9);
  expect(portSpeed(port("ethernet0/1"))).toBeUndefined();
  // Cisco reports 10M for a gigabit port with nothing in it.
  expect(portSpeed(port("GigabitEthernet1/0/2", "physical", 10e6, "down"))).toBeUndefined();
  expect(portSpeed(port("GigabitEthernet1/0/2", "physical", undefined, "down"))).toBeUndefined();
});

test("a password that has to be typed again is named with its device, and what changed", () => {
  const w = (k: string, v?: Record<string, unknown>) => (v ? `${k} ${Object.values(v).join(" / ")}` : k);
  const body: Obj = { diagnostics: { dhcp: { kind: "cisco_ssh", address: "192.0.2.1" } } };
  expect(secretAgain(body, "/diagnostics/dhcp/password", "address", w)).toEqual({ page: "switches", id: "dhcp.password", text: "secretAgain sec.dhcp 192.0.2.1 / field.password / field.address" });
  expect(secretAgain(body, "/somewhere/else", "address", w)).toBeUndefined();
});

test("the access points of the wireless page are those of the Ping page", () => {
  const server = readFileSync(new URL("../../internal/ping/catalog.go", import.meta.url), "utf8");
  expect(/GroupAP\s*=\s*"([^"]+)"/.exec(server)?.[1]).toBe(AP_GROUP);
});
