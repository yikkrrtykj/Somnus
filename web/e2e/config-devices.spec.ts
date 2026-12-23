import { expect, test } from "@playwright/test";
import { badEntries, communityState, follow, lineRows, listedSwitches, moreFirewalls, serverRows, setFirewallVIP, setLineRows, setLineSearch, setMoreFirewalls, setServerRows, setSwitches, splitAddresses, switchEntries, withCommunity } from "../src/pages/devices";
import type { Obj } from "../src/pages/json";

// A device is filled in once on its page. Pure rules, no browser.

type Any = Record<string, any>; // eslint-disable-line @typescript-eslint/no-explicit-any
const clone = (o: unknown) => JSON.parse(JSON.stringify(o)) as Any;

// What a V1 import writes: every device in every list.
const imported: Obj = {
  collection: {
    allowed_cidrs: ["10.0.0.0/24", "192.168.9.1/32"],
    credentials: { "v1-snmp": { version: "2c", community_env: "X" } },
    targets: [
      { address: "10.0.0.1", kind: "switch", role: "core", credential: "v1-snmp", capabilities: ["ifmib", "fdb", "arp"] },
      { address: "10.0.0.31", kind: "switch", role: "stage", credential: "v1-snmp", capabilities: ["ifmib"] },
      { address: "192.168.9.1", kind: "firewall", role: "firewall", credential: "v1-snmp", capabilities: ["ifmib", "wan"] },
    ],
    discovery: { ranges: ["10.0.0.10-40"], credential: "v1-snmp" },
  },
  infra: {
    isp: { auto_discovery: true, discovery_targets: ["192.168.9.1"], wan_keywords: [], lines: [{ name: "ISP-A", gateway: "203.0.113.1" }] },
    firewall: { name: "FW", vip: "192.168.9.1", ha_mode: "active_standby", units: [{ name: "FW-1", address: "192.168.9.2" }, { name: "FW-2", address: "192.168.9.3" }] },
    gateways: [
      { name: "Core", kind: "core", address: "10.0.0.1" },
      { name: "Stage-1", kind: "stage", address: "10.0.0.31" },
      { name: "GS-1", kind: "server", address: "198.51.100.10" },
      { name: "ISP-A", kind: "isp_gateway", address: "203.0.113.1" },
      { name: "FW", kind: "firewall_vip", address: "192.168.9.1" },
      { name: "Relay", kind: "remote", address: "198.51.100.77" },
    ],
    resources: [],
  },
  monitor: {
    targets: [
      { job: "infra-core-ping", address: "10.0.0.1", name: "Core" },
      { job: "infra-dist-ping", address: "10.0.0.31", name: "Stage-1" },
      { job: "infra-srv-ping", address: "198.51.100.10", name: "GS-1" },
      { job: "infra-srv-ping", address: "10.0.0.200", name: "NAS" },
      { job: "infra-isp-ping", address: "203.0.113.1", name: "ISP-A" },
      { job: "infra-fw-ping", address: "192.168.9.1", name: "FW" },
      { job: "infra-fw-ping", address: "192.168.9.2", name: "FW-1" },
    ],
    custom: {},
  },
};

test("a box takes any separator and either hyphen; what is no address is named", () => {
  expect(splitAddresses("10.0.0.1，10.0.0.2、10.0.0.3\n10.0.0.31 - 34 10.0.0.0/24, 10.0.0.1")).toEqual(["10.0.0.1", "10.0.0.2", "10.0.0.3", "10.0.0.31-34", "10.0.0.0/24"]);
  expect(splitAddresses("10.0.0.31－34；")).toEqual(["10.0.0.31-34"]);
  expect(badEntries("stage", ["10.0.0.31-34", "10.0.0.1", "10.0.0.0/24", "10.0.0", "10.0.0.40-30", "10.0.0.300", "sw1", "10.0.0.1/33"])).toEqual(["10.0.0", "10.0.0.40-30", "10.0.0.300", "sw1", "10.0.0.1/33"]);
  expect(badEntries("core", ["10.0.0.1", "10.0.0.1-99"])).toEqual(["10.0.0.1-99"]);
});

