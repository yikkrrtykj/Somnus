import { expect, test } from "@playwright/test";
import { businessGraph, type BizConfigured, type BizDevice, type BizDeviceEdge, type BizGraph } from "../src/live/businessTopo";
import { NODE_W } from "../src/live/topoLayout";
import { wiring, type Wiring, type WiringOptions } from "../src/live/topoWires";
import { boxes, clashes, dev, link, site } from "./topo-sites";

// The drawing of the topology: one line down from the core, the switches left
// and right of it. Pure rules, no browser.

const none: BizConfigured = { isps: [], firewalls: [], servers: [] };
const draw = (g: BizGraph, o?: WiringOptions): Wiring => {
  const d = wiring(g, o);
  expect(clashes(g, d)).toEqual([]);
  expect(d.positions.size).toBe(g.nodes.length);
  return d;
};
const graph = (devices: BizDevice[], links: BizDeviceEdge[], cfg = none) => businessGraph(devices, links, cfg);
const at = (d: Wiring, id: string) => d.positions.get(id) as { x: number; y: number };
const spanX = (g: BizGraph, d: Wiring) => {
  const b = boxes(g, d);
  return Math.max(...b.map((x) => x.x + x.w / 2)) - Math.min(...b.map((x) => x.x - x.w / 2));
};

for (const n of [9, 15, 25, 40])
  for (const o of [{}, { deep: true, lines: 3 }, { deep: true, lines: 4, cores: 2 }])
    test(`${n} switches ${JSON.stringify(o)}: nothing covers anything, on a screen and on a phone`, () => {
      const g = site(n, o);
      const d = draw(g);
      // As wide as a small laptop at the most, however many there are.
      expect(spanX(g, d)).toBeLessThan(1300);
      expect(d.extras.length).toBeLessThanOrEqual(1);
      const p = draw(g, { narrow: true });
      for (const [id, s] of p.sides) expect([id, s]).toEqual([id, 1]);
    });

test("from the top: lines, firewalls, core; then a switch to a row, by name, families together, both sides about as long", () => {
  const g = site(25);
  const d = draw(g);
  const y = (id: string) => at(d, id).y;
  expect(y("isp:l0")).toBeLessThan(y("fw:0"));
  expect(y("fw:0")).toBe(y("fw:1"));
  expect(y("fw:0")).toBeLessThan(y("zhuji-core"));
  const side = (s: number) => g.nodes.filter((n) => d.sides.get(n.id) === s && n.kind === "access").sort((a, b) => y(a.id) - y(b.id));
  const [left, right] = [side(-1), side(1)];
  expect(left.length + right.length).toBe(25);
  const names = [...left, ...right].map((n) => n.name);
  expect(names).toEqual([...names].sort((a, b) => a.localeCompare(b, undefined, { numeric: true })));
  const last = (l: typeof left) => y(l.at(-1)?.id as string);
  expect(Math.abs(last(left) - last(right))).toBeLessThan(250);
  for (const n of [...left, ...right]) expect(y(n.id)).toBeGreaterThan(y("zhuji-core"));
  expect(new Set(left.map((n) => at(d, n.id).x)).size).toBe(1);
});

test("each of two uplinks is a line of its own with its ports; five cables are four lines, the last one says how many more", () => {
  const two = draw(graph([dev("core", "core"), dev("a", "access")], [link("e1", "core", "a", "Te1/1/1", "Te1/1/1"), link("e2", "core", "a", "Te2/1/1", "Te2/1/1")]));
  const own = two.wires.filter((w) => w.target === "a");
  expect(own.map((w) => [w.cable, w.from?.text, w.to?.text])).toEqual([
    ["e1", "Te1/1/1", "Te1/1/1"],
    ["e2", "Te2/1/1", "Te2/1/1"],
  ]);
  // The line down from the core belongs to nobody: it stands for no link.
  expect(two.wires.filter((w) => w.target !== "a").every((w) => !w.edge && !w.cable)).toBe(true);
  const five = draw(graph([dev("core", "core"), dev("a", "access")], [1, 2, 3, 4, 5].map((i) => link(`e${i}`, "core", "a", `Te1/1/${i}`, `Gi1/0/${i}`))));
  expect(five.wires.filter((w) => w.target === "a").map((w) => w.to?.text)).toEqual(["Gi1/0/1", "Gi1/0/2", "Gi1/0/3", "Gi1/0/4 +1"]);
});

