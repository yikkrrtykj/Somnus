// Checks a pasted Cisco "show running-config" (V1 platform.js
// lintSwitchConfig): what the ports of the players need so that a wrong
// cable or a private router does not take the event down. Pure rules over
// the text; nothing is sent anywhere.

export type Level = "bad" | "warn" | "info";
export type Source = "core" | "access" | "both";
export type Code =
  | "bpduguard" | "bpduguardIdle" | "portfast" | "storm" | "stormAction" | "dhcpTrust" | "trunkGuard"
  | "vstack" | "logging" | "recoverBpdu" | "recoverStorm" | "recoverInterval"
  | "noUplink" | "uplinkVlans" | "snooping" | "noTrust" | "coreVlans" | "coreUnsure" | "nativeVlan" | "noPorts";
export interface Finding {
  source: Source;
  level: Level;
  code: Code;
  ports?: string; // "Gi1/0/1-10"
  count?: number;
  vlans?: string;
  other?: string;
}

interface Port {
  name: string;
  body: string;
  trunk: boolean;
  uplink: boolean;
  access: number | null | undefined; // VLAN, null: an access port without one
}
interface Config {
  global: string;
  ports: Port[];
}

// A port ends at the next line that is not indented; where the paste lost
// its indentation, at the next "!" or interface.
export function parseConfig(text: string): Config {
  const lines = text.split(/\r?\n/);
  const indented = lines.some((l) => /^\s+(switchport|description|spanning-tree|ip address|no |shutdown)/i.test(l));
  const global: string[] = [];
  const blocks: { name: string; lines: string[] }[] = [];
  let open = false;
  for (const line of lines) {
    const m = /^\s*interface\s+(.+?)\s*$/i.exec(line);
    if (m) {
      blocks.push({ name: m[1] as string, lines: [] });
      open = true;
    } else if (open && line.trim() !== "!" && (!indented || /^\s/.test(line) || !line.trim())) (blocks[blocks.length - 1] as { lines: string[] }).lines.push(line.trim());
    else {
      open = false;
      global.push(line.trim());
    }
  }
  const ports = blocks.map(({ name, lines: own }): Port => {
    const body = own.join("\n");
    const says = `${name}\n${/^description\s+(.*)$/im.exec(body)?.[1] ?? ""}`;
    const trunk = /^switchport mode trunk|^switchport trunk allowed|^channel-group \d+/im.test(body) || /^port-channel/i.test(name);
    const access = /^switchport mode access/im.test(body) || (/^switchport access vlan/im.test(body) && !/^switchport mode trunk/im.test(body));
    const uplink = trunk || /port-channel|\bpo\d+\b|uplink|to[-_ ]?(core|dist)|trunk|\bcore\b|firewall|\bfw\b|router|\blag\b/i.test(says);
    const vlan = /^switchport access vlan (\d+)/im.exec(body)?.[1];
    return { name, body, trunk, uplink, access: access && !uplink ? (vlan ? Number(vlan) : null) : undefined };
  });
  return { global: global.join("\n"), ports: ports.filter((p) => !/^shutdown$/im.test(p.body)) };
}

const SHORT: [RegExp, string][] = [
  [/^tengigabitethernet$/i, "Te"],
  [/^twentyfivegige?$/i, "Twe"],
  [/^fortygigabitethernet$|^fortygige?$/i, "Fo"],
  [/^hundredgige?$/i, "Hu"],
  [/^gigabitethernet$/i, "Gi"],
  [/^fastethernet$/i, "Fa"],
  [/^ethernet$/i, "Eth"],
  [/^port-channel$/i, "Po"],
];

// spans writes sorted numbers as "1-4,7".
export function spans(numbers: Iterable<number>): string {
  const out: [number, number][] = [];
  for (const n of [...new Set(numbers)].sort((a, b) => a - b)) {
    const last = out[out.length - 1];
    if (last && n === last[1] + 1) last[1] = n;
    else out.push([n, n]);
  }
  return out.map(([a, b]) => (a === b ? `${a}` : `${a}-${b}`)).join(",");
}

