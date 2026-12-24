import { expect, test } from "@playwright/test";
import { businessGraph, discoveredGraph, staleLink, withoutCable, type BizDevice, type BizDeviceEdge } from "../src/live/businessTopo";
import { insideAddress } from "../src/live/infra";
import { COL_GAP, ISOLATED, layeredPositions, tierRows, NODE_H, NODE_W, portLabelOffsets, portLines, ROW_GAP, type LabelBox } from "../src/live/topoLayout";
import { wiring } from "../src/live/topoWires";

// RC.4 I: the business main chain. Pure rules, no browser.

const dev = (id: string, role: string, kind = "switch"): BizDevice => ({ id, name: id, role, kind, status: "up" });
const link = (id: string, a: string, b: string, pa = "Gi1/0/1", pb = "Gi1/0/1"): BizDeviceEdge => ({ id, a: { device_id: a, port_name: pa }, b: { device_id: b, port_name: pb } });
const cfg = {
  isps: [
    { id: "l1", name: "ISP-A", status: "up" },
    { id: "l2", name: "ISP-B", status: "down" },
  ],
  firewalls: [
    { id: "0", name: "fw-a", status: "up" },
    { id: "1", name: "fw-b", status: "up" },
  ],
  servers: [{ id: "s1", name: "GS-1", status: "up" }],
};

test("rows: ISP, firewall, core, access by discovered depth; unlocated servers and devices in no chain last", () => {
  const devices = [dev("core1", "core"), dev("acc1", "access"), dev("acc2", "access"), dev("stage1", "stage"), dev("ap-ctl", "", "server")];
  const g = businessGraph(devices, [link("e1", "core1", "acc1"), link("e2", "acc1", "acc2"), link("e3", "core1", "stage1")], cfg);
  const row = (id: string) => g.nodes.find((n) => n.id === id)?.row;
  expect(row("isp:l1")).toBe(0);
  expect(row("fw:0")).toBe(1);
  expect(row("core1")).toBe(2);
  expect([row("acc1"), row("stage1")]).toEqual([3, 3]);
  expect(row("acc2")).toBe(4); // under another access switch
  expect(row("srv:s1")).toBe(6); // not located on a switch port: no link, last row
  expect(row("ap-ctl")).toBe(6); // no link: its own last row
  expect(g.rows.at(-1)?.kind).toBe("unlinked");
  expect(g.nodes.find((n) => n.id === "acc2")?.depth).toBe(2);
});

test("links: discovered ones are physical with ports; the chain gaps are logical, never physical", () => {
  const devices = [dev("core1", "core"), dev("acc1", "access"), dev("acc9", "access")];
  const g = businessGraph(devices, [link("e1", "core1", "acc1", "Te1/1/1", "Gi1/1/1")], cfg);
  const phys = g.edges.filter((e) => e.link === "physical");
  expect(phys).toEqual([{ id: "e1", source: "core1", target: "acc1", link: "physical", sl: "Te1/1/1", tl: "Gi1/1/1", ids: ["e1"], bonded: false, cables: [{ id: "e1", sl: "Te1/1/1", tl: "Gi1/1/1" }] }]);
  const logical = g.edges.filter((e) => e.link === "logical").map((e) => `${e.source}>${e.target}`);
  // ISP → each firewall, firewall → core (no discovered firewall link),
  // core → the access switch without a discovered uplink.
  expect(logical.sort()).toEqual(["core1>acc9", "fw:0>core1", "fw:1>core1", "isp:l1>fw:0", "isp:l1>fw:1", "isp:l2>fw:0", "isp:l2>fw:1"].sort());
  // Logical links carry no port (never presented as a cable).
  expect(g.edges.filter((e) => e.link === "logical").every((e) => !e.sl && !e.tl)).toBe(true);
});

