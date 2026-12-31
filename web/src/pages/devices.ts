// The devices of a configuration draft as the pages show them: a switch,
// firewall or server is filled in once, in the section that owns it, and
// the server derives the rest when it loads the draft
// (internal/wsconfig/derive.go). A configuration made before that also
// names its devices in the gateway and Ping lists: those entries are
// shown with the device, and go when it is removed. Pure rules over the
// draft body; nothing here writes to the server.

import type { Obj } from "./json";

export type SwitchRole = "core" | "stage" | "access";

const isObj = (v: unknown): v is Obj => !!v && typeof v === "object" && !Array.isArray(v);
const obj = (v: unknown): Obj => (isObj(v) ? v : {});
const list = (v: unknown): Obj[] => (Array.isArray(v) ? v.filter(isObj) : []);
const strings = (v: unknown): string[] => (Array.isArray(v) ? v.filter((x): x is string => typeof x === "string") : []);
const str = (v: unknown): string => (typeof v === "string" ? v : "");

// ---- Addresses -------------------------------------------------------------

export function ipv4(s: string): number | null {
  const p = s.split(".");
  if (p.length !== 4 || !p.every((x) => /^\d{1,3}$/.test(x) && Number(x) <= 255)) return null;
  return p.reduce((n, x) => n * 256 + Number(x), 0);
}
const dotted = (n: number) => [24, 16, 8, 0].map((b) => Math.floor(n / 2 ** b) % 256).join(".");

// A typed box: addresses and ranges parted by commas, spaces or new lines,
// with either hyphen and any spacing around it.
export function splitAddresses(text: string): string[] {
  const out = text
    .replace(/\s*[-\u2010-\u2015\uff0d~\uff5e]\s*/g, "-")
    .split(/[\s,;\uff0c\u3001\uff1b]+/)
    .filter(Boolean);
  return [...new Set(out)];
}

// The first and last address of an entry; null when it is neither an
// address, a range (10.0.0.10-40, 10.0.0.10-10.0.1.5) nor a CIDR.
export function span(entry: string): [number, number] | null {
  const single = ipv4(entry);
  if (single !== null) return [single, single];
  const dash = entry.split("-");
  if (dash.length === 2) {
    const from = ipv4(dash[0] as string);
    const end = dash[1] as string;
    if (from === null) return null;
    const to = /^\d{1,3}$/.test(end) ? (Number(end) <= 255 ? from - (from % 256) + Number(end) : null) : ipv4(end);
    return to !== null && to >= from ? [from, to] : null;
  }
  const [net, bits, more] = entry.split("/");
  const base = ipv4(net ?? "");
  if (base === null || more !== undefined || !/^\d{1,2}$/.test(bits ?? "") || Number(bits) > 32) return null;
  const size = 2 ** (32 - Number(bits));
  return [base - (base % size), base - (base % size) + size - 1];
}
export const isAddress = (e: string) => ipv4(e) !== null;
const inside = (address: string, cidr: string) => {
  const a = ipv4(address);
  const c = span(cidr);
  return a !== null && c !== null && a >= c[0] && a <= c[1];
};

// The entries that cannot be used, to name them beside the box. A core
// switch is an address of its own.
export function badEntries(role: SwitchRole, entries: string[]): string[] {
  return entries.filter((e) => (role === "core" ? !isAddress(e) : span(e) === null));
}

// ---- Sections --------------------------------------------------------------

export const SWITCH_CAPABILITIES = ["ifmib", "lag", "entity", "stackwise", "optics", "lldp", "cdp", "fdb"];
// The credential for a configuration that has none yet.
const DEFAULT_CREDENTIAL = "snmp";
const DEFAULT_CREDENTIAL_ENV = "SOMNUS_SNMP_COMMUNITY";