test("switches below switches stand further out beside theirs, whatever the depth", () => {
  const ids = ["s1", "s2", "s3", "s4"];
  const devices = [dev("core", "core"), ...ids.map((x) => dev(x, "access")), ...["b1", "b2", "b3", "c1", "c2", "d1"].map((x) => dev(x, "access"))];
  const links = [...ids.map((x, i) => link(`u${x}`, "core", x, `Te1/1/${i}`)), link("1", "s1", "b1"), link("2", "s1", "b2"), link("3", "s1", "b3"), link("4", "b2", "c1"), link("5", "b2", "c2"), link("6", "c2", "d1")];
  const d = draw(graph(devices, links));
  const out = (id: string) => Math.abs(at(d, id).x);
  expect(out("b1")).toBeGreaterThan(out("s1"));
  expect(out("c1")).toBeGreaterThan(out("b2"));
  expect(out("d1")).toBeGreaterThan(out("c2"));
  expect(at(d, "b1").y).toBeLessThan(at(d, "s1").y);
  expect(at(d, "b3").y).toBeGreaterThan(at(d, "s1").y);
});

test("a switch with two above it is drawn once, with a line to each; a ring and a cable between two neighbours too", () => {
  const devices = ["s1", "s2", "s3", "x"].map((x) => dev(x, "access"));
  const up = ["s1", "s2", "s3"].map((x, i) => link(`u${i}`, "core", x, `Te1/1/${i}`));
  const g = graph([dev("core", "core"), ...devices], [...up, link("a", "s1", "x", "Gi1/0/1", "Gi0/1"), link("b", "s3", "x", "Gi1/0/3", "Gi0/2")]);
  const d = draw(g);
  expect(d.extras).toEqual([]);
  expect(d.wires.filter((w) => w.target === "x").map((w) => w.from?.text)).toEqual(["Gi1/0/1", "Gi1/0/3"]);
  expect(d.sides.get("s1")).toBe(d.sides.get("s3"));
  const r = graph([dev("core", "core"), ...devices], [...up, link("a", "s1", "s2", "Gi1/0/5", "Gi1/0/6"), link("b", "s2", "s3"), link("c", "s3", "s1"), link("d", "s1", "x")]);
  const ring = draw(r);
  expect(ring.extras).toEqual([]);
  expect(ring.wires.filter((w) => w.edge?.ids?.includes("a")).map((w) => w.target).sort()).toEqual(["s1", "s2"]);
});

test("no core, no firewall, no links at all, two separate parts: every device has a place", () => {
  draw(graph([], []));
  draw(graph([dev("core", "core")], []));
  draw(graph(["a", "b", "c"].map((x) => dev(x, "access")), [link("1", "a", "b"), link("2", "b", "c"), link("3", "c", "a")]));
  draw(graph(["a", "b", "c", "d"].map((x) => dev(x, "access")), [link("1", "a", "b"), link("2", "c", "d")]));
  draw(graph([dev("fw", "", "firewall"), dev("a", "access"), dev("b", "access")], [link("1", "fw", "a"), link("2", "a", "b")]));
  draw(graph([dev("core", "core"), ...Array.from({ length: 30 }, (_, i) => dev(`printer-${i}`, "", "printer"))], []));
});

