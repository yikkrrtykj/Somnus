import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useEnum } from "../enum";
import { ErrorText } from "@/components/ErrorText";
import { ArrowDownLeft, ArrowUpRight, Wifi } from "lucide-react";
import { cn } from "@/lib/utils";
import { DEVICE_GROUPS, align, dash, ifState, okValue, pingState, reachState, resState, verdictState, type BCResult, type DeviceResources, type Gateway, type InfraView as InfraBody, type PingResult, type PingView, type WanLine } from "@/live/infra";
import { domainView, useLive, useNow } from "@/live/live";
import type { State } from "@/live/state";
import { Chart } from "../Chart";
import { fmtBps, fmtDuration, fmtMs, fmtPct } from "../format";
import { setParam, useHashRoute, useTime } from "../time";
import { Metric, Panel, StatePill, stateText } from "../ui";
import { DataState } from "./Bigscreen";
import { FaultBanner, type Fault } from "./InfraFaults";
import { useWANHistory, WAN_HISTORY_MAX_LINES } from "@/live/wanHistory";
import { useExternalLinks } from "@/live/links";

// E5: the UniFi out-link for engineers (never on the big screen).
function ExternalLinksRow({ ws }: { ws?: string }) {
  const { t } = useTranslation();
  const q = useExternalLinks(ws);
  const links = q.data;
  if (!links?.unifi) return null;
  return (
    <p className="flex gap-3 pt-1" data-testid="external-links">
      <a data-testid="link-unifi" className="text-sky-400 hover:underline" href={links.unifi} target="_blank" rel="noopener noreferrer">
        {t("proto.infra.openUnifi")}
      </a>
    </p>
  );
}

// D2 Infra on the real infra and ping domains: core network at a glance,
// the V1 overview's device Ping and uptime (network devices and servers)
// as compact tiles. WAN charts: RX/TX on one axis over the snapshot's own
// rate points (real timestamps). Zero traffic and an invalid sample are
// distinct; a value that is not valid is "—", never 0.

function WanPanel({ line, screen, gateway }: { line: WanLine; screen?: boolean; gateway?: Gateway }) {
  const { t } = useTranslation();
  const en = useEnum();
  const time = useTime();
  const chart = align([line.in.points, line.out.points]);
  const rx = line.in.validity === "valid" ? line.in.bps : null;
  const tx = line.out.validity === "valid" ? line.out.bps : null;
  const cap = line.capacity.down_bps;
  const utilFrac = line.in_utilization === null && line.out_utilization === null ? null : Math.max(line.in_utilization ?? 0, line.out_utilization ?? 0);
  const util = utilFrac === null ? null : utilFrac * 100;
  const failed = line.in.validity !== "valid" && line.out.validity !== "valid";
  const zero = !failed && rx === 0 && tx === 0;
  const utilState: State = util === null ? "unknown" : util >= 85 ? "critical" : util >= 70 ? "degraded" : "normal";
  // VB-03: a line whose ISP gateway does not answer is a line fault, shown
  // on the line itself (whatever its traffic counters say).
  const probe = line.probe ?? "none";
  const probeState: State | null = probe === "none" ? null : pingState(probe);
  const cardState: State = probeState === "critical" ? "critical" : failed ? "unknown" : probeState === "degraded" && utilState === "normal" ? "degraded" : utilState;
  return (
    <Panel
      testId={`wan-${line.id}`}
      state={cardState}
      title={
        <span className="inline-flex flex-wrap items-center gap-2">
          {line.name}
          <span className="text-xs font-normal text-slate-400" data-role={line.role}>{en("role", line.role)}</span>
          {probeState ? (
            <span className={cn("inline-flex items-center gap-1 text-xs font-normal", stateText[probeState])} data-testid={`wan-${line.id}-probe`} data-probe={probe}>
              {t("proto.infra.lineProbe")}
              <StatePill state={probeState} />
            </span>
          ) : null}
        </span>
      }
      extra={
        <span className="tabular-nums" data-testid={gateway ? `gw-${gateway.id}` : undefined}>
          {t("proto.infra.gateway")} {dash(line.gateway)}
          {gateway ? ` · ${fmtMs(gateway.rtt_ms)} · ${fmtPct(gateway.loss === null ? null : gateway.loss * 100, 1)}` : ""}
        </span>
      }
    >
      <div className="grid grid-cols-[minmax(0,13rem)_minmax(0,1fr)] items-center gap-x-3 gap-y-1 max-sm:grid-cols-1">
        <div className="grid grid-cols-2 gap-x-3 gap-y-1">
          <Metric label={<span className="inline-flex items-center gap-1"><ArrowDownLeft className="h-3 w-3" aria-hidden />{t("proto.infra.rx")}</span>} value={fmtBps(rx)} testId={`wan-${line.id}-rx`} />
          <Metric label={<span className="inline-flex items-center gap-1"><ArrowUpRight className="h-3 w-3" aria-hidden />{t("proto.infra.tx")}</span>} value={fmtBps(tx)} />
          <Metric label={t("proto.infra.capacity")} value={fmtBps(cap)} sub={cap === null ? t("proto.infra.capacityUnknown") : t("proto.infra.capacityConfigured")} />
          <Metric label={t("proto.infra.utilization")} value={fmtPct(util)} state={utilState} sub={util === null ? en("reason", line.utilization_reason) : dash(line.wan_ip)} />
        </div>
        <div className="min-w-0">
          <Chart
            testId={`wan-${line.id}-chart`}
            t={chart.t}
            unit="bps"
            compact
            yAxis
            tooltip
            failed={failed}
            failedText={line.state === "unbound" ? t("proto.infra.unbound") : undefined}
            height={screen ? 110 : 92}
            series={[
              { label: t("proto.infra.rx"), color: "#38BDF8", values: chart.values[0] ?? [] },
              { label: t("proto.infra.tx"), color: "#F472B6", values: chart.values[1] ?? [] },
            ]}
          />
        </div>
      </div>
      {zero ? (
        <p className="mt-1 text-[0.6875rem] text-slate-400" data-testid={`wan-${line.id}-zero`}>
          {t("proto.infra.zeroTraffic")}
        </p>
      ) : null}
      {failed && line.in.reason ? <p className="mt-1 text-[0.6875rem] text-slate-500" data-reason={line.in.reason}>{en("reason", line.in.reason)}</p> : null}
      {time.range.mode !== "live" ? <p className="mt-1 text-[0.6875rem] text-slate-500">{t("proto.infra.liveWindowOnly")}</p> : null}
    </Panel>
  );
}

