import { expect, test, type Page } from "@playwright/test";
import { businessGraph, type BizConfigured, type BizDevice, type BizGraph } from "../src/live/businessTopo";
import { checkSwitches } from "../src/live/switchCheck";
import { findNode, pingAddresses, shortNames, shortSwitchName } from "../src/live/topoNames";
import { wiring } from "../src/live/topoWires";
import { boxes, clashes, dev, link, site } from "./topo-sites";

// The short names of the switches on the topology: what is written on the
// picture, never what a device is.

const none: BizConfigured = { isps: [], firewalls: [], servers: [] };
const named = (id: string, name: string, role = "access", kind = "switch"): BizDevice => ({ ...dev(id, role, kind), name });
const short = (devices: BizDevice[], g: BizGraph, addresses: Record<string, string> = {}) => {
  const switches = new Set(devices.filter((d) => d.kind === "switch").map((d) => d.id));
  return shortNames(g, (id) => switches.has(id), (id) => addresses[id]);
};
const drawn = (devices: BizDevice[], cfg = none, addresses: Record<string, string> = {}) => short(devices, businessGraph(devices, [], cfg), addresses);
const labels = (g: BizGraph) => Object.fromEntries(g.nodes.map((n) => [n.id, n.name]));

test("only the domain at the very end goes, in any case", () => {
  for (const [name, want] of [
    ["FOH-24P.test.local", "FOH-24P"],
    ["FOH-24P.TEST.Local", "FOH-24P"],
    ["FOH-24P", "FOH-24P"],
    ["FOH-24P.local", "FOH-24P.local"],
    ["FOH-24P.mytest.local", "FOH-24P.mytest.local"],
    ["FOH-24P.test.local.cn", "FOH-24P.test.local.cn"],
    ["FOH.test.local-2", "FOH.test.local-2"],
    ["舞台-主.test.local", "舞台-主"],
    [".test.local", ".test.local"],
    ["", ""],
  ] as const)
    expect(shortSwitchName(name)).toBe(want);
});

test("switches are written short, whatever their part; firewalls, servers, APs and printers keep their name", () => {
  const devices = [named("c", "zhuji-core.test.local", "core"), named("s", "stage1.test.local"), named("o", "spare.test.local", ""), named("p", "printer.test.local", "", "printer"), named("f", "fw.test.local", "", "firewall")];
  const g = drawn(devices, { ...none, servers: [{ id: "1", name: "game.test.local", status: "up" }], aps: [{ id: "1", name: "ap.test.local", status: "up" }] });
  expect(labels(g)).toEqual({ c: "zhuji-core", s: "stage1", o: "spare", p: "printer.test.local", f: "fw.test.local", "srv:1": "game.test.local", "ap:1": "ap.test.local" });
  expect(g.nodes.find((n) => n.id === "s")?.full).toBe("stage1.test.local");
  expect(g.nodes.find((n) => n.id === "p")?.full).toBeUndefined();
});

test("a short name that is taken stays whole; the same whole name twice gets the address; no box is lost", () => {
  // Beside a switch that has the short name already.
  expect(labels(drawn([named("a", "office-2"), named("b", "office-2.test.local"), named("d", "hero.test.local")]))).toEqual({ a: "office-2", b: "office-2.test.local", d: "hero" });
  // Beside an AP of that name, in another case.
  expect(labels(drawn([named("b", "Hall.test.local")], { ...none, aps: [{ id: "1", name: "hall", status: "up" }] }))).toEqual({ b: "Hall.test.local", "ap:1": "hall" });
  // The same whole name, or one that differs only in its case.
  for (const second of ["FOH-24P.test.local", "foh-24p.TEST.LOCAL"]) {
    const devices = [named("dev_000001", "FOH-24P.test.local"), named("dev_000002", second)];
    const g = drawn(devices, none, { dev_000001: "192.168.10.25", dev_000002: "192.168.10.33" });
    expect(labels(g)).toEqual({ dev_000001: "FOH-24P.test.local (192.168.10.25)", dev_000002: `${second} (192.168.10.33)` });
    // No address known: the end of the device id.
    expect(labels(drawn(devices))).toEqual({ dev_000001: "FOH-24P.test.local (000001)", dev_000002: `${second} (000002)` });
  }
  // Two switches without the domain are not touched.
  expect(labels(drawn([named("a", "office-2"), named("b", "office-2"), named("d", "x.test.local")]))).toEqual({ a: "office-2", b: "office-2", d: "x" });
});

