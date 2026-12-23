import { expect, test } from "@playwright/test";
import { checkSwitches, parseConfig, portRanges, type Finding } from "../src/live/switchCheck";

// The rules of V1 (librenms+grafana/tests/test_bigscreen_platform.js).
const codes = (f: Finding[], level?: string) => f.filter((x) => !level || x.level === level).map((x) => x.code);
const GLOBAL = "no vstack\nip dhcp snooping vlan 41\nip dhcp snooping\nerrdisable recovery cause bpduguard\nerrdisable recovery cause storm-control\nerrdisable recovery interval 60\n!\n";
const port = (n: number, more = "") => `interface GigabitEthernet1/0/${n}\n description team 1-${n}\n switchport access vlan 41\n switchport mode access\n storm-control broadcast level 1.00 0.50\n storm-control action shutdown\n spanning-tree portfast edge\n${more}!\n`;
const GUARD = " spanning-tree bpduguard enable\n";
const uplink = (vlans: string, more = "") => `interface GigabitEthernet1/0/48\n description to-core\n switchport trunk allowed vlan ${vlans}\n switchport mode trunk\n ip dhcp snooping trust\n${more}!\n`;
// The server of the logs stands behind the ports in a real show run.
const END = "ip forward-protocol nd\nlogging host 192.168.41.253\nline vty 0 4\n login\nend\n";

test("a protected switch has nothing to change", () => {
  expect(checkSwitches("", GLOBAL + port(1, GUARD) + uplink("40,41") + END)).toEqual([]);
  // Switched on for all ports, in the old and the new wording.
  for (const line of ["spanning-tree portfast bpduguard default", "spanning-tree portfast edge bpduguard default"]) expect(checkSwitches("", `${line}\n${GLOBAL}${port(1)}${uplink("41")}${END}`)).toEqual([]);
});

test("many ports with one fault are one line, a closed port none", () => {
  const ports = Array.from({ length: 10 }, (_, i) => port(i + 1)).join("");
  const f = checkSwitches("", GLOBAL + ports + port(12, " shutdown\n") + uplink("41") + END);
  expect(f).toEqual([{ source: "access", level: "bad", code: "bpduguard", ports: "Gi1/0/1-10", count: 10 }]);
  expect(portRanges(["GigabitEthernet1/0/1", "GigabitEthernet1/0/3", "TenGigabitEthernet1/1/1", "Port-channel1", "Vlan-x"])).toBe("Gi1/0/1,3 Te1/1/1 Po1 Vlan-x");
});

test("the uplink: its own VLANs, BPDU Guard, and trust", () => {
  expect(checkSwitches("", GLOBAL + port(1, GUARD) + uplink("40") + END)).toEqual([{ source: "access", level: "bad", code: "uplinkVlans", vlans: "41" }]);
  expect(codes(checkSwitches("", GLOBAL + port(1, GUARD) + uplink("41", GUARD) + END))).toEqual(["trunkGuard"]);
  expect(codes(checkSwitches("", GLOBAL + port(1, `${GUARD} ip dhcp snooping trust\n`) + uplink("41") + END))).toEqual(["dhcpTrust"]);
  // "add" goes on with the list of the line before.
  expect(checkSwitches("", GLOBAL + port(1, GUARD) + uplink("10-20\n switchport trunk allowed vlan add 41") + END)).toEqual([]);
});

test("the core: no rules for player ports, and the VLANs of the other switch", () => {
  const core = (vlans: string, more = "") => `${GLOBAL}interface GigabitEthernet1/0/1\n description to-dist\n switchport mode trunk\n switchport trunk allowed vlan ${vlans}\n${more}!\ninterface GigabitEthernet1/0/2\n switchport access vlan 41\n switchport mode access\n!\n${END}`;
  const other = GLOBAL + port(1, GUARD) + uplink("41,50", " switchport trunk native vlan 9\n") + END;
  expect(checkSwitches(core("41,50"), other)).toEqual([]);
  expect(checkSwitches(core("40-49"), other)).toEqual([{ source: "both", level: "bad", code: "coreVlans", vlans: "50" }]);
  expect(checkSwitches(core("41,50", " switchport trunk native vlan 1\n"), other)).toEqual([{ source: "both", level: "warn", code: "nativeVlan", vlans: "1", other: "9" }]);
});

test("a bare switch is told everything; a paste without indentation reads the same", () => {
  const bare = "interface GigabitEthernet1/0/1\n switchport access vlan 41\n switchport mode access\n!\nend\n";
  expect(codes(checkSwitches("", bare))).toEqual(["bpduguard", "portfast", "storm", "snooping", "logging", "noUplink", "recoverBpdu", "recoverStorm", "recoverInterval", "vstack"]);
  const whole = GLOBAL + port(1, GUARD) + port(2) + uplink("41") + END;
  expect(checkSwitches("", whole.replace(/^ +/gm, ""))).toEqual(checkSwitches("", whole));
  expect(parseConfig(whole).global).toContain("logging host");
  expect(codes(checkSwitches("", "Building configuration..."))).toEqual(["noPorts"]);
});