// One device as monitored: its Ping (V1 overview tiles), its SNMP
// resources and the gateways probing its address, merged (VB-15: a device
// is shown once). Tier from the Ping group (core, distribution, stage
// access, servers); devices with resources but no Ping are "other".
interface DeviceRow {
  key: string;
  id: string;
  name: string;
  address: string;
  tier: "core" | "firewall" | "distribution" | "access" | "server" | "other";
  ping?: PingResult;
  res?: DeviceResources;
  gateways: Gateway[];
}

const TIER_OF: Record<string, DeviceRow["tier"]> = { core: "core", distribution: "distribution", stage: "access", firewall_vip: "firewall", firewall_unit: "firewall", server: "server" };

function deviceRows(ping?: PingView, s?: InfraBody["snapshot"]): DeviceRow[] {
  const resources = s?.resources ?? [];
  const gws = (s?.gateways ?? []).filter((g) => g.kind !== "isp_gateway");
  const rows: DeviceRow[] = [];
  const usedRes = new Set<string>();
  const usedGw = new Set<string>();
  const targets = (ping?.targets ?? []).filter((p) => DEVICE_GROUPS.includes(p.group));
  targets.sort((a, b) => DEVICE_GROUPS.indexOf(a.group) - DEVICE_GROUPS.indexOf(b.group) || a.name.localeCompare(b.name, undefined, { numeric: true }));
  for (const p of targets) {
    const res = resources.find((r) => (p.device_id && r.device_id === p.device_id) || (p.address && r.address === p.address));
    if (res) usedRes.add(res.id);
    const g = gws.filter((x) => p.address && x.address === p.address);
    g.forEach((x) => usedGw.add(x.id));
    rows.push({ key: p.key, id: p.id, name: p.name, address: p.address, tier: TIER_OF[p.group] ?? "other", ping: p, res, gateways: g });
  }
  for (const r of resources) {
    if (usedRes.has(r.id)) continue;
    const g = gws.filter((x) => x.address === r.address);
    g.forEach((x) => usedGw.add(x.id));
    rows.push({ key: `res:${r.id}`, id: r.id, name: r.name, address: r.address, tier: "other", res: r, gateways: g });
  }
  for (const g of gws) {
    if (usedGw.has(g.id)) continue;
    rows.push({ key: `gw:${g.id}`, id: g.id, name: g.name, address: g.address, tier: g.kind === "core" ? "core" : "other", gateways: [g] });
  }
  return rows;
}

function rowState(d: DeviceRow): State {
  if (d.ping) return pingState(d.ping.state);
  const g = d.gateways[0];
  if (g) return pingState(g.state);
  return d.res ? resState(d.res.cpu_percent) : "unknown";
}

function DeviceTile({ d, detail }: { d: DeviceRow; detail?: boolean }) {
  const { t, i18n } = useTranslation();
  const state = rowState(d);
  const up = okValue(d.res?.uptime_seconds);
  const recent = up !== null && up < 3600;
  const cpu = okValue(d.res?.cpu_percent);
  const mem = okValue(d.res?.memory_used_fraction);
  const errs = okValue(d.res?.error_ports);
  const rtt = d.ping ? d.ping.rtt_ms : (d.gateways[0]?.rtt_ms ?? null);
  const loss = d.ping ? d.ping.loss : (d.gateways[0]?.loss ?? null);
  return (
    <li className={cn("min-w-0 rounded border-l-2 bg-bg-2 px-2 py-1 text-xs", state === "critical" ? "border-state-critical bg-state-critical/10" : state === "degraded" ? "border-state-degraded" : state === "normal" ? "border-transparent" : "border-state-unknown/60")} data-testid={d.ping ? `device-${d.id}` : d.res ? `core-${d.id}` : undefined} data-state={state} data-tier={d.tier}>
      <div className="flex items-center justify-between gap-2">
        <span className="truncate font-medium text-slate-100" title={d.name}>
          {d.name}
        </span>
        <StatePill state={state} />
      </div>
      <div className="flex flex-wrap items-baseline gap-x-2 tabular-nums text-[0.6875rem] text-slate-400">
        <span>{dash(d.address)}</span>
        <span className="font-semibold text-slate-200" data-testid={d.ping ? `device-${d.id}-rtt` : undefined}>
          {fmtMs(rtt)}
        </span>
        <span>{fmtPct(loss === null ? null : loss * 100, 1)}</span>
        {d.ping || d.res ? (
          <span className={cn(recent && "text-state-degraded")} data-testid={d.ping ? `device-${d.id}-uptime` : undefined} title={recent ? t("proto.infra.recentRestart") : undefined}>
            {t("proto.infra.uptime", { value: up === null ? "—" : fmtDuration(up, i18n.language) })}
          </span>
        ) : null}
      </div>
      {detail && d.res ? (
        <div className="flex flex-wrap gap-x-2 tabular-nums text-[0.6875rem] text-slate-400">
          <span>
            {t("proto.infra.cpu")} {fmtPct(cpu)}
          </span>
          <span>
            {t("proto.infra.mem")} {fmtPct(mem === null ? null : mem * 100)}
          </span>
          <span className={cn(errs ? "text-state-degraded" : undefined)}>{t("proto.infra.errorPorts", { n: errs ?? "—" })}</span>
        </div>
      ) : null}
      {d.gateways.map((g) => (
        <div key={g.id} className="tabular-nums text-[0.6875rem] text-slate-400" data-testid={`gw-${g.id}`} data-state={pingState(g.state)}>
          {t("proto.infra.gatewayProbe", { name: g.name })} · {fmtMs(g.rtt_ms)} · {fmtPct(g.loss === null ? null : g.loss * 100, 1)}
        </div>
      ))}
    </li>
  );
}