interface Parts {
  collection: Obj;
  targets: Obj[];
  gateways: Obj[];
  pings: Obj[];
}
const parts = (body: Obj): Parts => {
  const collection = obj(body.collection);
  return { collection, targets: list(collection.targets), gateways: list(obj(body.infra).gateways), pings: list(obj(body.monitor).targets) };
};

// The sections a device needs: without them the server has nothing to load
// it into. Topology has no switch of its own on the pages.
export function withSections(body: Obj): Obj {
  const infra = obj(body.infra);
  const monitor = obj(body.monitor);
  return {
    ...body,
    infra: { ...infra, gateways: infra.gateways ?? [], resources: infra.resources ?? [] },
    monitor: { ...monitor, targets: monitor.targets ?? [], custom: monitor.custom ?? {}, topology: monitor.topology ?? { enabled: true } },
  };
}

// Every polled address is allowed: an allowed network that covers it stays
// as it is, else the address itself is added, and goes with the device.
function withCollection(body: Obj, targets: Obj[], discovery: Obj | undefined): Obj {
  const old = obj(body.collection);
  const before = new Set(list(old.targets).map((t) => str(t.address)));
  const now = targets.map((t) => str(t.address));
  let cidrs = strings(old.allowed_cidrs).filter((c) => !(c.endsWith("/32") && before.has(c.slice(0, -3)) && !now.includes(c.slice(0, -3))));
  for (const a of now) if (isAddress(a) && !cidrs.some((c) => inside(a, c))) cidrs = [...cidrs, `${a}/32`];
  const next: Obj = { ...old, allowed_cidrs: cidrs, credentials: isObj(old.credentials) ? old.credentials : {}, targets, discovery };
  if (!discovery) delete next.discovery;
  // A credential that is used but not there yet is the default one.
  for (const name of [...targets.map((t) => str(t.credential)), str(obj(discovery).credential)]) {
    if (name && !isObj(obj(next.credentials)[name])) next.credentials = { ...obj(next.credentials), [name]: { version: "2c", community_env: DEFAULT_CREDENTIAL_ENV } };
  }
  return { ...withSections(body), collection: next };
}

// ---- Switches --------------------------------------------------------------

const GATEWAY_ROLE: Record<string, SwitchRole> = { core: "core", stage: "stage", distribution: "access" };
const PING_ROLE: Record<string, SwitchRole> = { "infra-core-ping": "core", "infra-dist-ping": "access" };
const ROLE_GATEWAY: Record<SwitchRole, string> = { core: "core", stage: "stage", access: "distribution" };

// The place of a polled device among the switches (a firewall, server or
// AP has none).
function targetRole(t: Obj): SwitchRole | null {
  if (!["switch", "router", "unknown"].includes(str(t.kind))) return null;
  return t.role === "core" || t.role === "stage" ? t.role : t.role === "access" || t.role === "other" ? "access" : null;
}

// The firewall page answers for all of these: some sites list a unit with
// the job of the VIP.
export function firewallAddresses(body: Obj): string[] {
  const fw = obj(obj(body.infra).firewall);
  return [str(fw.vip), ...list(fw.units).map((u) => str(u.address))].filter(Boolean);
}

// The addresses listed one by one, with their place.
export function listedSwitches(body: Obj): Map<string, SwitchRole> {
  const { targets, gateways, pings } = parts(body);
  const out = new Map<string, SwitchRole>();
  const others = new Set(targets.filter((t) => targetRole(t) === null).map((t) => str(t.address)));
  for (const t of targets) {
    const r = targetRole(t);
    if (r) out.set(str(t.address), r);
  }
  const add = (address: string, r: SwitchRole | undefined) => {
    if (address && r && !out.has(address) && !others.has(address)) out.set(address, r);
  };
  for (const g of gateways) add(str(g.address), GATEWAY_ROLE[str(g.kind)]);
  for (const p of pings) add(str(p.address), PING_ROLE[str(p.job)]);
  return out;
}