test("negative control: a server is never attached without evidence; no core → access logical link when discovered", () => {
  const devices = [dev("core1", "core"), dev("acc1", "access")];
  const g = businessGraph(devices, [link("e1", "core1", "acc1")], cfg);
  expect(g.edges.some((e) => e.source === "srv:s1" || e.target === "srv:s1")).toBe(false);
  expect(g.edges.filter((e) => e.target === "acc1" || e.source === "acc1").map((e) => e.link)).toEqual(["physical"]);
});

test("a discovered firewall replaces the configured one; a discovered firewall-core link suppresses the logical ones", () => {
  const devices = [dev("fw1", "", "firewall"), dev("core1", "core"), dev("core2", "core")];
  const single = { ...cfg, firewalls: [{ id: "vip", name: "Firewall", status: "up" }] };
  const g = businessGraph(devices, [link("e1", "fw1", "core1")], single);
  expect(g.nodes.filter((n) => n.kind === "firewall").map((n) => [n.id, n.source])).toEqual([["fw1", "discovered"]]);
  expect(g.edges.filter((e) => e.link === "logical" && e.source === "fw1")).toEqual([]);
  expect(g.edges.filter((e) => e.link === "logical").map((e) => `${e.source}>${e.target}`).sort()).toEqual(["isp:l1>fw1", "isp:l2>fw1"]);
});

test("no ISP, no firewall configured: nothing invented", () => {
  const g = businessGraph([dev("core1", "core")], [], { isps: [], firewalls: [], servers: [] });
  expect(g.nodes.map((n) => n.id)).toEqual(["core1"]);
  expect(g.edges).toEqual([]);
});

test("HA pair (V1 parity): both units drawn side by side with an HA relation; the VIP device is the pair, never a third box", () => {
  const fwA: BizDevice = { ...dev("dev-fwa", "", "firewall"), ha_unit: "fw-a" };
  const vip: BizDevice = { ...dev("dev-vip", "", "firewall"), ha_vip: true };
  const devices = [fwA, vip, dev("core1", "core")];
  const g = businessGraph(devices, [link("e1", "dev-vip", "core1", "port1", "Te1/1/1")], cfg);
  const fws = g.nodes.filter((n) => n.kind === "firewall");
  // fw-a is the discovered unit device; fw-b has no device: configured box.
  expect(fws.map((n) => [n.id, n.name, n.source])).toEqual([
    ["dev-fwa", "fw-a", "discovered"],
    ["fw:1", "fw-b", "configured"],
  ]);
  expect(fws.every((n) => n.row === 1)).toBe(true);
  // Either box opens: a member without a device of its own shows the ports of
  // the pair, which answer on the shared address only.
  expect(fws.map((n) => [n.unit, n.device])).toEqual([
    ["fw-a", "dev-fwa"],
    ["fw-b", "dev-vip"],
  ]);
  expect(g.nodes.some((n) => n.id === "dev-vip")).toBe(false);
  // The VIP's discovered link is drawn from the pair (first unit), as a cable with its ports.
  expect(g.edges.filter((e) => e.link === "physical")).toEqual([{ id: "e1", source: "dev-fwa", target: "core1", link: "physical", sl: "port1", tl: "Te1/1/1", ids: ["e1"], bonded: false, cables: [{ id: "e1", sl: "port1", tl: "Te1/1/1" }] }]);
  // The HA relation between the units: not a cable, no ports.
  const ha = g.edges.filter((e) => e.link === "ha");
  expect(ha).toEqual([{ id: "ha:dev-fwa>fw:1", source: "dev-fwa", target: "fw:1", link: "ha" }]);
  // Units sit side by side on the same row.
  const place = wiring(g).positions;
  const y = (id: string) => place.get(id)?.y;
  expect(y("dev-fwa")).toBe(y("fw:1"));
});