test("ids, kinds, rows and links stay as they are, and a site without the domain is not touched at all", () => {
  const devices = [named("core", "core.test.local", "core"), named("s1", "stage1.test.local"), named("s2", "stage2")];
  const links = [link("e1", "core", "s1", "Te1/1/1", "Gi1/0/25"), link("e2", "s1", "s2", "Gi1/0/1", "Gi0/1")];
  const g = businessGraph(devices, links, none);
  const before = structuredClone(g);
  const s = short(devices, g);
  expect(g).toEqual(before);
  expect(s.edges).toBe(g.edges);
  expect(s.rows).toBe(g.rows);
  const rest = (x: BizGraph) => x.nodes.map(({ name: _, full: __, ...n }) => n);
  expect(rest(s)).toEqual(rest(g));
  // Again from the same data (a refresh): the same names.
  expect(short(devices, g)).toEqual(s);
  const plain = site(9);
  expect(shortNames(plain, () => true)).toBe(plain);
});

test("the short and the whole name both lead to the switch, the exact one first", () => {
  const devices = [named("a", "FOH-24P-2.test.local"), named("b", "FOH-24P.test.local"), named("c", "office-2.test.local"), named("d", "office-2")];
  const g = drawn(devices);
  const id = (q: string) => findNode(g.nodes, q)?.id;
  for (const q of ["FOH-24P", "foh-24p", " FOH-24P.test.local ", "foh-24p.TEST.LOCAL"]) expect([q, id(q)]).toEqual([q, "b"]);
  expect(id("FOH-24P-2.test.local")).toBe("a");
  expect(id("office-2")).toBe("d");
  expect(id("office-2.test.local")).toBe("c");
  expect(id("24P-2")).toBe("a");
  expect(id("nothing")).toBeUndefined();
  expect(id("  ")).toBeUndefined();
  // And the whole address of a switch; a part of one names nobody.
  const at = new Map([["a", "192.168.10.14"], ["b", "192.168.10.1"]]);
  expect(findNode(g.nodes, "192.168.10.1", at)?.id).toBe("b");
  expect(findNode(g.nodes, " 192.168.10.14 ", at)?.id).toBe("a");
  expect(findNode(g.nodes, "192.168.10", at)).toBeUndefined();
});

test("an address the reader may not see marks nothing", () => {
  expect([...pingAddresses([{ device_id: "b", address: "addr-0123456789ab" }, { device_id: "a", address: "192.168.10.3" }, { device_id: "a", address: "192.168.10.2" }, { address: "192.168.10.9" }])]).toEqual([["a", "192.168.10.2"]]);
  expect(pingAddresses(null).size).toBe(0);
});

for (const o of [{}, { deep: true, lines: 3 }, { deep: true, lines: 4, cores: 2 }])
  for (const kind of ["short", "whole", "marked"] as const)
    test(`names, ports and lines keep clear of each other: 25 switches ${JSON.stringify(o)}, ${kind} names`, () => {
      const g = site(25, o);
      const isSwitch = (id: string) => !!g.nodes.find((n) => n.id === id && (n.kind === "core" || n.kind === "access"));
      const full = { ...g, nodes: g.nodes.map((n) => (isSwitch(n.id) ? { ...n, name: kind === "marked" ? "FOH-24P.test.local" : `${n.name}.test.local` } : n)) };
      const s = kind === "whole" ? full : shortNames(full, isSwitch, () => "192.168.100.133");
      if (kind === "short") expect(labels(s)).toEqual(labels(g));
      if (kind === "marked") expect(s.nodes.find((n) => n.id === "stage1")?.name).toBe("FOH-24P.test.local (192.168.100.133)");
      for (const narrow of [false, true]) {
        const d = wiring(s, { narrow });
        expect(clashes(s, d)).toEqual([]);
        expect(d.positions.size).toBe(g.nodes.length);
      }
      // The picture gets no wider than with the whole names.
      const width = (x: BizGraph) => {
        const b = boxes(x, wiring(x));
        return Math.max(...b.map((y) => y.x + y.w / 2)) - Math.min(...b.map((y) => y.x - y.w / 2));
      };
      if (kind === "short") expect(width(s)).toBeLessThan(width(full));
    });

