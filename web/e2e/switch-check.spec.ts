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

test("the trunk that leads to the other switch counts, not all of them together", () => {
  const trunk = (name: string, more = "") => `interface ${name}\n switchport mode trunk\n${more}!\n`;
  const allowed = (v: string) => ` switchport trunk allowed vlan ${v}\n`;
  const core = (...ports: string[]) => GLOBAL + ports.join("") + END;
  const other = "hostname office-2\n" + GLOBAL + port(1, GUARD) + uplink("41,50") + END;
  const told = (text: string, more = other) => checkSwitches(text, more).filter((f) => f.source === "both");
  const missing = (vlans: string, ports?: string): Finding[] => [{ source: "both", level: "bad", code: "coreVlans", vlans, ...(ports ? { ports } : {}) }];
  const unsure = (vlans: string, ports: string): Finding[] => [{ source: "both", level: "info", code: "coreUnsure", vlans, ports }];
  // Issue #390: one trunk lets everything through, another has a list. That
  // is no fault; which of them is the link is not known, and that is said.
  expect(told(core(trunk("Te1/1/6"), trunk("Te2/1/5", allowed("1,10"))))).toEqual(unsure("41,50", "Te2/1/5"));
  expect(told(core(trunk("Te1/1/6", allowed("all")), trunk("Te2/1/5", allowed("1,10"))))).toEqual(unsure("41,50", "Te2/1/5"));
  expect(told(core(trunk("Te1/1/6"), trunk("Te2/1/5")))).toEqual([]);
  // The description says which one it is, whatever the others do.
  expect(told(core(trunk("Te1/1/6"), trunk("Te2/1/5", ` description to office-2\n${allowed("1,41")}`)))).toEqual(missing("50", "Te2/1/5"));
  expect(told(core(trunk("Te1/1/6", allowed("1")), trunk("Te2/1/5", " description office-2\n")))).toEqual([]);
  expect(told(core(trunk("Te1/1/6"), trunk("Te2/1/5", ` description office-21\n${allowed("1")}`)))).toEqual(unsure("41,50", "Te2/1/5"));
  // Every trunk has a list: two halves on two links are not one link.
  expect(told(core(trunk("Te1/1/6", allowed("41")), trunk("Te2/1/5", allowed("50,60"))))).toEqual(missing("50"));
  expect(told(core(trunk("Te1/1/6", allowed("41")), trunk("Te2/1/5", allowed("41,50"))))).toEqual(unsure("50", "Te1/1/6"));
  expect(told(core(trunk("Te1/1/6", allowed("except 50"))))).toEqual(missing("50"));
  expect(told(core(trunk("Te1/1/6", allowed("none"))))).toEqual(missing("41,50"));
  // A member of a port-channel is not another link; a routed port is none.
  const member = "interface Te1/1/1\n switchport mode trunk\n channel-group 1 mode active\n!\n";
  expect(told(core(member, trunk("Port-channel1", allowed("41")), "interface Te1/1/2\n no switchport\n channel-group 2 mode on\n!\n"))).toEqual(missing("50"));
  // The same on the switch itself: a trunk to an AP says nothing of the uplink.
  const ap = trunk("GigabitEthernet1/0/20", " description AP-Hall\n");
  expect(codes(checkSwitches("", GLOBAL + port(1, GUARD) + ap + uplink("40") + END))).toEqual(["uplinkVlans"]);
  expect(checkSwitches("", GLOBAL + port(1, GUARD) + ap + uplink("40").replace(/ switchport trunk allowed.*\n/, "") + END)).toEqual([]);
  // The native VLAN of a port to an AP is not that of the link.
  expect(told(core(trunk("Te1/1/6", " switchport trunk native vlan 9\n")), other.replace("!\n", "!\n" + trunk("GigabitEthernet1/0/20", " switchport trunk native vlan 60\n")))).toEqual([]);
});