test("discovered view: the shared address of a pair is no box; both members are on the core and nothing is left unlinked", () => {
  const vip: BizDevice = { ...dev("dev-vip", "firewall", "firewall"), name: "SG-6000", ha_vip: true };
  const devices = [vip, dev("core1", "core"), dev("acc1", "access")];
  const cables = [link("e1", "core1", "acc1", "Te1/1/1", "Te1/1/4"), link("e2", "core1", "acc1", "Te1/1/2", "Te1/1/3")];
  const at = { device: "core1", port: "p1", name: "Te1/1/7" };
  const units = [{ id: "0", name: "fw-a", status: "up", at }, { id: "1", name: "fw-b", status: "down" }];
  const linked = (g: ReturnType<typeof discoveredGraph>) => g.links.map((l) => ({ a: { device_id: l.source }, b: { device_id: l.target } }));
  const g = discoveredGraph(devices, cables, units);
  expect(g.nodes.map((n) => [n.id, n.name, n.status, n.device, n.unit])).toEqual([
    ["core1", "core1", "up", "core1", undefined],
    ["acc1", "acc1", "up", "acc1", undefined],
    ["fw:0", "fw-a", "up", "dev-vip", "fw-a"],
    ["fw:1", "fw-b", "down", "dev-vip", "fw-b"],
  ]);
  // Every cable stays one line; the pair is on the core: with its port where
  // it is learned, dashed where it is not; between the two only HA.
  expect(g.links.map((l) => [l.link, l.source, l.target, l.sl, l.tl])).toEqual([
    ["physical", "core1", "acc1", "Te1/1/1", "Te1/1/4"],
    ["physical", "core1", "acc1", "Te1/1/2", "Te1/1/3"],
    ["physical", "fw:0", "core1", "", "Te1/1/7"],
    ["ha", "fw:0", "fw:1", "", ""],
    ["logical", "fw:1", "core1", "", ""],
  ]);
  expect(g.cluster).toEqual({ device: "dev-vip", as: "fw:0" });
  expect(tierRows(g.nodes, linked(g)).some((r) => r.tier === ISOLATED)).toBe(false);
  const place = layeredPositions(g.nodes, linked(g));
  expect(place.get("fw:0")?.y).toBe(place.get("fw:1")?.y);
  expect(place.get("fw:0")?.y).toBeLessThan(place.get("core1")?.y ?? 0);
  // A cable read from the shared address starts at the first member.
  expect(discoveredGraph(devices, [link("e3", "dev-vip", "core1", "eth0", "Te1/1/7")], units).links[0]).toMatchObject({ id: "e3", source: "fw:0", target: "core1", sl: "eth0" });
  // A member read at its own address is its own device.
  const own: BizDevice = { ...dev("dev-a", "firewall", "firewall"), ha_unit: "fw-a" };
  expect(discoveredGraph([own, ...devices], cables, units).nodes.filter((n) => n.kind === "firewall").map((n) => [n.id, n.device, n.unit])).toEqual([
    ["dev-a", "dev-a", "fw-a"],
    ["fw:1", "dev-vip", "fw-b"],
  ]);
  // Both read: two boxes, each opening itself, in both views; the shared
  // address stays no box and nothing is left unlinked.
  const pair = [own, { ...dev("dev-b", "firewall", "firewall"), ha_unit: "fw-b" }];
  const both = discoveredGraph([...pair, ...devices], cables, units);
  expect(both.nodes.filter((n) => n.kind === "firewall").map((n) => [n.id, n.device, n.unit])).toEqual([
    ["dev-a", "dev-a", "fw-a"],
    ["dev-b", "dev-b", "fw-b"],
  ]);
  expect(both.links.slice(2).map((l) => [l.link, l.source, l.target])).toEqual([
    ["physical", "dev-a", "core1"],
    ["ha", "dev-a", "dev-b"],
    ["logical", "dev-b", "core1"],
  ]);
  expect(both.cluster).toEqual({ device: "dev-vip", as: "dev-a" });
  expect(tierRows(both.nodes, linked(both)).some((r) => r.tier === ISOLATED)).toBe(false);
  expect(businessGraph([...pair, ...devices], cables, { isps: [], firewalls: units, servers: [] }).nodes.filter((n) => n.kind === "firewall").map((n) => [n.id, n.device])).toEqual([
    ["dev-a", "dev-a"],
    ["dev-b", "dev-b"],
  ]);
});

