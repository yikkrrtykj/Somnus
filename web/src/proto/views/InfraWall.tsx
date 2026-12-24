import { useMemo, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { api, type Workspace } from "@/lib/api";
import { DOWN, UP } from "@/lib/palette";
import { cn } from "@/lib/utils";
import { useAlerts } from "@/live/alerts";
import { align, dash, neverAnswered, okValue, pingState, reachState, type BCItem, type Direction, type InfraView as InfraBody, type PingView, type WanLine } from "@/live/infra";
import { domainView, useLive, useNow } from "@/live/live";
import { flatten, useHistoryMany } from "@/live/history";
import { deviceHref, portHref, shortPort, usePortLoads, type PortLoads, type PortState } from "@/live/ports";
import type { State } from "@/live/state";
import { siteTraffic, trafficColumns, worstFirst } from "@/live/wall";
import { Chart } from "../Chart";
import { useEnum } from "../enum";
import { fmtBps, fmtDuration, fmtPct, fmtTime } from "../format";
import { stateDot, stateText } from "../ui";
import { Bar, Spark, useWho } from "../parts";
import { DataState, useNarrow } from "./Bigscreen";
import { fmtAge } from "./Health";
import { deviceRows, rowState, type DeviceRow } from "./Infra";

// The infrastructure screen, read from across the room with nobody at it: traffic per line and business VLAN on top, the switches and
// the gateways and servers below. What is down keeps the size of its
// neighbours but stands first, in red, with its address and since when.
// Nothing here is clicked, searched or paged. The console opens on the same
// screen below its top bar (framed); a phone lists the devices first.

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
  util: number | null;
  broken: boolean;
  reason?: string;
}

interface Row {
  key: string;
  testId?: string;
  name: string;
  address: string;
  state: State;
  pingKey?: string;
  rtt: number | null;
  jitter: number | null;
  loss: number | null;
  // A finding that does not make the device itself slow (CPU, memory,
  // ports with errors).
  note?: string;
  uptime?: number | null;
  uptimeId?: string;
  // Its page, for a device of the inventory.
  deviceId?: string;
  cpu?: number | null;
  mem?: number | null; // 0..1
  // Never answered a ping: no fault, so it stands last.
  noPing?: boolean;
  // Active or standby, for a unit of the firewall pair.
  role?: string;
}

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
  return <span className="ml-auto text-[1.75rem] tabular-nums text-slate-300">{fmtTime(useNow(1000) / 1000, i18n.language)}</span>;
}

// Traffic charts give way to the lists below when there are many cells.
const CHART_HEIGHT = [0, 190, 112, 64];
// Traffic cells side by side (trafficColumns); fewer on a small window.
const COLUMNS: Record<number, string> = { 1: "", 2: "lg:grid-cols-2", 3: "lg:grid-cols-3", 4: "lg:grid-cols-4", 5: "lg:grid-cols-5", 6: "lg:grid-cols-6" };
// One list row at scale 1, in pixels.
const ROW_HEIGHT = 43;

