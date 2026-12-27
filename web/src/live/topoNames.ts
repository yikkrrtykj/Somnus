// The names on the topology. A switch reports its name with the domain set on
// it (FOH-24P.test.local); on the picture only FOH-24P is written. Nothing
// else changes: the device keeps its name, its id and its links, and the
// Inspector shows the whole name.
//
// Pure and deterministic.

import type { BizGraph, BizNode } from "./businessTopo";
import { dash } from "./infra";

const SUFFIX = /\.test\.local$/i;

export const shortSwitchName = (name: string): string => name.replace(SUFFIX, "") || name;

const same = (s: string) => s.toLowerCase();

// shortNames writes the short name of each switch, and keeps the whole one in
// full. A short name that something else on the picture has too, in whatever
// case, stays whole; where the whole names are the same as well, the address
// (or the end of the device id) tells them apart. Two boxes stay two boxes.
export function shortNames(g: BizGraph, isSwitch: (device: string) => boolean, addressOf: (device: string) => string | undefined = () => undefined): BizGraph {
  const cut = new Map<string, string>(); // node id: the short name
  for (const n of g.nodes) {
    const short = n.device && !n.unit && isSwitch(n.device) ? shortSwitchName(n.name) : n.name;
    if (short !== n.name) cut.set(n.id, short);
  }
  if (!cut.size) return g;
  const count = (names: string[]) => {
    const seen = new Map<string, number>();
    for (const s of names) seen.set(same(s), (seen.get(same(s)) ?? 0) + 1);
    return (s: string) => (seen.get(same(s)) ?? 0) > 1;
  };
  const twice = count(g.nodes.map((n) => cut.get(n.id) ?? n.name));
  const label = new Map(g.nodes.map((n) => [n.id, twice(cut.get(n.id) ?? n.name) ? n.name : (cut.get(n.id) ?? n.name)]));
  const still = count([...label.values()]);
  const mark = (n: BizNode) => addressOf(n.device ?? "") ?? n.id.slice(-6);
  return {
    ...g,
    nodes: g.nodes.map((n) => {
      if (!cut.has(n.id)) return n;
      const name = label.get(n.id) as string;
      return { ...n, name: still(name) ? `${name} (${mark(n)})` : name, full: n.name };
    }),
  };
}

// findNode is the box a typed name or address leads to: the one of just that
// name, short or whole, then the one at just that address (addresses: of each
// device), before those whose name only contains it.
export function findNode<T extends Pick<BizNode, "id" | "name" | "full" | "device">>(nodes: T[], typed: string, addresses?: ReadonlyMap<string, string>): T | undefined {
  const q = same(typed.trim());
  if (!q) return undefined;
  const names = (n: T) => [n.name, n.full ?? ""].map(same);
  return nodes.find((n) => names(n).includes(q)) ?? nodes.find((n) => addresses?.get(n.device ?? n.id) === q) ?? nodes.find((n) => [...names(n), same(n.id)].some((s) => s.includes(q)));
}

// pingAddresses is the address each device is pinged on (the first of several);
// one the reader may not see is left out.
export function pingAddresses(targets?: { device_id?: string; address: string }[] | null): Map<string, string> {
  const out = new Map<string, string>();
  for (const p of [...(targets ?? [])].sort((a, b) => a.address.localeCompare(b.address)))
    if (p.device_id && !out.has(p.device_id) && dash(p.address) !== "—") out.set(p.device_id, p.address);
  return out;
}
