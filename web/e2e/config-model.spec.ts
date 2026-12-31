import { expect, test } from "@playwright/test";
import { changes, followCore, linesWithoutBandwidth, overridden, pageOf, pageOfCheck, problems, secretSet, setFirewall, setStage, setTunnelRows, setVLANs, stageOf, stopped, taken, tunnelRows, unchanged, withPlayers, withSecrets, type Words } from "../src/pages/configModel";
import { foundLines, hideFound, lineRows, moreFirewalls, serverRows, setMoreFirewalls, setFirewallVIP, setLineRows, setLineSearch, setServerRows, setSwitches, showFound } from "../src/pages/devices";
import { CATEGORIES, categoriesOn } from "../src/pages/feishu";
import { getAt, merge3, same, setAt, type Obj } from "../src/pages/json";

// The rules behind the configuration pages. Pure rules, no browser.

const words: Words = (key, params) => (params ? `${key}(${Object.values(params).join(",")})` : key);
const bad = (body: Obj, secrets = {}) => problems(body, secrets).map((p) => `${p.page} ${p.id} ${p.text}`);
const set = (body: Obj, path: (string | number)[], v: unknown) => setAt(body, path, v) as Obj;

// What is typed in on site: one core, the stage range, a firewall, a server.
function onSite(): Obj {
  let b = setSwitches({}, "core", ["10.0.0.1"]);
  b = setSwitches(b, "stage", ["10.0.0.31-34"]);
  b = setServerRows(b, [{ name: "Recorder", address: "10.0.9.10" }]);
  return setFirewall(setFirewallVIP(b, "10.0.0.254"), { name: "FW", ha_mode: "none" });
}

test("an empty configuration has nothing wrong, and a filled one needs the community", () => {
  expect(problems({}, {})).toEqual([]);
  const b = onSite();
  expect(bad(b)).toEqual(["switches snmp community"]);
  expect(bad(b, { snmp: "public-ro" })).toEqual([]);
  const saved = withSecrets(b, { snmp: "public-ro" });
  expect(secretSet(saved, "snmp")).toBe(true);
  expect(bad(saved)).toEqual([]);
});

test("a list saved while the player alert existed loads without it", () => {
  const known = [...CATEGORIES, "player_ping"];
  expect(categoriesOn({ categories: ["infra", "player_ping"], known_categories: known })).toEqual(["infra"]);
  expect(categoriesOn({ categories: ["player_ping"], known_categories: known })).toEqual([]);
  expect(categoriesOn({})).toEqual([...CATEGORIES]);
  expect(bad({ notifications: { feishu: { categories: ["infra", "player_ping"], known_categories: known } } })).toEqual([]);
});

test("each fault names its page and box", () => {
  const list = bad(
    {
      ...setServerRows(onSite(), [
        { name: "Recorder", address: "10.0.9.10" },
        { name: "recorder", address: "10.0.9.300" },
        { name: "", address: "10.0.9.10" },
      ]),
      integrations: { unifi: { enabled: true, url: "10.0.0.5", username: "" } },
      notifications: { feishu: { enabled: true, mentions: ["all", "someone"], sustain_seconds: 3 }, feishu_bot: { enabled: true, app_id: "x", chat: "" } },
      diagnostics: { dhcp: { kind: "cisco_ssh", address: "", username: "" }, iperf: { enabled: true, servers: [{ server: "10.0.0.999" }, { server: "iperf.example.com", ports: "x" }] } },
    },
    { snmp: "x" },
  );
  expect(list).toEqual([
    "switches sv.1.name twice",
    "switches sv.2.name empty",
    "switches sv.1.address ip",
    "switches sv.2.address twice",
    "switches dhcp.address coreFirst",
    "switches dhcp.username empty",
    "wireless unifi.url url",
    "wireless unifi.username empty",
    "wireless unifi.password empty",
    "feishu sustain_seconds range",
    "feishu mentions mention",
    "feishu bot.app_id appId",
    "feishu bot.secret empty",
    "feishu bot.chat empty",
    "speed speed.0.server host",
    "speed speed.1.ports ports",
  ]);
});