// The console's device lists: one line per device, what is wrong first; the
// rest of a device (uptime, resources, its gateway probes) opens on a click.
const RANK: Record<State, number> = { critical: 0, degraded: 1, stale: 2, unknown: 3, normal: 4, unconfigured: 5 };

function DeviceLine({ d, detail, fold }: { d: DeviceRow; detail?: boolean; fold?: boolean }) {
  const { t, i18n } = useTranslation();
  const state = rowState(d);
  // The same words as the faults above the lists.
  const word = state === "critical" ? t("proto.infra.faultDown") : state === "degraded" ? t("proto.infra.faultSlow") : null;
  const up = okValue(d.res?.uptime_seconds);
  const recent = up !== null && up < 3600;
  const cpu = okValue(d.res?.cpu_percent);
  const mem = okValue(d.res?.memory_used_fraction);
  const errs = okValue(d.res?.error_ports);
  const rtt = d.ping ? d.ping.rtt_ms : (d.gateways[0]?.rtt_ms ?? null);
  const loss = d.ping ? d.ping.loss : (d.gateways[0]?.loss ?? null);
  return (
    <li className={cn("min-w-0 border-t border-bg-3 text-xs first:border-t-0", state === "critical" && "bg-state-critical/10", fold && state === "normal" && "max-md:hidden")} data-testid={d.ping ? `device-${d.id}` : d.res ? `core-${d.id}` : undefined} data-state={state} data-tier={d.tier}>
      <details>
        <summary className="flex cursor-pointer list-none items-center gap-2 py-1.5 hover:bg-bg-2 max-md:py-2.5 [&::-webkit-details-marker]:hidden">
          <StatePill state={state} hideText={state === "normal" || !!word} />
          {word ? <span className={cn("shrink-0", stateText[state])}>{word}</span> : null}
          <span className={cn("min-w-0 flex-1 truncate", state === "critical" || state === "degraded" ? "font-semibold text-slate-50" : "text-slate-200")} title={d.name}>
            {d.name}
          </span>
          {recent ? <span className="shrink-0 text-state-degraded">{t("proto.infra.recentRestart")}</span> : null}
          <span className="shrink-0 tabular-nums text-slate-500">{dash(d.address)}</span>
          {loss ? <span className="shrink-0 tabular-nums text-slate-400">{fmtPct(loss * 100, 1)}</span> : null}
          <span className="w-16 shrink-0 text-right font-semibold tabular-nums text-slate-200" data-testid={d.ping ? `device-${d.id}-rtt` : undefined}>
            {fmtMs(rtt)}
          </span>
        </summary>
        <div className="space-y-0.5 pb-1.5 pl-4 tabular-nums text-[0.6875rem] text-slate-400">
          <div className="flex flex-wrap gap-x-3">
            <span data-testid={d.ping ? `device-${d.id}-uptime` : undefined}>{t("proto.infra.uptime", { value: up === null ? "—" : fmtDuration(up, i18n.language) })}</span>
            <span>
              {t("proto.ping.loss")} {fmtPct(loss === null ? null : loss * 100, 1)}
            </span>
            {detail && d.res ? (
              <>
                <span>
                  {t("proto.infra.cpu")} {fmtPct(cpu)}
                </span>
                <span>
                  {t("proto.infra.mem")} {fmtPct(mem === null ? null : mem * 100)}
                </span>
                <span className={cn(errs ? "text-state-degraded" : undefined)}>{t("proto.infra.errorPorts", { n: errs ?? "—" })}</span>
              </>
            ) : null}
          </div>
          {d.gateways.map((g) => (
            <div key={g.id} data-testid={`gw-${g.id}`} data-state={pingState(g.state)}>
              {t("proto.infra.gatewayProbe", { name: g.name })} · {fmtMs(g.rtt_ms)} · {fmtPct(g.loss === null ? null : g.loss * 100, 1)}
            </div>
          ))}
        </div>
      </details>
    </li>
  );
}