test("nothing jumps: the same site gives the same picture in any order, and a new switch leaves the others on their side", () => {
  const g = site(15);
  const d = draw(g);
  const again = wiring({ ...g, nodes: [...g.nodes].reverse(), edges: [...g.edges].reverse() });
  for (const n of g.nodes.filter((x) => x.kind !== "isp" && x.kind !== "firewall")) expect([n.id, again.positions.get(n.id)]).toEqual([n.id, at(d, n.id)]);
  const more = draw(site(16), { sides: d.sides });
  for (const [id, s] of d.sides) expect([id, more.sides.get(id)]).toEqual([id, s]);
  // Status is no part of it.
  const down = wiring({ ...g, nodes: g.nodes.map((n) => ({ ...n, status: "down" })) });
  expect([...down.positions]).toEqual([...d.positions]);
});

test("names and ports in Chinese and long ones keep their room", () => {
  const devices = [dev("core", "core"), dev("舞台交换机-主", "access"), dev("content-switch-left-side.local", "access"), dev("导播间", "access")];
  const d = draw(graph(devices, devices.slice(1).map((x, i) => link(`e${i}`, "core", x.id, `TwentyFiveGigE1/0/${i}`, "TenGigabitEthernet1/1/1"))));
  expect(NODE_W).toBeLessThan(Math.abs(at(d, "导播间").x));
});

test("300 switches are drawn in a moment", () => {
  const g = site(300, { deep: true });
  const t0 = Date.now();
  wiring(g);
  expect(Date.now() - t0).toBeLessThan(1000);
});

test("the APs stand below their switch, after what else is there, each with its switch port; one that is nowhere stands last", () => {
  const on = (n: number) => ({ device: "s1", port: `p${n}`, name: `Gi1/0/${n}` });
  const g = graph([dev("core", "core"), dev("s1", "access"), dev("s2", "access"), dev("s3", "access")], [link("1", "core", "s1"), link("2", "core", "s2"), link("3", "s1", "s3")], {
    ...none,
    aps: [{ id: "a", name: "舞台A-主", status: "up", at: on(5) }, { id: "b", name: "舞台A-备", status: "down", at: on(6) }, { id: "c", name: "仓库", status: "down" }],
  });
  const d = draw(g);
  const spot = (id: string) => at(d, id);
  expect(d.wires.filter((w) => w.target.startsWith("ap:")).map((w) => [w.target, w.from?.text])).toEqual([["ap:b", "Gi1/0/6"], ["ap:a", "Gi1/0/5"]].sort());
  expect(spot("ap:a").x).toBe(spot("s3").x);
  expect(Math.abs(spot("ap:a").x)).toBeGreaterThan(Math.abs(spot("s1").x));
  expect(Math.min(spot("ap:a").y, spot("ap:b").y)).toBeGreaterThan(spot("s3").y);
  expect(d.loose).toEqual(["ap:c"]);
});

test("30 APs on five switches: nothing covers anything, and the switches keep their distance", () => {
  const sw = Array.from({ length: 12 }, (_, i) => `stage${i + 1}`);
  const g = graph([dev("core", "core"), ...sw.map((x) => dev(x, "access"))], sw.map((x, i) => link(`u${i}`, "core", x, `Te1/1/${i}`, "Te1/1/1")), {
    ...none,
    aps: Array.from({ length: 30 }, (_, i) => ({ id: `${i}`, name: `AP-${i + 1}`, status: "up", at: { device: sw[i % 5] as string, port: `p${i}`, name: `Gi1/0/${i + 1}` } })),
  });
  for (const o of [{}, { narrow: true }]) {
    const d = draw(g, o);
    for (const s of [-1, 1]) {
      const ys = sw.filter((id) => d.sides.get(id) === s).map((id) => at(d, id).y).sort((a, b) => a - b);
      for (let i = 1; i < ys.length; i++) expect((ys[i] as number) - (ys[i - 1] as number)).toBeGreaterThanOrEqual(50);
    }
  }
});