test("a robot address that is not one is told at its box; a pasted space is taken off", () => {
  const b: Obj = { notifications: { feishu: { enabled: true } } };
  expect(bad(b, { webhook: "https://example.com/open-apis/bot/v2/hook/abcdefgh" })).toEqual(["feishu webhook webhook"]);
  expect(bad(b, { webhook: "abcdefgh", sign: "short" })).toEqual(["feishu sign copied"]);
  const ok = " https://open.feishu.cn/open-apis/bot/v2/hook/0a1b2c3d-example\n";
  expect(bad(b, { webhook: ok })).toEqual([]);
  expect(getAt(withSecrets(b, { webhook: ok }), ["notifications", "feishu", "webhook"])).toEqual({ $secret: { value: ok.trim() } });
});

test("alerts need a robot address or the app, not both", () => {
  const on = { enabled: true };
  expect(bad({ notifications: { feishu: on } }, {})).toEqual(["feishu webhook empty"]);
  expect(bad({ notifications: { feishu: on, feishu_bot: { enabled: false } } }, {})).toEqual(["feishu webhook empty"]);
  expect(bad({ notifications: { feishu: on, feishu_bot: { enabled: true, app_id: "cli_a1b2c3d4e5f6", chat: "oc_0123456789abcdef" } } }, { bot: "0123456789abcdefABCDEF0123456789" })).toEqual([]);
});

test("a pair of firewalls needs both units; a single one none", () => {
  const pair = setFirewall(onSite(), { ha_mode: "active_standby", units: [{ name: "FW-1", address: "10.0.0.252" }] });
  expect(bad(pair, { snmp: "x" })).toEqual(["wan units twoUnits"]);
  const both = setFirewall(pair, { units: [{ name: "FW-1", address: "10.0.0.252" }, { name: "FW-2", address: "10.0.0.254" }] });
  expect(bad(both, { snmp: "x" })).toEqual(["wan unit.1.address twice"]);
  expect(getAt(setFirewall(both, { ha_mode: "none" }), ["infra", "firewall", "units"])).toEqual([]);
  // Emptied boxes are no firewall.
  expect(getAt(setFirewall(setFirewall(onSite(), { name: "" }), { vip: "" }), ["infra", "firewall"])).toBeUndefined();
});

test("a mistyped firewall address is one fault and loses nothing that was filled in beside it", () => {
  const b = setTunnelRows(
    set(setFirewall(onSite(), { ha_mode: "active_standby", units: [{ name: "FW-1", address: "10.0.0.252" }, { name: "FW-2", address: "10.0.0.253" }] }), ["infra", "isp"], {
      ...(getAt(onSite(), ["infra", "isp"]) as Obj),
      lines: [{ name: "telecom-1" }],
      capacity: [{ isp: "telecom-1", down_mbps: 1000, up_mbps: 200, source: "contract" }],
    }),
    [{ name: "OB", interface: "tunnel.1", peer: "10.9.0.1" }],
  );
  expect(bad(b, { snmp: "x" })).toEqual([]);
  const wrong = setFirewallVIP(b, "10.0.0.999");
  expect(bad(wrong, { snmp: "x" })).toEqual(["wan fw.vip ip"]);
  for (const at of [["infra", "isp", "lines"], ["infra", "isp", "capacity"], ["infra", "firewall", "units"], ["infra", "gateways"]]) expect(getAt(wrong, at)).toEqual(getAt(b, at));
  expect(setFirewallVIP(wrong, "10.0.0.254")).toEqual(b);
});