test("CDP says which trunk it is, before an old description", () => {
  const core = `hostname CORE\n${GLOBAL}interface TenGigabitEthernet1/1/6\n description to office-2\n switchport mode trunk\n!\ninterface TenGigabitEthernet2/1/5\n description spare\n switchport mode trunk\n switchport trunk allowed vlan 1,41\n!\n${END}`;
  const other = `hostname office-2\n${GLOBAL}${port(1, GUARD)}${port(2, GUARD).replace(/41/g, "50")}${uplink("41,50")}${END}`;
  const cable = (p: string) => [{ device: "core.example.lan", port: p, peer: "Office-2", peerPort: "Gi1/0/48", peerCore: false }, { device: "office-2", port: "Gi1/0/48", peer: "core", peerPort: p, peerCore: true }];
  expect(checkSwitches(core, other)).toEqual([]); // the description
  expect(checkSwitches(core, other, cable("Te2/1/5"))).toEqual([{ source: "both", level: "bad", code: "coreVlans", vlans: "50", ports: "Te2/1/5" }]);
  expect(checkSwitches(core, other, cable("Te1/1/6"))).toEqual([]);
  // A port this paste does not have: the description counts again.
  expect(checkSwitches(core, other, cable("Te3/1/1"))).toEqual([]);
  // The members of a port-channel are cabled, the port-channel has the list.
  const lag = core.replace(" description spare\n", " description spare\n channel-group 7 mode active\n") + "interface Port-channel7\n switchport mode trunk\n switchport trunk allowed vlan 41\n!\n";
  expect(checkSwitches(lag, other, cable("TenGigabitEthernet2/1/5"))).toEqual([{ source: "both", level: "bad", code: "coreVlans", vlans: "50", ports: "Po7" }]);
  // The uplink of the switch itself, whatever its description says.
  const wrong = other.replace("description to-core\n switchport trunk allowed vlan 41,50", "description printer\n switchport trunk allowed vlan 41") + "interface GigabitEthernet1/0/47\n description uplink\n switchport mode trunk\n!\n";
  expect(checkSwitches("", wrong, cable("Te1/1/6"))).toEqual([{ source: "access", level: "bad", code: "uplinkVlans", vlans: "50" }]);
});

test("native VLANs are compared cable by cable", () => {
  const trunk = (name: string, more = "") => `interface ${name}\n switchport mode trunk\n ip dhcp snooping trust\n${more}!\n`;
  const native = (v: number) => ` switchport trunk native vlan ${v}\n`;
  const core = `hostname core\n${GLOBAL}${trunk("Te1/1/1", native(9))}${trunk("Te1/1/2")}${END}`;
  const other = (first: string) => `hostname office\n${GLOBAL}${port(1, GUARD)}${trunk("Te1/0/1", first)}${trunk("Te1/0/2")}${END}`;
  const cables = [1, 2].map((n) => ({ device: "core", port: `Te1/1/${n}`, peer: "office", peerPort: `Te1/0/${n}`, peerCore: false }));
  // The second link fits; the first does not, whether it says 1 or nothing.
  for (const first of [native(1), ""]) expect(checkSwitches(core, other(first), cables)).toEqual([{ source: "both", level: "warn", code: "nativeVlan", vlans: "9", other: "1" }]);
  expect(checkSwitches(core, other(native(9)), cables)).toEqual([]);
});

test("the global BPDU Guard works on PortFast ports only", () => {
  const guard = "spanning-tree portfast bpduguard default\n";
  const slow = port(1).replace(" spanning-tree portfast edge\n", "");
  const told = (more: string, p: string) => codes(checkSwitches("", more + GLOBAL + p + uplink("41") + END));
  expect(told(guard, port(1))).toEqual([]);
  expect(told(guard, slow)).toEqual(["bpduguardIdle"]);
  expect(told(`${guard}spanning-tree portfast default\n`, slow)).toEqual([]);
  expect(told(`${guard}spanning-tree portfast default\n`, port(1).replace("portfast edge", "portfast disable"))).toEqual(["bpduguardIdle"]);
  expect(told(guard, port(1, " spanning-tree bpduguard disable\n"))).toEqual(["bpduguard"]);
  expect(told("", slow)).toEqual(["bpduguard", "portfast"]);
  expect(told("", slow.replace("!\n", `${GUARD}!\n`))).toEqual(["portfast"]);
});

test("a bare switch is told everything; a paste without indentation reads the same", () => {
  const bare = "interface GigabitEthernet1/0/1\n switchport access vlan 41\n switchport mode access\n!\nend\n";
  expect(codes(checkSwitches("", bare))).toEqual(["bpduguard", "portfast", "storm", "snooping", "logging", "noUplink", "recoverBpdu", "recoverStorm", "recoverInterval", "vstack"]);
  const whole = GLOBAL + port(1, GUARD) + port(2) + uplink("41") + END;
  expect(checkSwitches("", whole.replace(/^ +/gm, ""))).toEqual(checkSwitches("", whole));
  expect(parseConfig(whole).global).toContain("logging host");
  expect(codes(checkSwitches("", "Building configuration..."))).toEqual(["noPorts"]);
});