function ranges(body: Obj): Record<"stage" | "access", string[]> {
  const d = obj(obj(body.collection).discovery);
  const plain = strings(d.ranges);
  const stage = strings(d.stage_ranges);
  // discovery.role is the older way to say the ranges are the stage's.
  return d.role === "stage" ? { stage: [...stage, ...plain], access: [] } : { stage, access: plain };
}

export function switchEntries(body: Obj, role: SwitchRole): string[] {
  const listed = [...listedSwitches(body)].filter(([, r]) => r === role).map(([a]) => a);
  return [...new Set([...listed, ...(role === "core" ? [] : ranges(body)[role])])];
}

// A short core range is written out: 10.0.0.1-2 are two core switches.
function coreAddresses(entries: string[]): string[] {
  return entries.flatMap((e) => {
    const s = isAddress(e) ? null : span(e);
    if (!s || s[1] - s[0] >= 16) return [e];
    return Array.from({ length: s[1] - s[0] + 1 }, (_, i) => dotted(s[0] + i));
  });
}

// setSwitches puts entries (as typed) in the box of role. What is not an
// address or a range is kept, so the check before an apply names it; a
// switch typed into another box moves there.
export function setSwitches(body: Obj, role: SwitchRole, typed: string[]): Obj {
  const entries = role === "core" ? [...new Set(coreAddresses(typed))] : typed;
  const listed = listedSwitches(body);
  // An address that was entered as a range of one stays a range.
  const asRange = new Set(role === "core" ? [] : ranges(body)[role].filter((e) => !listed.has(e)));
  const single = (e: string) => role === "core" || (isAddress(e) && !asRange.has(e));
  const removed = new Set(switchEntries(body, role).filter((e) => listed.has(e) && !entries.includes(e)));
  const wanted = entries.filter(single);
  const { collection, targets, gateways, pings } = parts(body);
  const credential = snmpCredential(body, "switch");

  const caps = (own: unknown) => {
    const c = strings(own).length ? strings(own) : SWITCH_CAPABILITIES;
    return role === "core" && !c.includes("arp") ? [...c, "arp"] : c;
  };
  let next = targets.filter((t) => !(targetRole(t) && removed.has(str(t.address))));
  for (const a of wanted) {
    // Only what changes is written: a switch already in this box stays as
    // it is, also one that is only pinged.
    if (listed.get(a) === role) continue;
    const i = next.findIndex((t) => str(t.address) === a);
    if (i >= 0) next = next.map((t, j) => (j === i ? { ...t, kind: "switch", role, capabilities: caps(t.capabilities) } : t));
    else next = [...next, { address: a, kind: "switch", role, credential, capabilities: caps(undefined) }];
  }

  const own = entries.filter((e) => !single(e));
  const all = ranges(body);
  const plan = role === "core" ? all : { ...all, [role]: own };
  const old = obj(collection.discovery);
  const discovery: Obj = { ...old, ranges: plan.access, stage_ranges: plan.stage, credential: str(old.credential) || credential };
  if (!plan.stage.length) delete discovery.stage_ranges;
  if (plan !== all) delete discovery.role;

  const out = withCollection(body, next, plan.access.length || plan.stage.length ? (plan === all ? old : discovery) : undefined);
  const moved = new Set(wanted.filter((a) => listed.has(a) && listed.get(a) !== role));
  const infra = obj(out.infra);
  const monitor = obj(out.monitor);
  return {
    ...out,
    infra: {
      ...infra,
      gateways: gateways
        .filter((g) => !(GATEWAY_ROLE[str(g.kind)] && removed.has(str(g.address))))
        .map((g) => (GATEWAY_ROLE[str(g.kind)] && moved.has(str(g.address)) ? { ...g, kind: ROLE_GATEWAY[role] } : g)),
    },
    monitor: { ...monitor, targets: pings.filter((p) => !(PING_ROLE[str(p.job)] && (removed.has(str(p.address)) || moved.has(str(p.address))))) },
  };
}