test("VLANs and the DHCP login follow the core switch", () => {
  let b = setVLANs(onSite(), [
    { vlan: 10, name: "Players", target: "10.0.0.1" },
    { vlan: 20, name: "Media", target: "10.0.0.11" },
    { vlan: 30, name: "OB", target: "" },
  ]);
  b = set(b, ["diagnostics", "dhcp"], { kind: "cisco_ssh", address: "10.0.0.1", username: "ro" });
  const moved = followCore(["10.0.0.1"], setSwitches(b, "core", ["10.0.0.2"]));
  expect((getAt(moved, ["infra", "business_vlans"]) as Obj[]).map((v) => v.target)).toEqual(["10.0.0.2", "10.0.0.11", "10.0.0.2"]);
  expect(getAt(moved, ["diagnostics", "dhcp", "address"])).toBe("10.0.0.2");
  // A second core moves nothing; an unfinished address neither.
  expect(getAt(followCore(["10.0.0.1"], setSwitches(b, "core", ["10.0.0.1", "10.0.0.2"])), ["diagnostics", "dhcp", "address"])).toBe("10.0.0.1");
  expect(getAt(followCore(["10.0.0.1"], setSwitches(b, "core", ["10.0.0."])), ["diagnostics", "dhcp", "address"])).toBe("10.0.0.1");
  expect(getAt(b, ["business_vlan", "enabled"])).toBe(true);
  expect(getAt(setVLANs(b, []), ["business_vlan", "enabled"])).toBe(false);
});

test("a tunnel row carries its far end", () => {
  const b = setTunnelRows(onSite(), [{ name: "Studio", interface: "tunnel.1", peer: "10.9.0.1" }]);
  expect(getAt(b, ["infra", "gateways"])).toEqual(expect.arrayContaining([{ kind: "peer", address: "10.9.0.1", name: "Studio" }]));
  expect(getAt(b, ["infra", "tunnels"])).toEqual([{ name: "Studio", interface: "tunnel.1", target: "10.0.0.254", remote_target: "Studio" }]);
  expect(getAt(b, ["remote_ob", "enabled"])).toBe(true);
  expect(tunnelRows(b)[0]?.peer).toBe("10.9.0.1");
  // The firewall moves: so does the tunnel.
  expect(tunnelRows(setFirewallVIP(b, "10.0.0.253"))[0]?.target).toBe("10.0.0.253");
  // Another far end replaces it, without one the entry goes.
  const other = setTunnelRows(b, [{ ...tunnelRows(b)[0], peer: "10.9.0.2" }]);
  expect(tunnelRows(other)[0]?.peer).toBe("10.9.0.2");
  expect(JSON.stringify(other)).not.toContain("10.9.0.1");
  expect(JSON.stringify(setTunnelRows(b, []))).not.toContain("Studio");
});

test("a new event: a pair of firewalls and the APs are offered, and nothing filled in is no mistake", () => {
  const fresh: Obj = { basics: { event_name: "New" }, integrations: { unifi: { enabled: true } } };
  const bad = (b: Obj, secrets = {}) => problems(b, secrets).map((p) => `${p.page} ${p.id} ${p.text}`);
  expect(bad(fresh)).toEqual([]);
  // One box of either asks for the rest.
  const vip = setFirewall(setFirewallVIP(fresh, "10.0.0.254"), {});
  expect(getAt(vip, ["infra", "firewall", "ha_mode"])).toBe("active_standby");
  expect(bad(vip)).toEqual(["wan unit.0.name empty", "wan unit.1.name empty", "wan unit.0.address empty", "wan unit.1.address empty"]);
  // One firewall alone.
  expect(bad(setFirewall(setFirewallVIP(fresh, "10.0.0.254"), { ha_mode: "none" }))).toEqual([]);
  // Emptied again: no firewall.
  expect(getAt(setFirewall(setFirewallVIP(vip, ""), {}), ["infra", "firewall"])).toBeUndefined();
  expect(bad(setAt(fresh, ["integrations", "unifi", "url"], "https://10.0.0.5") as Obj)).toEqual(["wireless unifi.username empty", "wireless unifi.password empty"]);
  expect(bad(fresh, { unifi: "word" })).toEqual(["wireless unifi.url url", "wireless unifi.username empty"]);
});