export function portRanges(names: string[]): string {
  const groups = new Map<string, number[]>();
  const rest: string[] = [];
  for (const name of names) {
    const m = /^([a-z][a-z-]*?)\s*((?:\d+\/)*)(\d+)$/i.exec(name);
    if (!m) {
      rest.push(name);
      continue;
    }
    const head = `${SHORT.find(([re]) => re.test(m[1] as string))?.[1] ?? m[1]}${m[2]}`;
    groups.set(head, [...(groups.get(head) ?? []), Number(m[3])]);
  }
  return [...[...groups].map(([head, n]) => head + spans(n)), ...rest].join(" ");
}

// What one trunk lets through. Without a list, or with "all" and "except",
// that is every VLAN but those in out; with a list only those in list.
interface Trunk {
  port: Port;
  list: Set<number> | null;
  out: Set<number>;
  native: number; // 1 unless it says another
  explicit: boolean; // it says a native VLAN
}

const numbersOf = (text: string): number[] => {
  const out: number[] = [];
  for (const part of text.split(",")) {
    const [from = 0, to = from] = part.trim().split("-").map(Number);
    for (let v = from; v > 0 && v <= Math.min(to, 4094); v++) out.push(v);
  }
  return out;
};

const descriptionOf = (p: Port) => /^description\s+(.*)$/im.exec(p.body)?.[1] ?? "";

// The trunks of a configuration. The members of a port-channel say what it
// says; where it is in the paste they are not trunks of their own.
function trunks(c: Config): Trunk[] {
  const channels = new Set(c.ports.map((p) => /^port-channel\s*(\d+)$/i.exec(p.name)?.[1]).filter(Boolean));
  return c.ports
    .filter((p) => p.trunk && !/^no switchport$|^switchport mode access/im.test(p.body) && !channels.has(/^channel-group (\d+)/im.exec(p.body)?.[1]))
    .map((port) => {
      let list: Set<number> | null = null;
      const out = new Set<number>();
      for (const m of port.body.matchAll(/^switchport trunk allowed vlan (?:(add|remove|except) )?(all|none|[\d,\- ]+)$/gim)) {
        const [how, what] = [m[1]?.toLowerCase(), (m[2] as string).toLowerCase()];
        const n = what === "all" || what === "none" ? [] : numbersOf(what);
        if (how === "add") n.forEach((v) => (list ? list.add(v) : out.delete(v)));
        else if (how === "remove") n.forEach((v) => (list ? list.delete(v) : out.add(v)));
        else {
          list = what === "all" || how === "except" ? null : new Set(n);
          out.clear();
          if (how === "except") n.forEach((v) => out.add(v));
        }
      }
      const native = /^switchport trunk native vlan (\d+)/im.exec(port.body)?.[1];
      return { port, list, out, native: native ? Number(native) : 1, explicit: !!native };
    });
}

const passes = (x: Trunk, v: number) => (x.list ? x.list.has(v) : !x.out.has(v));
const accessVLANs = (c: Config) => new Set(c.ports.map((p) => p.access).filter((v): v is number => typeof v === "number"));

// One end of a cable that CDP told of: the port of a switch and the switch at
// the other end.
export interface Cable {
  device: string;
  port: string;
  peer: string;
  peerPort: string;
  peerCore: boolean;
}

const short = (name: string) => name.trim().toLowerCase().split(".")[0] ?? "";
const hostname = (c: Config) => short(/^hostname\s+(\S+)/im.exec(c.global)?.[1] ?? "");
const portKey = (name: string) => portRanges([name.replace(/\s+/g, "")]).toLowerCase();

// The trunks at the ports that are cabled so. A member stands for its
// port-channel. null: CDP says nothing of a port in this paste.
function cabled(c: Config, cables: Cable[], to: (x: Cable) => boolean): Trunk[] | null {
  const name = hostname(c);
  const at = new Set(cables.filter((x) => name && short(x.device) === name && to(x)).map((x) => portKey(x.port)));
  const ports = c.ports.filter((p) => at.has(portKey(p.name)));
  if (!ports.length) return null;
  return trunksAt(c, ports);
}