// ---- SNMP community --------------------------------------------------------

const FIREWALL_CREDENTIAL = "snmp-firewall";

// The credential the switches (or the firewall) are read with. The firewall
// follows the switches unless it was given its own, which is done in the
// whole body (or by an earlier version, whose page had a box for it).
export function snmpCredential(body: Obj, of: "switch" | "firewall"): string {
  const { collection, targets } = parts(body);
  const used = (firewall: boolean) => str(targets.find((t) => (t.kind === "firewall") === firewall && str(t.credential))?.credential);
  // Members without a shared address have no polled device to name theirs.
  if (of === "firewall" && (used(true) || isObj(obj(collection.credentials)[FIREWALL_CREDENTIAL]))) return used(true) || FIREWALL_CREDENTIAL;
  return str(obj(collection.discovery).credential) || used(false) || (Object.keys(obj(collection.credentials)).find((c) => !c.includes("firewall")) ?? DEFAULT_CREDENTIAL);
}

// How the community is set: typed on the page, kept in the server's files
// (which the page cannot look into), the switches' own, or not at all.
export function communityState(body: Obj, of: "switch" | "firewall"): "set" | "env" | "same" | "unset" {
  const name = snmpCredential(body, of);
  if (of === "firewall" && name === snmpCredential(body, "switch")) return "same";
  const c = obj(obj(obj(body.collection).credentials)[name]);
  const secret = obj(obj(c.community).$secret);
  if (secret.set || secret.value) return "set";
  // The page itself names the environment of a new configuration.
  return str(c.community_file) || (str(c.community_env) && c.community_env !== DEFAULT_CREDENTIAL_ENV) ? "env" : "unset";
}

// withCommunity puts the typed community of the switches into the body that
// is saved. The environment or file named before stays as it is; the typed
// one goes first.
export function withCommunity(body: Obj, value: string): Obj {
  const old = obj(body.collection);
  const name = snmpCredential(body, "switch");
  const credentials = obj(old.credentials);
  const before = isObj(credentials[name]) ? credentials[name] : { version: "2c" };
  const next: Obj = { ...old, allowed_cidrs: old.allowed_cidrs ?? [], targets: list(old.targets), credentials: { ...credentials, [name]: { ...before, community: { $secret: { value } } } } };
  return { ...withSections(body), collection: next };
}

// ---- Firewall --------------------------------------------------------------

// setFirewallVIP changes the address of the firewall everywhere it is
// named: it is polled (interfaces and WAN), and searched for WAN lines.
export function setFirewallVIP(body: Obj, vip: string): Obj {
  const infra = obj(body.infra);
  const fw = obj(infra.firewall);
  const old = str(fw.vip);
  const { collection, targets } = parts(body);
  const credentials = Object.keys(obj(collection.credentials));
  const at = targets.findIndex((t) => t.kind === "firewall" && (old ? str(t.address) === old : !str(t.address)));
  const more = new Set(moreFirewalls(body).map((r) => str(r.address)));
  const known = targets.some((t) => (t.kind === "firewall" && !more.has(str(t.address))) || str(t.address) === vip);
  let next = targets;
  if (!vip) next = targets.filter((_, i) => i !== at);
  else if (at >= 0) next = targets.map((t, i) => (i === at ? { ...t, address: vip } : t));
  else if (!known) next = [...targets, { address: vip, kind: "firewall", role: "firewall", credential: credentials.find((c) => c.includes("firewall")) ?? credentials[0] ?? DEFAULT_CREDENTIAL, capabilities: ["ifmib", "wan"] }];
  const isp = obj(infra.isp);
  const lines = list(isp.lines).some((l) => old && l.metric_target === old) ? { lines: list(isp.lines).map((l) => (l.metric_target === old ? { ...l, metric_target: vip || undefined } : l)) } : {};
  // The tunnels are on the firewall unless another device was given.
  const tunnels = Array.isArray(infra.tunnels) ? { tunnels: list(infra.tunnels).map((t) => (!str(t.target) || t.target === old ? { ...t, target: vip } : t)) } : {};
  const out = withCollection({ ...body, infra: { ...infra, ...tunnels, firewall: { ...fw, vip } } }, next, isObj(collection.discovery) ? collection.discovery : undefined);
  // The WAN lines are looked for on the firewall unless that was switched
  // off; without an address there is nothing to look at.
  const search: Obj = { ...isp, ...lines };
  const others = strings(isp.discovery_targets).filter((a) => a !== old || more.has(a));
  const searched = vip && ((old && strings(isp.discovery_targets).includes(old)) || (isp.auto_discovery !== false && !others.some((a) => !more.has(a)))) ? [...new Set([vip, ...others])] : others;
  if (searched.length || isp.auto_discovery === false) Object.assign(search, { auto_discovery: isp.auto_discovery !== false, discovery_targets: searched });
  else {
    delete search.auto_discovery;
    delete search.discovery_targets;
  }
  if (Object.keys(search).length) obj(out.infra).isp = search;
  return follow(body, out);
}