test("the layout is written to the screen and to the seats", () => {
  const b = withPlayers(setStage({}, "tournament-64-2layer", null, 0), { enabled: true });
  const { rows, size } = stageOf(b);
  expect(rows.length).toBe(2);
  expect(getAt(b, ["monitor", "players", "layout"])).toBe("tournament-64-2layer");
  expect(getAt(b, ["monitor", "players", "team_order"])).toEqual(rows.flat());
  const swapped = setStage(b, "tournament-64-2layer", [[...(rows[0] as number[])].reverse(), rows[1] as number[]], size);
  expect(getAt(swapped, ["monitor", "players", "team_order"])).toEqual(stageOf(swapped).rows.flat());
  expect(bad(set({}, ["monitor", "players"], { enabled: true }))).toEqual(["event layout layoutFirst"]);
});

test("what was changed is told per setting, and what stops being watched", () => {
  const before = onSite();
  let after = setServerRows(before, [{ name: "Recorder", address: "10.0.9.10" }, { name: "Stream", address: "10.0.9.11" }]);
  after = setSwitches(after, "stage", ["10.0.0.31-32"]);
  expect(changes(before, before, {}, words)).toEqual([]);
  expect(changes(before, after, { webhook: "x" }, words).map((c) => [c.page, c.label, c.before, c.after])).toEqual([
    ["switches", "sec.stage", "10.0.0.31-34", "10.0.0.31-32"],
    ["switches", "sec.servers field.named(Stream)", "", "10.0.9.11"],
    ["feishu", "sec.feishu field.webhook", "", "newSecret"],
  ]);
  // Something only the JSON page shows is still a change.
  expect(changes(before, { ...before, topology: { poll_seconds: 60 } }, {}, words).map((c) => c.key)).toEqual(["other"]);
  const found = [{ address: "10.0.0.32", name: "Stage-2" }, { address: "10.0.0.33", name: "Stage-3" }];
  expect(stopped(before, after, found, () => "")).toEqual([{ address: "10.0.0.33", name: "Stage-3" }]);
  expect(stopped(before, setSwitches(before, "core", ["10.0.0.2"]), found, (a) => `at ${a}`)).toEqual([{ address: "10.0.0.1", name: "at 10.0.0.1" }]);
});

test("two people's changes are put together", () => {
  const base = onSite();
  const mine = set(base, ["basics", "event_name"], "Cup");
  const theirs = setSwitches(base, "stage", ["10.0.0.31-36"]);
  const both = merge3(base, mine, theirs) as Obj;
  expect(getAt(both, ["basics", "event_name"])).toBe("Cup");
  expect(same(merge3(base, base, theirs), theirs)).toBe(true);
  expect(changes(theirs, both, {}, words).map((c) => c.key)).toEqual(["event_name"]);
  expect(overridden(base, both, theirs, words)).toEqual([]);
  // Both changed the list of servers: mine is kept, and theirs is told.
  const a = setServerRows(base, [...serverRows(base), { name: "A", address: "10.0.9.21" }]);
  const b = setServerRows(base, [...serverRows(base), { name: "B", address: "10.0.9.22" }]);
  const merged = merge3(base, a, b) as Obj;
  expect(serverRows(merged).map((r) => r.name)).toEqual(["Recorder", "A"]);
  expect(overridden(base, merged, b, words)).toEqual(["sec.servers field.named(B)"]);
});

test("former addresses and server checks lead to a page", () => {
  expect([pageOf("stage"), pageOf("isp"), pageOf("dhcp"), pageOf("ping"), pageOf("import"), pageOf(null), pageOf("nothing")]).toEqual(["event", "wan", "switches", "limits", "event", "event", "event"]);
  expect([pageOfCheck("infra.firewall"), pageOfCheck("diagnostics.dhcp"), pageOfCheck("monitor.players.layout"), pageOfCheck("notifications.feishu"), pageOfCheck("integrations.unifi"), pageOfCheck("unknown")]).toEqual(["wan", "switches", "event", "feishu", "wireless", "json"]);
});