test("switches from nothing: one box each writes a draft the server can load", () => {
  let b: Obj = setSwitches({ basics: { event_name: "Cup" } }, "core", ["10.0.0.1-2"]);
  b = setSwitches(b, "stage", ["10.0.0.31-34"]);
  b = setSwitches(b, "access", ["10.0.0.11", "10.0.1.0/24"]);
  const c = clone(b);
  expect(c.collection.targets.map((t: Any) => `${t.role} ${t.address} ${t.credential}`)).toEqual(["core 10.0.0.1 v1-snmp", "core 10.0.0.2 v1-snmp", "access 10.0.0.11 v1-snmp"]);
  expect(c.collection.targets[0].capabilities.includes("arp")).toBe(true);
  expect(c.collection.targets[2].capabilities.includes("arp")).toBe(false);
  expect(c.collection.discovery).toEqual({ ranges: ["10.0.1.0/24"], stage_ranges: ["10.0.0.31-34"], credential: "v1-snmp" });
  expect(c.collection.allowed_cidrs).toEqual(["10.0.0.1/32", "10.0.0.2/32", "10.0.0.11/32"]);
  expect(Object.keys(c.collection.credentials)).toEqual(["v1-snmp"]);
  // Without these sections the switches would not be pinged or drawn.
  expect(c.infra.gateways).toEqual([]);
  expect(c.monitor.targets).toEqual([]);
  expect(c.monitor.topology).toEqual({ enabled: true });
  expect(switchEntries(b, "stage")).toEqual(["10.0.0.31-34"]);
  // Emptied again: no search, no address left behind.
  b = setSwitches(setSwitches(setSwitches(b, "stage", []), "access", []), "core", []);
  expect(clone(b).collection).toEqual({ allowed_cidrs: [], credentials: c.collection.credentials, targets: [] });
});

test("an imported configuration: shown once, unchanged until edited, removed everywhere", () => {
  expect(switchEntries(imported, "core")).toEqual(["10.0.0.1"]);
  expect(switchEntries(imported, "stage")).toEqual(["10.0.0.31"]);
  expect(switchEntries(imported, "access")).toEqual(["10.0.0.10-40"]);
  // Typing the same again changes no device.
  const same = clone(setSwitches(imported, "stage", ["10.0.0.31"]));
  expect(same.collection).toEqual(clone(imported.collection));
  expect(same.infra.gateways).toEqual(clone(imported).infra.gateways);
  expect(same.monitor.targets).toEqual(clone(imported).monitor.targets);
  // Removed from its box: also from the older lists, or it would go on
  // being pinged and alerted.
  const gone = setSwitches(imported, "stage", ["10.0.0.32"]);
  expect(JSON.stringify(gone).includes('"10.0.0.31"')).toBe(false);
  expect(switchEntries(gone, "stage")).toEqual(["10.0.0.32"]);
  // Typed into another box: it moves.
  const moved = setSwitches(imported, "access", ["10.0.0.31", "10.0.0.10-40"]);
  expect(switchEntries(moved, "stage")).toEqual([]);
  expect(clone(moved).infra.gateways.find((g: Any) => g.address === "10.0.0.31").kind).toBe("distribution");
  // A range of the stage's, said the older way.
  const older = clone(imported);
  older.collection.discovery.role = "stage";
  expect(switchEntries(older, "stage")).toEqual(["10.0.0.31", "10.0.0.10-40"]);
  const split = clone(setSwitches(older, "access", ["10.0.2.0/24"]));
  expect(split.collection.discovery).toEqual({ ranges: ["10.0.2.0/24"], stage_ranges: ["10.0.0.10-40"], credential: "v1-snmp" });
});