function trunksAt(c: Config, ports: Port[]): Trunk[] {
  const names = new Set(ports.flatMap((p) => [portKey(p.name), `po${/^channel-group (\d+)/im.exec(p.body)?.[1] ?? "-"}`]));
  return trunks(c).filter((x) => names.has(portKey(x.port.name)));
}

// The native VLANs that differ, cable by cable where CDP names both ends:
// another link that fits says nothing of this one. Elsewhere only what both
// configurations say is compared, and one pair that fits is enough.
function nativeDiffers(core: Config, other: Config, link: Trunk[], cables: Cable[]): [number[], number[]] | null {
  const [here, there] = [hostname(core), hostname(other)];
  const at = (c: Config, name: string) => trunksAt(c, c.ports.filter((p) => portKey(p.name) === portKey(name)))[0];
  const pairs = cables
    .filter((x) => here && there && short(x.device) === here && short(x.peer) === there)
    .flatMap((x) => {
      const [a, b] = [at(core, x.port), at(other, x.peerPort)];
      return a && b ? [[a, b] as const] : [];
    });
  if (pairs.length) {
    const wrong = pairs.filter(([a, b]) => a.native !== b.native);
    return wrong.length ? [wrong.map(([a]) => a.native), wrong.map(([, b]) => b.native)] : null;
  }
  const says = (list: Trunk[]) => list.filter((x) => x.explicit).map((x) => x.native);
  const up = towardsCore(other, cables);
  const [a, b] = [says(link), says(up)];
  return a.length && b.length && !up.some((x) => link.some((y) => y.native === x.native)) ? [a, b] : null;
}

// The trunks of a switch towards the core: the cabled ones, those that say
// so in the description, else any.
function towardsCore(c: Config, cables: Cable[]): Trunk[] {
  const known = cabled(c, cables, (x) => x.peerCore);
  if (known) return known;
  const all = trunks(c);
  const named = all.filter((x) => /uplink|to[-_ ]?(core|dist)|\bcore\b/i.test(descriptionOf(x.port)));
  return named.length ? named : all;
}

// The trunks of the core to the other switch. A description may be older than
// the cable: it counts only where CDP says nothing. Without either every
// trunk may be the link.
function towards(core: Config, other: Config, cables: Cable[]): { sure: boolean; list: Trunk[] } {
  const name = hostname(other);
  const known = cabled(core, cables, (x) => !!name && short(x.peer) === name);
  if (known) return { sure: true, list: known };
  const all = trunks(core);
  const word = new RegExp(`(^|[^a-z0-9])${name.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}($|[^a-z0-9])`, "i");
  const own = name ? all.filter((x) => word.test(descriptionOf(x.port))) : [];
  return own.length ? { sure: true, list: own } : { sure: false, list: all };
}

