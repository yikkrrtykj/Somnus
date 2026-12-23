// Checks a pasted Cisco "show running-config" (V1 platform.js
// lintSwitchConfig): what the ports of the players need so that a wrong
// cable or a private router does not take the event down. Pure rules over
// the text; nothing is sent anywhere.

export type Level = "bad" | "warn" | "info";
export type Source = "core" | "access" | "both";
export type Code =
  | "bpduguard" | "portfast" | "storm" | "stormAction" | "dhcpTrust" | "trunkGuard"
  | "vstack" | "logging" | "recoverBpdu" | "recoverStorm" | "recoverInterval"
  | "noUplink" | "uplinkVlans" | "snooping" | "noTrust" | "coreVlans" | "nativeVlan" | "noPorts";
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

// The VLANs a configuration serves and lets through its trunks.
function vlans(c: Config) {
  const allowed = new Set<number>();
  const native = new Set<number>();
  let restricted = false;
  for (const p of c.ports.filter((x) => x.uplink)) {
    for (const m of p.body.matchAll(/^switchport trunk allowed vlan(?: add)? ([\d,\- ]+)$/gim)) {
      restricted = true;
      for (const part of (m[1] as string).split(",")) {
        const [from = 0, to = from] = part.trim().split("-").map(Number);
        for (let v = from; v > 0 && v <= Math.min(to, 4094); v++) allowed.add(v);
      }
    }
    const n = /^switchport trunk native vlan (\d+)/im.exec(p.body)?.[1];
    if (n) native.add(Number(n));
  }
  return { allowed, native, restricted, access: new Set(c.ports.map((p) => p.access).filter((v): v is number => typeof v === "number")) };
}

function checkOne(c: Config, source: "core" | "access"): Finding[] {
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
  if (!g(/^spanning-tree portfast (edge )?bpduguard default$/im)) at("bad", "bpduguard", without(access, /^spanning-tree bpduguard enable/im));
  at("bad", "dhcpTrust", having(access, /^ip dhcp snooping trust/im));
  at("bad", "trunkGuard", having(c.ports.filter((p) => p.trunk), /^spanning-tree bpduguard enable/im));
  if (!g(/^spanning-tree portfast (edge )?default$/im)) at("warn", "portfast", without(access, /^spanning-tree portfast/im));
  at("warn", "storm", without(access, /^storm-control broadcast level/im));
  at("warn", "stormAction", without(having(access, /^storm-control broadcast level/im), /^storm-control action shutdown/im));

  if (access.length) {
    const v = vlans(c);
    const missing = [...v.access].filter((x) => !v.allowed.has(x));
    if (!c.ports.some((p) => p.uplink)) add("info", "noUplink");
    else if (v.restricted && missing.length) add("bad", "uplinkVlans", { vlans: spans(missing) });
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
// and whether the two fit together.
export function checkSwitches(coreText: string, accessText: string): Finding[] {
  const core = coreText.trim() ? parseConfig(coreText) : null;
  const other = accessText.trim() ? parseConfig(accessText) : null;
  const out = [...(core ? checkOne(core, "core") : []), ...(other ? checkOne(other, "access") : [])];
  if (core && other) {
    const a = vlans(core);
    const b = vlans(other);
    const missing = [...new Set([...b.access, ...b.allowed])].filter((v) => !a.allowed.has(v));
    if (a.restricted && missing.length) out.push({ source: "both", level: "bad", code: "coreVlans", vlans: spans(missing) });
    if (a.native.size && b.native.size && ![...b.native].some((v) => a.native.has(v))) out.push({ source: "both", level: "warn", code: "nativeVlan", vlans: spans(a.native), other: spans(b.native) });
  }
  return out.sort((x, y) => RANK[x.level] - RANK[y.level]);
}