test("servers: one list in screen order, one written only for Ping is in it, removed from both lists", () => {
  const rows = serverRows(imported);
  expect(rows.map((r) => `${r.name} ${r.address}`)).toEqual(["GS-1 198.51.100.10", "NAS 10.0.0.200"]);
  // The other devices are not touched, and nothing is pinged twice.
  const servers = (b: Any) => [b.infra.gateways.filter((g: Any) => g.kind === "server"), b.monitor.targets.filter((p: Any) => p.job === "infra-srv-ping")].map((l) => l.map((x: Any) => x.address));
  const swapped = clone(setServerRows(imported, [rows[1]!, rows[0]!, { name: "GS-2", address: "198.51.100.11" }]));
  expect(servers(swapped)).toEqual([["10.0.0.200", "198.51.100.10", "198.51.100.11"], ["10.0.0.200", "198.51.100.10"]]);
  expect(swapped.infra.gateways.length).toBe(8);
  expect(swapped.monitor.targets.length).toBe(7);
  // Another address: the entry under the old one goes.
  expect(servers(clone(setServerRows(imported, [{ ...rows[0]!, address: "198.51.100.12" }])))).toEqual([["198.51.100.12"], []]);
  expect(servers(clone(setServerRows(imported, [])))).toEqual([[], []]);
});

test("firewall and lines: the address is typed once, entries under the old one go", () => {
  const b = clone(setFirewallVIP(imported, "192.168.9.10"));
  expect(b.collection.targets.filter((t: Any) => t.kind === "firewall").map((t: Any) => t.address)).toEqual(["192.168.9.10"]);
  expect(b.collection.allowed_cidrs).toEqual(["10.0.0.0/24", "192.168.9.10/32"]);
  expect(b.infra.isp.discovery_targets).toEqual(["192.168.9.10"]);
  expect(JSON.stringify(b).includes('"192.168.9.1"')).toBe(false);
  // Typed key by key into an empty draft, one device comes out.
  let typed: Obj = { infra: { firewall: { name: "", vip: "", ha_mode: "none", units: [] } } };
  const vip = "10.0.0.254";
  for (let i = 1; i <= vip.length; i++) typed = setFirewallVIP(typed, vip.slice(0, i));
  expect(clone(typed).collection.targets.map((t: Any) => t.address)).toEqual([vip]);
  expect(clone(typed).collection.allowed_cidrs).toEqual([`${vip}/32`]);
  // A renamed line is derived again with its new name.
  const renamed = clone(imported);
  renamed.infra.isp.lines[0].name = "ISP-B";
  const after = clone(follow(imported, renamed));
  expect(after.infra.gateways.some((g: Any) => g.kind === "isp_gateway")).toBe(false);
  expect(after.monitor.targets.some((p: Any) => p.job === "infra-isp-ping")).toBe(false);
  expect(after.monitor.targets.length).toBe(6);
  expect([...listedSwitches(imported).keys()]).toEqual(["10.0.0.1", "10.0.0.31"]);
});

test("SNMP community: one for the switches, the firewall follows it until it gets its own", () => {
  const word = { $secret: { value: "word" } };
  expect(communityState(imported, "switch")).toBe("env");
  expect(communityState(imported, "firewall")).toBe("same");
  const one = clone(withCommunity(imported, "switch", "word"));
  // The environment named before stays as the fallback.
  expect(one.collection.credentials).toEqual({ "v1-snmp": { version: "2c", community_env: "X", community: word } });
  expect(one.collection.targets).toEqual((imported.collection as Any).targets);
  expect(communityState(one, "switch")).toBe("set");
  expect(communityState(one, "firewall")).toBe("same");
  const two = clone(withCommunity(one, "firewall", "wall"));
  expect(two.collection.credentials["v1-snmp-firewall"]).toEqual({ version: "2c", community: { $secret: { value: "wall" } } });
  expect(two.collection.targets.map((t: Any) => t.credential)).toEqual(["v1-snmp", "v1-snmp", "v1-snmp-firewall"]);
  expect(two.collection.discovery.credential).toBe("v1-snmp");
  expect(communityState(two, "firewall")).toBe("set");
  // Typed again: the same place.
  expect(Object.keys(clone(withCommunity(two, "firewall", "new")).collection.credentials)).toEqual(["v1-snmp", "v1-snmp-firewall"]);
  // Members without a shared address: what was typed is still the firewall's.
  const members = withCommunity(setSwitches({ infra: { firewall: { name: "FW", vip: "", ha_mode: "active_standby", units: [{ name: "a", address: "10.0.0.2" }] } } }, "core", ["10.0.0.1"]), "firewall", "wall");
  expect(communityState(members, "firewall")).toBe("set");
  expect(communityState(members, "switch")).toBe("unset");
  // A firewall first, with its own: no other community is asked for, and
  // switches added later get theirs.
  const wall = clone(withCommunity(setFirewallVIP({ infra: { firewall: { name: "FW", vip: "", ha_mode: "none", units: [] } } }, "10.0.0.254"), "firewall", "wall"));
  expect(Object.keys(wall.collection.credentials)).toEqual(["v1-snmp-firewall"]);
  const later = clone(setSwitches(wall, "core", ["10.0.0.1"]));
  expect(later.collection.targets.map((t: Any) => t.credential)).toEqual(["v1-snmp-firewall", "v1-snmp"]);
  expect(Object.keys(later.collection.credentials)).toEqual(["v1-snmp-firewall", "v1-snmp"]);
  expect(communityState(later, "switch")).toBe("unset");
  // Before any switch: the ones added later are read with it.
  const first = clone(setSwitches(withCommunity({}, "switch", "word"), "core", ["10.0.0.1"]));
  expect(first.collection.targets[0].credential).toBe("v1-snmp");
  expect(first.collection.credentials).toEqual({ "v1-snmp": { version: "2c", community: word } });
  expect(communityState(setSwitches({}, "core", ["10.0.0.1"]), "switch")).toBe("unset");
});