test("the configuration check goes on reading the whole names of the devices", () => {
  const trunk = (name: string, vlans: string) => `interface ${name}\n switchport mode trunk\n switchport trunk allowed vlan ${vlans}\n!\n`;
  const core = `hostname zhuji-core\nip domain-name test.local\n${trunk("Te1/1/6", "10,50")}${trunk("Te2/1/5", "10")}`;
  const access = "hostname FOH-24P\nip domain-name test.local\ninterface Gi1/0/1\n switchport mode access\n switchport access vlan 50\n!\ninterface Gi1/0/25\n switchport mode trunk\n!\n";
  const cable = (d: string) => [{ device: `zhuji-core${d}`, port: "Te2/1/5", peer: `FOH-24P${d}`, peerPort: "Gi1/0/25", peerCore: false }];
  for (const d of [".test.local", ""]) expect(checkSwitches(core, access, cable(d)).filter((f) => f.code === "coreVlans")).toEqual([{ source: "both", level: "bad", code: "coreVlans", vlans: "50", ports: "Te2/1/5" }]);
});

// ---- in the browser: real fonts, the real page -----------------------------

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type Any = any;
const DOMAIN = ".test.local";

// The demo site, its switches with the domain in their name, and more of them:
// two of one name, one that has the short name of another, a deeper one.
async function withDomain(page: Page) {
  const state = { reads: 0 };
  // Refused, not cut off: the page then reads /live again and again.
  await page.route("**/api/v2/workspaces/demo/stream*", (r) => r.fulfill({ status: 503, body: "" }));
  await page.route("**/api/v2/workspaces/demo/live*", async (route) => {
    const r = await route.fetch();
    const j = (await r.json()) as Any;
    for (const s of Object.values(j.data.domains) as Any[]) if (s.valid_until) s.valid_until = new Date(Date.now() + 600_000).toISOString();
    const topo = j.data.domains.topology.body;
    const core = topo.nodes.find((n: Any) => n.name === "core-1");
    for (const n of topo.nodes) if (n.kind === "switch") n.name += DOMAIN;
    const add = (id: string, name: string, to: string, i: number) => {
      topo.nodes.push({ ...core, id, name, role: "access", degree: 1, stack_members: 0 });
      topo.edges.push({ id: `edge_${id}`, a: { device_id: to, port_id: `p_${id}_a`, port_name: `Te1/1/${i}` }, b: { device_id: id, port_id: `p_${id}_b`, port_name: "Gi1/0/25" }, sources: ["cdp"], validity: "valid" });
    };
    for (let i = 1; i <= 14; i++) add(`dev_more${i}`, `media${i}${DOMAIN}`, core.id, 10 + i);
    add("dev_foh001", `FOH-24P${DOMAIN}`, core.id, 30);
    add("dev_foh002", "foh-24p.TEST.LOCAL", core.id, 31);
    add("dev_off001", "office-2", core.id, 32);
    add("dev_off002", `office-2${DOMAIN}`, "dev_off001", 33);
    j.data.domains.ping.body.targets.push({ ...j.data.domains.ping.body.targets[0], id: "x1", key: "x|10.9.0.25", device_id: "dev_foh001", address: "10.9.0.25" }, { ...j.data.domains.ping.body.targets[0], id: "x2", key: "x|10.9.0.33", device_id: "dev_foh002", address: "10.9.0.33" });
    state.reads++;
    await route.fulfill({ response: r, json: j });
  });
  return state;
}

// What the canvas shows: the names, and which of them cover something.
const seen = (page: Page) =>
  page.getByTestId("topo-canvas").evaluate((el) => {
    const c = (el as Any)._cyreg.cy;
    const nodes = c.nodes().filter((n: Any) => !n.data("layer"));
    const at: { id: string; what: string; b: { x1: number; x2: number; y1: number; y2: number } }[] = [];
    nodes.forEach((n: Any) => {
      at.push({ id: n.id(), what: "name", b: n.boundingBox({ includeNodes: false, includeEdges: false, includeOverlays: false, includeLabels: true, includeMainLabels: true }) });
      at.push({ id: n.id(), what: "box", b: n.boundingBox({ includeLabels: false, includeOverlays: false }) });
    });
    c.edges().forEach((e: Any) => {
      for (const what of ["Source", "Target"])
        if (e.data(what === "Source" ? "sl" : "tl")) at.push({ id: `${e.id()}/${what}`, what: "port", b: e.boundingBox({ includeNodes: false, includeEdges: false, includeOverlays: false, includeMainLabels: false, includeSourceLabels: what === "Source", includeTargetLabels: what === "Target" }) });
    });
    const on: string[] = [];
    at.forEach((p, i) => {
      // 3 px: the room around a text belongs to it, its letters do not touch.
      for (const q of at.slice(i + 1)) if (Math.min(p.b.x2, q.b.x2) - Math.max(p.b.x1, q.b.x1) > 3 && Math.min(p.b.y2, q.b.y2) - Math.max(p.b.y1, q.b.y1) > 3 && p.id !== q.id) on.push(`${p.what} ${p.id} on ${q.what} ${q.id}`);
    });
    const names: Record<string, string> = {};
    const places: Record<string, string> = {};
    nodes.forEach((n: Any) => {
      names[n.id()] = n.data("label");
      places[n.id()] = `${Math.round(n.position("x"))},${Math.round(n.position("y"))}`;
    });
    return { names, places, on, selected: c.nodes(":selected").map((n: Any) => n.id()) as string[] };
  });