test("a line without a bandwidth is named: it never alerts when it is full", () => {
  const none = { names: [], found: false };
  expect(linesWithoutBandwidth({})).toEqual(none);
  // Lines found on the firewall by themselves have none.
  expect(linesWithoutBandwidth(onSite())).toEqual({ names: [], found: true });
  expect(linesWithoutBandwidth(set(onSite(), ["infra", "isp", "auto_discovery"], false))).toEqual(none);
  const b = setLineRows(onSite(), [{ name: "telecom", down_mbps: 500, up_mbps: 50 }, { name: "unicom" }, { name: "" }]);
  expect(linesWithoutBandwidth(b)).toEqual({ names: ["unicom"], found: false });
  const all = getAt(b, ["infra", "isp", "capacity"]) as Obj[];
  expect(linesWithoutBandwidth(set(b, ["infra", "isp", "capacity"], [...all, { isp: "*", down_mbps: 1000, source: "manual" }]))).toEqual(none);
});

// The interfaces as a firewall on site reports them.
test("the WAN interfaces of the firewall are offered as lines until they are written down", () => {
  const found = [
    { name: "vswitchif1" },
    { name: "MGT0", alias: "isp-mgt", address: "10.0.1.1" },
    { name: "HA0", alias: "wan" },
    { name: "ethernet0/0", alias: "telcom-100M", address: "198.51.100.234" },
    { name: "ethernet0/1", alias: "taiwan-office" },
    { name: "ethernet0/2", alias: "unicom-100M", address: "203.0.113.60" },
    { name: "ethernet0/3", alias: "LAN unicom hall" },
    { name: "ethernet0/4", alias: "telcom-1000M" },
    { name: "ethernet0/5", alias: "WAN2 backup", address: "10.64.3.7" },
    { name: "ethernet0/6", alias: "wan uplink", address: "10.0.0.254" },
    { name: "ethernet0/7", alias: "telcom-1000M" },
  ];
  const names = (b: Obj, on = new Map<string, string | undefined>()) => foundLines(b, found, on).map((r) => `${r.name}@${r.interface}`);
  const b = onSite();
  expect(names(b)).toEqual(["telcom-100M@ethernet0/0", "unicom-100M@ethernet0/2", "telcom-1000M@ethernet0/4", "WAN2 backup@ethernet0/5", "ethernet0/7@ethernet0/7"]);
  // Written down by description, by address, by interface, or bound there.
  const written = setLineRows(b, [{ name: "telcom-100M" }, { name: "B", wan_ip: "203.0.113.60" }, { name: "C", interface: "ethernet0/5" }, { name: "D" }]);
  expect(names(written, new Map([["d", "ethernet0/4"]]))).toEqual(["telcom-1000M@ethernet0/7"]);
  // Taken off the page, and switched off.
  expect(names(hideFound(written, ["ethernet0/4", "ethernet0/7"]))).toEqual([]);
  expect(names(setLineSearch(b, false))).toEqual([]);
  expect(names({})).toEqual([]);
  // Words of one's own.
  expect(names(set(b, ["infra", "isp", "wan_keywords"], ["office"]))).toEqual(["taiwan-office@ethernet0/1"]);
  expect(lineRows(b)).toEqual([]);
});

test("a second event for the same site: told once whose the devices are", () => {
  const at = (reason: string, address: string, workspace = "a") => ({ reason, params: { address, workspace, claim: "config" } });
  expect(taken([at("collection_target_in_other_workspace", "10.0.0.1"), at("infra_address_in_other_workspace", "10.0.0.254"), at("collection_target_in_other_workspace", "10.0.0.254"), at("player_address_in_other_workspace", "10.0.9.1", "b"), { reason: "topology_invalid" }])).toEqual([
    { ws: "a", addresses: ["10.0.0.1", "10.0.0.254"] },
    { ws: "b", addresses: ["10.0.9.1"] },
  ]);
});