// fold: on a phone, only what is not normal (the page has one button for the
// rest). The fullscreen screen keeps its own tiles.
function DeviceTier({ title, rows, testId, detail, cols, empty, screen, fold }: { title: string; rows: DeviceRow[]; testId: string; detail?: boolean; cols?: string; empty?: string; screen?: boolean; fold?: boolean }) {
  const bad = rows.filter((d) => rowState(d) === "critical").length;
  const warn = rows.filter((d) => rowState(d) === "degraded").length;
  return (
    <Panel testId={testId} className={fold && rows.length && rows.every((d) => rowState(d) === "normal") ? "max-md:hidden" : undefined} title={title} state={bad ? "critical" : warn ? "degraded" : undefined} extra={rows.length ? <span className="tabular-nums">{rows.length}</span> : null}>
      {rows.length && !screen ? (
        <ul>
          {[...rows]
            .sort((a, b) => RANK[rowState(a)] - RANK[rowState(b)])
            .map((d) => (
              <DeviceLine key={d.key} d={d} detail={detail} fold={fold} />
            ))}
        </ul>
      ) : rows.length ? (
        <ul className={cn("grid gap-1", cols ?? "grid-cols-1")}>
          {rows.map((d) => (
            <DeviceTile key={d.key} d={d} detail={detail} />
          ))}
        </ul>
      ) : (
        <p className="text-xs text-slate-400">{empty}</p>
      )}
    </Panel>
  );
}

function BCList({ r, testId, kind }: { r: BCResult; testId: string; kind: "tunnel" | "vlan" }) {
  const { t } = useTranslation();
  if (r.state === "unconfigured")
    return (
      <p className="text-xs text-slate-400" data-testid={kind === "tunnel" ? "remote-ob-off" : "vlans-off"}>
        {t(kind === "tunnel" ? "proto.infra.remoteObOff" : "proto.infra.unconfiguredHint")}
      </p>
    );
  if (r.state === "error")
    return (
      <p className="text-xs text-state-critical" data-testid={`${testId}-error`}>
        {t("proto.infra.sourceError")} <span className="font-mono">{r.error}</span>
      </p>
    );
  return (
    <ul className={cn("grid gap-1", kind === "vlan" ? "grid-cols-1 md:grid-cols-3" : "grid-cols-1")}>
      {(r.items ?? []).map((it) => {
        const st = ifState(it.interface_status);
        const valid = it.traffic_validity === "valid";
        const chart = kind === "vlan" ? align([it.rx.points, it.tx.points]) : null;
        return (
          <li key={it.id} className="min-w-0 rounded bg-bg-2 px-2 py-1 text-xs" data-testid={`${kind}-${it.id}`} data-state={st}>
            <div className="flex flex-wrap items-center justify-between gap-x-2">
              <span className="truncate font-medium text-slate-100">{it.name}</span>
              <StatePill state={st} />
            </div>
            <div className="flex flex-wrap gap-x-3 tabular-nums text-slate-400">
              <span className="font-mono">{dash(it.interface)}</span>
              <span>
                {t("proto.infra.rx")} {valid ? fmtBps(it.rx.bps) : "—"}
              </span>
              <span>
                {t("proto.infra.tx")} {valid ? fmtBps(it.tx.bps) : "—"}
              </span>
              {it.remote_target ? (
                <span>
                  {it.remote_target} · {t(`status.${reachState(it.remote_reachability)}`)}
                </span>
              ) : null}
            </div>
            {chart && chart.t.length ? (
              <Chart t={chart.t} unit="bps" failed={!valid} height={72} compact series={[{ label: t("proto.infra.rx"), color: "#38BDF8", values: chart.values[0] ?? [] }, { label: t("proto.infra.tx"), color: "#F472B6", values: chart.values[1] ?? [] }]} />
            ) : null}
          </li>
        );
      })}
    </ul>
  );
}

const HIST_COLORS = ["#38BDF8", "#F472B6", "#A3E635", "#FBBF24"];