// The firewalls that have nothing to do with the first one: a name and an
// address each. They are gateways of the VIP kind that the firewall itself
// does not account for.
// An address alone does not tell them apart: one that is being typed may
// pass through the address of the first (10.0.0.2 on the way to 10.0.0.25).
const isMore = (g: Obj, body: Obj) => {
  if (g.kind !== "firewall_vip") return false;
  if (!firewallAddresses(body).includes(str(g.address))) return true;
  const fw = obj(obj(body.infra).firewall);
  const name = str(g.name);
  const base = str(fw.name) || "firewall";
  return ![base, ...list(fw.units).map((u) => str(u.name))].includes(name) && !(name.startsWith(`${base}-`) && /^\d+$/.test(name.slice(base.length + 1)));
};
export function moreFirewalls(body: Obj): Obj[] {
  return parts(body).gateways.filter((g) => isMore(g, body));
}

// setMoreFirewalls writes the list: like the first firewall, each is pinged,
// polled and searched for WAN lines.
export function setMoreFirewalls(body: Obj, rows: Obj[]): Obj {
  const infra = obj(body.infra);
  const { collection, targets, gateways, pings } = parts(body);
  const own = firewallAddresses(body);
  const before = moreFirewalls(body);
  // Typing changes a row in place; its device goes along.
  const moved = new Map(before.length === rows.length ? before.map((g, i) => [str(g.address), str(rows[i]?.address)]) : []);
  const now = new Set(rows.map((r) => str(r.address)).filter(Boolean));
  const gone = new Set(before.map((g) => str(g.address)).filter((a) => a && !now.has(a) && !own.includes(a)));
  let next = targets.flatMap((t) => {
    if (t.kind !== "firewall" || !gone.has(str(t.address))) return [t];
    const to = moved.get(str(t.address));
    return to && !targets.some((x) => x.address === to) ? [{ ...t, address: to }] : [];
  });
  const credential = snmpCredential(body, "firewall");
  for (const a of now) if (!next.some((t) => t.address === a)) next = [...next, { address: a, kind: "firewall", role: "firewall", credential, capabilities: ["ifmib", "wan"] }];
  const isp = obj(infra.isp);
  const was = strings(isp.discovery_targets);
  const kept = was.filter((a) => !gone.has(a));
  // One whose search was taken away by hand stays without it.
  const fresh = [...now].filter((a) => !kept.includes(a) && (!before.some((g) => g.address === a) || was.includes(a)));
  const search = isp.auto_discovery === false ? kept : [...kept, ...fresh];
  const lines: Obj = { ...isp };
  if (search.length) Object.assign(lines, { auto_discovery: isp.auto_discovery !== false, discovery_targets: search });
  else if (was.length) {
    delete lines.auto_discovery;
    delete lines.discovery_targets;
  }
  const out = withCollection(
    {
      ...body,
      infra: { ...infra, ...(Object.keys(lines).length ? { isp: lines } : {}), gateways: [...gateways.filter((g) => !isMore(g, body)), ...rows.map((r): Obj => ({ ...r, kind: "firewall_vip" }))] },
    },
    next,
    isObj(collection.discovery) ? collection.discovery : undefined,
  );
  if (pings.length) out.monitor = { ...obj(out.monitor), targets: pings.filter((p) => !(str(p.job).startsWith("infra-fw") && gone.has(str(p.address)))) };
  return out;
}

