import { useEffect, useMemo, useRef, type MouseEvent, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { api, type Workspace } from "@/lib/api";
import { DOWN, UP } from "@/lib/palette";
import { cn } from "@/lib/utils";
import { useAlerts } from "@/live/alerts";
import { bare, course, dash, neverAnswered, noRateYet, wanTop, okValue, pingState, reachState, type BCItem, type Direction, type InfraView as InfraBody, type PingResult, type PingView, type WanLine } from "@/live/infra";
import { domainView, useLive, useNow } from "@/live/live";
import { flatten, lastMinutes, useHistoryMany, type Reading } from "@/live/history";
import { deviceHref, usePortLoads, type PortState } from "@/live/ports";
import type { State } from "@/live/state";
import { LIST_ROW, siteTraffic, slowestFirst, trafficRows, wallRoom, worstFirst } from "@/live/wall";
import { Chart } from "../Chart";
import { useEnum } from "../enum";
import { fmtAge, fmtBps, fmtDuration, fmtPct, fmtTime } from "../format";
import { stateDot, stateText } from "../ui";
import { Bar, Spark } from "../parts";
import { useScale } from "../scale";
import { DataState, useNarrow, useViewport } from "./Bigscreen";
import { DeviceSheet, useOpenRow } from "./DeviceSheet";
import { deviceRows, rowState, type DeviceRow } from "./Infra";

// The infrastructure screen, read from across the room with nobody at it: traffic per
// line and business VLAN on top, below them the switches and the way out
// (firewall, its outside addresses, gateways, DNS). What is down keeps the
// size of its neighbours but stands first, in red, with its address and
// since when.
// Nothing here is clicked, searched or paged. The console opens on the same
// screen below its top bar (framed), where a row opens beside the page
// (DeviceSheet); a phone lists the devices first.

interface Cell {
  id: string;
  testId: string;
  name: string;
  sub?: string;
  // down/up as the site sees them: down is towards the clients.
  down: Direction;
  up: Direction;
  // An interface pair is valid or not as a whole; a line per direction.
  valid: [boolean, boolean];
  broken: boolean;
  reason?: string;
  waiting?: boolean; // there will be a rate soon
  line?: WanLine; // its chart ends at the bandwidth set for it
}

interface Row {
  key: string;
  testId?: string;
  name: string;
  address: string;
  state: State;
  pingKey?: string;
  // The middle of the last minute.
  median: number | null;
  // The newest probe.
  last?: Reading;
  jitter: number | null;
  loss: number | null;
  // A finding that does not make the device itself slow (CPU, memory,
  // ports with errors).
  note?: string;
  uptime?: number | null;
  uptimeId?: string;
  firewall?: boolean;
  // Its page, for a device of the inventory.
  deviceId?: string;
  cpu?: number | null;
  mem?: number | null; // 0..1
  // Never answered a ping: no fault, so it stands last.
  noPing?: boolean;
  // Why it is degraded, as the server says.
  reason?: string;
  // Active or standby, for a unit of the firewall pair.
  role?: string;
}

const reading = (p: PingResult): Reading | undefined => {
  const t = Math.floor(Date.parse(p.sample_at ?? "") / 1000);
  return Number.isFinite(t) ? { t, rtt: p.rtt_ms } : undefined;
};

// When a Ping target went down (Unix ms), null when it is not known.
type DownSince = (pingKey?: string) => number | null;

// The seconds tick in here only, so the charts are not redrawn for them.
function Outage({ since }: { since: number | null }) {
  const { t, i18n } = useTranslation();
  const now = useNow(1000);
  return <>{since === null ? t("proto.wall.down") : t("proto.wall.downFor", { time: fmtAge(Math.max(0, Math.floor((now - since) / 1000) * 1000), i18n.language) })}</>;
}

function WallClock() {
  const { i18n } = useTranslation();
  return <span className="ml-auto text-xl tabular-nums text-slate-300">{fmtTime(useNow(1000) / 1000, i18n.language)}</span>;
}

// Traffic cells side by side (trafficRows); fewer on a small window.
const COLUMNS: Record<number, string> = { 1: "", 2: "lg:grid-cols-2", 3: "lg:grid-cols-3", 4: "lg:grid-cols-4", 5: "lg:grid-cols-5", 6: "lg:grid-cols-6" };

export function InfraWall({ ws, framed }: { ws?: string; framed?: boolean }) {
  const { t } = useTranslation();
  const en = useEnum();
  const now = useNow();
  const live = useLive(ws);
  const iv = domainView<InfraBody>(live, "infra", now);
  const pv = domainView<PingView>(live, "ping", now);
  const names = useQuery({ queryKey: ["workspaces"], enabled: !framed, queryFn: ({ signal }) => api<Workspace[]>("GET", "/api/workspaces", undefined, signal) });
  const s = iv.body?.snapshot;
  const devices = useMemo(() => deviceRows(pv.body, s), [pv.body, s]);
  const loads = usePortLoads(ws);
  const narrow = useNarrow();
  const view = useViewport();
  const scale = useScale();
  // All open alerts: the longest outage is the oldest event.
  const alerts = useAlerts(ws, 500);
  // The console only: the row that is open beside the page.
  const { open, pick, close } = useOpenRow();
  const word = useStateWord();
  if (!s)
    return (
      <div className="p-2" data-testid="view-infra">
        <DataState status={iv.status} testId="infra-state" />
      </div>
    );

  const targets = pv.body?.targets ?? [];
  const pingAt = (address?: string | null) => (address ? targets.find((p) => p.address === address) : undefined);
  // Since when, from the target's open alert. Without one (just now, or
  // alerting is off) no time is shown.
  const downSince: DownSince = (pingKey) => {
    const e = pingKey ? alerts.data?.events.find((x) => !x.resolved_at && x.key === `infra:${pingKey}`) : undefined;
    const since = e ? Date.parse(e.problem_since) : NaN;
    return Number.isFinite(since) ? since : null;
  };

  const why = (reason?: string) => ({ reason: reason ? en("reason", reason) : undefined, waiting: noRateYet(reason) });
  const lineCell = (l: WanLine): Cell => ({
    id: l.id,
    line: l,
    testId: `wan-${l.id}`,
    name: l.name,
    down: l.in,
    up: l.out,
    valid: [l.in.validity === "valid", l.out.validity === "valid"],
    broken: pingState(l.probe) === "critical",
    ...why(l.state === "unbound" ? (l.state_reason ?? "unbound") : (l.in.reason ?? l.out.reason)),
  });
  const itemCell = (kind: "vlan" | "tunnel") => (it: BCItem): Cell => {
    const valid = it.traffic_validity === "valid";
    return {
      id: it.id,
      testId: `${kind}-${it.id}`,
      name: it.name,
      sub: it.interface,
      ...siteTraffic(kind, it),
      valid: [valid, valid],
      broken: it.interface_status === "down" || (kind === "tunnel" && reachState(it.remote_reachability) === "critical"),
      ...why(it.reason),
    };
  };
  const cells = [...(s.wan.lines ?? []).map(lineCell), ...(s.business_vlans.items ?? []).map(itemCell("vlan")), ...(s.remote_ob.items ?? []).map(itemCell("tunnel"))];

  const note = (d: DeviceRow): string | undefined => {
    const cpu = okValue(d.res?.cpu_percent);
    const mem = okValue(d.res?.memory_used_fraction);
    const errs = okValue(d.res?.error_ports);
    if (cpu !== null && cpu >= 90) return `${t("proto.infra.cpu")} ${fmtPct(cpu)}`;
    if (mem !== null && mem >= 0.9) return `${t("proto.infra.mem")} ${fmtPct(mem * 100)}`;
    return errs ? t("proto.infra.errorPorts", { n: errs }) : undefined;
  };
  const deviceRow = (d: DeviceRow): Row => {
    const g = d.gateways[0];
    const src = d.ping ?? g;
    return {
      key: d.key,
      testId: `device-${d.id}`,
      name: d.name,
      address: d.address,
      // Without the Ping domain an SNMP answer alone does not make a device
      // "normal" here.
      state: !pv.body && !src ? "unknown" : rowState(d),
      pingKey: d.ping?.key ?? pingAt(g?.address)?.key,
      median: src?.rtt_median_ms ?? src?.rtt_ms ?? null,
      last: d.ping ? reading(d.ping) : undefined,
      jitter: src?.rtt_stddev_ms ?? null,
      loss: src?.loss ?? null,
      noPing: neverAnswered(src),
      reason: src?.reason,
      note: note(d),
      uptime: d.res ? okValue(d.res.uptime_seconds) : undefined,
      uptimeId: `device-${d.id}-uptime`,
      deviceId: d.res?.device_id || d.ping?.device_id,
      cpu: d.res ? okValue(d.res.cpu_percent) : undefined,
      mem: d.res ? okValue(d.res.memory_used_fraction) : undefined,
    };
  };

  const isSwitch = (d: DeviceRow) =>
    d.tier === "core" || d.tier === "distribution" || d.tier === "access" || (d.tier === "other" && (d.gateways[0] ? ["distribution", "stage"].includes(d.gateways[0].kind) : true));
  const switches = worstFirst(devices.filter(isSwitch).map(deviceRow));

  const firewall = devices.filter((d) => d.tier === "firewall");
  // A firewall address without its own Ping target still shows whether it
  // answers.
  const haRow = (name: string, address: string | undefined, state: string): Row[] =>
    (address ? firewall.some((d) => d.address === address) : firewall.length > 0) ? [] : [{ key: `ha:${name}`, name, address: address ?? "", state: reachState(state), firewall: true, median: null, jitter: null, loss: null }];
  const roleAt = (address: string): string | undefined => {
    const u = address && s.ha.state !== "unconfigured" ? s.ha.units?.find((x) => x.address === address) : undefined;
    return u && u.role !== "unknown" ? en("role", u.role) : undefined;
  };
  const ispRows: Row[] = (s.gateways ?? [])
    .filter((g) => g.kind === "isp_gateway")
    .map((g) => ({ key: g.id, testId: `gw-${g.id}`, name: /网关|gw|gateway/i.test(g.name) ? g.name : t("proto.wall.gatewayOf", { name: g.name }), address: g.address, state: pingState(g.state), pingKey: pingAt(g.address)?.key, median: g.rtt_median_ms ?? g.rtt_ms, jitter: g.rtt_stddev_ms ?? null, loss: g.loss, noPing: neverAnswered(g), reason: g.reason }));
  const pinged = (p: PingResult, name: string): Row => ({ key: p.key, testId: `way-${p.id}`, name, address: p.address, state: pingState(p.state), pingKey: p.key, median: p.rtt_median_ms ?? p.rtt_ms, jitter: p.rtt_stddev_ms ?? null, loss: p.loss, noPing: neverAnswered(p), reason: p.reason });
  // Named after the line only: visitors do not see public addresses.
  const outside = targets.filter((p) => p.group === "wan").map((p) => pinged(p, t("proto.wall.outsideOf", { name: bare(p.name) }).trim()));
  // The one chosen on the Ping page, a DNS server mostly.
  const chosen = pv.body?.custom?.find((c) => c.wall);
  const dns = targets.filter((p) => chosen?.key && p.key === chosen.key).map((p) => pinged(p, bare(p.name) || "DNS"));
  const firewallName = (name: string) => (/防火墙|fw|firewall/i.test(name) ? name : `${t("proto.infra.firewall")} ${name}`);
  const wayOut = [
    ...outside,
    ...ispRows,
    ...dns,
    ...(s.ha.state === "unconfigured" || !s.ha.vip ? [] : haRow(`${t("proto.infra.firewall")} ${t("proto.infra.vip")}`, s.ha.vip, s.ha.vip_reachability.state)),
    ...firewall.map((d) => ({ ...deviceRow(d), name: firewallName(d.name), firewall: true, role: roleAt(d.address) })),
    ...(s.ha.state === "unconfigured" ? [] : (s.ha.units ?? []).flatMap((u) => haRow(u.name, u.address, u.reachability.state).map((x) => ({ ...x, name: firewallName(x.name), role: roleAt(u.address) })))),
    // Servers have their Ping page and their alerts, not a row here.
    ...devices.filter((d) => d.tier === "other" && !isSwitch(d) && d.gateways[0]?.kind !== "server").map(deviceRow),
  ];

  // What would make the numbers below misleading, or has no row of its own.
  const sources = Object.values(s.sources ?? {});
  const notices: { text: string; state: State; id: string }[] = [];
  if (iv.status === "stale" || pv.status === "stale") notices.push({ id: "stale", text: t("proto.wall.stale"), state: "critical" });
  if (!pv.body) notices.push({ id: "ping", text: t("proto.wall.noPing"), state: "critical" });
  if (sources.some((x) => x.state === "error") || s.wan.error || s.business_vlans.state === "error" || s.remote_ob.state === "error") notices.push({ id: "source", text: t("proto.wall.sourceLost"), state: "critical" });
  else if (sources.some((x) => x.state === "partial")) notices.push({ id: "partial", text: t("proto.wall.sourcePartial"), state: "degraded" });
  if (s.ha.state !== "unconfigured" && !["normal", "single_unit"].includes(s.ha.status)) notices.push({ id: "ha", text: `${t("proto.infra.firewall")} ${en("haStatus", s.ha.status)}`, state: s.ha.status === "no_active" ? "critical" : "degraded" });
  if (s.ha.role_switched) notices.push({ id: "ha-switched", text: `${t("proto.infra.firewall")} ${t("proto.infra.roleSwitched")}`, state: "degraded" });

  const picked = framed && open ? [...switches, ...wayOut].find((r) => r.key === open) : undefined;
  const press: Press | undefined = framed ? { on: pick, open: picked?.key } : undefined;

  const { rows, curves } = trafficRows((s.wan.lines ?? []).length, cells.length - (s.wan.lines ?? []).length);
  // A few switches get a row each with their own figures, many share the
  // rows. The console scrolls, the screen does not.
  const wide = !narrow && switches.length > 0 && switches.length <= (framed ? 24 : wallRoom(rows.length, curves, Infinity).room - 1);
  // Reckoned with every switch down, so nothing moves when one goes down.
  const need = Math.max(wide ? switches.length + 1 : Math.ceil(switches.length / 2), wayOut.length + 1);
  const { chart: high, row: loose } = wallRoom(rows.length, curves, need, framed, framed && !narrow ? view.h / scale : undefined);
  // What does not fit below is a scroll away in the console: nothing is left out for a low window.
  const { room } = wallRoom(rows.length, curves, need, framed);
  const row = narrow ? LIST_ROW : loose;
  const chart = narrow ? Math.min(high, 130) : high;
  const small = Math.max(...rows) > 4;
  const icmp = s.wireless.state === "unconfigured" ? null : s.wireless.icmp;
  return (
    <div className="flex flex-1 flex-col gap-2 p-2.5" data-testid="view-infra" data-status={iv.status}>
      <header className="flex flex-wrap items-baseline gap-x-4 gap-y-1 px-1">
        {/* The console's top bar names the event already. */}
        {framed ? null : <h1 className="text-2xl font-semibold text-slate-50">{names.data?.find((w) => w.id === ws)?.name ?? ""}</h1>}
        {cells.length ? <span className="text-xs text-slate-400">{t("proto.wall.window")}</span> : null}
        {notices.map((n) => (
          <span key={n.id} className={cn("text-base font-semibold", stateText[n.state])} data-testid={`wall-notice-${n.id}`}>
            {n.text}
          </span>
        ))}
        <WallClock />
      </header>
      {cells.length ? (
        <div className="grid gap-2 max-md:order-last" data-testid="wall-traffic">
          {rows.map((n, i) => {
            const from = rows.slice(0, i).reduce((a, b) => a + b, 0);
            return (
              <div key={i} className={cn("grid gap-2", n > 1 && "md:grid-cols-2 md:max-lg:[&>:last-child:nth-child(odd)]:col-span-2", COLUMNS[n])} data-testid="wall-traffic-row">
                {cells.slice(from, from + n).map((c) => (
                  <TrafficCell key={c.id} c={c} height={i < curves ? chart : 0} small={small} since={c.broken ? downSince(pingAt((s.wan.lines ?? []).find((l) => l.id === c.id)?.gateway)?.key) : null} />
                ))}
              </div>
            );
          })}
        </div>
      ) : null}
      <div className="grid flex-1 gap-2 lg:grid-cols-[minmax(0,1.55fr)_minmax(0,1fr)]">
        <div className="min-w-0">
          <Switches rows={switches} room={room} row={row} downSince={downSince} loaded={!!pv.body} ap={icmp && icmp.total ? { up: icmp.up + icmp.lossy, total: icmp.total, known: icmp.up + icmp.lossy + icmp.down > 0 } : null} detail={wide ? { ws, beat: pv.computedAt, uplinks: loads.data?.uplinks ?? {} } : undefined} press={press} />
        </div>
        <div className="min-w-0">{wayOut.length ? <WayOut press={press} rows={wayOut} room={room - 1} row={row} downSince={downSince} /> : null}</div>
      </div>
      {picked ? (
        <DeviceSheet
          key={picked.key}
          ws={ws}
          d={{ ...picked, word: picked.state === "critical" ? <Outage since={downSince(picked.pingKey)} /> : word(picked) }}
          uplink={picked.deviceId ? loads.data?.uplinks[picked.deviceId]?.utilization : null}
          onClose={close}
        />
      ) : null}
    </div>
  );
}

function TrafficCell({ c, height, small, since }: { c: Cell; height: number; small: boolean; since: number | null }) {
  const { t } = useTranslation();
  const chart = course(c.down, c.up);
  const failed = !c.valid[0] && !c.valid[1];
  const value = (label: string, d: Direction, valid: boolean, color: string, testId: string) => (
    <span className="whitespace-nowrap">
      <span className="text-xs" style={{ color }}>{label} </span>
      <span className={cn("font-semibold tabular-nums text-slate-50", small ? "text-base" : "text-[1.1875rem]")} data-testid={testId}>
        {fmtBps(valid ? d.bps : null)}
      </span>
    </span>
  );
  return (
    <section className={cn("flex min-w-0 flex-col border px-3 pb-1 pt-2", c.broken ? "rounded border-state-critical" : "border-transparent border-t-bg-3")} data-testid={c.testId} data-state={c.broken ? "critical" : failed ? "unknown" : "normal"}>
      <div className="flex items-baseline gap-2">
        <h2 className="truncate text-[0.9375rem] font-semibold leading-tight text-slate-50">{c.name}</h2>
        <span className="shrink-0 text-xs text-slate-400">{c.sub}</span>
        {c.broken ? (
          <span className="ml-auto shrink-0 text-sm font-semibold leading-tight text-state-critical"><Outage since={since} /></span>
        ) : null}
      </div>
      <div className={cn("flex flex-wrap items-baseline", small ? "gap-x-4" : "gap-x-6")}>
        {value(t("proto.wall.downlink"), c.down, c.valid[0], DOWN, `${c.testId}-down`)}
        {value(t("proto.wall.uplink"), c.up, c.valid[1], UP, `${c.testId}-up`)}
      </div>
      {/* Without a curve the reason stands in its place. */}
      {height ? (
        <div className="mt-auto">
          <Chart
            testId={`${c.testId}-chart`}
            t={chart.t}
            unit="bps"
            compact
            yAxis
            axisFont={11}
            tight
            failed={failed}
            failedText={c.reason}
            waiting={c.waiting}
            yMax={c.line ? wanTop([c.line], chart.values) : undefined}
            height={height}
            series={[
              { label: t("proto.wall.downlink"), color: DOWN, values: chart.values[0] ?? [] },
              { label: t("proto.wall.uplink"), color: UP, values: chart.values[1] ?? [] },
            ]}
          />
        </div>
      ) : failed && c.reason ? (
        <p className={cn("truncate text-xs", c.waiting ? "text-slate-400" : "text-state-critical")}>{c.reason}</p>
      ) : null}
    </section>
  );
}

function Section({ title, summary, extra, children, testId }: { title: string; summary?: ReactNode; extra?: ReactNode; children: ReactNode; testId: string }) {
  return (
    <section className="min-w-0 border-t border-bg-3 px-4 py-2 max-md:px-3" data-testid={testId}>
      <header className="mb-1 flex flex-wrap items-baseline gap-x-4">
        <h2 className="text-[1.0625rem] font-semibold leading-snug text-slate-50">{title}</h2>
        {summary}
        {extra ? <span className="ml-auto text-sm tabular-nums text-slate-400">{extra}</span> : null}
      </header>
      {children}
    </section>
  );
}

// The writing of the lists goes a little with the height of their rows.
// A row grows with the text of a large display.
const rem = (px: number) => `${px / 16}rem`;
const listText = (row: number) => (row >= 34 ? "text-[0.9375rem]" : "text-sm");

const Dot = ({ state }: { state: State }) => <span className={cn("h-2 w-2 shrink-0 rounded-full", stateDot[state])} aria-hidden />;

// Where a click on a row leads: the page of the device, or else its latency
// on the Ping page.
const hrefOf = (r: Row) => (r.deviceId ? deviceHref(r.deviceId) : r.pingKey ? `#/ping?sel=${encodeURIComponent(r.pingKey)}` : undefined);

// The rows of the console can be pressed: on opens one, open is the one that is.
interface Press {
  on: (key: string) => void;
  open?: string;
}
// pressed: what a row needs for it, and the look of the open one.
const pressed = (r: Row, press: Press | undefined) =>
  press && hrefOf(r)
    ? { onClick: () => press.on(r.key), className: cn("cursor-pointer hover:bg-bg-2", press.open === r.key && "bg-bg-2 shadow-[inset_2px_0_0_#6FA8DC]") }
    : { onClick: undefined, className: "" };

// The same for the row of a table, whose cells carry the colour: a row has no
// corners of its own.
const ENDS = "[&>td:first-child]:rounded-l [&>td:last-child]:rounded-r";
const pressedCells = (r: Row, press: Press | undefined) =>
  press && hrefOf(r) ? cn("cursor-pointer hover:[&>td]:bg-bg-2", press.open === r.key && "[&>td]:bg-bg-2 [&>td:first-child]:shadow-[inset_2px_0_0_#6FA8DC]") : "";

// A name is the link to the page of the row, for a new tab; a plain click opens
// the row like one anywhere else on it.
function Name({ r, link, className }: { r: Row; link: boolean; className?: string }) {
  const href = link ? hrefOf(r) : undefined;
  const plain = (e: MouseEvent) => {
    if (!e.metaKey && !e.ctrlKey && !e.shiftKey) e.preventDefault();
    else e.stopPropagation();
  };
  return href ? (
    <a className={cn("min-w-0 truncate hover:underline", className)} href={href} onClick={plain}>
      {r.name}
    </a>
  ) : (
    <span className={cn("min-w-0 truncate", className)}>{r.name}</span>
  );
}

// useReadings keeps the readings of the last minutes, a little longer than the
// history goes without being read.
function useReadings(rows: Row[]): Map<string, Reading[]> {
  const kept = useRef(new Map<string, Reading[]>());
  return useMemo(() => {
    const next = new Map<string, Reading[]>();
    for (const { key, last } of rows) {
      const old = kept.current.get(key) ?? [];
      next.set(key, last && last.t > (old.at(-1)?.t ?? 0) ? [...old.filter((r) => r.t > last.t - 180), last] : old);
    }
    kept.current = next;
    return next;
  }, [rows]);
}

// useWith holds what was read until beat moves on, so that it is drawn with the
// next numbers and not between two of them.
function useWith<T>(read: { byKey: Map<string, T>; loading: boolean }, beat: string | undefined): Map<string, T> {
  const shown = useRef({ beat, map: read.byKey, whole: false });
  // The first reading comes in parts, which are drawn as they come.
  if (!shown.current.whole || !shown.current.map.size || (shown.current.beat !== beat && !read.loading)) shown.current = { beat, map: read.byKey, whole: !read.loading };
  return shown.current.map;
}

// The switches that answer, one per row: how the latency went, CPU, memory,
// and how full the way to the core is.
function SwitchTable({ ws, beat, rows, row, uplinks, press }: { ws?: string; beat?: string; rows: Row[]; row: number; uplinks: Record<string, PortState>; press?: Press }) {
  const { t, i18n } = useTranslation();
  // The history is read once a minute; the readings pushed since go on from it.
  const to = Math.floor(useNow(5000) / 60_000) * 60;
  const keys = rows.flatMap((r) => (r.pingKey && !r.noPing ? [r.pingKey] : []));
  const past = useWith(useHistoryMany(ws, keys, to - 900, to, false), beat);
  const own = useReadings(rows);
  const end = Math.max(0, ...rows.map((r) => r.last?.t ?? 0));
  const cell = "py-1 pl-4";
  return (
    <table className={cn("w-full table-fixed", listText(row))} data-testid="wall-switch-table">
      <thead>
        <tr className="text-left text-xs text-slate-400 [&>th]:pb-1 [&>th]:font-normal">
          <th />
          <th className="w-[6.25rem] text-right">{t("proto.wall.rtt")}</th>
          <th className="w-[11rem] pl-4 max-[1500px]:hidden">{t("proto.ping.rttTrend")}</th>
          <th className="w-[7.5rem] pl-4">{t("proto.infra.cpu")}</th>
          <th className="w-[7.5rem] pl-4">{t("proto.infra.mem")}</th>
          <th className="w-[7.5rem] pl-4">{t("proto.wall.uplinkUse")}</th>
          <th className="w-[6rem] pr-2 text-right">{t("proto.topo.uptime")}</th>
        </tr>
      </thead>
      <tbody>
        {rows.map((r) => {
          const quiet = r.state === "unknown" || r.state === "stale";
          return (
            <tr key={r.key} style={{ height: rem(row) }} onClick={pressed(r, press).onClick} className={cn("border-t border-bg-3", ENDS, pressedCells(r, press))} data-testid={r.testId} data-state={r.state}>
              <td className="py-1 pl-2">
                <span className="flex min-w-0 items-center gap-x-2.5">
                  <Dot state={r.state} />
                  <Name r={r} link={!!press} className={r.state === "normal" ? "text-slate-200" : cn("font-semibold", stateText[r.state])} />
                  {r.note ? <span className="shrink-0 text-xs text-state-degraded">{r.note}</span> : null}
                </span>
              </td>
              <td className={cn(cell, "whitespace-nowrap text-right tabular-nums", r.state === "normal" ? "text-slate-200" : cn("font-semibold", stateText[r.state]))}>{quiet ? t("proto.wall.silent") : ms(r.median)}</td>
              <td className={cn(cell, "max-[1500px]:hidden")}>
                <Spark course={lastMinutes(flatten(r.pingKey ? past.get(r.pingKey) : undefined), own.get(r.key) ?? [], end)} height={Math.min(28, row - 11)} />
              </td>
              <td className={cn(cell, "text-xs")}>
                <Bar v={r.cpu === null || r.cpu === undefined ? null : r.cpu / 100} />
              </td>
              <td className={cn(cell, "text-xs")}>
                <Bar v={r.mem} />
              </td>
              <td className={cn(cell, "text-xs")}>
                <Bar v={r.deviceId ? uplinks[r.deviceId]?.utilization : null} />
              </td>
              <td className={cn("whitespace-nowrap py-1 pr-2 text-right text-xs tabular-nums", r.uptime !== null && r.uptime !== undefined && r.uptime < 3600 ? "text-state-degraded" : "text-slate-400")} data-testid={r.uptimeId}>
                {fmtDuration(r.uptime, i18n.language)}
              </td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

function Switches({ rows, room, row, downSince, loaded, ap, detail, press }: { rows: Row[]; room: number; row: number; downSince: DownSince; loaded: boolean; ap: { up: number; total: number; known: boolean } | null; detail?: { ws?: string; beat?: string; uplinks: Record<string, PortState> }; press?: Press }) {
  const { t, i18n } = useTranslation();
  const down = rows.filter((r) => r.state === "critical");
  const slow = rows.filter((r) => r.state === "degraded").length;
  const silent = rows.filter((r) => r.state === "unknown" || r.state === "stale").length;
  const rest = rows.filter((r) => r.state !== "critical");
  // Only normal switches are ever counted instead of listed.
  const free = Math.max(0, room - Math.ceil(down.length / 2)) * 3;
  const must = rest.filter((r) => r.state !== "normal" || r.note).length;
  const shown = rest.length <= free ? rest : rest.slice(0, Math.max(must, free - 3));
  const more = rest.length - shown.length;
  const apText = ap ? <span className={ap.known && ap.up < ap.total ? "text-state-degraded" : undefined}>{t("proto.wall.ap", { up: ap.known ? ap.up : "—", total: ap.total })}</span> : null;
  return (
    <Section
      testId="wall-switches"
      title={t("proto.wall.switches")}
      summary={
        rows.length ? (
          <span className="flex flex-wrap items-baseline gap-x-4 text-sm font-semibold" data-testid="wall-switches-summary" data-down={down.length}>
            {down.length ? <span className="text-state-critical">{t("proto.wall.downCount", { n: down.length })}</span> : null}
            {slow ? <span className="text-state-degraded">{t("proto.wall.slowCount", { n: slow })}</span> : null}
            {silent ? <span className="text-slate-400">{t("proto.wall.silentCount", { n: silent })}</span> : null}
            {!down.length && !slow && !silent ? <span className="font-normal text-state-normal">{t("proto.wall.allNormal")}</span> : null}
          </span>
        ) : null
      }
      extra={
        <>
          {rows.length ? t("proto.wall.online", { up: silent < rows.length ? rows.length - down.length - silent : "—", total: rows.length }) : null}
          {rows.length && apText ? " · " : null}
          {apText}
        </>
      }
    >
      {!rows.length ? <p className="text-sm text-slate-400">{t(loaded ? "proto.wall.noSwitches" : "proto.wall.noPing")}</p> : null}
      {down.length ? (
        <ul className="grid gap-x-8 lg:grid-cols-2" data-testid="wall-down">
          {down.map((r) => (
            <li key={r.key} style={{ minHeight: rem(row) }} onClick={pressed(r, press).onClick} className={cn("flex min-w-0 items-center gap-x-2.5 border-t border-bg-3 rounded max-md:flex-wrap px-2 py-1 font-semibold text-state-critical", listText(row), pressed(r, press).className, "bg-state-critical/15")} data-testid={r.testId} data-state={r.state}>
              <Dot state={r.state} />
              <Name r={r} link={!!press} />
              <span className="shrink-0 font-normal tabular-nums text-slate-200">{dash(r.address)}</span>
              <span className="ml-auto shrink-0 tabular-nums"><Outage since={downSince(r.pingKey)} /></span>
            </li>
          ))}
        </ul>
      ) : null}
      {detail && rest.length ? <SwitchTable ws={detail.ws} beat={detail.beat} rows={rest} row={row} uplinks={detail.uplinks} press={press} /> : null}
      {detail ? null : <ul className="grid gap-x-8 lg:grid-cols-3">
        {shown.map((r) => (
          <li key={r.key} style={{ minHeight: rem(row) }} onClick={pressed(r, press).onClick} className={cn("flex min-w-0 items-center gap-2.5 border-t border-bg-3 px-2 py-1", listText(row), pressed(r, press).className)} data-testid={r.testId} data-state={r.state}>
            <Dot state={r.state} />
            <Name r={r} link={!!press} className={cn("flex-1", r.state === "normal" ? "text-slate-200" : cn("font-semibold", stateText[r.state]))} />
            {r.note ? (
              <span className="shrink-0 text-xs text-state-degraded">{r.note}</span>
            ) : r.state === "normal" && r.uptime !== undefined ? (
              <span className={cn("shrink-0 text-xs tabular-nums", r.uptime !== null && r.uptime < 3600 ? "text-state-degraded" : "text-slate-500")} data-testid={r.uptimeId}>
                {t("proto.infra.uptime", { value: fmtDuration(r.uptime, i18n.language) })}
              </span>
            ) : null}
            <span className={cn("shrink-0 tabular-nums", r.state === "normal" ? "text-slate-300" : cn("font-semibold", stateText[r.state]))}>
              {r.state === "unknown" || r.state === "stale" ? t("proto.wall.silent") : `${ms(r.median)} ms`}
              {r.state === "degraded" && r.loss ? ` · ${t("proto.wall.lost", { value: fmtPct(r.loss * 100) })}` : ""}
            </span>
          </li>
        ))}
      </ul>}
      {more > 0 && !detail ? (
        <p className="border-t border-bg-3 px-2 pt-2 text-sm text-slate-400" data-testid="wall-switches-more">
          {t("proto.wall.moreNormal", { n: more })}
        </p>
      ) : null}
    </Section>
  );
}

const ms = (v: number | null) => (v === null ? "—" : v >= 100 ? v.toFixed(0) : v.toFixed(1));

// The state in a word. Slow and losing packets have one color; the word says
// which it is.
function useStateWord() {
  const { t } = useTranslation();
  return (r: Row): string => {
    if (r.noPing) return t("proto.wall.neverAnswered");
    if (r.state === "critical") return t("proto.wall.is.down");
    if (r.state === "degraded") return t(r.reason === "loss_over_threshold" ? "proto.wall.is.loss" : "proto.wall.is.slow");
    return t(r.state === "normal" ? "proto.wall.is.normal" : "proto.wall.silent");
  };
}

function WayOut({ rows, room, row, downSince, press }: { rows: Row[]; room: number; row: number; downSince: DownSince; press?: Press }) {
  const { t } = useTranslation();
  // As it stood at the last reading.
  const prev = useRef<string[]>([]);
  const sorted = slowestFirst(rows, prev.current);
  const order = sorted.map((r) => r.key).join("\n");
  useEffect(() => {
    prev.current = order ? order.split("\n") : [];
  }, [order]);
  // Only normal ones are ever counted instead of listed, the fastest first.
  const drop = new Set(rows.length <= room ? [] : sorted.filter((r) => r.state === "normal" && !r.note).slice(-(rows.length - room + 1)).map((r) => r.key));
  const shown = sorted.filter((r) => !drop.has(r.key));
  const firstFirewall = shown.find((r) => r.firewall)?.key;
  const num = "py-1 pl-4 text-right tabular-nums max-md:pl-1";
  const word = useStateWord();
  // A phone has no column for the jitter.
  const figures = useNarrow() ? 2 : 3;
  return (
    <Section testId="wall-gateways" title={t("proto.wall.wayOut")}>
      <table className={cn("w-full table-fixed", listText(row))}>
        <thead>
          <tr className="text-xs text-slate-400 ">
            <th className="pb-1" />
            <th className="w-[5.5rem] pb-1 pl-4 text-left font-normal max-[1599px]:w-[4.75rem] max-[1399px]:w-[4.5rem] max-md:w-[4.25rem] max-md:pl-1">{t("proto.wall.state")}</th>
            <th className="w-[6.25rem] pb-1 max-[1599px]:w-[5.5rem] max-[1399px]:w-[5.25rem] max-md:w-[4rem] text-right font-normal">{t("proto.wall.rtt")}</th>
            <th className="w-[5.5rem] pb-1 max-[1599px]:w-[4rem] max-[1399px]:w-[3.5rem] max-md:hidden text-right font-normal">{t("proto.wall.jitter")}</th>
            <th className="w-[4.5rem] pb-1 max-[1599px]:w-[3.75rem] max-[1399px]:w-[3.25rem] max-md:w-[3.75rem] text-right font-normal">{t("proto.wall.loss")}</th>
          </tr>
        </thead>
        <tbody>
          {shown.map((r) => {
            const bad = r.state !== "normal" && !r.noPing;
            const down = r.state === "critical";
            const since = down ? downSince(r.pingKey) : null;
            return (
              <tr
                key={r.key}
                style={{ height: rem(row) }}
                onClick={pressed(r, press).onClick}
                className={cn("border-t border-bg-3", ENDS, pressedCells(r, press), down ? "[&>td]:bg-state-critical/15" : r.state === "degraded" ? "[&>td]:bg-state-degraded/10" : "", bad ? cn("font-semibold", stateText[r.state]) : r.noPing ? "text-slate-400" : "text-slate-200")}
                data-testid={r.key === firstFirewall ? "infra-firewall" : r.testId}
                data-state={r.state}
              >
                <td className="py-1 pl-2">
                  <span className="flex min-w-0 items-center gap-x-2.5 max-[1399px]:gap-x-1.5 max-md:flex-wrap">
                    <Dot state={r.state} />
                    <Name r={r} link={!!press} className="max-md:max-w-[calc(100%-1.125rem)] max-md:whitespace-normal" />
                    {r.role ? <span className="shrink-0 text-xs font-normal text-slate-400">{r.role}</span> : null}
                    {down ? <span className="shrink-0 text-xs font-normal tabular-nums text-slate-200">{dash(r.address)}</span> : null}
                    {!down && r.note ? <span className="shrink-0 text-xs font-normal text-state-degraded">{r.note}</span> : null}
                  </span>
                </td>
                <td className={cn("whitespace-nowrap py-1 pl-4 max-md:pl-1", r.state === "normal" && "text-state-normal")} data-testid="way-state">
                  {word(r)}
                </td>
                {since !== null ? (
                  <td className={num} colSpan={figures}>
                    <Outage since={since} />
                  </td>
                ) : down || r.state === "unknown" || r.state === "stale" ? (
                  <td className={num} colSpan={figures}>
                    —
                  </td>
                ) : (
                  <>
                    <td className={num}>{ms(r.median)}</td>
                    <td className={cn(num, "max-md:hidden")}>{ms(r.jitter)}</td>
                    <td className={num}>{r.loss === null ? "—" : +(r.loss * 100).toFixed(1)}</td>
                  </>
                )}
              </tr>
            );
          })}
        </tbody>
      </table>
      {rows.length > shown.length ? <p className="border-t border-bg-3 px-2 pt-2 text-sm text-slate-400">{t("proto.wall.moreNormal", { n: rows.length - shown.length })}</p> : null}
    </Section>
  );
}