for (const [size, viewport] of [["1080p", { width: 1920, height: 1080 }], ["mobile", { width: 390, height: 844 }]] as const)
  test(`the topology in the browser writes short names, finds both, and opens the switch with its whole name (${size})`, async ({ browser }) => {
    const ctx = await browser.newContext({ locale: "zh-CN", viewport });
    const page = await ctx.newPage();
    const state = await withDomain(page);
    await page.goto("/#/topology");
    await expect(page.getByTestId("topo-canvas")).toBeVisible();
    await expect.poll(async () => Object.values((await seen(page)).names)).toContain("core-1");
    const first = await seen(page);
    const names = Object.values(first.names);
    for (const n of ["stage-a", "stage-b", "media1", "media14", "office-2", `office-2${DOMAIN}`, `FOH-24P${DOMAIN} (10.9.0.25)`, "foh-24p.TEST.LOCAL (10.9.0.33)"]) expect(names).toContain(n);
    expect(names.filter((n) => n.startsWith("media") && n.endsWith(DOMAIN))).toEqual([]);
    expect(first.on).toEqual([]);

    // Read again: nothing moves.
    const reads = state.reads;
    await expect.poll(() => state.reads, { timeout: 30_000 }).toBeGreaterThan(reads + 1);
    expect((await seen(page)).places).toEqual(first.places);

    // Both names lead to it; the panel says the whole one.
    const stage = Object.entries(first.names).find(([, n]) => n === "stage-b")?.[0] ?? "";
    const find = async (q: string) => {
      await page.goto("/#/topology");
      await expect(page.getByTestId("inspector")).toHaveCount(0);
      await page.getByTestId("topo-locate").fill(q);
      await page.getByTestId("topo-locate").press("Enter");
    };
    for (const q of ["stage-b", "STAGE-B", `stage-b${DOMAIN}`, "Stage-B.TEST.local"]) {
      await find(q);
      await expect(page).toHaveURL(new RegExp(`node=${stage}`));
      await expect(page.getByTestId("inspector-title")).toHaveText(`stage-b${DOMAIN}`);
      await page.getByTestId("inspector-close").click();
    }
    await find(`office-2${DOMAIN}`);
    await expect(page).toHaveURL(/node=dev_off002/);
    await expect(page.getByTestId("inspector-title")).toHaveText(`office-2${DOMAIN}`);

    // The page again with the same address: the same switch is open.
    await page.goto(`/#/topology?node=${stage}`);
    await page.reload();
    await expect(page.getByTestId("inspector-title")).toHaveText(`stage-b${DOMAIN}`);
    await expect(page.getByTestId("inspector-switch")).toBeVisible();
    await expect.poll(async () => (await seen(page)).selected).toEqual([stage]);

    // A click on the box opens it too.
    await page.getByTestId("inspector-close").click();
    await expect(page.getByTestId("inspector")).toHaveCount(0);
    const spot = await page.getByTestId("topo-canvas").evaluate((el, id) => {
      const n = (el as Any)._cyreg.cy.getElementById(id);
      n.cy().center(n);
      const r = el.getBoundingClientRect();
      return { x: r.x + n.renderedPosition("x"), y: r.y + n.renderedPosition("y") };
    }, stage);
    await page.mouse.click(spot.x, spot.y);
    await expect(page.getByTestId("inspector-title")).toHaveText(`stage-b${DOMAIN}`);
    await ctx.close();
  });