// The firewall and ISP devices of a body, as "address name".
function owned(body: Obj): { firewall: Set<string>; line: Set<string> } {
  const infra = obj(body.infra);
  const fw = obj(infra.firewall);
  const id = (address: unknown, name: unknown) => `${str(address)} ${str(name)}`;
  return {
    firewall: new Set([id(fw.vip, fw.name), ...list(fw.units).map((u) => id(u.address, u.name))]),
    line: new Set(list(obj(infra.isp).lines).map((l) => id(l.gateway, l.name))),
  };
}

// follow drops the gateway and Ping entries of a firewall or line that was
// changed or removed on its page: the server derives them again from what
// the page says, under the same key.
export function follow(before: Obj, after: Obj): Obj {
  const was = owned(before);
  const is = owned(after);
  const gone = (k: "firewall" | "line") => new Set([...was[k]].filter((x) => !is[k].has(x)).map((x) => x.slice(0, x.indexOf(" "))));
  const fw = gone("firewall");
  const line = gone("line");
  if (!fw.size && !line.size) return after;
  const { gateways, pings } = parts(after);
  const out = { ...after };
  if (gateways.length) out.infra = { ...obj(after.infra), gateways: gateways.filter((g) => !((str(g.kind).startsWith("firewall_") && fw.has(str(g.address)) && !isMore(g, before)) || (g.kind === "isp_gateway" && line.has(str(g.address))))) };
  if (pings.length) out.monitor = { ...obj(after.monitor), targets: pings.filter((p) => !((str(p.job).startsWith("infra-fw") && fw.has(str(p.address))) || (p.job === "infra-isp-ping" && line.has(str(p.address))))) };
  return out;
}

// ---- ISP lines -------------------------------------------------------------

const sameLine = (a: unknown, b: unknown) => str(a).trim().toLowerCase() === str(b).trim().toLowerCase();
// "*" is the bandwidth of every other line, not a line.
const ofLine = (c: Obj) => c.isp !== "*";
const withoutEmpty = (o: Obj): Obj => Object.fromEntries(Object.entries(o).filter(([, v]) => v !== undefined));

// A line and its bandwidth are one row (down_mbps, up_mbps, source beside
// the fields of the line), also where only the bandwidth was written, for
// a line that is found by itself.
export function lineRows(body: Obj): Obj[] {
  const isp = obj(obj(body.infra).isp);
  let left = list(isp.capacity).filter(ofLine);
  const bandwidth = (c: Obj | undefined) => withoutEmpty({ down_mbps: c?.down_mbps, up_mbps: c?.up_mbps, source: c?.source });
  const rows = list(isp.lines).map((line) => {
    const capacity = left.find((c) => sameLine(c.isp, line.name));
    left = left.filter((c) => c !== capacity);
    return { ...line, ...bandwidth(capacity) };
  });
  return [...rows, ...left.map((c) => ({ name: str(c.isp), ...bandwidth(c) }))];
}

// The lines that run now, to compare with: a line read on the firewall went
// along with a new address of it, which is no change of the line.
export function linesBefore(applied: Obj, body: Obj): Obj[] {
  const vip = (b: Obj) => str(obj(obj(b.infra).firewall).vip);
  const old = vip(applied);
  return lineRows(applied).map((l) => (old && l.metric_target === old ? { ...l, metric_target: vip(body) || undefined } : l));
}

