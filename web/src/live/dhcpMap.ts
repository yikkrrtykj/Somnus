import type { DHCPPool } from "./diagnostics";

// RC.4 Phase C: IPv4 helpers of the pool drill-down (ranges as printed
// by the device, "a - b").
export function ipNum(ip: string): number | null {
  const m = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(ip.trim());
  if (!m) return null;
  const o = m.slice(1).map(Number);
  return o.some((x) => x > 255) ? null : ((o[0]! << 24) >>> 0) + (o[1]! << 16) + (o[2]! << 8) + o[3]!;
}

export function poolBounds(range: string): [number, number] | null {
  const [a, b] = range.split("-").map((x) => ipNum(x));
  return a != null && b != null ? [Math.min(a, b), Math.max(a, b)] : null;
}

export const numIP = (v: number) => [v >>> 24, (v >>> 16) & 255, (v >>> 8) & 255, v & 255].join(".");

// Consecutive addresses as ranges ("a–b"), for the excluded list.
export function compressRanges(ips: string[]): string[] {
  const v = ips.map(ipNum).filter((x): x is number => x != null).sort((x, y) => x - y);
  const out: string[] = [];
  for (let i = 0; i < v.length; ) {
    let j = i;
    while (j + 1 < v.length && v[j + 1] === v[j]! + 1) j++;
    out.push(i === j ? numIP(v[i]!) : `${numIP(v[i]!)}–${numIP(v[j]!)}`);
    i = j + 1;
  }
  return out;
}

// V1 parity (bigscreen/dhcp-panel.js): pools sort by their first address,
// then by name.
export function comparePools(a: DHCPPool, b: DHCPPool): number {
  const x = poolBounds(a.range)?.[0];
  const y = poolBounds(b.range)?.[0];
  if (x != null && y != null && x !== y) return x - y;
  if (x != null && y == null) return -1;
  if (x == null && y != null) return 1;
  return a.name.localeCompare(b.name, "zh-CN", { numeric: true });
}

// V1 address map states, plus "arp": seen in ARP without a lease (an ARP
// entry is never counted as a DHCP lease).
export type AddrState = "conflict" | "reserved-used" | "excluded" | "used" | "arp" | "inactive" | "unknown" | "pool";

// What the map knows (RC.4 R02): an address is confirmed free ("pool")
// only when the leases, the excluded addresses, the conflicts and the ARP
// table were all read; otherwise an address without positive evidence is
// "unknown", never free. An inactive lease (Selecting, Expired) is not an
// active lease either.
export interface AddrEvidence {
  conflicts: Set<string>;
  excluded: Set<string>;
  leased: Set<string>;
  arp: Set<string>;
  inactive?: Set<string>;
  known: { leases: boolean; excluded: boolean; conflicts: boolean; arp: boolean };
}

export function addressState(ip: string, s: AddrEvidence): AddrState {
  if (s.conflicts.has(ip)) return "conflict";
  if (s.excluded.has(ip)) return s.leased.has(ip) || s.arp.has(ip) ? "reserved-used" : "excluded";
  if (s.leased.has(ip)) return "used";
  if (s.arp.has(ip)) return "arp";
  const k = s.known;
  if (!k.leases || !k.excluded || !k.conflicts || !k.arp) return "unknown";
  if (s.inactive?.has(ip)) return "inactive";
  return "pool";
}

// An active lease: no state column, or "Active" (R02).
export const activeLease = (state?: string) => !state || state.toLowerCase() === "active";

// Summary values the device did not fully give (R02): shown as "—".
export const summaryUnknown = (unknown: string[] | null | undefined, k: string) => (unknown ?? []).includes(k);

// Leases belong to the pool view only when both come from one read scope
// (same configuration and device); a missing scope is not a match.
export const sameScope = (a?: string, b?: string) => !!a && !!b && a === b;

// The addresses of a range, grouped by /24; null past a bound (a map of
// thousands of cells helps no one).
export const MAP_LIMIT = 2048;
export function addressBlocks(range: string): { prefix: string; ips: string[] }[] | null {
  const b = poolBounds(range);
  if (!b || b[1] - b[0] + 1 > MAP_LIMIT) return null;
  const out: { prefix: string; ips: string[] }[] = [];
  for (let v = b[0]; v <= b[1]; v++) {
    const ip = numIP(v);
    const prefix = ip.slice(0, ip.lastIndexOf("."));
    if (out.at(-1)?.prefix !== prefix) out.push({ prefix, ips: [] });
    out.at(-1)!.ips.push(ip);
  }
  return out;
}