test("discovered view: one firewall alone is drawn as it is read, linked or not", () => {
  const fw: BizDevice = { ...dev("dev-fw", "firewall", "firewall"), ha_vip: true };
  const g = discoveredGraph([fw, dev("core1", "core")], [], [{ id: "vip", name: "Firewall", status: "up" }]);
  expect(g.nodes.map((n) => n.id)).toEqual(["dev-fw", "core1"]);
  expect(g.links).toEqual([]);
  expect(g.cluster).toBeUndefined();
  // Two members configured, nothing read of them: nothing is added.
  expect(discoveredGraph([dev("core1", "core")], [], cfg.firewalls).nodes.map((n) => n.id)).toEqual(["core1"]);
});

test("a line on an inside address is not called public", () => {
  for (const ip of ["192.168.1.82", "10.0.0.1", "172.16.0.1", "172.31.9.9", "100.64.3.9", "fd00::1"]) expect(insideAddress(ip), ip).toBe(true);
  for (const ip of ["203.0.113.2", "172.32.0.1", "100.128.0.1", "192.169.1.1", "2001:db8::1", "addr-0123456789ab", ""]) expect(insideAddress(ip), ip).toBe(false);
});

test("HA pair with only configuration: two configured units and one HA relation; a discovered heartbeat cable replaces it", () => {
  const g = businessGraph([dev("core1", "core")], [], cfg);
  expect(g.nodes.filter((n) => n.kind === "firewall").map((n) => n.id)).toEqual(["fw:0", "fw:1"]);
  expect(g.edges.filter((e) => e.link === "ha").map((e) => e.id)).toEqual(["ha:fw:0>fw:1"]);
  const a: BizDevice = { ...dev("fa", "", "firewall"), ha_unit: "fw-a" };
  const b: BizDevice = { ...dev("fb", "", "firewall"), ha_unit: "fw-b" };
  const h = businessGraph([a, b, dev("core1", "core")], [link("hb", "fa", "fb", "ha1", "ha1")], cfg);
  expect(h.edges.filter((e) => e.link === "ha")).toEqual([]);
  expect(h.edges.filter((e) => e.link === "physical").map((e) => e.id)).toEqual(["hb"]);
});

test("core stack: one node like V1, no member count, no invented member nodes", () => {
  const stack: BizDevice = { ...dev("core1", "core"), stack_members: 2 };
  const solo: BizDevice = { ...dev("acc1", "access"), stack_members: 1 };
  const g = businessGraph([stack, solo], [link("e1", "core1", "acc1")], cfg);
  const core = g.nodes.find((n) => n.id === "core1");
  expect(core?.name).toBe("core1");
  expect(core && "stack" in core).toBe(false);
  expect(g.nodes.filter((n) => n.kind === "core").length).toBe(1);
});

