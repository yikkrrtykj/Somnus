import { findLayout, rowsFor, withTeamSize, type Layout } from "../live/layouts";
import { checkTeamName } from "../live/teamNames";
import { badEntries, communityState, firewallAddresses, isAddress, lineRows, listedSwitches, moreFirewalls, serverRows, setLineRows, setServerRows, span, switchEntries, withCommunity, withSections } from "./devices";
import { categoriesOn } from "./feishu";
import { arr, getAt, isObj, same, setAt, str, words, type Obj, type Path } from "./json";

// The rules behind the configuration pages, over the configuration body:
// which page a setting is on, what is wrong with it, what was changed (in
// words) and which devices a change stops watching. Pure functions; the
// server checks everything again before it applies.

export const MAIN = ["event", "wan", "switches", "wireless", "feishu"] as const;
export const EXTRA = ["seats", "history", "limits", "speed", "workspaces", "json"] as const;
export type ConfigPageId = (typeof MAIN)[number] | (typeof EXTRA)[number];

// Addresses of the former pages, as in bookmarks and older links.
const FORMER: Record<string, ConfigPageId> = {
  basics: "event",
  layout: "event",
  stage: "event",
  players: "event",
  isp: "wan",
  firewall: "wan",
  remote_ob: "wan",
  vlan: "switches",
  dhcp: "switches",
  credentials: "switches",
  ping: "limits",
};
export function pageOf(id: string | null | undefined): ConfigPageId {
  if (id && ([...MAIN, ...EXTRA] as string[]).includes(id)) return id as ConfigPageId;
  return FORMER[id ?? ""] ?? "event";
}

// ---- Passwords -------------------------------------------------------------

// Typed passwords are kept beside the body and put into it only for the
// save; the server seals them and never sends one back.
export type SecretId = "snmp" | "dhcp" | "dhcpEnable" | "unifi" | "webhook" | "sign" | "bot";
export type Secrets = Partial<Record<SecretId, string>>;
const SECRET_AT: Partial<Record<SecretId, Path>> = {
  dhcp: ["diagnostics", "dhcp", "password"],
  dhcpEnable: ["diagnostics", "dhcp", "enable_password"],
  unifi: ["integrations", "unifi", "password"],
  webhook: ["notifications", "feishu", "webhook"],
  sign: ["notifications", "feishu", "sign_secret"],
  bot: ["notifications", "feishu_bot", "app_secret"],
};

export function secretSet(body: Obj, id: SecretId): boolean {
  if (id === "snmp") return communityState(body, "switch") !== "unset";
  const v = getAt(body, [...(SECRET_AT[id] as Path), "$secret"]);
  return isObj(v) && (!!v.set || !!v.value);
}

export function withSecrets(body: Obj, secrets: Secrets): Obj {
  let out = body;
  // Pasted ones come with a space or a line break; a password may hold one.
  secrets = { ...secrets, webhook: secrets.webhook?.trim(), sign: secrets.sign?.trim(), bot: secrets.bot?.trim() };
  if (secrets.snmp) out = withCommunity(out, secrets.snmp);
  for (const [id, path] of Object.entries(SECRET_AT)) {
    const v = secrets[id as SecretId];
    if (v) out = setAt(out, path as Path, { $secret: { value: v } }) as Obj;
  }
  return out;
}

// A stored password that the server will not send to where it goes now. The
// box to fill in again, whose password it is, and what changed.
export function secretAgain(body: Obj, path: string, field: string, w: Words): { page: ConfigPageId; id: string; text: string } | undefined {
  const box = SECRET_BOX[path];
  if (!box) return undefined;
  const [page, id, sec, name, device] = box;
  const where = str(getAt(body, device));
  const what = ({ port: "port", ssh_host_key: "hostKey", kind: "dhcpKind", app_id: "appId" } as Record<string, string>)[field] ?? "address";
  return { page, id, text: w("secretAgain", { device: where ? `${w(`sec.${sec}`)} ${where}` : w(`sec.${sec}`), secret: w(`field.${name}`), what: w(`field.${what}`) }) };
}
const SECRET_BOX: Record<string, [ConfigPageId, string, string, string, Path]> = {
  "/diagnostics/dhcp/password": ["switches", "dhcp.password", "dhcp", "password", ["diagnostics", "dhcp", "address"]],
  "/diagnostics/dhcp/enable_password": ["switches", "dhcp.enable", "dhcp", "enablePassword", ["diagnostics", "dhcp", "address"]],
  "/integrations/unifi/password": ["wireless", "unifi.password", "unifi", "password", ["integrations", "unifi", "url"]],
  "/notifications/feishu_bot/app_secret": ["feishu", "bot.secret", "bot", "appSecret", ["notifications", "feishu_bot", "app_id"]],
};

export const hasSecrets = (s: Secrets) => Object.values(s).some(Boolean);

// ---- Core switch -----------------------------------------------------------

export const cores = (body: Obj): string[] => switchEntries(body, "core").filter(isAddress);

