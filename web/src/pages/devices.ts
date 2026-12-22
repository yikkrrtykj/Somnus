// The devices of a configuration draft as the pages show them: a switch,
// firewall or server is filled in once, in the section that owns it, and
// the server derives the rest when it loads the draft
// (internal/wsconfig/derive.go). A configuration made before that, or
// imported from V1, also names its devices in the gateway and Ping lists:
// those entries are shown with the device, and go when it is removed.
// Pure rules over the draft body; nothing here writes to the server.

export type Obj = Record<string, unknown>;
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
// The credential of a V1 import, for a configuration that has none yet.
const DEFAULT_CREDENTIAL = "v1-snmp";
const DEFAULT_CREDENTIAL_ENV = "MONITOR_V1_SNMP_COMMUNITY";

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
function withSections(body: Obj): Obj {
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
  // A credential that is used but not there yet is the one of a V1 import.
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

const FIREWALL_CREDENTIAL = "v1-snmp-firewall";

// The credential the switches (or the firewall) are read with. The switches
// have one; the firewall follows it until it gets its own.
export function snmpCredential(body: Obj, of: "switch" | "firewall"): string {
  const { collection, targets } = parts(body);
  const used = (firewall: boolean) => str(targets.find((t) => (t.kind === "firewall") === firewall && str(t.credential))?.credential);
  if (of === "firewall" && used(true)) return used(true);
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

// withCommunity puts a typed community into the body that is saved. The
// environment or file named before stays as it is; the typed one goes first.
export function withCommunity(body: Obj, of: "switch" | "firewall", value: string): Obj {
  const old = obj(body.collection);
  const own = of === "firewall" && snmpCredential(body, of) === snmpCredential(body, "switch");
  const name = own ? FIREWALL_CREDENTIAL : snmpCredential(body, of);
  const credentials = obj(old.credentials);
  const before = isObj(credentials[name]) ? credentials[name] : { version: "2c" };
  const targets = list(old.targets).map((t) => (own && t.kind === "firewall" ? { ...t, credential: name } : t));
  const next: Obj = { ...old, allowed_cidrs: old.allowed_cidrs ?? [], targets, credentials: { ...credentials, [name]: { ...before, community: { $secret: { value } } } } };
  // The one the firewall leaves behind, never filled in and used by nothing
  // else, would keep asking for a community nobody needs.
  const left = obj(credentials[DEFAULT_CREDENTIAL]);
  if (own && !left.community && left.community_env === DEFAULT_CREDENTIAL_ENV && !targets.some((t) => t.credential === DEFAULT_CREDENTIAL) && str(obj(old.discovery).credential) !== DEFAULT_CREDENTIAL)
    delete (next.credentials as Obj)[DEFAULT_CREDENTIAL];
  return { ...withSections(body), collection: next };
}

// ---- Firewall --------------------------------------------------------------

// setFirewallVIP changes the address of the firewall everywhere it is
// named: it is polled (interfaces and WAN), and searched for WAN lines.
export function setFirewallVIP(body: Obj, vip: string): Obj {
  const infra = obj(body.infra);
  const fw = obj(infra.firewall);
  const old = str(fw.vip);
  const rename = (a: unknown) => (old && a === old ? vip : a);
  const { collection, targets } = parts(body);
  const credentials = Object.keys(obj(collection.credentials));
  const at = targets.findIndex((t) => t.kind === "firewall" && (old ? str(t.address) === old : !str(t.address)));
  const known = targets.some((t) => t.kind === "firewall" || str(t.address) === vip);
  let next = targets;
  if (!vip) next = targets.filter((_, i) => i !== at);
  else if (at >= 0) next = targets.map((t, i) => (i === at ? { ...t, address: vip } : t));
  else if (!known) next = [...targets, { address: vip, kind: "firewall", role: "firewall", credential: credentials.find((c) => c.includes("firewall")) ?? credentials[0] ?? DEFAULT_CREDENTIAL, capabilities: ["ifmib", "wan"] }];
  const isp = obj(infra.isp);
  const out = withCollection({ ...body, infra: { ...infra, firewall: { ...fw, vip } } }, next, isObj(collection.discovery) ? collection.discovery : undefined);
  const nextInfra = obj(out.infra);
  if (strings(isp.discovery_targets).includes(old) && old)
    nextInfra.isp = {
      ...isp,
      discovery_targets: strings(isp.discovery_targets).map(rename).filter(Boolean),
      ...(isp.lines ? { lines: list(isp.lines).map((l) => (l.metric_target === old ? { ...l, metric_target: vip || undefined } : l)) } : {}),
    };
  return follow(body, out);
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
  if (gateways.length) out.infra = { ...obj(after.infra), gateways: gateways.filter((g) => !((str(g.kind).startsWith("firewall_") && fw.has(str(g.address))) || (g.kind === "isp_gateway" && line.has(str(g.address))))) };
  if (pings.length) out.monitor = { ...obj(after.monitor), targets: pings.filter((p) => !((str(p.job).startsWith("infra-fw") && fw.has(str(p.address))) || (p.job === "infra-isp-ping" && line.has(str(p.address))))) };
  return out;
}

// ---- Servers and other devices -----------------------------------------------

export interface ServerRow {
  name: string;
  address: string;
  // game: on the event screen; else only pinged and alerted.
  game: boolean;
  // The entries behind the row.
  gateway?: Obj;
  ping?: Obj;
}

const SERVER_JOB = "infra-srv-ping";

// What the other pages answer for.
function shownElsewhere(body: Obj): { gateway: (g: Obj) => boolean; ping: (p: Obj) => boolean } {
  const fw = new Set(firewallAddresses(body));
  const lines = new Set(list(obj(obj(body.infra).isp).lines).map((l) => str(l.gateway)));
  const switches = listedSwitches(body);
  return {
    gateway: (g) => {
      const kind = str(g.kind);
      const a = str(g.address);
      if (kind === "remote") return true; // the Remote OB page
      if (GATEWAY_ROLE[kind]) return switches.has(a);
      return kind.startsWith("firewall_") ? fw.has(a) : kind === "isp_gateway" ? lines.has(a) : false;
    },
    ping: (p) => {
      const job = str(p.job);
      const a = str(p.address);
      if (PING_ROLE[job]) return switches.has(a);
      return job.startsWith("infra-fw") ? fw.has(a) : job === "infra-isp-ping" ? lines.has(a) : false;
    },
  };
}

const GATEWAY_JOB: Record<string, string> = { server: SERVER_JOB, firewall_vip: "infra-fw-ping", firewall_unit: "infra-fw-unit-ping", isp_gateway: "infra-isp-ping" };

// The game servers in screen order, then every device that no other page
// shows: nothing pinged is hidden.
export function serverRows(body: Obj): ServerRow[] {
  const { gateways, pings } = parts(body);
  const elsewhere = shownElsewhere(body);
  const used = new Set<Obj>();
  const row = (g: Obj): ServerRow => {
    const ping = pings.find((p) => !used.has(p) && str(p.address) !== "" && str(p.address) === str(g.address) && p.job === GATEWAY_JOB[str(g.kind)]);
    if (ping) used.add(ping);
    return { name: str(g.name), address: str(g.address), game: g.kind === "server", gateway: g, ping };
  };
  const shown = gateways.filter((g) => !elsewhere.gateway(g));
  const rows = [...shown.filter((g) => g.kind === "server"), ...shown.filter((g) => g.kind !== "server")].map(row);
  for (const p of pings) if (!used.has(p) && !elsewhere.ping(p)) rows.push({ name: str(p.name), address: str(p.address), game: false, ping: p });
  return rows;
}

const named = (o: Obj, r: ServerRow): Obj => {
  const next: Obj = { ...o, address: r.address, name: r.name };
  if (!r.name && !("kind" in o)) delete next.name;
  return next;
};

export function setServerRows(body: Obj, rows: ServerRow[]): Obj {
  const before = serverRows(body);
  const mine = new Set(before.flatMap((r) => [r.gateway, r.ping]).filter(Boolean));
  const out = withSections(body);
  const { gateways, pings } = parts(body);
  const nextGateways: Obj[] = [];
  const nextPings: Obj[] = [];
  for (const r of rows) {
    const wasGame = r.gateway?.kind === "server";
    if (r.game) {
      nextGateways.push(named(wasGame ? (r.gateway as Obj) : { kind: "server" }, r));
      // Its own Ping entry follows it; without one the server pings it.
      if (r.ping && r.ping.job === SERVER_JOB && str(r.ping.address) === r.address) nextPings.push(named(r.ping, r));
    } else {
      if (r.gateway && !wasGame) nextGateways.push(named(r.gateway, r));
      if (r.ping || !r.gateway || wasGame) nextPings.push(named(r.ping ?? { job: SERVER_JOB }, r));
    }
  }
  return {
    ...out,
    infra: { ...obj(out.infra), gateways: [...gateways.filter((g) => !mine.has(g)), ...nextGateways] },
    monitor: { ...obj(out.monitor), targets: [...pings.filter((p) => !mine.has(p)), ...nextPings] },
  };
}