test("V1 parity: cables between two devices are one line; a port-channel or several cables is bonded, each end lists its ports", () => {
  const devices = [dev("core1", "core"), dev("acc1", "access"), dev("acc2", "access")];
  const lagA = { device_id: "core1", port_name: "Te1/1/2", lag_port_id: "po1" };
  const g = businessGraph(
    devices,
    [
      link("e2", "acc1", "core1", "Gi1/1/2", "Te1/1/10"), // reversed, still the same pair
      link("e1", "core1", "acc1", "Te1/1/1", "Gi1/1/1"),
      link("e3", "core1", "acc1", "Te1/1/3", "Gi1/1/3"),
      { id: "e4", a: lagA, b: { device_id: "acc2", port_name: "Gi1/1/1" } },
    ],
    cfg,
  );
  const phys = g.edges.filter((e) => e.link === "physical");
  expect(phys.length).toBe(2);
  const c1 = phys.find((e) => e.ids?.includes("e1"));
  expect(c1).toMatchObject({ source: "core1", target: "acc1", bonded: true, ids: ["e1", "e2", "e3"] });
  // Every one of them with its own two ports, by the port of the first device.
  expect(c1?.cables).toEqual([
    { id: "e1", sl: "Te1/1/1", tl: "Gi1/1/1" },
    { id: "e3", sl: "Te1/1/3", tl: "Gi1/1/3" },
    { id: "e2", sl: "Te1/1/10", tl: "Gi1/1/2" },
  ]);
  // Natural order, at most two names per end then a count.
  expect(c1?.sl).toBe("Te1/1/1, Te1/1/3 +1");
  expect(c1?.tl).toBe("Gi1/1/1, Gi1/1/2 +1");
  // One cable that is a port-channel member: thick as well.
  expect(phys.find((e) => e.ids?.includes("e4"))).toMatchObject({ bonded: true, sl: "Te1/1/2", tl: "Gi1/1/1" });
  // A single plain cable is not bonded.
  const one = businessGraph(devices, [link("e1", "core1", "acc1")], cfg).edges.find((e) => e.link === "physical");
  expect(one?.bonded).toBe(false);
});

test("server under its switch (V1 parity): located by ARP + edge FDB, drawn one row below with the port; cloud server stays unlinked", () => {
  const devices = [dev("core1", "core"), dev("acc1", "access")];
  const servers = [
    { id: "s1", name: "GS-1", status: "up", at: { device: "acc1", port: "p24", name: "Gi1/0/24" } },
    { id: "s2", name: "GS-cloud", status: "up" },
    { id: "s3", name: "GS-gone", status: "up", at: { device: "missing-switch", port: "p1", name: "Gi1/0/1" } },
  ];
  const g = businessGraph(devices, [link("e1", "core1", "acc1")], { ...cfg, servers });
  const row = (id: string) => g.nodes.find((n) => n.id === id)?.row;
  expect(row("srv:s1")).toBe((row("acc1") ?? 0) + 1);
  expect(g.edges.filter((e) => e.target === "srv:s1")).toEqual([{ id: "srv:s1@acc1", source: "acc1", target: "srv:s1", link: "physical", sl: "Gi1/0/24", at: { device: "acc1", port: "p24", name: "Gi1/0/24" } }]);
  // Negative controls: no evidence (cloud) or a switch not in the graph → no link, unlinked row.
  for (const id of ["srv:s2", "srv:s3"]) {
    expect(g.edges.some((e) => e.source === id || e.target === id)).toBe(false);
    expect(g.rows.find((r) => r.row === row(id))?.kind).toBe("unlinked");
  }
});

test("a firewall learned on a core port has its cable and port; a line names its firewall interface; the member not learned keeps the dashed line", () => {
  const at = { device: "core1", port: "p1", name: "Te1/1/1" };
  const g = businessGraph([dev("core1", "core"), dev("acc1", "access"), dev("acc9", "access")], [link("e1", "core1", "acc1")], {
    isps: [{ id: "l1", name: "ISP-A", status: "up", port: "wan1" }],
    firewalls: [{ id: "0", name: "fw-a", status: "up", at }, { id: "1", name: "fw-b", status: "up" }],
    servers: [],
  });
  const edge = (a: string, b: string) => g.edges.find((e) => e.source === a && e.target === b);
  expect(edge("fw:0", "core1")).toMatchObject({ link: "physical", tl: "Te1/1/1", at });
  expect(edge("fw:1", "core1")?.link).toBe("logical");
  expect(edge("isp:l1", "fw:0")).toMatchObject({ link: "logical", tl: "wan1" });
  // Of the switches, only the one no cable was read for is counted.
  expect(withoutCable(g).map((n) => n.id)).toEqual(["acc9"]);
});