// The VLANs and the DHCP login that use a core switch follow its address.
// was: the addresses the core had while its box was typed in.
export function followCore(was: string[], body: Obj): Obj {
  const now = cores(body);
  const first = now[0];
  if (!first) return body;
  const next = (v: unknown) => (str(v) === "" || (was.includes(str(v)) && !now.includes(str(v))) ? first : v);
  let out = body;
  const vlans = getAt(body, ["infra", "business_vlans"]);
  if (Array.isArray(vlans)) out = setAt(out, ["infra", "business_vlans"], arr(vlans).map((r) => ({ ...r, target: next(r.target) }))) as Obj;
  const dhcp = getAt(body, ["diagnostics", "dhcp"]);
  if (isObj(dhcp) && str(dhcp.kind).startsWith("cisco")) out = setAt(out, ["diagnostics", "dhcp", "address"], next(dhcp.address)) as Obj;
  return out;
}

// ---- Business VLANs and tunnels --------------------------------------------

// A VLAN in the list is watched; nothing else has to be switched on.
export function setVLANs(body: Obj, rows: Obj[]): Obj {
  const module = isObj(body.business_vlan) ? body.business_vlan : {};
  const mapped = arr(module.mappings).length > 0;
  return setAt({ ...body, business_vlan: { ...module, mappings: module.mappings ?? [], enabled: rows.length > 0 || (mapped && module.enabled === true) } }, ["infra", "business_vlans"], rows) as Obj;
}

// The configuration as these pages write it. A change that was taken back is
// none, also where the page wrote an entry in another way than an imported
// configuration had it, or put a device back at the end of its list. The order
// counts among the switches of a role, the gateways of a kind and the lines.
const by = (key: (x: Obj) => string, list: Obj[]) => list.map((x): [string, Obj] => [key(x), x]).sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0)).map(([, x]) => x);
function written(body: Obj): Obj {
  let out = setVLANs(setLineRows(setServerRows(body, serverRows(body)), lineRows(body)), arr(getAt(body, ["infra", "business_vlans"])));
  const sorted = (path: Path, key?: (x: Obj) => string) => {
    const v = getAt(out, path);
    if (Array.isArray(v)) out = setAt(out, path, key ? by(key, arr(v)) : words(v).sort()) as Obj;
  };
  sorted(["collection", "allowed_cidrs"]);
  sorted(["infra", "isp", "discovery_targets"]);
  sorted(["collection", "targets"], (x) => (x.kind === "switch" ? `switch ${str(x.role)}` : `${str(x.kind)} ${str(x.address)}`));
  sorted(["infra", "gateways"], (x) => str(x.kind));
  sorted(["monitor", "targets"], (x) => str(x.job));
  return out;
}
export const unchanged = (base: Obj, next: Obj): boolean => same(written(base), written(next));

// The firewall has no switch either: with every box empty there is none. A
// new one is a pair, with a row for each of the two.
export const NEW_UNITS: Obj[] = [
  { name: "", address: "" },
  { name: "", address: "" },
];
export function setFirewall(body: Obj, change: Obj): Obj {
  const old = getAt(body, ["infra", "firewall"]);
  const fw: Obj = { name: "", vip: "", units: [], ...(isObj(old) ? old : {}), ...change };
  if (!str(fw.ha_mode)) fw.ha_mode = "active_standby";
  if (fw.ha_mode === "none" && str(fw.vip)) fw.units = [];
  if (fw.ha_mode !== "none" && !arr(fw.units).length) fw.units = NEW_UNITS;
  return setAt(body, ["infra", "firewall"], str(fw.name) || str(fw.vip) || arr(fw.units).some((u) => str(u.name) || str(u.address)) ? fw : undefined) as Obj;
}

const isPeer = (g: Obj) => g.kind === "remote" || g.kind === "peer";

// A tunnel and its far end are one row: peer is the address of the gateway
// entry the tunnel names.
export function tunnelRows(body: Obj): Obj[] {
  const gateways = arr(getAt(body, ["infra", "gateways"]));
  return arr(getAt(body, ["infra", "tunnels"])).map((t) => ({ ...t, peer: str(gateways.find((g) => isPeer(g) && g.name === t.remote_target)?.address) }));
}

export function setTunnelRows(body: Obj, rows: Obj[]): Obj {
  const before = arr(getAt(body, ["infra", "tunnels"]));
  const gateways = arr(getAt(body, ["infra", "gateways"]));
  const named = new Set(before.map((t) => str(t.remote_target)).filter(Boolean));
  const kept = gateways.filter((g) => !(isPeer(g) && named.has(str(g.name))));
  const used = new Set(kept.map((g) => str(g.name)));
  const vip = str(getAt(body, ["infra", "firewall", "vip"]));
  const added: Obj[] = [];
  const tunnels = rows.map((row) => {
    const { peer, ...t } = row;
    const address = str(peer);
    const out: Obj = { ...t, target: str(t.target) || vip };
    delete out.remote_target;
    if (!address) return out;
    const old = gateways.find((g) => isPeer(g) && g.name === t.remote_target);
    let g: Obj = old && old.kind === "remote" && old.address === address ? old : { ...old, kind: "peer", address, name: str(t.name) || address };
    // Names identify a gateway entry.
    if (used.has(str(g.name))) g = { ...g, name: `${str(g.name)} (${address})` };
    if (!used.has(str(g.name))) added.push(g);
    used.add(str(g.name));
    out.remote_target = g.name;
    return out;
  });
  const module = isObj(body.remote_ob) ? body.remote_ob : {};
  const enabled = rows.length > before.length ? true : module.enabled === true;
  const next = setAt(setAt(body, ["infra", "tunnels"], tunnels), ["infra", "gateways"], [...kept, ...added]) as Obj;
  return { ...next, remote_ob: { ...module, mappings: module.mappings ?? [], enabled } };
}