// D-F01 WAN history (V1 Infra history panel): RX and TX of up to four
// lines over the global time context. Points come from one line
// generation each; resets, discontinuities and missing samples are gaps.
function WANHistoryPanel({ ws, lines }: { ws?: string; lines: WanLine[] }) {
  const { t } = useTranslation();
  const en = useEnum();
  const time = useTime();
  const { params } = useHashRoute();
  const known = new Set(lines.map((l) => l.id));
  const raw = params.get("wanh");
  const picked = (raw === null ? lines.map((l) => l.id) : raw.split(",")).filter((id) => known.has(id)).slice(0, WAN_HISTORY_MAX_LINES);
  const q = useWANHistory(ws, picked, time.range, time.now);
  const toggle = (id: string) => {
    const next = picked.includes(id) ? picked.filter((x) => x !== id) : [...picked, id];
    setParam("wanh", next.join(",") || "none");
  };
  const r = q.data;
  const tt = r?.lines[0]?.points.map((p) => Math.floor(Date.parse(p.t) / 1000)) ?? [];
  const range: [number, number] | undefined = r ? [Date.parse(r.start) / 1000, Date.parse(r.end) / 1000] : undefined;
  const series = (dir: "in_bps" | "out_bps") => (r?.lines ?? []).map((l, i) => ({ label: l.name, color: HIST_COLORS[i] ?? "#94A3B8", values: l.points.map((p) => p[dir]) }));
  return (
    <Panel
      testId="wan-history"
      title={t("proto.infra.wanHistory")}
      state={q.error ? "critical" : r?.partial ? "degraded" : undefined}
      extra={<span>{t("proto.infra.wanHistoryNote", { max: WAN_HISTORY_MAX_LINES })}</span>}
    >
      <div className="mb-2 flex flex-wrap gap-1.5" data-testid="wan-history-lines">
        {lines.map((l) => {
          const on = picked.includes(l.id);
          return (
            <button
              key={l.id}
              type="button"
              aria-pressed={on}
              disabled={!on && picked.length >= WAN_HISTORY_MAX_LINES}
              onClick={() => toggle(l.id)}
              className={cn("rounded border px-1.5 py-0.5 text-xs", on ? "border-sky-500/70 text-slate-100" : "border-bg-3 text-slate-400", "disabled:opacity-40")}
              data-testid={`wan-history-pick-${l.id}`}
            >
              {l.name}
            </button>
          );
        })}
      </div>
      {!picked.length ? (
        <p className="text-xs text-slate-400">{t("proto.infra.wanHistoryPick")}</p>
      ) : q.error ? (
        <div data-testid="wan-history-error">
          <ErrorText error={q.error} />
        </div>
      ) : !r ? (
        <DataState status="loading" testId="wan-history-state" />
      ) : (
        <>
          <div className="grid grid-cols-1 gap-2 xl:grid-cols-2" data-testid="wan-history-charts" data-step={r.step_seconds} data-partial={r.partial ? "true" : "false"}>
            <div className="min-w-0">
              <h3 className="mb-1 text-xs text-slate-400">{t("proto.infra.rx")}</h3>
              <Chart testId="wan-history-rx" t={tt} range={range} unit="bps" height={170} series={series("in_bps")} />
            </div>
            <div className="min-w-0">
              <h3 className="mb-1 text-xs text-slate-400">{t("proto.infra.tx")}</h3>
              <Chart testId="wan-history-tx" t={tt} range={range} unit="bps" height={170} series={series("out_bps")} />
            </div>
          </div>
          <ul className="mt-2 space-y-0.5 text-[0.6875rem] text-slate-400" data-testid="wan-history-coverage">
            {r.lines.map((l, i) => {
              const gaps = Object.entries(l.gaps ?? {}).filter(([, n]) => n > 0);
              return (
                <li key={l.id} data-testid={`wan-history-line-${l.id}`} data-generations={l.generations.length} data-gaps={gaps.reduce((a, [, n]) => a + n, 0)}>
                  <span className="mr-1 inline-block h-2 w-2 rounded-full" style={{ background: HIST_COLORS[i] }} aria-hidden />
                  {t("proto.infra.wanHistoryCoverage", { name: l.name, rx: l.in_points, tx: l.out_points, total: l.points.length, gens: l.generations.length })}
                  {gaps.length ? <span className="ml-1">{t("proto.infra.wanHistoryGaps", { list: gaps.map(([k, n]) => `${t(`proto.infra.gap.${k}` as "proto.infra.gap.no_rate")} ${n}`).join(" · ") })}</span> : null}
                  {l.error ? <span className="ml-1 text-state-critical" data-error={l.error}>{en("reason", l.error)}</span> : null}
                </li>
              );
            })}
          </ul>
          <p className="mt-1 text-[0.6875rem] text-slate-500">{t("proto.infra.wanHistoryStep", { step: r.step_seconds, window: r.rate_window_seconds })}</p>
        </>
      )}
    </Panel>
  );
}

// VB-16: why the summary is not healthy, as words: every key domain that
// is not healthy with its reason, then the device anomalies (names
// resolved, raw code kept in the title).
function useReasons(v: InfraBody, rows: DeviceRow[]) {
  const { t, i18n } = useTranslation();
  const en = useEnum();
  const s = v.snapshot;
  const nameOf = (id: string) =>
    s.wan.lines?.find((l) => l.id === id)?.name ?? (s.gateways ?? []).find((g) => g.id === id)?.name ?? rows.find((d) => d.id === id)?.name ?? (s.resources ?? []).find((r) => r.id === id)?.name ?? id;
  const out: { code: string; text: string; state: State; anchor?: string }[] = [];
  for (const d of s.summary.domains ?? []) {
    if (!d.key || d.state === "healthy" || d.state === "unconfigured") continue;
    const dk = `proto.infra.domain.${d.domain}`;
    out.push({
      code: `${d.domain}:${d.state}${d.reason ? `:${d.reason}` : ""}`,
      // Without a reason code the state itself is the explanation (in words).
      text: `${i18n.exists(dk) ? t(dk as "proto.infra.domain.wan") : d.domain} · ${d.reason ? en("reason", d.reason) : t(`status.${verdictState(d.state)}` as "status.normal")}`,
      state: verdictState(d.state),
      anchor: d.domain === "wan" ? "infra-wan-lines" : d.domain === "ha" ? "infra-firewall" : d.domain === "gateway" ? "infra-core" : d.domain === "remote_ob" ? "infra-tunnels" : d.domain === "business_vlan" ? "infra-vlans" : undefined,
    });
  }
  for (const a of s.summary.device_anomalies ?? []) {
    // Only the first colon separates the code: device IDs contain colons
    // (e.g. res:core-1).
    const cut = a.indexOf(":");
    const code = cut < 0 ? a : a.slice(0, cut);
    const id = cut < 0 ? undefined : a.slice(cut + 1);
    const k = `proto.infra.anomaly.${code}`;
    out.push({ code: a, text: i18n.exists(k) ? t(k as "proto.infra.anomaly.gateway_down", { name: id ? nameOf(id) : "" }) : a, state: code.endsWith("_down") || code === "vip_unreachable" ? "critical" : "degraded" });
  }
  return out;
}