test("port labels sit at their own device: nearest to it, clear of boxes, names and each other", () => {
  const g = businessGraph(
    [dev("core1", "core"), ...["acc1", "acc2", "acc3", "acc4", "acc5"].map((id) => dev(id, "access"))],
    [
      link("e1", "core1", "acc1", "Te1/0/1", "Te1/1/1"),
      link("e2", "core1", "acc1", "Te2/0/1", "Te1/1/2"),
      link("e3", "core1", "acc2", "Gi1/0/22", "Gi1/0/49"),
      link("e4", "core1", "acc3", "Gi1/0/23", "Gi1/0/49"),
      link("e5", "core1", "acc4", "Gi1/0/24", "Gi1/0/49"),
      link("e6", "core1", "acc5", "Gi1/0/25", "Gi1/0/49"),
    ],
    { isps: [], firewalls: [], servers: [{ id: "s1", name: "SRV", status: "up", at: { device: "core1", port: "p30", name: "Gi1/0/30" } }] },
  );
  // Rows of devices, as in the view of all discovered links.
  const below = g.nodes.filter((n) => n.id !== "core1");
  const at = (id: string) => (id === "core1" ? { x: 0, y: 0 } : { x: (below.findIndex((n) => n.id === id) - (below.length - 1) / 2) * COL_GAP, y: ROW_GAP });
  const labels = portLabelOffsets(
    g.nodes.map((n) => ({ id: n.id, name: n.name, kind: n.kind, ...at(n.id) })),
    g.edges.map((e) => ({ id: e.id, source: e.source, target: e.target, sl: e.sl ?? "", tl: e.tl ?? "" })),
  );
  const boxes: LabelBox[] = g.nodes.map((n) => ({ ...at(n.id), w: NODE_W, h: NODE_H }));
  const far = (p: { x: number; y: number }, q: { x: number; y: number }) => Math.hypot(p.x - q.x, p.y - q.y);
  for (const e of g.edges) {
    const l = labels.get(e.id);
    if (l?.source) {
      expect(far(l.source, at(e.source))).toBeLessThan(far(l.source, at(e.target)));
      boxes.push(l.source);
    }
    if (l?.target) {
      expect(far(l.target, at(e.target))).toBeLessThan(far(l.target, at(e.source)));
      // Above a box the label touches it.
      expect(l.to).toBeLessThan(40);
      boxes.push(l.target);
    }
  }
  expect(boxes).toHaveLength(g.nodes.length + 11);
  for (const [i, a] of boxes.entries())
    for (const b of boxes.slice(i + 1)) expect(Math.abs(a.x - b.x) >= (a.w + b.w) / 2 || Math.abs(a.y - b.y) >= (a.h + b.h) / 2).toBe(true);
  expect(portLines("Te1/1/1, Te1/1/2")).toBe("Te1/1/1\nTe1/1/2");
});

test("a server's link is never drawn as stale; a discovered link is once none of its ids is valid", () => {
  expect(staleLink({}, new Set())).toBe(false);
  expect(staleLink({ ids: ["a", "b"] }, new Set(["b"]))).toBe(false);
  expect(staleLink({ ids: ["a"] }, new Set())).toBe(true);
});

test("port labels of a core with 300 access switches: every label placed, none far from its device", () => {
  const nodes = [{ id: "c", name: "core", kind: "core", x: 0, y: 0 }, ...Array.from({ length: 300 }, (_, i) => ({ id: `a${i}`, name: `acc-${i}`, kind: "access", x: (i - 149.5) * 160, y: 130 }))];
  const labels = portLabelOffsets(
    nodes,
    nodes.slice(1).map((n, i) => ({ id: `e${i}`, source: "c", target: n.id, sl: `Gi1/0/${i}`, tl: "Gi1/0/49" })),
  );
  expect(labels.size).toBe(300);
  for (const l of labels.values()) expect(!!l.source && !!l.target && l.so <= 200 && l.to <= 200).toBe(true);
});
