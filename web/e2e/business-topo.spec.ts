import { expect, test } from "@playwright/test";
import { businessGraph, type BizDevice, type BizDeviceEdge } from "../src/live/businessTopo";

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

test("rows: ISP, firewall, core, access by discovered depth, servers; devices in no chain last", () => {
  const devices = [dev("core1", "core"), dev("acc1", "access"), dev("acc2", "access"), dev("stage1", "stage"), dev("ap-ctl", "", "server")];
  const g = businessGraph(devices, [link("e1", "core1", "acc1"), link("e2", "acc1", "acc2"), link("e3", "core1", "stage1")], cfg);
  const row = (id: string) => g.nodes.find((n) => n.id === id)?.row;
  expect(row("isp:l1")).toBe(0);
  expect(row("fw:0")).toBe(1);
  expect(row("core1")).toBe(2);
  expect([row("acc1"), row("stage1")]).toEqual([3, 3]);
  expect(row("acc2")).toBe(4); // under another access switch
  expect(row("srv:s1")).toBe(5);
  expect(row("ap-ctl")).toBe(6); // no link: its own last row
  expect(g.rows.at(-1)?.kind).toBe("unlinked");
  expect(g.nodes.find((n) => n.id === "acc2")?.depth).toBe(2);
});

test("links: discovered ones are physical with ports; the chain gaps are logical, never physical", () => {
  const devices = [dev("core1", "core"), dev("acc1", "access"), dev("acc9", "access")];
  const g = businessGraph(devices, [link("e1", "core1", "acc1", "Te1/1/1", "Gi1/1/1")], cfg);
  const phys = g.edges.filter((e) => e.link === "physical");
  expect(phys).toEqual([{ id: "e1", source: "core1", target: "acc1", link: "physical", sl: "Te1/1/1", tl: "Gi1/1/1" }]);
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
  const g = businessGraph(devices, [link("e1", "fw1", "core1")], cfg);
  expect(g.nodes.filter((n) => n.kind === "firewall").map((n) => [n.id, n.source])).toEqual([["fw1", "discovered"]]);
  expect(g.edges.filter((e) => e.link === "logical" && e.source === "fw1")).toEqual([]);
  expect(g.edges.filter((e) => e.link === "logical").map((e) => `${e.source}>${e.target}`).sort()).toEqual(["isp:l1>fw1", "isp:l2>fw1"]);
});

test("no ISP, no firewall configured: nothing invented", () => {
  const g = businessGraph([dev("core1", "core")], [], { isps: [], firewalls: [], servers: [] });
  expect(g.nodes.map((n) => n.id)).toEqual(["core1"]);
  expect(g.edges).toEqual([]);
});

test("deterministic: the same input gives the same positions", () => {
  const devices = Array.from({ length: 12 }, (_, i) => dev(`acc${i + 1}`, "access")).concat([dev("core1", "core")]);
  const links = devices.filter((d) => d.role === "access").map((d, i) => link(`e${i}`, "core1", d.id));
  const a = businessGraph(devices, links, cfg);
  const b = businessGraph([...devices].reverse(), [...links].reverse(), cfg);
  expect([...a.positions.entries()].sort()).toEqual([...b.positions.entries()].sort());
  // Natural order inside a row: acc2 before acc10.
  const x = (id: string) => a.positions.get(id)?.x ?? 0;
  expect(x("acc2")).toBeLessThan(x("acc10"));
});