// ---- Stage -----------------------------------------------------------------

export interface Stage {
  layout: Layout | null;
  rows: number[][];
  size: number;
}

export function stageOf(body: Obj): Stage {
  const bs = isObj(body.bigscreen) ? body.bigscreen : {};
  const found = findLayout(str(bs.layout));
  const layout = found ? withTeamSize(found, Number(bs.team_size) || 0) : null;
  return { layout, rows: layout ? rowsFor(layout, bs.stage_groups as number[][] | null) : [], size: layout?.teamSize ?? 0 };
}

// setStage writes the layout, the positions and the team size to the screen
// and to the seats at once: they have to be the same.
export function setStage(body: Obj, id: string, rows: number[][] | null, size: number): Obj {
  const layout = findLayout(id);
  if (!layout) return body;
  const groups = rows ?? layout.groups;
  const teamSize = layout.teamSizes.includes(size) && size !== layout.teamSize ? size : undefined;
  let out = setAt(body, ["bigscreen"], { ...(isObj(body.bigscreen) ? body.bigscreen : {}), layout: id, stage_groups: groups, team_size: teamSize }) as Obj;
  if (isObj(getAt(body, ["monitor", "players"]))) out = withPlayers(out, {});
  return out;
}

export function withPlayers(body: Obj, change: Obj): Obj {
  const { layout, rows, size } = stageOf(body);
  const old = getAt(body, ["monitor", "players"]);
  const plain = findLayout(layout?.id);
  const stage: Obj = layout ? { layout: layout.id, team_order: rows.flat(), team_size: size === plain?.teamSize ? undefined : size } : {};
  return setAt(withSections(body), ["monitor", "players"], { ...(isObj(old) ? old : {}), ...stage, ...change }) as Obj;
}

// ---- What is wrong ---------------------------------------------------------

// sec, field, text: the names under config.sec, config.field and config.bad.
export interface Problem {
  page: ConfigPageId;
  id: string;
  sec: string;
  field?: string;
  text: string;
  params?: Record<string, unknown>;
}