test("ISP lines from nothing: a name and its bandwidth in one row, found on the firewall", () => {
  let b: Obj = { infra: { firewall: { name: "FW", vip: "", ha_mode: "none", units: [] } } };
  // Either page first.
  b = setLineRows(b, [{ name: "eth0", down_mbps: 500, up_mbps: 100 }]);
  const vip = "10.0.0.254";
  for (let i = 1; i <= vip.length; i++) b = setFirewallVIP(b, vip.slice(0, i));
  const isp = () => clone(b).infra.isp;
  // The server loads exactly this (internal/app/isplines_test.go).
  expect(isp()).toEqual({ auto_discovery: true, discovery_targets: [vip], lines: [{ name: "eth0" }], capacity: [{ isp: "eth0", down_mbps: 500, up_mbps: 100, source: "contract" }] });
  expect(clone(b).collection.targets[0].capabilities).toContain("wan");
  // A second line typed key by key, through the name of the first.
  for (const name of ["e", "eth0", "eth0b"]) b = setLineRows(b, [lineRows(b)[0]!, { ...(lineRows(b)[1] ?? {}), name, up_mbps: 20 }]);
  expect(lineRows(b)).toEqual([{ name: "eth0", down_mbps: 500, up_mbps: 100, source: "contract" }, { name: "eth0b", up_mbps: 20, source: "contract" }]);
  b = setLineRows(b, lineRows(b).slice(1));
  expect(isp().capacity).toEqual([{ isp: "eth0b", up_mbps: 20, source: "contract" }]);
  // The interface picked for a line stays with it.
  const picked = setLineRows(b, [{ ...lineRows(b)[0]!, interface: "ethernet0/1" }]);
  expect(clone(picked).infra.isp.lines).toEqual([{ name: "eth0b", interface: "ethernet0/1" }]);
  expect(lineRows(picked)[0]!.interface).toBe("ethernet0/1");
  // Without a firewall there is nothing to look at; its next address is.
  b = setFirewallVIP(b, "");
  expect(isp().auto_discovery).toBeUndefined();
  expect(isp().discovery_targets).toBeUndefined();
  b = setFirewallVIP(b, vip);
  expect(isp().auto_discovery).toBe(true);
  // Switched off by hand it stays off, and comes back with the address.
  b = setFirewallVIP(setLineSearch(b, false), "10.0.0.253");
  expect(isp().auto_discovery).toBe(false);
  expect(isp().discovery_targets).toEqual(["10.0.0.253"]);
  expect(clone(setLineSearch({ infra: { firewall: { vip } } }, true)).infra.isp).toEqual({ auto_discovery: true, discovery_targets: [vip] });
});