function checkOne(c: Config, source: "core" | "access", cables: Cable[]): Finding[] {
  const out: Finding[] = [];
  const add = (level: Level, code: Code, more: Partial<Finding> = {}) => out.push({ source, level, code, ...more });
  if (!c.ports.length) return [{ source, level: "info", code: "noPorts" }];
  const g = (re: RegExp) => re.test(c.global);
  const at = (level: Level, code: Code, ports: Port[]) => {
    if (ports.length) add(level, code, { ports: portRanges(ports.map((p) => p.name)), count: ports.length });
  };
  const without = (ports: Port[], re: RegExp) => ports.filter((p) => !re.test(p.body));
  const having = (ports: Port[], re: RegExp) => ports.filter((p) => re.test(p.body));

  // The core has no players on it: its ports are not held to these.
  const access = source === "core" ? [] : c.ports.filter((p) => p.access !== undefined);
  // The global BPDU Guard works on PortFast ports only (Catalyst 2960-X
  // Layer 2 guide), and a port can switch either off for itself.
  const fast = (p: Port) => /^spanning-tree portfast( edge)?( trunk)?$/im.test(p.body) || (g(/^spanning-tree portfast (edge )?default$/im) && !/^spanning-tree portfast (disable|network)/im.test(p.body));
  const guard = g(/^spanning-tree portfast (edge )?bpduguard default$/im);
  const open = without(access, /^spanning-tree bpduguard enable/im);
  const idle = open.filter((p) => guard && !fast(p) && !/^spanning-tree bpduguard disable/im.test(p.body));
  at("bad", "bpduguard", open.filter((p) => !idle.includes(p) && !(guard && fast(p) && !/^spanning-tree bpduguard disable/im.test(p.body))));
  at("bad", "bpduguardIdle", idle);
  at("bad", "dhcpTrust", having(access, /^ip dhcp snooping trust/im));
  at("bad", "trunkGuard", having(c.ports.filter((p) => p.trunk), /^spanning-tree bpduguard enable/im));
  at("warn", "portfast", access.filter((p) => !fast(p) && !idle.includes(p)));
  at("warn", "storm", without(access, /^storm-control broadcast level/im));
  at("warn", "stormAction", without(having(access, /^storm-control broadcast level/im), /^storm-control action shutdown/im));

  if (access.length) {
    const up = towardsCore(c, cables);
    const missing = [...accessVLANs(c)].filter((v) => !up.some((x) => passes(x, v)));
    if (!c.ports.some((p) => p.uplink)) add("info", "noUplink");
    else if (up.length && missing.length) add("bad", "uplinkVlans", { vlans: spans(missing) });
    if (!g(/^ip dhcp snooping( vlan .*)?$/im)) add("warn", "snooping");
    else if (!c.ports.some((p) => /^ip dhcp snooping trust/im.test(p.body))) add("warn", "noTrust");
  }
  if (!g(/^logging (host )?\d{1,3}(\.\d{1,3}){3}/im)) add("warn", "logging");
  if (!g(/^errdisable recovery cause (bpduguard|all)$/im)) add("info", "recoverBpdu");
  if (!g(/^errdisable recovery cause (storm-control|all)$/im)) add("info", "recoverStorm");
  if (!g(/^errdisable recovery interval \d+/im)) add("info", "recoverInterval");
  if (!g(/^no vstack$/im)) add("info", "vstack");
  return out;
}

const RANK: Record<Level, number> = { bad: 0, warn: 1, info: 2 };

// checkSwitches reads the core and one other switch, either may be empty,
// and whether the two fit together. cables are those CDP told of.
export function checkSwitches(coreText: string, accessText: string, cables: Cable[] = []): Finding[] {
  const core = coreText.trim() ? parseConfig(coreText) : null;
  const other = accessText.trim() ? parseConfig(accessText) : null;
  const out = [...(core ? checkOne(core, "core", cables) : []), ...(other ? checkOne(other, "access", cables) : [])];
  if (core && other) {
    const there = trunks(other);
    const link = towards(core, other, cables);
    const used = [...new Set([...accessVLANs(other), ...there.flatMap((x) => [...(x.list ?? [])])])];
    // A link must let every VLAN through by itself. When nothing says which
    // trunk it is, one that does is enough, and the best of them is told of.
    const missing = link.list.map((x) => used.filter((v) => !passes(x, v))).sort((x, y) => x.length - y.length)[0] ?? [];
    if (missing.length) out.push({ source: "both", level: "bad", code: "coreVlans", vlans: spans(missing), ...(link.sure ? { ports: portRanges(link.list.map((x) => x.port.name)) } : {}) });
    else if (!link.sure) {
      const tight = link.list.filter((x) => used.some((v) => !passes(x, v)));
      if (tight.length) out.push({ source: "both", level: "info", code: "coreUnsure", vlans: spans(used.filter((v) => tight.some((x) => !passes(x, v)))), ports: portRanges(tight.map((x) => x.port.name)) });
    }
    const native = nativeDiffers(core, other, link.list, cables);
    if (native) out.push({ source: "both", level: "warn", code: "nativeVlan", vlans: spans(native[0]), other: spans(native[1]) });
  }
  return out.sort((x, y) => RANK[x.level] - RANK[y.level]);
}