test("a change taken back is none, also in a configuration that was not written on these pages", () => {
  const base: Obj = {
    infra: { isp: { lines: [{ name: "ISP-A" }], capacity: [{ isp: "ISP-A", down_mbps: 500 }] }, gateways: [{ name: "Core", kind: "core", address: "10.0.0.1" }], business_vlans: [{ vlan: 100, name: "Players" }] },
    monitor: { targets: [{ job: "infra-srv-ping", address: "10.0.9.10", name: "Recorder" }, { job: "infra-core-ping", address: "10.0.0.1", name: "Core" }] },
  };
  const line = (mbps: number, b: Obj) => setLineRows(b, lineRows(b).map((r) => ({ ...r, down_mbps: mbps })));
  expect(unchanged(base, line(1000, base))).toBe(false);
  expect(unchanged(base, line(500, line(1000, base)))).toBe(true);
  const servers = serverRows(base);
  expect(unchanged(base, setServerRows(base, []))).toBe(false);
  expect(unchanged(base, setServerRows(setServerRows(base, []), servers))).toBe(true);
  const vlans = getAt(base, ["infra", "business_vlans"]) as Obj[];
  expect(unchanged(base, setVLANs(base, []))).toBe(false);
  expect(unchanged(base, setVLANs(setVLANs(base, []), vlans))).toBe(true);
  // Anything else is one.
  expect(unchanged(base, set(base, ["basics", "event_name"], "Cup"))).toBe(false);
});

test("a device put back at the end of its list is no change; the order of switches and servers is one", () => {
  let base = setFirewallVIP(setSwitches({}, "core", ["10.0.0.1", "10.0.0.2"]), "10.0.0.254");
  base = setMoreFirewalls(base, [{ name: "FW2", address: "10.0.0.240" }, { name: "FW3", address: "10.0.0.241" }]);
  base = setServerRows(base, [{ name: "A", address: "10.0.9.1" }, { name: "B", address: "10.0.9.2" }]);
  base = JSON.parse(JSON.stringify(base)) as Obj;
  const more = moreFirewalls(base);
  expect(unchanged(base, setMoreFirewalls(setMoreFirewalls(base, more.slice(1)), more))).toBe(true);
  expect(unchanged(base, setMoreFirewalls(base, more.slice(1)))).toBe(false);
  expect(unchanged(base, setFirewallVIP(setFirewallVIP(base, "10.0.0.99"), "10.0.0.254"))).toBe(true);
  expect(unchanged(base, setFirewallVIP(base, "10.0.0.99"))).toBe(false);
  const core = (b: Obj, list: string[]) => setSwitches(b, "core", list);
  expect(unchanged(base, core(core(base, ["10.0.0.3"]), ["10.0.0.1", "10.0.0.2"]))).toBe(true);
  expect(unchanged(base, core(core(base, []), ["10.0.0.2", "10.0.0.1"]))).toBe(false);
  expect(unchanged(base, setServerRows(base, [...serverRows(base)].reverse()))).toBe(false);
});

test("a line taken out and put back is not kept away any more", () => {
  const base: Obj = { infra: { isp: { lines: [{ name: "ISP-A", interface: "ethernet0/1" }] } } };
  const out = hideFound(setLineRows(base, []), ["ethernet0/1"]);
  expect(unchanged(base, setLineRows(out, lineRows(base)))).toBe(false);
  expect(unchanged(base, showFound(setLineRows(out, lineRows(base)), ["ethernet0/1", ""], base))).toBe(true);
  // One that was hidden before stays so.
  const had = hideFound(base, ["ethernet0/7"]);
  expect(showFound(had, ["ethernet0/7"], had)).toBe(had);
});