export function setLineRows(body: Obj, rows: Obj[]): Obj {
  const out = withSections(body);
  const infra = obj(out.infra);
  const isp = obj(infra.isp);
  const capacity = rows
    // Two rows of one name, as while typing, keep their own numbers.
    .filter((r) => r.down_mbps !== undefined || r.up_mbps !== undefined || rows.some((x) => x !== r && sameLine(x.name, r.name)))
    .map((r) => withoutEmpty({ isp: str(r.name), down_mbps: r.down_mbps, up_mbps: r.up_mbps, source: str(r.source) || "contract" }));
  const lines = rows.map((r) => withoutEmpty({ ...r, name: str(r.name), down_mbps: undefined, up_mbps: undefined, source: undefined }));
  const all = [...capacity, ...list(isp.capacity).filter((c) => !ofLine(c))];
  // What was typed and emptied again leaves nothing behind.
  const next = { ...isp, lines, ...(all.length || isp.capacity ? { capacity: all } : {}) };
  return follow(body, { ...out, infra: { ...infra, isp: next } });
}

// The words of a WAN interface, when none are typed in.
export const WAN_KEYWORDS = ["telecom", "telcom", "unicom", "isp", "wan"];

interface Found {
  name: string;
  alias?: string;
  address?: string;
}

// Interfaces that are no line whatever they are called: the pair's own link,
// the management port, virtual ones; and the words that say so.
const NO_LINE = /^(ha|mgt|mgmt|management|vswitchif|loopback|lo|null|tunnel|vlan|bvi)[\d./_-]*$/i;
const INSIDE = /(^|[^a-z])(ha|mgt|mgmt|management|lan|inside|trust|dmz)([^a-z]|$)|内网|管理|心跳/i;

// saysWAN: a label holds one of the words; a short one (isp, wan) only as a
// word of its own: "taiwan" is no line.
function saysWAN(label: string, keywords: string[]): boolean {
  const text = label.toLowerCase();
  return keywords.some((k) => {
    for (let at = text.indexOf(k); at >= 0; at = text.indexOf(k, at + 1)) {
      const [before, after] = [text[at - 1] ?? "", text[at + k.length] ?? ""];
      if (/\d$/.test(k) ? !/\d/.test(after) : k.length > 4 || (!/[a-z]/.test(before) && !/[a-z]/.test(after))) return true;
    }
    return false;
  });
}

// foundLines are the WAN interfaces of the firewall that no line is written
// down for, as rows to fill in the bandwidth of. on: the interface each line
// is on, by its name. Nothing of it is in the configuration.
export function foundLines(body: Obj, found: Found[], on: Map<string, string | undefined>): Obj[] {
  const infra = obj(body.infra);
  const isp = obj(infra.isp);
  const fw = obj(infra.firewall);
  if (!str(fw.vip) || isp.auto_discovery === false) return [];
  const own = new Set(firewallAddresses(body));
  const typed = strings(isp.wan_keywords).map((k) => k.trim().toLowerCase()).filter(Boolean);
  const keywords = typed.length ? typed : WAN_KEYWORDS;
  const low = (v: unknown) => str(v).trim().toLowerCase();
  const hidden = new Set(strings(isp.hidden_interfaces).map(low));
  const lines = lineRows(body);
  const labels = new Set(lines.flatMap((l) => [low(l.name), low(l.interface), low(on.get(low(l.name)))]).filter(Boolean));
  const addresses = new Set(lines.map((l) => str(l.wan_ip)).filter(Boolean));
  const names = new Set(lines.map((l) => low(l.name)));
  const out: Obj[] = [];
  for (const f of found) {
    const alias = str(f.alias).trim();
    const address = str(f.address).split("/")[0] ?? "";
    if (NO_LINE.test(f.name) || INSIDE.test(alias) || hidden.has(low(f.name)) || own.has(address)) continue;
    if (!saysWAN(alias, keywords) && !saysWAN(f.name, keywords)) continue;
    if (labels.has(low(f.name)) || (alias && labels.has(low(alias))) || (address && addresses.has(address))) continue;
    if (out.some((x) => x.interface === f.name)) continue;
    // Two interfaces of one description are told apart by their names.
    const name = [alias, f.name, `${alias} ${f.name}`].find((n) => n && !names.has(low(n))) ?? f.name;
    names.add(low(name));
    out.push({ name, interface: f.name });
  }
  return out;
}