test("other firewalls: each is pinged, polled and searched, beside the first", () => {
  let b: Obj = setFirewallVIP({ infra: { firewall: { name: "FW", vip: "", ha_mode: "none", units: [] } } }, "10.0.0.2");
  b = setMoreFirewalls(b, [{ name: "OB", address: "" }]);
  // Typed key by key, through the address of the first.
  const address = "10.0.0.25";
  for (let i = 1; i <= address.length; i++) {
    b = setMoreFirewalls(b, [{ name: "OB", address: address.slice(0, i) }]);
    expect(moreFirewalls(b)).toHaveLength(1);
  }
  const done = clone(b);
  // The server loads exactly this (internal/wsconfig/derive_test.go).
  expect(done.infra.gateways).toEqual([{ name: "OB", address, kind: "firewall_vip" }]);
  expect(done.infra.isp).toEqual({ auto_discovery: true, discovery_targets: ["10.0.0.2", address] });
  expect(done.collection.targets.map((t: Obj) => [t.address, t.kind, t.credential])).toEqual([["10.0.0.2", "firewall", "v1-snmp"], [address, "firewall", "v1-snmp"]]);
  expect(done.collection.allowed_cidrs).toEqual(["10.0.0.2/32", `${address}/32`]);
  // The first one typed through the address of the other leaves it alone.
  for (const vip of ["10.0.0.25", "10.0.0.254"]) b = setFirewallVIP(b, vip);
  expect(moreFirewalls(b)).toEqual([{ name: "OB", address, kind: "firewall_vip" }]);
  expect(clone(b).infra.isp.discovery_targets).toEqual(["10.0.0.254", address]);
  expect(clone(b).collection.targets.map((t: Obj) => t.address).sort()).toEqual([address, "10.0.0.254"]);
  // A community of their own is that of every firewall.
  const wall = clone(withCommunity(b, "firewall", "wall"));
  expect(new Set(wall.collection.targets.map((t: Obj) => t.credential)).size).toBe(1);
  // Removed, nothing of it stays.
  const gone = clone(setMoreFirewalls(b, []));
  expect(JSON.stringify(gone)).not.toMatch(/"10\.0\.0\.25["/]/);
  // The gateway of an imported firewall is that firewall, not another one.
  expect(moreFirewalls(imported)).toEqual([]);
});

test("ISP lines of a V1 import: bandwidth without a line is a row, the default for the others stays", () => {
  const v1 = clone(imported);
  v1.infra.isp.lines[0].wan_ip = "203.0.113.2";
  v1.infra.isp.capacity = [
    { isp: "*", down_mbps: 1000, up_mbps: 1000, source: "v1_default" },
    { isp: "isp-a", down_mbps: 300, up_mbps: 300, source: "v1_port_speed" },
    { isp: "ISP-C", down_mbps: 50, up_mbps: 50, source: "v1_port_speed" },
  ];
  const rows = lineRows(v1);
  expect(rows.map((r) => `${r.name} ${r.down_mbps} ${r.wan_ip ?? ""}`)).toEqual(["ISP-A 300 203.0.113.2", "ISP-C 50 "]);
  const saved = clone(setLineRows(v1, rows)).infra;
  expect(saved.isp.lines).toEqual([{ name: "ISP-A", gateway: "203.0.113.1", wan_ip: "203.0.113.2" }, { name: "ISP-C" }]);
  expect(saved.isp.capacity.map((c: Any) => `${c.isp} ${c.down_mbps} ${c.source}`)).toEqual(["ISP-A 300 v1_port_speed", "ISP-C 50 v1_port_speed", "* 1000 v1_default"]);
  expect(saved.gateways.length).toBe(clone(imported).infra.gateways.length);
  // Renamed: its bandwidth goes with it, the entry under the old name goes.
  const renamed = clone(setLineRows(v1, [{ ...rows[0]!, name: "ISP-B" }, rows[1]!])).infra;
  expect(renamed.isp.capacity[0].isp).toBe("ISP-B");
  expect(renamed.gateways.some((g: Any) => g.kind === "isp_gateway")).toBe(false);
});