// The address of a group robot, or its last part alone (notify.ParseWebhook).
const WEBHOOK = /^(https:\/\/open\.(feishu\.cn|larksuite\.com)\/open-apis\/bot\/v2\/hook\/)?[A-Za-z0-9-]{8,128}$/i;
const INTERFACE = /^[A-Za-z][A-Za-z0-9._/-]{0,62}$/;
const SEAT = /^\s*(?:team\s*)?\d+\s*-\s*\d+\s*[=@]\s*([\d.]+)\s*(?::\s*(?:wired|wireless)\s*)?$/i;
const cidr = (s: string) => /\/\d{1,2}$/.test(s) && span(s) !== null;
export const HOST = /^(?=.{1,253}$)[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$/i;

export function problems(body: Obj, secrets: Secrets): Problem[] {
  const out: Problem[] = [];
  let page: ConfigPageId = "event";
  const bad = (id: string, sec: string, field: string | undefined, text: string, params?: Record<string, unknown>) => out.push({ page, id, sec, field, text, params });
  const has = (id: SecretId) => !!secrets[id] || secretSet(body, id);
  // Every row of a list has its own name.
  const names = (rows: Obj[], list: string, sec: string) =>
    rows.forEach((r, i) => {
      const n = str(r.name).trim().toLowerCase();
      if (!n) bad(`${list}.${i}.name`, sec, "name", "empty");
      else if (rows.findIndex((x) => str(x.name).trim().toLowerCase() === n) < i) bad(`${list}.${i}.name`, sec, "name", "twice", { value: str(r.name) });
    });
  const within = (id: string, sec: string, field: string, v: unknown, from: number, to: number, low = "range") => {
    if (typeof v === "number" && !(v >= from && v <= to)) bad(id, sec, field, v < from ? low : "range", { from: Math.ceil(from), to });
  };
  const ip = (id: string, sec: string, field: string, v: unknown, optional = false) => {
    const s = str(v);
    if (s === "" ? !optional : !isAddress(s)) bad(id, sec, field, s === "" ? "empty" : "ip", { value: s });
  };

  const stage = stageOf(body);
  if (getAt(body, ["monitor", "players", "enabled"]) === true && !stage.layout) bad("layout", "layout", "layout", "layoutFirst");
  const teamNames = getAt(body, ["bigscreen", "team_names"]);
  if (isObj(teamNames)) for (const [n, v] of Object.entries(teamNames)) if (checkTeamName(str(v))) bad(`team.${n}`, "layout", "teamName", "teamName", { n });
  const grace = getAt(body, ["monitor", "players", "offline_grace_seconds"]);
  within("grace", "players", "grace", grace, 0, 3600);

  page = "seats";
  const seats = words(getAt(body, ["monitor", "players", "static"])).filter((s) => s.trim() && !isAddress(SEAT.exec(s)?.[1] ?? ""));
  if (seats.length) bad("seats", "seats", "seats", "seat", { value: seats[0] });
  for (const k of ["wired_cidrs", "wireless_cidrs"]) {
    const wrong = words(getAt(body, ["monitor", "players", k])).filter((s) => s.trim() && !cidr(s.trim()));
    if (wrong.length) bad(k, "seats", k, "cidr", { value: wrong[0] });
  }

  page = "wan";
  const fw = getAt(body, ["infra", "firewall"]);
  if (isObj(fw)) {
    const units = arr(fw.units);
    const ha = str(fw.ha_mode) !== "" && fw.ha_mode !== "none";
    if (str(fw.vip) !== "" || !units.length) ip("fw.vip", "firewall", "address", fw.vip);
    if (ha && units.length < 2) bad("units", "firewall", "units", "twoUnits");
    names(units, "unit", "firewall");
    units.forEach((u, i) => {
      ip(`unit.${i}.address`, "firewall", "address", u.address);
      if (str(u.address) !== "" && (u.address === fw.vip || units.findIndex((x) => x.address === u.address) < i)) bad(`unit.${i}.address`, "firewall", "address", "twice", { value: u.address });
    });
  }
  const more = moreFirewalls(body);
  names(more, "fwm", "moreFirewalls");
  more.forEach((r, i) => {
    ip(`fwm.${i}.address`, "moreFirewalls", "address", r.address);
    if (str(r.address) && (firewallAddresses(body).includes(str(r.address)) || more.findIndex((x) => x.address === r.address) < i)) bad(`fwm.${i}.address`, "moreFirewalls", "address", "twice", { value: r.address });
  });
  const lines = lineRows(body);
  names(lines, "line", "lines");
  lines.forEach((l, i) => {
    ip(`line.${i}.wan_ip`, "lines", "wanIp", l.wan_ip, true);
    ip(`line.${i}.gateway`, "lines", "gateway", l.gateway, true);
    ip(`line.${i}.metric_target`, "lines", "metricTarget", l.metric_target, true);
    for (const k of ["down_mbps", "up_mbps"]) within(`line.${i}.${k}`, "lines", k, l[k], 0.001, 1000000, "positive");
    within(`line.${i}.metric_ifindex`, "lines", "ifIndex", l.metric_ifindex, 1, 2147483647);
  });
  const tunnels = tunnelRows(body);
  names(tunnels, "tunnel", "remoteOb");
  tunnels.forEach((r, i) => {
    if (!INTERFACE.test(str(r.interface))) bad(`tunnel.${i}.interface`, "remoteOb", "tunnelIf", str(r.interface) ? "interface" : "empty");
    if (!str(r.target)) bad(`tunnel.${i}.name`, "remoteOb", undefined, "firewallFirst");
    ip(`tunnel.${i}.peer`, "remoteOb", "peer", r.peer, true);
  });

  page = "switches";
  for (const role of ["core", "stage", "access"] as const) {
    const wrong = badEntries(role, switchEntries(body, role));
    if (wrong.length) bad(`sw.${role}`, role, undefined, role === "core" ? "ip" : "addresses", { value: wrong.join(", ") });
  }
// Switches read over SNMP; an imported list that is only pinged needs none.
  const discovery = getAt(body, ["collection", "discovery"]);
  const polled = arr(getAt(body, ["collection", "targets"])).some((r) => r.kind !== "firewall") || (isObj(discovery) && Object.values(discovery).some((v) => Array.isArray(v) && v.length > 0));
  if (polled && !has("snmp")) bad("snmp", "community", undefined, "community");
  const servers = serverRows(body).map((r): Obj => ({ name: r.name, address: r.address }));
  names(servers, "sv", "servers");
  servers.forEach((r, i) => {
    ip(`sv.${i}.address`, "servers", "ip", r.address);
    if (str(r.address) && servers.findIndex((x) => x.address === r.address) < i) bad(`sv.${i}.address`, "servers", "ip", "twice", { value: r.address });
  });
  const vlans = arr(getAt(body, ["infra", "business_vlans"]));
  vlans.forEach((r, i) => {
    const n = Number(r.vlan);
    if (!Number.isInteger(n) || n < 1 || n > 4094) bad(`vlan.${i}.vlan`, "vlans", "vlan", "range", { from: 1, to: 4094 });
    else if (vlans.findIndex((x) => Number(x.vlan) === n && x.target === r.target) < i) bad(`vlan.${i}.vlan`, "vlans", "vlan", "twice", { value: n });
    if (!str(r.name).trim()) bad(`vlan.${i}.name`, "vlans", "name", "empty");
    if (!isAddress(str(r.target))) bad(`vlan.${i}.target`, "vlans", "target", str(r.target) ? "ip" : "coreFirst", { value: str(r.target) });
  });
  const dhcp = getAt(body, ["diagnostics", "dhcp"]);
  if (isObj(dhcp) && str(dhcp.kind)) {
    if (dhcp.kind === "kea") {
      if (!/^https?:\/\/[^/\s]+/i.test(str(dhcp.url))) bad("dhcp.url", "dhcp", "keaUrl", "url");
    } else {
      const host = str(dhcp.address);
      if (!host) bad("dhcp.address", "dhcp", "dhcpDevice", "coreFirst");
      else if (!isAddress(host) && !HOST.test(host)) bad("dhcp.address", "dhcp", "dhcpDevice", "ip", { value: host });
      if (dhcp.kind === "cisco_ssh" && !str(dhcp.username)) bad("dhcp.username", "dhcp", "username", "empty");
    }
    within("dhcp.port", "dhcp", "port", dhcp.port, 1, 65535);
    within("dhcp.refresh", "dhcp", "refresh", dhcp.refresh_seconds, 30, 3600);
  }

  page = "wireless";
  const unifi = getAt(body, ["integrations", "unifi"]);
  // On with nothing filled in, as in a new event: there is no controller.
  if (isObj(unifi) && unifi.enabled === true && (str(unifi.url) || str(unifi.username) || has("unifi"))) {
    if (!/^https?:\/\/[^/\s@?#]+\/?$/i.test(str(unifi.url))) bad("unifi.url", "unifi", "unifiUrl", "url");
    if (!str(unifi.username)) bad("unifi.username", "unifi", "username", "empty");
    if (!has("unifi")) bad("unifi.password", "unifi", "password", "empty");
  }

  page = "feishu";
  const fs = getAt(body, ["notifications", "feishu"]);
  if (isObj(fs)) {
    // The app that answers the commands sends the alerts too; what it lacks
    // is told at its own boxes.
    if (fs.enabled === true && !has("webhook") && getAt(body, ["notifications", "feishu_bot", "enabled"]) !== true) bad("webhook", "feishu", "webhook", "empty");
    if (secrets.webhook && !WEBHOOK.test(secrets.webhook.trim())) bad("webhook", "feishu", "webhook", "webhook");
    if (secrets.sign && !/^\S{8,128}$/.test(secrets.sign.trim())) bad("sign", "feishu", "sign", "copied");
    for (const [k, from] of [["sustain_seconds", 4], ["recover_seconds", 10]] as const) if (fs[k] !== 0) within(k, "feishu", k, fs[k], from, 3600);
    const who = words(fs.mentions).find((m) => m !== "all" && !/^ou_\w+$/.test(m));
    if (who) bad("mentions", "feishu", "mentions", "mention", { value: who });
  }
  const bot = getAt(body, ["notifications", "feishu_bot"]);
  if (isObj(bot) && bot.enabled === true) {
    if (!/^cli_\w+$/.test(str(bot.app_id))) bad("bot.app_id", "bot", "appId", str(bot.app_id) ? "appId" : "empty");
    if (!has("bot")) bad("bot.secret", "bot", "appSecret", "empty");
    if (secrets.bot && !/^[A-Za-z0-9]{16,128}$/.test(secrets.bot.trim())) bad("bot.secret", "bot", "appSecret", "copied");
    if (!str(bot.chat).trim()) bad("bot.chat", "bot", "chat", "empty");
    if (bot.delete_apply === true && !str(bot.delete_as)) bad("bot.delete_as", "bot", "deleteAs", "empty");
  }

  page = "limits";
  const loss = getAt(body, ["monitor", "loss_pct"]);
  const rtt = getAt(body, ["monitor", "rtt_ms"]);
  within("loss", "limits", "loss", loss, 0.001, 100);
  within("rtt", "limits", "rtt", rtt, 0.001, 60000);
  if ((loss === undefined) !== (rtt === undefined)) bad(loss === undefined ? "loss" : "rtt", "limits", loss === undefined ? "loss" : "rtt", "both");

  page = "speed";
  const speed = arr(getAt(body, ["diagnostics", "iperf", "servers"]));
  speed.forEach((r, i) => {
    const host = str(r.server);
    if (!isAddress(host) && !(HOST.test(host) && !/^[\d.]+$/.test(host))) bad(`speed.${i}.server`, "speed", "server", host ? "host" : "empty", { value: host });
    else if (speed.findIndex((x) => str(x.server).toLowerCase() === host.toLowerCase()) < i) bad(`speed.${i}.server`, "speed", "server", "twice", { value: host });
    if (str(r.ports) && !/^\d{1,5}(\s*-\s*\d{1,5})?$/.test(str(r.ports))) bad(`speed.${i}.ports`, "speed", "ports", "ports");
  });
  return out;
}

// The page of a check of the server (its id starts with the section).
const CHECK_PAGE: [string, ConfigPageId][] = [
  ["infra.wireless", "wireless"],
  ["infra", "wan"],
  ["remote_ob", "wan"],
  ["collection", "switches"],
  ["business_vlan", "switches"],
  ["diagnostics.dhcp", "switches"],
  ["diagnostics.iperf", "speed"],
  ["monitor.players", "event"],
  ["monitor", "switches"],
  ["basics", "event"],
  ["bigscreen", "event"],
  ["integrations", "wireless"],
  ["notifications", "feishu"],
  ["cross_workspace.infra", "wan"],
  ["cross_workspace.players", "event"],
  ["cross_workspace", "switches"],
];
export const pageOfCheck = (id: string): ConfigPageId => CHECK_PAGE.find(([p]) => id === p || id.startsWith(`${p}.`))?.[1] ?? "json";

// taken gathers the addresses another event holds, per event: a second event
// for the same site is refused once per device otherwise.
const TAKEN = /^(collection_target|infra_address|player_address)_in_other_workspace$/;
export const isTaken = (reason?: string) => TAKEN.test(reason ?? "");
export function taken(checks: { reason?: string; params?: Record<string, unknown> }[]): { ws: string; addresses: string[] }[] {
  const by = new Map<string, Set<string>>();
  for (const c of checks) if (isTaken(c.reason)) by.set(str(c.params?.workspace), (by.get(str(c.params?.workspace)) ?? new Set()).add(str(c.params?.address)));
  return [...by].map(([ws, a]) => ({ ws, addresses: [...a] }));
}

// ---- What was changed ------------------------------------------------------

export type Words = (key: string, params?: Record<string, unknown>) => string;

export interface Change {
  key: string;
  page: ConfigPageId;
  // The part of the page it is in (config.sec).
  sec: string;
  label: string;
  before: string;
  after: string;
}

// The parts of a page with more than one, in their order; each has the test id
// cfg-sec-<name>.
export const PARTS: Partial<Record<ConfigPageId, readonly string[]>> = {
  event: ["event", "layout", "players"],
  wan: ["firewall", "moreFirewalls", "lines", "remoteOb"],
  switches: ["community", "core", "stage", "access", "servers", "vlans", "dhcp"],
  feishu: ["feishu", "bot"],
};

type Facts = Map<string, { page: ConfigPageId; sec: string; label: string; value: string }>;

// facts lists a configuration as the pages show it, one line per setting.
// w words a name under "config".
function facts(body: Obj, w: Words): Facts {
  const out: Facts = new Map();
  let page: ConfigPageId = "event";
  const at = (path: Path) => getAt(body, path);
  const add = (key: string, sec: string, field: string | undefined, value: string, params?: Record<string, unknown>) => {
    if (value) out.set(key, { page, sec, label: field ? `${w(`sec.${sec}`)} ${w(`field.${field}`, params)}`.trim() : w(`sec.${sec}`), value });
  };
  const flag = (v: unknown) => (v === true ? w("on") : "");
  const text = (key: string, sec: string, field: string, path: Path) => add(key, sec, field, str(at(path)));

  text("event_name", "event", "eventName", ["basics", "event_name"]);
  text("language", "event", "screenLanguage", ["bigscreen", "language"]);
  text("timezone", "event", "timezone", ["basics", "timezone"]);
  const { layout, rows, size } = stageOf(body);
  if (layout) {
    add("layout", "layout", "layout", w(`layoutName.${layout.id}`));
    add("size", "layout", "teamSize", w("players", { n: size }));
    add("order", "layout", "order", same(rows, layout.groups) ? w("orderDefault") : rows.map((r) => r.join(" ")).join(" / "));
  }
  const teams = at(["bigscreen", "team_names"]);
  if (isObj(teams)) for (const [n, v] of Object.entries(teams)) add(`team.${n}`, "layout", "teamN", str(v), { n });
  add("players", "players", "playersOn", flag(at(["monitor", "players", "enabled"])));
  text("grace", "players", "grace", ["monitor", "players", "offline_grace_seconds"]);

  page = "seats";
  add("seats", "seats", "seats", words(at(["monitor", "players", "static"])).join(", "));
  add("wired", "seats", "wired_cidrs", words(at(["monitor", "players", "wired_cidrs"])).join(", "));
  add("wifi", "seats", "wireless_cidrs", words(at(["monitor", "players", "wireless_cidrs"])).join(", "));

  page = "wan";
  text("fw.name", "firewall", "name", ["infra", "firewall", "name"]);
  text("fw.vip", "firewall", "address", ["infra", "firewall", "vip"]);
  const mode = str(at(["infra", "firewall", "ha_mode"]));
  if (at(["infra", "firewall"])) add("fw.mode", "firewall", "haMode", w(`haMode.${mode || "none"}`));
  add("fw.units", "firewall", "units", arr(at(["infra", "firewall", "units"])).map((u) => `${str(u.name)} ${str(u.address)}`.trim()).filter(Boolean).join(", "));
  for (const r of moreFirewalls(body)) add(`fwm.${str(r.address)}`, "moreFirewalls", "named", str(r.address), { name: str(r.name) });
  for (const l of lineRows(body))
    add(
      `line.${str(l.name)}`,
      "lines",
      "named",
      [
        l.down_mbps ? w("down", { n: l.down_mbps }) : "",
        l.up_mbps ? w("up", { n: l.up_mbps }) : "",
        str(l.interface),
        str(l.wan_ip),
        l.gateway ? `${w("field.gateway")} ${str(l.gateway)}` : "",
        l.metric_ifindex ? `${w("field.ifIndex")} ${str(l.metric_ifindex)}` : "",
      ]
        .filter(Boolean)
        .join(", ") || w("on"),
      { name: str(l.name) },
    );
  if (at(["infra", "isp"])) add("lineSearch", "lines", "lineSearch", at(["infra", "isp", "auto_discovery"]) === false ? w("off") : w("on"));
  add("keywords", "lines", "keywords", words(at(["infra", "isp", "wan_keywords"])).join(", "));
  add("linesHidden", "lines", "linesHidden", words(at(["infra", "isp", "hidden_interfaces"])).join(", "));
  add("remote_ob", "remoteOb", "remoteObOn", flag(at(["remote_ob", "enabled"])));
  for (const r of tunnelRows(body)) add(`tunnel.${str(r.name)}`, "remoteOb", "named", [r.interface, r.configured_isp, r.peer].map(str).filter(Boolean).join(", ") || w("on"), { name: str(r.name) });

  page = "switches";
  for (const role of ["core", "stage", "access"] as const) add(`sw.${role}`, role, undefined, switchEntries(body, role).join(", "));
  const servers = serverRows(body);
  for (const s of servers) add(`sv.${s.address}`, "servers", "named", s.address, { name: s.name });
  for (const v of arr(at(["infra", "business_vlans"]))) add(`vlan.${str(v.vlan)}.${str(v.target)}`, "vlans", "named", [str(v.name), w(`purpose.${str(v.purpose) || "other"}`), str(v.target)].join(", "), { name: str(v.vlan) });
  const kind = str(at(["diagnostics", "dhcp", "kind"]));
  if (kind) {
    add("dhcp.kind", "dhcp", "dhcpKind", w(`dhcpKind.${kind}`));
    text("dhcp.address", "dhcp", kind === "kea" ? "keaUrl" : "dhcpDevice", ["diagnostics", "dhcp", kind === "kea" ? "url" : "address"]);
    text("dhcp.username", "dhcp", "username", ["diagnostics", "dhcp", "username"]);
    text("dhcp.port", "dhcp", "port", ["diagnostics", "dhcp", "port"]);
    text("dhcp.refresh", "dhcp", "refresh", ["diagnostics", "dhcp", "refresh_seconds"]);
    // The key itself says nothing to anybody.
    add("dhcp.key", "dhcp", "hostKey", str(at(["diagnostics", "dhcp", "ssh_host_key"])) ? w("keep") : "");
    add("dhcp.legacy", "dhcp", "sshLegacy", flag(at(["diagnostics", "dhcp", "ssh_legacy_algorithms"])));
  }

  page = "wireless";
  add("unifi", "unifi", "unifiOn", flag(at(["integrations", "unifi", "enabled"])));
  text("unifi.url", "unifi", "unifiUrl", ["integrations", "unifi", "url"]);
  text("unifi.username", "unifi", "username", ["integrations", "unifi", "username"]);
  add("unifi.sites", "unifi", "sites", words(at(["integrations", "unifi", "sites"])).join(", "));
  add("unifi.tls", "unifi", "verifyTls", flag(at(["integrations", "unifi", "verify_tls"])));

  page = "feishu";
  add("feishu", "feishu", "feishuOn", flag(at(["notifications", "feishu", "enabled"])));
  add("feishu.mentions", "feishu", "mentions", words(at(["notifications", "feishu", "mentions"])).join(", "));
  text("feishu.language", "feishu", "cardLanguage", ["notifications", "feishu", "language"]);
  text("feishu.sustain", "feishu", "sustain_seconds", ["notifications", "feishu", "sustain_seconds"]);
  text("feishu.recover", "feishu", "recover_seconds", ["notifications", "feishu", "recover_seconds"]);
  const feishu = at(["notifications", "feishu"]);
  if (isObj(feishu) && feishu.enabled === true) add("feishu.categories", "feishu", "categories", categoriesOn(feishu).map((c) => w(`category.${c}`)).join(", ") || w("off"));
  add("bot", "bot", "botOn", flag(at(["notifications", "feishu_bot", "enabled"])));
  text("bot.app_id", "bot", "appId", ["notifications", "feishu_bot", "app_id"]);
  text("bot.chat", "bot", "chat", ["notifications", "feishu_bot", "chat"]);
  add("bot.lark", "bot", "lark", flag(at(["notifications", "feishu_bot", "lark"])));
  add("bot.delete", "bot", "deleteApply", flag(at(["notifications", "feishu_bot", "delete_apply"])));
  text("bot.delete_as", "bot", "deleteAs", ["notifications", "feishu_bot", "delete_as"]);

  page = "limits";
  text("loss", "limits", "loss", ["monitor", "loss_pct"]);
  text("rtt", "limits", "rtt", ["monitor", "rtt_ms"]);

  page = "speed";
  add("speed", "speed", "speedOn", flag(at(["diagnostics", "iperf", "enabled"])));
  for (const r of arr(at(["diagnostics", "iperf", "servers"]))) add(`speed.${str(r.server)}`, "speed", "named", [str(r.label), str(r.ports)].filter(Boolean).join(", ") || w("on"), { name: str(r.server) });
  add("speed.internal", "speed", "allowInternal", flag(at(["diagnostics", "iperf", "allow_internal"])));
  return out;
}

const SECRET_PAGE: Record<SecretId, [ConfigPageId, string, string | undefined]> = {
  snmp: ["switches", "community", undefined],
  dhcp: ["switches", "dhcp", "password"],
  dhcpEnable: ["switches", "dhcp", "enablePassword"],
  unifi: ["wireless", "unifi", "password"],
  webhook: ["feishu", "feishu", "webhook"],
  sign: ["feishu", "feishu", "sign"],
  bot: ["feishu", "bot", "appSecret"],
};

// changes words the difference between two configurations, in page order.
export function changes(before: Obj, after: Obj, secrets: Secrets, w: Words): Change[] {
  const a = facts(before, w);
  const b = facts(after, w);
  const out: Change[] = [];
  for (const key of new Set([...a.keys(), ...b.keys()])) {
    const x = a.get(key);
    const y = b.get(key);
    if (x?.value === y?.value && x?.label === y?.label) continue;
    const { page, sec, label } = (y ?? x) as { page: ConfigPageId; sec: string; label: string };
    out.push({ key, page, sec, label, before: x?.value ?? "", after: y?.value ?? "" });
  }
  // The servers are shown in their order.
  const order = (o: Obj) => serverRows(o).map((s) => s.name).join(", ");
  if (order(before) !== order(after) && !out.some((c) => c.key.startsWith("sv."))) out.push({ key: "sv", page: "switches", sec: "servers", label: w("sec.servers"), before: order(before), after: order(after) });
  for (const [id, [page, sec, field]] of Object.entries(SECRET_PAGE) as [SecretId, [ConfigPageId, string, string | undefined]][])
    if (secrets[id]) out.push({ key: `secret.${id}`, page, sec, label: field ? `${w(`sec.${sec}`)} ${w(`field.${field}`)}` : w(`sec.${sec}`), before: "", after: w("newSecret") });
  if (!out.length && !same(withSections(before), withSections(after))) out.push({ key: "other", page: "json", sec: "other", label: w("sec.other"), before: "", after: w("changed") });
  const rank = (p: ConfigPageId) => ([...MAIN, ...EXTRA] as string[]).indexOf(p);
  return out.sort((x, y) => rank(x.page) - rank(y.page));
}

// overridden names what somebody else changed (from base to theirs) that a
// configuration put together from both (mine) has otherwise.
export function overridden(base: Obj, mine: Obj, theirs: Obj, w: Words): string[] {
  const lost = new Set(changes(theirs, mine, {}, w).map((c) => c.key));
  return changes(base, theirs, {}, w)
    .filter((c) => lost.has(c.key))
    .map((c) => c.label);
}

// ---- What a change stops watching ------------------------------------------

export interface Watched {
  address: string;
  name: string;
}

// The devices of a configuration that are pinged and alerted on. found: the
// switches that were found in its ranges.
function watched(body: Obj, found: Watched[]): Map<string, string> {
  const out = new Map<string, string>();
  const add = (address: string, name: string) => {
    if (isAddress(address) && !out.get(address)) out.set(address, name);
  };
  for (const [a] of listedSwitches(body)) add(a, "");
  const ranges = [...switchEntries(body, "stage"), ...switchEntries(body, "access")].map(span);
  for (const x of found) {
    const n = span(x.address)?.[0] ?? -1;
    if (ranges.some((r) => r && n >= r[0] && n <= r[1])) add(x.address, x.name);
  }
  for (const s of serverRows(body)) add(s.address, s.name);
  for (const r of moreFirewalls(body)) add(str(r.address), str(r.name));
  const fw = getAt(body, ["infra", "firewall"]);
  if (isObj(fw)) {
    const units = arr(fw.units);
    for (const a of firewallAddresses(body)) add(a, str(units.find((u) => u.address === a)?.name) || str(fw.name));
  }
  return out;
}

export function stopped(before: Obj, after: Obj, found: Watched[], nameOf: (address: string) => string): Watched[] {
  const now = watched(after, found);
  return [...watched(before, found)].filter(([a]) => !now.has(a)).map(([address, name]) => ({ address, name: name || nameOf(address) }));
}

// linesWithoutBandwidth: the bandwidth alert of a line is a share of what is
// typed here, so a line without it fills up unnoticed. names are the listed
// lines without any; found is true while lines are found on the firewall and
// none is listed. A bandwidth for the other lines covers them all.
export function linesWithoutBandwidth(body: Obj): { names: string[]; found: boolean } {
  const some = (o: Obj) => Number(o.down_mbps) > 0 || Number(o.up_mbps) > 0;
  const capacity = getAt(body, ["infra", "isp", "capacity"]);
  if (Array.isArray(capacity) && capacity.some((c) => isObj(c) && c.isp === "*" && some(c))) return { names: [], found: false };
  const rows = lineRows(body);
  const found = !rows.length && !!getAt(body, ["infra", "firewall", "vip"]) && getAt(body, ["infra", "isp", "auto_discovery"]) !== false;
  return { names: rows.filter((r) => str(r.name) && !some(r)).map((r) => str(r.name)), found };
}
