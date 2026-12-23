import { naturalCompare } from "./topoLayout";
import { portStatus, type InspectorPort } from "./topology";

// The ports of a device laid out as on its front (V1 port-panel.js): one
// block per stack member, its banks by kind of port, 24 or more in two rows
// (odd above even, or even above odd where the numbers start at 0).

export interface PortCell {
  port: InspectorPort;
  number: number;
}
export interface PortBank {
  title: string; // "Gi 1/0"
  member: number;
  rows: PortCell[][];
}
export interface PortGroups {
  members: { member: number; banks: PortBank[] }[];
  other: InspectorPort[]; // VLANs, aggregates, management ports
}

const FAMILY: [RegExp, string, number][] = [
  [/^(twentyfivegige|twentyfivegigabitethernet|twe)$/, "Twe", 25e9],
  [/^(hundredgige|hundredgigabitethernet|hu)$/, "Hu", 100e9],
  [/^(fortygige|fortygigabitethernet|fo)$/, "Fo", 40e9],
  [/^(tengige|tengigabitethernet|te|xethernet|xge|xgigabitethernet)$/, "Te", 10e9],
  [/^(twogigabitethernet|tw)$/, "Tw", 2.5e9],
  [/^(fivegigabitethernet|fi)$/, "Fi", 5e9],
  [/^(gigabitethernet|gige|gi|ge)$/, "Gi", 1e9],
  [/^(fastethernet|fa)$/, "Fa", 100e6],
  [/^(ethernet|eth|et)$/, "Eth", 0],
];

// parse splits "GigabitEthernet1/0/12" into its family, the part before the
// last number, and that number. A port without a slot is no part of a front.
function parse(name: string) {
  const m = /^([A-Za-z-]+)\s*((?:\d+\/)+)(\d{1,3})$/.exec(name.trim());
  if (!m) return undefined;
  const word = (m[1] as string).toLowerCase();
  const slot = (m[2] as string).slice(0, -1);
  const family = FAMILY.find(([re]) => re.test(word));
  return { word: m[1] as string, short: family?.[1] ?? (m[1] as string), speed: family?.[2] ?? 0, slot, number: Number(m[3]) };
}

// portSpeed is what a port that is up runs at; where that was not read, its
// name tells. One with no link has no speed: a switch reports 10M for it.
export function portSpeed(p: Pick<InspectorPort, "name" | "live" | "operational">): number | undefined {
  if (portStatus(p) !== "up") return undefined;
  const now = p.live?.capacity_bps;
  if (now) return now;
  return parse(p.name)?.speed || undefined;
}

// slowPort: a link that came up slower than the port is, as with a broken
// pair in the cable.
export function slowPort(p: Pick<InspectorPort, "name" | "live" | "operational">): boolean {
  const own = parse(p.name)?.speed ?? 0;
  const now = p.live?.capacity_bps ?? 0;
  return portStatus(p) === "up" && now > 0 && now < Math.min(own, 1e9);
}

export function portGroups(ports: InspectorPort[]): PortGroups {
  const banks = new Map<string, { title: string; member: number; cells: PortCell[] }>();
  const other: InspectorPort[] = [];
  for (const p of ports) {
    const at = p.kind === "physical" || p.kind === "unknown" ? parse(p.name) : undefined;
    if (!at) {
      other.push(p);
      continue;
    }
    const parts = at.slot.split("/");
    const key = `${at.word.toLowerCase()} ${at.slot}`;
    // The first of three numbers is the stack member.
    const bank = banks.get(key) ?? { title: `${at.short} ${at.slot}`, member: parts.length > 1 ? Number(parts[0]) : 0, cells: [] };
    bank.cells.push({ port: p, number: at.number });
    banks.set(key, bank);
  }
  const members = new Map<number, PortBank[]>();
  for (const b of [...banks.values()].sort((x, y) => x.member - y.member || naturalCompare(x.title, y.title))) {
    const cells = b.cells.sort((x, y) => x.number - y.number);
    const first = (cells[0] as PortCell).number % 2;
    const two = cells.length >= 24;
    const rows = two ? [cells.filter((c) => c.number % 2 === first), cells.filter((c) => c.number % 2 !== first)] : [cells];
    members.set(b.member, [...(members.get(b.member) ?? []), { title: b.title, member: b.member, rows }]);
  }
  return {
    members: [...members].sort(([a], [b]) => a - b).map(([member, list]) => ({ member, banks: list.sort((x, y) => Number(y.rows.length > 1) - Number(x.rows.length > 1)) })),
    other: other.sort((a, b) => naturalCompare(a.name, b.name)),
  };
}