// hideFound keeps an interface out of foundLines for good.
export function hideFound(body: Obj, interfaces: string[]): Obj {
  if (!interfaces.length) return body;
  const infra = obj(body.infra);
  const isp = obj(infra.isp);
  return { ...body, infra: { ...infra, isp: { ...isp, hidden_interfaces: [...new Set([...strings(isp.hidden_interfaces), ...interfaces])] } } };
}

// A line that is put in again is no longer one to stay away; kept: the
// interfaces that were hidden before.
export function showFound(body: Obj, interfaces: string[], kept: Obj): Obj {
  const hidden = (b: Obj) => strings(obj(obj(b.infra).isp).hidden_interfaces);
  const left = hidden(body).filter((x) => !interfaces.includes(x) || hidden(kept).includes(x));
  if (left.length === hidden(body).length) return body;
  const infra = obj(body.infra);
  return { ...body, infra: { ...infra, isp: { ...obj(infra.isp), hidden_interfaces: left.length || Array.isArray(obj(obj(kept.infra).isp).hidden_interfaces) ? left : undefined } } };
}

// setLineSearch switches the search for WAN lines on the firewall.
export function setLineSearch(body: Obj, on: boolean): Obj {
  const infra = obj(body.infra);
  const vip = str(obj(infra.firewall).vip);
  const isp = obj(infra.isp);
  const targets = strings(isp.discovery_targets);
  return { ...body, infra: { ...infra, isp: { ...isp, auto_discovery: on, discovery_targets: on && !targets.length && vip ? [vip] : targets } } };
}

// ---- Servers ---------------------------------------------------------------

export interface ServerRow {
  name: string;
  address: string;
  // The entries behind the row.
  gateway?: Obj;
  ping?: Obj;
}

const SERVER_JOB = "infra-srv-ping";

// The servers in screen order. One written only in the Ping section is a
// server like any other (wsconfig/derive.go).
export function serverRows(body: Obj): ServerRow[] {
  const { gateways, pings } = parts(body);
  const targets = pings.filter((p) => p.job === SERVER_JOB);
  const rows: ServerRow[] = gateways
    .filter((g) => g.kind === "server")
    .map((g) => ({ name: str(g.name), address: str(g.address), gateway: g, ping: targets.find((p) => str(p.address) !== "" && p.address === g.address) }));
  const used = new Set(rows.map((r) => r.ping));
  return [...rows, ...targets.filter((p) => !used.has(p)).map((p) => ({ name: str(p.name) || str(p.address), address: str(p.address), ping: p }))];
}

export function setServerRows(body: Obj, rows: ServerRow[]): Obj {
  const out = withSections(body);
  const { gateways, pings } = parts(body);
  const named = (o: Obj, r: ServerRow): Obj => ({ ...o, address: r.address, name: r.name });
  return {
    ...out,
    infra: { ...obj(out.infra), gateways: [...gateways.filter((g) => g.kind !== "server"), ...rows.map((r) => named(r.gateway ?? { kind: "server" }, r))] },
    // Its own Ping entry follows it; without one the server pings it.
    monitor: {
      ...obj(out.monitor),
      targets: [...pings.filter((p) => p.job !== SERVER_JOB), ...rows.flatMap((r) => (r.ping && str(r.ping.address) === r.address ? [named(r.ping, r)] : []))],
    },
  };
}