export function InfraWall({ ws, framed }: { ws?: string; framed?: boolean }) {
  const { t } = useTranslation();
  const en = useEnum();
  const now = useNow();
  const live = useLive(ws);
  const iv = domainView<InfraBody>(live, "infra", now);
  const pv = domainView<PingView>(live, "ping", now);
  const names = useQuery({ queryKey: ["workspaces"], enabled: !framed, queryFn: ({ signal }) => api<Workspace[]>("GET", "/api/v2/workspaces", undefined, signal) });
  const s = iv.body?.snapshot;
  const devices = useMemo(() => deviceRows(pv.body, s), [pv.body, s]);
  const loads = usePortLoads(ws);
  const narrow = useNarrow();
  // All open alerts: the longest outage is the oldest event.
  const alerts = useAlerts(ws, 500);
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

  const lineCell = (l: WanLine): Cell => ({
    id: l.id,
    testId: `wan-${l.id}`,
    name: l.name,
    down: l.in,
    up: l.out,
    valid: [l.in.validity === "valid", l.out.validity === "valid"],
    util: l.in_utilization === null && l.out_utilization === null ? null : Math.max(l.in_utilization ?? 0, l.out_utilization ?? 0) * 100,
    broken: pingState(l.probe) === "critical",
    reason: l.state === "unbound" ? en("reason", l.state_reason ?? "unbound") : l.in.reason ? en("reason", l.in.reason) : undefined,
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
      util: null,
      broken: it.interface_status === "down" || (kind === "tunnel" && reachState(it.remote_reachability) === "critical"),
      reason: it.reason ? en("reason", it.reason) : undefined,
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
      rtt: src?.rtt_ms ?? null,
      jitter: src?.rtt_stddev_ms ?? null,
      loss: src?.loss ?? null,
      noPing: neverAnswered(src),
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
    (address ? firewall.some((d) => d.address === address) : firewall.length > 0) ? [] : [{ key: `ha:${name}`, name, address: address ?? "", state: reachState(state), rtt: null, jitter: null, loss: null }];
  const roleAt = (address: string): string | undefined => {
    const u = address && s.ha.state !== "unconfigured" ? s.ha.units?.find((x) => x.address === address) : undefined;
    return u && u.role !== "unknown" ? en("role", u.role) : undefined;
  };
  const ispRows: Row[] = (s.gateways ?? [])
    .filter((g) => g.kind === "isp_gateway")
    .map((g) => ({ key: g.id, testId: `gw-${g.id}`, name: /网关|gw|gateway/i.test(g.name) ? g.name : t("proto.wall.gatewayOf", { name: g.name }), address: g.address, state: pingState(g.state), pingKey: pingAt(g.address)?.key, rtt: g.rtt_ms, jitter: g.rtt_stddev_ms ?? null, loss: g.loss, noPing: neverAnswered(g) }));
  const gateways = worstFirst([
    ...ispRows,
    ...(s.ha.state === "unconfigured" || !s.ha.vip ? [] : haRow(`${t("proto.infra.firewall")} ${t("proto.infra.vip")}`, s.ha.vip, s.ha.vip_reachability.state)),
    ...firewall.map((d) => ({ ...deviceRow(d), role: roleAt(d.address) })),
    ...(s.ha.state === "unconfigured" ? [] : (s.ha.units ?? []).flatMap((u) => haRow(u.name, u.address, u.reachability.state).map((x) => ({ ...x, role: roleAt(u.address) })))),
    ...devices.filter((d) => d.tier !== "firewall" && !isSwitch(d)).map(deviceRow),
  ]);

  // What would make the numbers below misleading, or has no row of its own.
  const sources = Object.values(s.sources ?? {});
  const notices: { text: string; state: State; id: string }[] = [];
  if (iv.status === "stale" || pv.status === "stale") notices.push({ id: "stale", text: t("proto.wall.stale"), state: "critical" });
  if (!pv.body) notices.push({ id: "ping", text: t("proto.wall.noPing"), state: "critical" });
  if (sources.some((x) => x.state === "error") || s.wan.error || s.business_vlans.state === "error" || s.remote_ob.state === "error") notices.push({ id: "source", text: t("proto.wall.sourceLost"), state: "critical" });
  else if (sources.some((x) => x.state === "partial")) notices.push({ id: "partial", text: t("proto.wall.sourcePartial"), state: "degraded" });
  if (s.ha.state !== "unconfigured" && !["normal", "single_unit"].includes(s.ha.status)) notices.push({ id: "ha", text: `${t("proto.infra.firewall")} ${en("haStatus", s.ha.status)}`, state: s.ha.status === "no_active" ? "critical" : "degraded" });
  if (s.ha.role_switched) notices.push({ id: "ha-switched", text: `${t("proto.infra.firewall")} ${t("proto.infra.roleSwitched")}`, state: "degraded" });

  const cols = trafficColumns(cells.length);
  const rows = Math.ceil(cells.length / cols);
  // List rows that fit below the traffic at 16:9. What the lists cannot
  // need goes to the charts; it is reckoned with every switch down, so
  // nothing moves when one goes down.
  const fits = rows === 0 ? 20 : rows === 1 ? 14 : rows === 2 ? 11 : 10;
  // A few switches get a row each with their own figures, many share the
  // rows. The console scrolls, the screen does not.
  const busiest = loads.data?.top ?? [];
  const wide = !narrow && switches.length > 0 && switches.length <= (framed ? 16 : fits - (busiest.length ? 6 : 1));
  const need = Math.max(wide ? switches.length + 1 + (busiest.length ? 5 : 0) : Math.ceil(switches.length / 2), gateways.length + 1);
  const taller = rows ? Math.min(60, Math.floor((Math.max(0, fits - need) * ROW_HEIGHT) / rows)) : 0;
  const room = fits - Math.ceil((taller * rows) / ROW_HEIGHT);
  // The ranking takes what the switches leave, four ports at least.
  const left = room - (wide ? switches.length + 1 : Math.ceil(switches.length / 3) + 1) - 2;
  const ranked = busiest.slice(0, framed ? 10 : Math.min(10, left));
  const icmp = s.wireless.state === "unconfigured" ? null : s.wireless.icmp;
  return (
    <div className="flex flex-1 flex-col gap-3 p-3" data-testid="view-infra" data-status={iv.status}>
      <header className="flex flex-wrap items-baseline gap-x-4 gap-y-1 px-1">
        {/* The console's top bar names the event already. */}
        {framed ? null : <h1 className="text-[1.75rem] font-semibold text-slate-50">{names.data?.find((w) => w.id === ws)?.name ?? ""}</h1>}
        {cells.length ? <span className="text-sm text-slate-400">{t("proto.wall.window")}</span> : null}
        {notices.map((n) => (
          <span key={n.id} className={cn("text-lg font-semibold", stateText[n.state])} data-testid={`wall-notice-${n.id}`}>
            {n.text}
          </span>
        ))}
        <WallClock />
      </header>
      {cells.length ? (
        <div className={cn("grid gap-3 max-md:order-last", cols > 1 && "md:grid-cols-2", COLUMNS[cols])} data-testid="wall-traffic">
          {cells.map((c) => (
            <TrafficCell key={c.id} c={c} height={(CHART_HEIGHT[Math.min(rows, 3)] ?? 64) + taller} small={cols > 4} since={c.broken ? downSince(pingAt((s.wan.lines ?? []).find((l) => l.id === c.id)?.gateway)?.key) : null} />
          ))}
        </div>
      ) : null}
      <div className="grid flex-1 gap-3 lg:grid-cols-[minmax(0,1.55fr)_minmax(0,1fr)]">
        <div className="flex min-w-0 flex-col gap-3">
          <Switches rows={switches} room={room} downSince={downSince} loaded={!!pv.body} ap={icmp && icmp.total ? { up: icmp.up + icmp.lossy, total: icmp.total } : null} detail={wide ? { ws, uplinks: loads.data?.uplinks ?? {} } : undefined} link={!!framed} />
          {ranked.length >= 4 || (framed && ranked.length) ? <Busiest rows={ranked} link={!!framed} /> : null}
        </div>
        {gateways.length ? <Gateways link={!!framed} rows={gateways} room={room - 1} downSince={downSince} firstFirewall={gateways.find((r) => firewall.some((d) => d.key === r.key) || r.key.startsWith("ha:"))?.key} /> : null}
      </div>
    </div>
  );
}

function TrafficCell({ c, height, small, since }: { c: Cell; height: number; small: boolean; since: number | null }) {
  const { t } = useTranslation();
  const chart = align([c.down.points, c.up.points]);
  const failed = !c.valid[0] && !c.valid[1];
  const value = (label: string, d: Direction, valid: boolean, color: string, testId: string) => (
    <span className="whitespace-nowrap">
      <span className="text-sm" style={{ color }}>{label} </span>
      <span className={cn("font-semibold tabular-nums text-slate-50", small ? "text-lg" : "text-lg min-[1800px]:text-[1.75rem]")} data-testid={testId}>
        {fmtBps(valid ? d.bps : null)}
      </span>
    </span>
  );
  return (
    <section className={cn("flex min-w-0 flex-col border px-4 pb-1 pt-2.5", c.broken ? "border-state-critical" : "border-transparent border-t-bg-3")} data-testid={c.testId} data-state={c.broken ? "critical" : failed ? "unknown" : "normal"}>
      <div className="flex items-baseline gap-2">
        <h2 className="truncate text-lg font-semibold leading-tight text-slate-50">{c.name}</h2>
        <span className="shrink-0 text-sm text-slate-400">{c.sub}</span>
        {c.broken ? (
          <span className="ml-auto shrink-0 text-lg font-semibold leading-tight text-state-critical"><Outage since={since} /></span>
        ) : c.util !== null ? (
          <span className={cn("ml-auto shrink-0 text-lg leading-tight tabular-nums", c.util >= 85 ? "font-semibold text-state-critical" : c.util >= 70 ? "font-semibold text-state-degraded" : "text-slate-300")}>{t("proto.wall.used", { value: fmtPct(c.util) })}</span>
        ) : null}
      </div>
      <div className="flex flex-wrap items-baseline gap-x-6">
        {value(t("proto.wall.downlink"), c.down, c.valid[0], DOWN, `${c.testId}-down`)}
        {value(t("proto.wall.uplink"), c.up, c.valid[1], UP, `${c.testId}-up`)}
      </div>
      <Chart
        testId={`${c.testId}-chart`}
        t={chart.t}
        unit="bps"
        compact
        yAxis
        axisFont={14}
        failed={failed}
        failedText={c.reason}
        height={height}
        series={[
          { label: t("proto.wall.downlink"), color: DOWN, values: chart.values[0] ?? [] },
          { label: t("proto.wall.uplink"), color: UP, values: chart.values[1] ?? [] },
        ]}
      />
    </section>
  );
}

function Section({ title, summary, extra, children, testId }: { title: string; summary?: ReactNode; extra?: ReactNode; children: ReactNode; testId: string }) {
  return (
    <section className="min-w-0 border-t border-bg-3 px-5 py-3.5 max-md:px-3" data-testid={testId}>
      <header className="mb-2 flex flex-wrap items-baseline gap-x-4">
        <h2 className="text-lg font-semibold text-slate-50">{title}</h2>
        {summary}
        {extra ? <span className="ml-auto text-lg tabular-nums text-slate-400">{extra}</span> : null}
      </header>
      {children}
    </section>
  );
}

const Dot = ({ state }: { state: State }) => <span className={cn("h-2.5 w-2.5 shrink-0 rounded-full", stateDot[state])} aria-hidden />;

// A name leads to the page of the device where there is somebody to click.
function Name({ r, link, className }: { r: Row; link: boolean; className?: string }) {
  return link && r.deviceId ? (
    <a className={cn("min-w-0 truncate hover:underline", className)} href={deviceHref(r.deviceId)}>
      {r.name}
    </a>
  ) : (
    <span className={cn("min-w-0 truncate", className)}>{r.name}</span>
  );
}

// The switches that answer, one per row: how the latency went, CPU, memory,
// and how full the way to the core is.
function SwitchTable({ ws, rows, uplinks, link }: { ws?: string; rows: Row[]; uplinks: Record<string, PortState>; link: boolean }) {
  const { t, i18n } = useTranslation();
  // The course is redrawn once a minute.
  const to = Math.floor(useNow(5000) / 60_000) * 60;
  const keys = rows.flatMap((r) => (r.pingKey && !r.noPing ? [r.pingKey] : []));
  const past = useHistoryMany(ws, keys, to - 900, to, false);
  const cell = "py-[0.4375rem] pl-4";
  return (
    <table className="w-full table-fixed text-lg" data-testid="wall-switch-table">
      <thead>
        <tr className="text-left text-sm text-slate-400 [&>th]:pb-1 [&>th]:font-normal">
          <th />
          <th className="w-[5.5rem] text-right">{t("proto.wall.rtt")}</th>
          <th className="w-[11rem] pl-4 max-[1500px]:hidden">{t("proto.ping.rttTrend")}</th>
          <th className="w-[8rem] pl-4">{t("proto.infra.cpu")}</th>
          <th className="w-[8rem] pl-4">{t("proto.infra.mem")}</th>
          <th className="w-[8rem] pl-4">{t("proto.wall.uplinkUse")}</th>
          <th className="w-[7.5rem] pr-2 text-right">{t("proto.topo.uptime")}</th>
        </tr>
      </thead>
      <tbody>
        {rows.map((r) => {
          const f = flatten(r.pingKey ? past.byKey.get(r.pingKey) : undefined);
          const quiet = r.state === "unknown" || r.state === "stale";
          return (
            <tr key={r.key} className="border-t border-bg-3" data-testid={r.testId} data-state={r.state}>
              <td className="py-[0.4375rem] pl-2">
                <span className="flex min-w-0 items-center gap-x-2.5">
                  <Dot state={r.state} />
                  <Name r={r} link={link} className={r.state === "normal" ? "text-slate-200" : cn("font-semibold", stateText[r.state])} />
                  {r.note ? <span className="shrink-0 text-sm text-state-degraded">{r.note}</span> : null}
                </span>
              </td>
              <td className={cn(cell, "whitespace-nowrap text-right tabular-nums", r.state === "normal" ? "text-slate-200" : cn("font-semibold", stateText[r.state]))}>{quiet ? t("proto.wall.silent") : ms(r.rtt)}</td>
              <td className={cn(cell, "max-[1500px]:hidden")}>
                <Spark rtt={f.rtt} loss={f.loss} />
              </td>
              <td className={cn(cell, "text-sm")}>
                <Bar v={r.cpu === null || r.cpu === undefined ? null : r.cpu / 100} />
              </td>
              <td className={cn(cell, "text-sm")}>
                <Bar v={r.mem} />
              </td>
              <td className={cn(cell, "text-sm")}>
                <Bar v={r.deviceId ? uplinks[r.deviceId]?.utilization : null} />
              </td>
              <td className={cn("whitespace-nowrap py-[0.4375rem] pr-2 text-right text-sm tabular-nums", r.uptime !== null && r.uptime !== undefined && r.uptime < 3600 ? "text-state-degraded" : "text-slate-400")} data-testid={r.uptimeId}>
                {r.uptime === null || r.uptime === undefined ? "—" : r.uptime >= 86400 ? t("proto.wall.days", { n: Math.floor(r.uptime / 86400) }) : fmtDuration(r.uptime, i18n.language)}
              </td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

// The ports that carry the most now, one row per cable.
function Busiest({ rows, link }: { rows: PortLoads["top"]; link: boolean }) {
  const { t } = useTranslation();
  const who = useWho();
  return (
    <Section testId="wall-busiest" title={t("proto.wall.busiest")}>
      <table className="w-full table-fixed text-lg max-md:text-sm">
        <thead>
          <tr className="text-left text-sm text-slate-400 [&>th]:pb-1 [&>th]:font-normal">
            <th className="w-[34%] pl-2">{t("proto.topo.port")}</th>
            <th className="pl-4">{t("ports.device")}</th>
            <th className="w-[8rem] text-right max-md:w-[5.5rem]" style={{ color: DOWN }}>{t("proto.infra.rx")}</th>
            <th className="w-[8rem] text-right max-md:w-[5.5rem]" style={{ color: UP }}>{t("proto.infra.tx")}</th>
            <th className="w-[8rem] pl-4 max-md:hidden">{t("proto.infra.utilization")}</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((p) => {
            const name = `${p.device} ${shortPort(p.port)}`;
            return (
              <tr key={p.port_id} className="border-t border-bg-3" data-testid="wall-busy-port" data-port={p.port_id}>
                <td className="truncate py-[0.4375rem] pl-2 text-slate-200">
                  {link ? (
                    <a className="hover:underline" href={portHref(p.port_id)}>
                      {name}
                    </a>
                  ) : (
                    name
                  )}
                </td>
                <td className="truncate py-[0.4375rem] pl-4 text-slate-400">{p.peer || p.description || who(p.here, p.here_more)}</td>
                <td className="whitespace-nowrap py-[0.4375rem] text-right tabular-nums text-slate-100">{fmtBps(p.in_bps)}</td>
                <td className="whitespace-nowrap py-[0.4375rem] text-right tabular-nums text-slate-100">{fmtBps(p.out_bps)}</td>
                <td className="py-[0.4375rem] pl-4 text-sm max-md:hidden">
                  <Bar v={p.utilization} />
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </Section>
  );
}

function Switches({ rows, room, downSince, loaded, ap, detail, link }: { rows: Row[]; room: number; downSince: DownSince; loaded: boolean; ap: { up: number; total: number } | null; detail?: { ws?: string; uplinks: Record<string, PortState> }; link: boolean }) {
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
  const apText = ap ? <span className={ap.up < ap.total ? "text-state-degraded" : undefined}>{t("proto.wall.ap", { up: ap.up, total: ap.total })}</span> : null;
  return (
    <Section
      testId="wall-switches"
      title={t("proto.wall.switches")}
      summary={
        rows.length ? (
          <span className="flex flex-wrap items-baseline gap-x-4 text-lg font-semibold" data-testid="wall-switches-summary" data-down={down.length}>
            {down.length ? <span className="text-state-critical">{t("proto.wall.downCount", { n: down.length })}</span> : null}
            {slow ? <span className="text-state-degraded">{t("proto.wall.slowCount", { n: slow })}</span> : null}
            {silent ? <span className="text-slate-400">{t("proto.wall.silentCount", { n: silent })}</span> : null}
            {!down.length && !slow && !silent ? <span className="font-normal text-state-normal">{t("proto.wall.allNormal")}</span> : null}
          </span>
        ) : null
      }
      extra={
        <>
          {rows.length ? t("proto.wall.online", { up: rows.length - down.length - silent, total: rows.length }) : null}
          {rows.length && apText ? " · " : null}
          {apText}
        </>
      }
    >
      {!rows.length ? <p className="text-lg text-slate-400">{t(loaded ? "proto.wall.noSwitches" : "proto.wall.noPing")}</p> : null}
      {down.length ? (
        <ul className="grid gap-x-8 lg:grid-cols-2" data-testid="wall-down">
          {down.map((r) => (
            <li key={r.key} className="flex min-w-0 items-center gap-x-2.5 border-t border-bg-3 bg-state-critical/15 max-md:flex-wrap px-2 py-[0.4375rem] text-lg font-semibold text-state-critical" data-testid={r.testId} data-state={r.state}>
              <Dot state={r.state} />
              <Name r={r} link={link} />
              <span className="shrink-0 font-normal tabular-nums text-slate-200">{dash(r.address)}</span>
              <span className="ml-auto shrink-0 tabular-nums"><Outage since={downSince(r.pingKey)} /></span>
            </li>
          ))}
        </ul>
      ) : null}
      {detail && rest.length ? <SwitchTable ws={detail.ws} rows={rest} uplinks={detail.uplinks} link={link} /> : null}
      {detail ? null : <ul className="grid gap-x-8 lg:grid-cols-3">
        {shown.map((r) => (
          <li key={r.key} className="flex min-w-0 items-center gap-2.5 border-t border-bg-3 px-2 py-[0.4375rem] text-lg" data-testid={r.testId} data-state={r.state}>
            <Dot state={r.state} />
            <Name r={r} link={link} className={cn("flex-1", r.state === "normal" ? "text-slate-200" : cn("font-semibold", stateText[r.state]))} />
            {r.note ? (
              <span className="shrink-0 text-sm text-state-degraded">{r.note}</span>
            ) : r.state === "normal" && r.uptime !== undefined ? (
              <span className={cn("shrink-0 text-sm tabular-nums", r.uptime !== null && r.uptime < 3600 ? "text-state-degraded" : "text-slate-500")} data-testid={r.uptimeId}>
                {r.uptime !== null && r.uptime >= 86400 ? t("proto.wall.upDays", { n: Math.floor(r.uptime / 86400) }) : t("proto.infra.uptime", { value: r.uptime === null ? "—" : fmtDuration(r.uptime, i18n.language) })}
              </span>
            ) : null}
            <span className={cn("shrink-0 tabular-nums", r.state === "normal" ? "text-slate-300" : cn("font-semibold", stateText[r.state]))}>
              {r.state === "unknown" || r.state === "stale" ? t("proto.wall.silent") : `${ms(r.rtt)} ms`}
              {r.state === "degraded" && r.loss ? ` · ${t("proto.wall.lost", { value: fmtPct(r.loss * 100) })}` : ""}
            </span>
          </li>
        ))}
      </ul>}
      {more > 0 && !detail ? (
        <p className="border-t border-bg-3 px-2 pt-2 text-lg text-slate-400" data-testid="wall-switches-more">
          {t("proto.wall.moreNormal", { n: more })}
        </p>
      ) : null}
    </Section>
  );
}

const ms = (v: number | null) => (v === null ? "—" : v >= 100 ? v.toFixed(0) : v.toFixed(1));

function Gateways({ rows, room, downSince, firstFirewall, link }: { rows: Row[]; room: number; downSince: DownSince; firstFirewall?: string; link: boolean }) {
  const { t } = useTranslation();
  const must = rows.filter((r) => r.state !== "normal" || r.note).length;
  const shown = rows.length <= room ? rows : rows.slice(0, Math.max(must, room - 1));
  const num = "py-[0.4375rem] pl-4 text-right tabular-nums max-md:pl-1";
  return (
    <Section testId="wall-gateways" title={t("proto.wall.gateways")}>
      <table className="w-full table-fixed text-lg max-md:text-sm">
        <thead>
          <tr className="text-sm text-slate-400 ">
            <th className="pb-1" />
            <th className="w-[6.5rem] pb-1 max-md:w-[3.75rem] text-right font-normal">{t("proto.wall.rtt")}</th>
            <th className="w-[6.5rem] pb-1 max-md:w-[3.75rem] text-right font-normal">{t("proto.wall.jitter")}</th>
            <th className="w-[5.5rem] pb-1 max-md:w-[3.75rem] text-right font-normal">{t("proto.wall.loss")}</th>
          </tr>
        </thead>
        <tbody>
          {shown.map((r) => {
            const bad = r.state !== "normal" && !r.noPing;
            const down = r.state === "critical";
            return (
              <tr key={r.key} className={cn("border-t border-bg-3", down ? "bg-state-critical/15" : r.state === "degraded" ? "bg-state-degraded/10" : "", bad ? cn("font-semibold", stateText[r.state]) : r.noPing ? "text-slate-400" : "text-slate-200")} data-testid={r.key === firstFirewall ? "infra-firewall" : r.testId} data-state={r.state}>
                <td className="py-[0.4375rem] pl-2">
                  <span className="flex min-w-0 items-center gap-x-2.5 max-md:flex-wrap max-md:gap-x-1.5">
                    <Dot state={r.state} />
                    <Name r={r} link={link} />
                    {r.role ? <span className="shrink-0 text-sm font-normal text-slate-400">{r.role}</span> : null}
                    {down ? <span className="shrink-0 text-sm font-normal tabular-nums text-slate-200">{dash(r.address)}</span> : null}
                    {!down && r.note ? <span className="shrink-0 text-sm font-normal text-state-degraded">{r.note}</span> : null}
                  </span>
                </td>
                {down ? (
                  <td className={num} colSpan={3}>
                    <Outage since={downSince(r.pingKey)} />
                  </td>
                ) : r.state === "unknown" || r.state === "stale" ? (
                  <td className={num} colSpan={3}>
                    {t(r.noPing ? "proto.wall.neverAnswered" : "proto.wall.silent")}
                  </td>
                ) : (
                  <>
                    <td className={num}>{ms(r.rtt)}</td>
                    <td className={num}>{ms(r.jitter)}</td>
                    <td className={num}>{r.loss === null ? "—" : +(r.loss * 100).toFixed(1)}</td>
                  </>
                )}
              </tr>
            );
          })}
        </tbody>
      </table>
      {rows.length > shown.length ? <p className="border-t border-bg-3 px-2 pt-2 text-lg text-slate-400">{t("proto.wall.moreNormal", { n: rows.length - shown.length })}</p> : null}
    </Section>
  );
}