export function InfraView({ ws, screen }: { ws?: string; screen?: boolean }) {
  const { t } = useTranslation();
  const en = useEnum();
  const now = useNow();
  const live = useLive(ws);
  const iv = domainView<InfraBody>(live, "infra", now);
  const pv = domainView<PingView>(live, "ping", now);
  const { params } = useHashRoute();
  // A shared link that picks history lines opens the history.
  const [history, setHistory] = useState(() => params.has("wanh"));
  const v = iv.body;
  const rows = useMemo(() => deviceRows(pv.body, v?.snapshot), [pv.body, v?.snapshot]);
  const allReasons = useReasons(v ?? EMPTY_VIEW, rows);
  // Phone: the normal devices, folded until asked for.
  const [all, setAll] = useState(false);
  if (!v)
    return (
      <div className={cn("grid gap-2", screen ? "p-2" : "")} data-testid="view-infra">
        <DataState status={iv.status} testId="infra-state" />
      </div>
    );
  const s = v.snapshot;
  const overall = iv.status === "stale" ? "stale" : verdictState(v.state);
  const sources = Object.values(s.sources ?? {});
  const srcErr = sources.filter((x) => x.state === "error").length;
  const srcPartial = sources.filter((x) => x.state === "partial").length;
  const lines = s.wan.lines ?? [];
  const units = s.ha.units ?? [];
  // Firewall ICMP targets that are the VIP or a unit merge into those rows.
  const fwRows = rows.filter((d) => d.tier === "firewall");
  const fwKnown = new Set([s.ha.vip, ...units.map((u) => u.address)].filter(Boolean));
  const fwPing = (addr?: string | null) => (addr ? fwRows.find((d) => d.address === addr)?.ping : undefined);
  const fwExtra = fwRows.filter((d) => !fwKnown.has(d.address));
  const lossPct = (p?: { loss: number | null } | null) => (p && p.loss !== null ? p.loss * 100 : null);
  const ispGw = (s.gateways ?? []).filter((g) => g.kind === "isp_gateway");
  const tier = (x: DeviceRow["tier"][]) => rows.filter((d) => x.includes(d.tier));
  const offModules = [
    s.ha.state === "unconfigured" ? t("proto.infra.firewall") : null,
    s.remote_ob.state === "unconfigured" ? t("proto.infra.remoteOb") : null,
    s.business_vlans.state === "unconfigured" ? t("proto.infra.businessVlan") : null,
    s.wireless.state === "unconfigured" ? t("proto.infra.wireless") : null,
  ].filter(Boolean) as string[];
  // The firewall pair has its own panel, which is never folded.
  const normal = rows.filter((d) => rowState(d) === "normal" && (d.tier !== "firewall" || s.ha.state === "unconfigured")).length;
  const fold = !screen && !all;
  // The faults, large and first (console only). A line's fault is its ISP
  // gateway not answering.
  const faultRows = (st: State): Fault[] => [
    ...lines
      .filter((l) => l.probe && pingState(l.probe) === st)
      .map((l) => {
        const g = ispGw.find((x) => x.address === l.gateway);
        return { key: `wan-${l.id}`, name: l.name, address: l.gateway, pingKey: pv.body?.targets?.find((p) => p.group === "isp" && p.address === l.gateway)?.key, rtt: g?.rtt_ms ?? null, loss: g?.loss ?? null };
      }),
    ...rows
      .filter((d) => rowState(d) === st)
      .map((d) => ({ key: d.key, name: d.name, address: d.address, pingKey: d.ping?.key, rtt: d.ping ? d.ping.rtt_ms : (d.gateways[0]?.rtt_ms ?? null), loss: d.ping ? d.ping.loss : (d.gateways[0]?.loss ?? null) })),
  ];
  const down = screen ? [] : faultRows("critical");
  const slow = screen ? [] : faultRows("degraded");
  // What the banner already says is not repeated as a reason.
  // Only that: a gateway the banner does not name (its device answers Ping,
  // or its state is unknown) keeps its reason.
  const isNamed = (g?: Gateway) => {
    const st = pingState(g?.state);
    return !!g?.address && (st === "critical" ? down : st === "degraded" ? slow : []).some((f) => f.address === g.address);
  };
  const badGateways = (s.gateways ?? []).filter((g) => pingState(g.state) !== "normal");
  const reasons = allReasons.filter((r) => {
    if (r.code.startsWith("gateway_down:")) return !isNamed(badGateways.find((g) => `gateway_down:${g.id}` === r.code));
    if (r.code.startsWith("isp_gateway_down:")) return !down.some((f) => f.key === `wan-${r.code.slice("isp_gateway_down:".length)}`);
    return !(/^gateway:(degraded|down)/.test(r.code) && badGateways.length && badGateways.every(isNamed));
  });
  const lineCols = lines.length <= 1 ? "grid-cols-1" : lines.length === 2 ? "grid-cols-1 lg:grid-cols-2" : lines.length === 3 ? "grid-cols-1 lg:grid-cols-3" : "grid-cols-1 lg:grid-cols-2 2xl:grid-cols-4";
  return (
    <div className={cn("grid gap-2", screen ? "p-2" : "")} data-testid="view-infra" data-status={iv.status}>
      {!screen ? <FaultBanner ws={ws} down={down} slow={slow} /> : null}
      <section className="grid gap-1 rounded-md border border-bg-3 bg-bg-1 px-3 py-1.5" data-testid="infra-summary">
        <div className="flex flex-wrap items-center gap-x-6 gap-y-1">
          <Metric label={t("proto.infra.infraHealth")} value={<StatePill state={overall} testId="infra-health" />} sub={t(`proto.infra.confidence.${v.monitoring_confidence}` as "proto.infra.confidence.complete")} />
          <Metric label={t("proto.infra.devicesNormal")} value={s.summary.infra_up} state="normal" testId="infra-up" />
          <Metric label={t("proto.infra.devicesCritical")} value={s.summary.infra_down} state={s.summary.infra_down ? "critical" : undefined} testId="infra-down" />
          <Metric label={t("proto.infra.devicesUnknown")} value={s.summary.infra_unknown} state={s.summary.infra_unknown ? "unknown" : undefined} testId="infra-unknown" />
          <Metric label={t("proto.infra.ispOnline")} value={`${s.summary.isp_online}/${s.summary.isp_total}`} />
          <Metric
            label={t("proto.infra.sources")}
            value={srcErr ? t("proto.infra.sourceDisconnected") : srcPartial ? t("proto.infra.sourcePartial") : t("proto.infra.sourcesOk")}
            state={srcErr ? "critical" : srcPartial ? "degraded" : "normal"}
            testId="infra-sources"
          />
          <div className="ml-auto flex items-center gap-2 text-[0.6875rem] text-slate-500">
            {v.addresses_redacted ? <span data-testid="infra-redacted">{t("proto.infra.redacted")}</span> : null}
            <span>{t("proto.infra.playersSeparate")}</span>
          </div>
        </div>
        {reasons.length ? (
          <ul className="flex flex-wrap gap-1 text-xs" data-testid="infra-reasons" aria-label={t("proto.infra.reasons")}>
            {reasons.slice(0, 12).map((r) => (
              <li key={r.code}>
                <a
                  href={r.anchor ? `#infra-anchor-${r.anchor}` : undefined}
                  onClick={(e) => {
                    if (!r.anchor) return;
                    e.preventDefault();
                    document.querySelector(`[data-testid=${r.anchor}]`)?.scrollIntoView({ block: "center" });
                  }}
                  className={cn("inline-flex items-center gap-1 rounded border px-1.5 py-0.5", r.state === "critical" ? "border-state-critical/60 text-state-critical" : r.state === "degraded" ? "border-state-degraded/60 text-state-degraded" : "border-bg-3 text-slate-300")}
                  title={r.code}
                  data-code={r.code}
                >
                  {r.text}
                </a>
              </li>
            ))}
            {reasons.length > 12 ? <li className="px-1 text-slate-500">{`+${reasons.length - 12}`}</li> : null}
          </ul>
        ) : null}
      </section>

      {lines.length ? (
        <section className="grid gap-1" data-testid="infra-wan-lines">
          <div className={cn("grid gap-2", lineCols)}>
            {lines.map((l) => (
              <WanPanel key={l.id} line={l} screen={screen} gateway={ispGw.find((g) => g.address === l.gateway)} />
            ))}
          </div>
          {!screen ? (
            <button
              type="button"
              className="justify-self-start rounded border border-bg-3 px-2 py-0.5 text-xs text-slate-300 hover:bg-bg-2"
              aria-expanded={history}
              onClick={() => setHistory((x) => !x)}
              data-testid="wan-history-toggle"
            >
              {history ? t("proto.infra.hideHistory") : t("proto.infra.showHistory")}
            </button>
          ) : null}
        </section>
      ) : (
        <Panel testId="infra-wan" title={t("proto.infra.wan")} state="unconfigured">
          <p className="text-xs text-slate-400">{s.wan.error ? <span className="font-mono">{s.wan.error}</span> : t("proto.infra.noLines")}</p>
        </Panel>
      )}

      {!screen && lines.length && history ? <WANHistoryPanel ws={ws} lines={lines} /> : null}

      {!pv.body ? <DataState status="unavailable" testId="device-ping-state" /> : null}
      {!screen && normal ? (
        <button type="button" className="rounded border border-bg-3 py-2.5 text-sm text-slate-300 md:hidden" aria-expanded={all} onClick={() => setAll((x) => !x)} data-testid="infra-show-normal">
          {t(all ? "proto.infra.foldNormal" : "proto.infra.showNormal", { n: normal })}
        </button>
      ) : null}
      {/* J: device sections pack as columns (masonry), so a tall section
          never leaves the neighbouring columns empty below a short one. */}
      <div className="columns-1 gap-2 md:columns-2 xl:columns-3 [&>*]:mb-2 [&>*]:break-inside-avoid" data-testid="infra-devices">
        {s.ha.state !== "unconfigured" ? (
          <Panel testId="infra-firewall" title={t("proto.infra.firewall")} extra={s.ha.mode ? <span data-mode={s.ha.mode}>{en("haMode", s.ha.mode)}</span> : null} state={reachState(s.ha.vip_reachability.state) === "critical" ? "critical" : undefined}>
            <div className="mb-1 flex items-center justify-between gap-2 text-xs">
              <span className="text-slate-400">{t("proto.infra.vip")}</span>
              <span className="tabular-nums text-slate-200">
                {dash(s.ha.vip)}
                {fwPing(s.ha.vip) ? <span className="ml-2 text-slate-400">{`${fmtMs(fwPing(s.ha.vip)?.rtt_ms ?? null)} · ${fmtPct(lossPct(fwPing(s.ha.vip)), 1)}`}</span> : null}
              </span>
              <StatePill state={reachState(s.ha.vip_reachability.state)} testId="fw-vip-state" />
            </div>
            <p className="mb-1 text-[0.6875rem] text-slate-400" data-testid="fw-redundancy">
              {en("haStatus", s.ha.status)} · {en("redundancy", s.ha.redundancy)}
              {s.ha.role_switched ? ` · ${t("proto.infra.roleSwitched")}` : ""}
            </p>
            <ul className="space-y-1">
              {units.map((u) => (
                <li key={u.name} className="flex flex-wrap items-center justify-between gap-2 rounded bg-bg-2 px-2 py-1 text-xs" data-testid={`fw-unit-${u.name}`}>
                  <span className="font-medium text-slate-100">{u.name}</span>
                  <span className="text-slate-400" data-role={u.role}>{en("role", u.role)}</span>
                  <span className="tabular-nums text-slate-400">{dash(u.address)}</span>
                  {/* The unit's own ICMP target is shown here, not as a second tile (VB-15). */}
                  <span className="tabular-nums text-slate-300" data-testid={`fw-unit-${u.name}-rtt`}>
                    {fwPing(u.address) ? `${fmtMs(fwPing(u.address)?.rtt_ms ?? null)} · ${fmtPct(lossPct(fwPing(u.address)), 1)}` : "—"}
                  </span>
                  <StatePill state={reachState(u.reachability.state)} testId={`fw-unit-${u.name}-reach`} />
                </li>
              ))}
            </ul>
            {fwExtra.length ? (
              <ul className="mt-1 grid gap-1">
                {fwExtra.map((d) => (
                  <DeviceTile key={d.key} d={d} />
                ))}
              </ul>
            ) : null}
          </Panel>
        ) : tier(["firewall"]).length ? (
          <DeviceTier title={t("proto.infra.firewall")} rows={tier(["firewall"])} testId="infra-firewall" screen={screen} fold={fold} />
        ) : null}
        <DeviceTier title={t("proto.infra.tier.core")} rows={tier(["core"])} testId="infra-core" detail empty={t("proto.infra.noResources")} screen={screen} fold={fold} />
        <DeviceTier title={t("proto.infra.tier.access")} rows={tier(["distribution", "access"])} testId="infra-access" empty={t("proto.infra.noDevicePing")} cols="grid-cols-1 sm:grid-cols-2" screen={screen} fold={fold} />
        {tier(["server", "other"]).length ? <DeviceTier title={t("proto.infra.tier.other")} rows={tier(["server", "other"])} testId="infra-other" detail cols="grid-cols-1 sm:grid-cols-2" screen={screen} fold={fold} /> : null}
        {s.remote_ob.state !== "unconfigured" ? (
          <Panel testId="infra-tunnels" title={t("proto.infra.remoteOb")} extra={<span>{t("proto.infra.tunnelNote")}</span>}>
            <BCList r={s.remote_ob} testId="infra-tunnels" kind="tunnel" />
          </Panel>
        ) : null}
        {s.wireless.state !== "unconfigured" ? (
          <Panel testId="infra-wireless" title={<span className="inline-flex items-center gap-1"><Wifi className="h-3.5 w-3.5" aria-hidden />{t("proto.infra.wireless")}</span>}>
            <div className="space-y-1 text-xs text-slate-300">
              <p data-testid="wireless-icmp">{t("proto.infra.apIcmp", s.wireless.icmp)}</p>
              <p className="text-slate-400">{t("proto.infra.apsReported", { n: s.wireless.controller.aps_reported, scrape: s.wireless.controller.scrape })}</p>
              {(s.wireless.anomalies ?? []).slice(0, 8).map((a) => (
                <p key={a} className="font-mono text-[0.6875rem] text-state-degraded">
                  {a}
                </p>
              ))}
            </div>
            {!screen ? <ExternalLinksRow ws={ws} /> : null}
          </Panel>
        ) : null}
      </div>

      {s.business_vlans.state !== "unconfigured" ? (
        <Panel testId="infra-vlans" title={t("proto.infra.businessVlan")} extra={<span>{t("proto.infra.sviNote")}</span>}>
          <BCList r={s.business_vlans} testId="infra-vlans" kind="vlan" />
        </Panel>
      ) : null}

      {offModules.length ? (
        <p className="flex flex-wrap items-center gap-x-2 rounded-md border border-dashed border-bg-3 px-3 py-1 text-xs text-slate-400" data-testid="infra-unconfigured">
          <span>{t("proto.infra.notConfigured", { list: offModules.join(" · ") })}</span>
          {s.remote_ob.state === "unconfigured" ? <span className="sr-only" data-testid="remote-ob-off">{t("proto.infra.remoteObOff")}</span> : null}
          {s.business_vlans.state === "unconfigured" ? <span className="sr-only" data-testid="vlans-off">{t("proto.infra.unconfiguredHint")}</span> : null}
          {!screen ? (
            <a className="text-sky-400 hover:underline" href="#/admin?tab=config">
              {t("live.goConfig")}
            </a>
          ) : null}
          {!screen && s.wireless.state === "unconfigured" ? <ExternalLinksRow ws={ws} /> : null}
        </p>
      ) : null}
    </div>
  );
}

const EMPTY_VIEW = { snapshot: { summary: { domains: [], device_anomalies: [] }, wan: { lines: [] }, gateways: [], resources: [] } } as unknown as InfraBody;
