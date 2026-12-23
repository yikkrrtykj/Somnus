import { expect, test } from "@playwright/test";
import { readFileSync } from "node:fs";
import { followCore, problems, setFirewall, setStage, setTunnelRows, setVLANs, withPlayers, withSecrets, type Secrets } from "../src/pages/configModel";
import { setFirewallVIP, setLineRows, setServerRows, setSwitches } from "../src/pages/devices";
import { CATEGORIES } from "../src/pages/feishu";
import { setAt, type Obj } from "../src/pages/json";

// Everything of an event typed in on the five pages, from an empty
// configuration, with nothing but what a page writes. The result is the
// file that internal/app/filledin_test.go applies on a fresh installation:
// the pages and the server are held to the same document.

const set = (b: Obj, path: (string | number)[], v: unknown) => setAt(b, path, v) as Obj;

// What the server answers for a new event (wsconfig.Default).
const fresh: Obj = {
  schema_version: 2,
  basics: { event_name: "" },
  remote_ob: { enabled: false, mappings: [], source: "v2-default" },
  business_vlan: { enabled: false, mappings: [], source: "v2-default" },
  bigscreen: { layout: "", stage_groups: [], language: "zh-CN" },
  integrations: { librenms: { enabled: false }, unifi: { enabled: false } },
  notifications: { feishu: { enabled: false } },
  diagnostics: { dhcp: { kind: "" }, iperf: { enabled: false, allow_custom: false, allow_internal: false, servers: null } },
};

function filledIn(): Obj {
  let b = fresh;
  // Event and players.
  b = set(b, ["basics", "event_name"], "Example Cup");
  b = set(b, ["basics", "timezone"], "Asia/Shanghai");
  b = set(b, ["bigscreen", "language"], "zh-CN");
  b = setStage(b, "tournament-64-2layer", null, 0);
  b = set(b, ["bigscreen", "team_names"], { "1": "Nova", "2": "Falcons" });
  b = withPlayers(b, { enabled: true });
  b = set(b, ["monitor", "players", "static"], ["1-1=198.51.100.111"]);
  // WAN and firewall.
  b = setFirewall(setFirewallVIP(b, "192.0.2.254"), { name: "FW", ha_mode: "active_standby", units: [{ name: "FW-1", address: "192.0.2.252" }, { name: "FW-2", address: "192.0.2.253" }] });
  b = setLineRows(b, [
    { name: "telecom-1", down_mbps: 1000, up_mbps: 200 },
    { name: "unicom-1", down_mbps: 500, up_mbps: 100, role: "standby", gateway: "203.0.113.1" },
  ]);
  b = setTunnelRows(b, [{ name: "Studio", interface: "tunnel.1", configured_isp: "telecom-1", peer: "198.51.100.77", target: "192.0.2.254" }]);
  // Switches and servers.
  b = followCore([], setSwitches(b, "core", ["192.0.2.1"]));
  b = setSwitches(b, "stage", ["192.0.2.31-34"]);
  b = setSwitches(b, "access", ["192.0.2.11"]);
  b = setServerRows(b, [{ name: "Recorder", address: "198.51.100.10" }]);
  b = setVLANs(b, [{ vlan: 10, name: "Players", purpose: "player", target: "192.0.2.1" }]);
  b = set(b, ["diagnostics", "dhcp"], { kind: "cisco_telnet", address: "192.0.2.1", username: "ro" });
  // Wireless, Feishu, and the pages under "more".
  b = set(b, ["integrations", "unifi"], { enabled: true, url: "https://192.0.2.5", username: "monitor" });
  b = set(b, ["notifications", "feishu"], { enabled: true, categories: ["infra", "device_resource"], known_categories: [...CATEGORIES] });
  b = set(b, ["monitor", "loss_pct"], 5);
  b = set(b, ["monitor", "rtt_ms"], 50);
  b = set(b, ["diagnostics", "iperf"], { enabled: true, allow_custom: false, allow_internal: true, servers: [{ label: "Rack", server: "198.51.100.8", ports: "5201-5210" }] });
  return b;
}

const typed: Secrets = { snmp: "COMMUNITY", dhcp: "DHCP-PASSWORD", unifi: "UNIFI-PASSWORD", webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/EXAMPLE-ROBOT" };

test("the document of a filled in event", () => {
  const b = filledIn();
  expect(problems(b, typed)).toEqual([]);
  const file = new URL("../../fixtures/v2/config/filled-in.json", import.meta.url);
  expect(JSON.parse(JSON.stringify(withSecrets(b, typed)))).toEqual(JSON.parse(readFileSync(file, "utf8")));
});
