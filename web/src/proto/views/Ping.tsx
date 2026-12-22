import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { liveSelection } from "@/lib/select";
import { cn } from "@/lib/utils";
import { flatten, useHistory, useHistoryMany, windowOf, MAX_TARGETS, type Flat, type HistorySeries } from "@/live/history";
import { dash, pingState, type PingResult, type PingView as PingBody } from "@/live/infra";
import { domainView, useLive, useNow } from "@/live/live";
import { Chart } from "../Chart";
import { fmtDateTime, fmtMs, fmtPct } from "../format";
import { setParam, useHashRoute, useTime } from "../time";
import { Panel, StatePill } from "../ui";
import { DataState } from "./Bigscreen";
import { pingCSVHref } from "@/live/wanHistory";
import type { TopoPublished } from "@/live/topology";

// D2 Ping on the real ping domain and Ping history: V1 fixed groups and
// the V1 responsive wall (5 / 4 / 3 / 2 / 1 columns), current reading per
// target with its RTT + loss history (real timestamps, LIVE / HISTORY from
// the global time context), multi-target compare (at most 4, V1
// maxCompared and the server bound), Custom Ping DNS generations. Missing,
// lost, unknown and a true zero are distinct readings.

export const MAX_COMPARE = MAX_TARGETS;
const COLORS = ["#38BDF8", "#F472B6", "#A3E635", "#FBBF24"];

// V1 group order and their label keys; players belong to the tournament.
const GROUPS: [string, string][] = [
  ["core", "Core"],
  ["firewall_vip", "FW"],
  ["firewall_unit", "FWUnit"],
  ["isp", "ISP"],
  ["stage", "Stage"],
  ["distribution", "Dist"],
  ["access", "Access"],
  ["server", "Server"],
  ["ap_icmp", "AP"],
  ["custom", "Custom"],
];
const label = (g: string) => GROUPS.find(([c]) => c === g)?.[1] ?? "Custom";

export type Reading = "ok" | "lost" | "missing" | "unknown";

// VB-13: the V1 job infra-dist-ping probes distribution and access
// switches alike. Its targets are shown as access switches when their
// device's own role (identity, from the topology domain) says so; the
// Ping contract (jobs, groups, series) is unchanged.
export function displayGroup(p: PingResult, roles: Map<string, string>): string {
  if (p.group === "distribution" && p.device_id) {
    const r = roles.get(p.device_id);
    if (r === "access" || r === "stage") return "access";
  }
  return p.group;
}

// Columns of the V1 wall at the current width (the .ping-wall breakpoints).
function useWallCols(): number {
  const of = () => {
    const w = window.innerWidth;
    return w >= 1600 ? 5 : w >= 1051 ? 4 : w >= 721 ? 3 : w >= 481 ? 2 : 1;
  };
  const [cols, setCols] = useState(of);
  useEffect(() => {
    const on = () => setCols(of());
    window.addEventListener("resize", on);
    return () => window.removeEventListener("resize", on);
  }, []);
  return cols;
}

function reading(p: PingResult): Reading {
  if (p.state === "unknown") return "unknown";
  if (p.state === "stale" || p.state === "expired" || !p.sample_at) return "missing";
  if (p.state === "down") return "lost";
  return "ok";
}

export function flatStats(f: Flat) {
  const r = f.rtt.filter((x): x is number => x !== null);
  const l = f.loss.filter((x): x is number => x !== null);
  const sorted = [...r].sort((a, b) => a - b);
  return {
    avg: r.length ? r.reduce((a, b) => a + b, 0) / r.length : null,
    p95: sorted.length ? (sorted[Math.min(sorted.length - 1, Math.floor(sorted.length * 0.95))] ?? null) : null,
    max: sorted.length ? (sorted[sorted.length - 1] ?? null) : null,
    // loss over answered or lost probes; no probes → no value (not 0%).
    loss: l.length ? (l.reduce((a, b) => a + b, 0) / l.length) * 100 : null,
    samples: l.length,
    missing: f.loss.length - l.length,
  };
}

function Card({ p, hist, range, selected, onToggle, disabled }: { p: PingResult; hist?: HistorySeries; range?: [number, number]; selected: boolean; onToggle: () => void; disabled: boolean }) {
  const { t } = useTranslation();
  const r = reading(p);
  const state = pingState(p.state);
  const f = useMemo(() => flatten(hist), [hist]);
  return (
    <button
      type="button"
      onClick={onToggle}
      disabled={disabled && !selected}
      aria-pressed={selected}
      className={cn(
        "min-w-0 rounded-md border bg-bg-1 p-2 text-left transition-colors hover:bg-bg-2 disabled:cursor-not-allowed disabled:opacity-60",
        selected ? "border-sky-400/80 ring-1 ring-sky-400/50" : state === "critical" ? "border-state-critical/70" : state === "degraded" ? "border-state-degraded/60" : "border-bg-3",
      )}
      data-testid={`ping-card-${p.id}`}
      data-reading={r}
      data-state={state}
      data-history-points={f.t.length}
    >
      <div className="flex items-start justify-between gap-1">
        <div className="min-w-0">
          <div className="truncate text-[0.8125rem] font-semibold text-slate-100">{p.name}</div>
          <div className="truncate text-[0.6875rem] tabular-nums text-slate-500">{dash(p.address)}</div>
        </div>
        <StatePill state={state} device hideText />
      </div>
      <div className="mt-1 flex flex-wrap items-baseline gap-x-3 text-xs tabular-nums">
        <span className="text-base font-semibold text-slate-100" data-testid={`ping-card-${p.id}-rtt`}>
          {r === "ok" ? fmtMs(p.rtt_ms) : t(`proto.ping.reading.${r}`)}
        </span>
        <span className="text-slate-400">
          {t("proto.ping.loss")} {fmtPct(p.loss === null ? null : p.loss * 100, 1)}
        </span>
      </div>
      <Chart
        t={f.t}
        range={range}
        unit="ms"
        compact
        yAxis
        height={58}
        series={[
          { label: t("proto.ping.rtt"), color: "#38BDF8", values: f.rtt },
          { label: t("proto.ping.loss"), color: "#EF4444", values: f.loss.map((x) => (x !== null && x > 0 ? x : null)), bars: true },
        ]}
      />
    </button>
  );
}

function TableRow({ p, g, hist, range, selected, onToggle, disabled }: { p: PingResult; g: string; hist?: HistorySeries; range?: [number, number]; selected: boolean; onToggle: () => void; disabled: boolean }) {
  const { t } = useTranslation();
  const r = reading(p);
  const state = pingState(p.state);
  const f = useMemo(() => flatten(hist), [hist]);
  return (
    <tr className={cn("border-t border-bg-3", state === "critical" ? "bg-state-critical/10" : state === "degraded" ? "bg-state-degraded/5" : "")} data-testid={`ping-row-${p.id}`} data-state={state} data-reading={r}>
      <td className="py-0.5 pl-1">
        <input type="checkbox" checked={selected} disabled={disabled && !selected} onChange={onToggle} aria-label={t("proto.ping.compare")} data-testid={`ping-row-${p.id}-select`} />
      </td>
      <td className="whitespace-nowrap text-slate-400">{t(`proto.ping.group.${label(g)}` as "proto.ping.group.Core")}</td>
      <td className="max-w-[16rem] truncate font-medium text-slate-100" title={p.name}>
        {p.name}
      </td>
      <td className="whitespace-nowrap tabular-nums text-slate-400">{dash(p.address)}</td>
      <td>
        <StatePill state={state} device />
      </td>
      <td className="whitespace-nowrap text-right font-semibold tabular-nums text-slate-100">{r === "ok" ? fmtMs(p.rtt_ms) : t(`proto.ping.reading.${r}`)}</td>
      <td className="whitespace-nowrap text-right tabular-nums text-slate-400">{fmtPct(p.loss === null ? null : p.loss * 100, 1)}</td>
      <td className="w-[38%] min-w-[12rem] py-0.5 pr-1">
        <Chart
          t={f.t}
          range={range}
          unit="ms"
          compact
          height={30}
          series={[
            { label: t("proto.ping.rtt"), color: "#38BDF8", values: f.rtt },
            { label: t("proto.ping.loss"), color: "#EF4444", values: f.loss.map((x) => (x !== null && x > 0 ? x : null)), bars: true },
          ]}
        />
      </td>
    </tr>
  );
}

function Compare({ ws, targets }: { ws?: string; targets: PingResult[] }) {
  const { t } = useTranslation();
  const time = useTime();
  const keys = targets.map((p) => p.key);
  const hist = useHistory(ws, keys, time.from, time.to, time.range.mode === "live");
  const all = useMemo(() => targets.map((p) => ({ p, f: flatten(hist.data?.series.find((s) => s.key === p.key)) })), [targets, hist.data]);
  if (!targets.length) {
    return (
      <Panel title={t("proto.ping.compare")} testId="ping-compare">
        <p className="text-xs text-slate-400">{t("proto.ping.compareHint", { max: MAX_COMPARE })}</p>
      </Panel>
    );
  }
  // One time axis: the union of every target's real timestamps.
  const tt = [...new Set(all.flatMap(({ f }) => f.t))].sort((a, b) => a - b);
  const on = (f: Flat, v: (number | null)[]) => {
    const m = new Map(f.t.map((x, i) => [x, v[i] ?? null]));
    return tt.map((x) => m.get(x) ?? null);
  };
  return (
    <Panel
      testId="ping-compare"
      title={t("proto.ping.compare")}
      extra={
        <>
          <span>{t(time.range.mode === "live" ? "proto.ping.modeLive" : "proto.ping.modeHistory")}</span>
          {ws ? (
            <a className="rounded border border-bg-3 px-1.5 py-0.5 text-slate-300" href={pingCSVHref(ws, keys, time.range, time.now)} download data-testid="ping-export-csv">
              {t("proto.ping.exportCsv")}
            </a>
          ) : null}
          <button type="button" className="rounded border border-bg-3 px-1.5 py-0.5 text-slate-300" onClick={() => setParam("sel", undefined)} data-testid="ping-compare-clear">
            {t("proto.ping.clear")}
          </button>
        </>
      }
    >
      {!hist.data ? (
        <DataState status={hist.isLoading ? "loading" : hist.error ? "error" : "loading"} testId="ping-compare-state" />
      ) : (
        <>
          <div className="grid grid-cols-1 gap-2 xl:grid-cols-2">
            <div className="min-w-0">
              <h3 className="mb-1 text-xs text-slate-400">{t("proto.ping.rttTrend")}</h3>
              <Chart testId="ping-compare-rtt" t={tt} range={windowOf(hist.data)} unit="ms" height={190} series={all.map(({ p, f }, i) => ({ label: p.name, color: COLORS[i] ?? "#94A3B8", values: on(f, f.rtt) }))} />
            </div>
            <div className="min-w-0">
              <h3 className="mb-1 text-xs text-slate-400">{t("proto.ping.lossPulses")}</h3>
              <Chart
                testId="ping-compare-loss"
                t={tt}
                range={windowOf(hist.data)}
                unit="ratio"
                height={190}
                series={all.map(({ p, f }, i) => ({ label: `${p.name} ${t("proto.ping.loss")}`, color: COLORS[i] ?? "#94A3B8", values: on(f, f.loss), bars: true }))}
              />
            </div>
          </div>
          <div className="relative mt-2 overflow-x-auto">
            <table className="w-full min-w-[560px] text-xs tabular-nums" data-testid="ping-stats">
              <thead className="text-slate-400">
                <tr>
                  <th className="py-1 text-left font-normal">{t("proto.ping.target")}</th>
                  <th className="text-right font-normal">{t("proto.ping.avg")}</th>
                  <th className="text-right font-normal">{t("proto.ping.p95")}</th>
                  <th className="text-right font-normal">{t("proto.ping.max")}</th>
                  <th className="text-right font-normal">{t("proto.ping.loss")}</th>
                  <th className="text-right font-normal">{t("proto.ping.samples")}</th>
                  <th className="text-right font-normal">{t("proto.ping.missing")}</th>
                </tr>
              </thead>
              <tbody>
                {all.map(({ p, f }, i) => {
                  const st = flatStats(f);
                  return (
                    <tr key={p.key} className="border-t border-bg-3">
                      <td className="py-1">
                        <span className="mr-1 inline-block h-2 w-2 rounded-full" style={{ background: COLORS[i] }} aria-hidden />
                        {p.name}
                      </td>
                      <td className="text-right">{fmtMs(st.avg)}</td>
                      <td className="text-right">{fmtMs(st.p95)}</td>
                      <td className="text-right">{fmtMs(st.max)}</td>
                      <td className="text-right">{fmtPct(st.loss, 2)}</td>
                      <td className="text-right">{st.samples}</td>
                      <td className="text-right">{st.missing}</td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </>
      )}
    </Panel>
  );
}

interface CustomRow {
  id: string;
  name: string;
  group: string;
  kind: string;
  address: string;
  dns_status?: string;
  dns_error?: string;
  resolved_ips?: string[];
  probe_ip?: string;
  generation?: number;
  activated_at?: string | null;
  expires_at?: string | null;
}

function CustomDns({ rows, enabled }: { rows: CustomRow[]; enabled: boolean }) {
  const { t, i18n } = useTranslation();
  const at = (s?: string | null) => (s ? fmtDateTime(Date.parse(s) / 1000, i18n.language) : "—");
  // Known DNS status and error codes read as words; an unknown code stays as is.
  const code = (group: "dnsStatus" | "dnsError", c: string) =>
    i18n.exists(`proto.ping.${group}.${c}`) ? t(`proto.ping.${group}.${c}` as "proto.ping.dnsStatus.DNS_OK") : c;
  return (
    <Panel title={t("proto.ping.custom")} testId="ping-custom" extra={<span>{t("proto.ping.customNote")}</span>} state={enabled ? undefined : "unconfigured"}>
      {!enabled || !rows.length ? (
        <p className="text-xs text-slate-400" data-testid="ping-custom-empty">
          {t(enabled ? "proto.ping.customNone" : "proto.ping.customOff")}
        </p>
      ) : (
        <ul className="space-y-2">
          {rows.map((c) => (
            <li key={c.id} className="rounded bg-bg-2 p-2 text-xs" data-testid={`custom-${c.id}`}>
              <div className="flex flex-wrap items-center gap-2">
                <span className="font-medium text-slate-100">{c.name}</span>
                <span className="text-slate-400">{c.group}</span>
                <span className="tabular-nums text-slate-400">{dash(c.address)}</span>
                {c.dns_status ? <span className="text-[0.6875rem] text-slate-500" data-testid="dns-status">{code("dnsStatus", c.dns_status)}</span> : null}
              </div>
              {c.kind === "dns" ? (
                <table className="mt-1 w-full tabular-nums" data-testid="dns-generations">
                  <thead className="text-slate-500">
                    <tr>
                      <th className="text-left font-normal">{t("proto.ping.generation")}</th>
                      <th className="text-left font-normal">{t("proto.ping.resolved")}</th>
                      <th className="text-left font-normal">{t("proto.ping.since")}</th>
                      <th className="text-left font-normal">{t("proto.ping.until")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    <tr className="text-slate-100">
                      <td>{c.generation ? `#${c.generation}` : "—"}</td>
                      <td>{dash(c.probe_ip ?? c.resolved_ips?.join(", "))}</td>
                      <td>{at(c.activated_at)}</td>
                      <td>{c.expires_at ? at(c.expires_at) : t("proto.ping.current")}</td>
                    </tr>
                  </tbody>
                </table>
              ) : null}
              {c.dns_error ? <p className="mt-1 text-[0.6875rem] text-state-degraded" data-testid="dns-error">{code("dnsError", c.dns_error)}</p> : null}
            </li>
          ))}
        </ul>
      )}
      <p className="mt-2 text-[0.6875rem] text-slate-500">{t("proto.ping.generationNote")}</p>
    </Panel>
  );
}

export function PingView({ ws, screen }: { ws?: string; screen?: boolean }) {
  const { t } = useTranslation();
  const now = useNow();
  const time = useTime();
  const live = useLive(ws);
  const view = domainView<PingBody & { custom?: CustomRow[] | null }>(live, "ping", now);
  const topo = domainView<TopoPublished>(live, "topology", now);
  const roles = useMemo(() => new Map((topo.body?.nodes ?? []).map((n) => [n.id, n.role])), [topo.body]);
  const { params } = useHashRoute();
  const group = params.get("group") ?? "";
  const asTable = !screen && params.get("view") === "table";
  const cols = useWallCols();
  const targets = (view.body?.targets ?? []).filter((p) => p.group !== "player");
  const gOf = (p: PingResult) => displayGroup(p, roles);
  // UX-14: keys of targets that no longer exist neither count nor block.
  const { selected, dropped } = liveSelection(params.get("sel"), targets.map((p) => p.key), MAX_COMPARE);
  const groups = GROUPS.map(([g]) => g).filter((g) => targets.some((p) => gOf(p) === g));
  const visible = targets.filter((p) => !group || gOf(p) === group);
  const hist = useHistoryMany(ws, visible.map((p) => p.key), time.from, time.to, time.range.mode === "live");
  const toggle = (key: string) => {
    const next = selected.includes(key) ? selected.filter((x) => x !== key) : [...selected, key].slice(0, MAX_COMPARE);
    setParam("sel", next.join(","));
  };
  if (!view.body)
    return (
      <div className={cn("grid gap-2", screen ? "p-2" : "")} data-testid="view-ping">
        <DataState status={view.status} testId="ping-state" />
      </div>
    );
  const shown = group ? [group] : groups;
  const bad = visible.filter((p) => pingState(p.state) === "critical").length;
  const warn = visible.filter((p) => pingState(p.state) === "degraded").length;
  return (
    <div className={cn("grid gap-2", screen ? "p-2" : "")} data-testid="view-ping" data-status={view.status} data-layout={asTable ? "table" : "cards"}>
      {!screen ? (
        <div className="flex flex-wrap items-center gap-1">
          <div className="flex flex-wrap items-center gap-1" role="tablist" aria-label={t("proto.ping.groups")}>
            {["", ...groups].map((g) => (
              <button
                key={g || "all"}
                type="button"
                role="tab"
                aria-selected={group === g}
                className={cn("h-7 rounded px-2 text-xs", group === g ? "bg-bg-3 text-slate-100" : "text-slate-400 hover:bg-bg-2")}
                onClick={() => setParam("group", g || undefined)}
                data-testid={`ping-group-${g ? label(g) : "all"}`}
              >
                {g ? t(`proto.ping.group.${label(g)}` as "proto.ping.group.Core") : t("proto.ping.all")}
                <span className="ml-1 tabular-nums text-slate-500">{(g ? targets.filter((p) => gOf(p) === g) : targets).length}</span>
              </button>
            ))}
          </div>
          <span className="ml-2 text-xs tabular-nums" data-testid="ping-anomalies">
            {bad ? <span className="mr-2 text-state-critical">{t("proto.ping.countDown", { n: bad })}</span> : null}
            {warn ? <span className="text-state-degraded">{t("proto.ping.countWarn", { n: warn })}</span> : null}
          </span>
          {view.status === "stale" ? <StatePill state="stale" /> : null}
          <div className="ml-auto flex items-center rounded border border-bg-3 p-0.5" role="group" aria-label={t("proto.ping.layout")}>
            {(["cards", "table"] as const).map((m) => (
              <button
                key={m}
                type="button"
                aria-pressed={asTable === (m === "table")}
                className={cn("h-6 rounded px-2 text-xs", asTable === (m === "table") ? "bg-bg-3 text-slate-100" : "text-slate-400 hover:text-slate-200")}
                onClick={() => setParam("view", m === "table" ? "table" : undefined)}
                data-testid={`ping-view-${m}`}
              >
                {t(`proto.ping.view.${m}` as "proto.ping.view.cards")}
              </button>
            ))}
          </div>
        </div>
      ) : null}
      {targets.length === 0 ? (
        <p className="text-xs text-slate-400" data-testid="ping-empty">
          {t("proto.ping.noTargets")}
        </p>
      ) : null}
      {hist.failed ? (
        <p className="text-[0.6875rem] text-slate-500" data-testid="ping-history-unavailable">
          {t("proto.ping.historyUnavailable")}
        </p>
      ) : null}
      {!screen && dropped > 0 ? (
        <p className="flex flex-wrap items-center gap-2 text-[0.6875rem] text-slate-400" data-testid="ping-sel-dropped">
          {t("proto.ping.selDropped", { n: dropped })}
          <button type="button" className="rounded border border-bg-3 px-1.5 py-0.5 text-slate-300 hover:bg-bg-2" onClick={() => setParam("sel", selected.join(",") || undefined)} data-testid="ping-sel-clean">
            {t("proto.ping.selClean")}
          </button>
        </p>
      ) : null}
      {asTable ? (
        <div className="overflow-x-auto rounded-md border border-bg-3 bg-bg-1">
          <table className="w-full min-w-[760px] text-xs" data-testid="ping-table">
            <thead className="text-slate-400">
              <tr>
                <th className="w-6" />
                <th className="py-1 text-left font-normal">{t("proto.ping.groupCol")}</th>
                <th className="text-left font-normal">{t("proto.ping.target")}</th>
                <th className="text-left font-normal">{t("proto.ping.address")}</th>
                <th className="text-left font-normal">{t("proto.ping.state")}</th>
                <th className="text-right font-normal">{t("proto.ping.rtt")}</th>
                <th className="text-right font-normal">{t("proto.ping.loss")}</th>
                <th className="pl-2 text-left font-normal">{t("proto.ping.rttTrend")}</th>
              </tr>
            </thead>
            <tbody>
              {shown.flatMap((g) =>
                visible
                  .filter((p) => gOf(p) === g)
                  .map((p) => (
                    <TableRow key={p.key} p={p} g={g} hist={hist.byKey.get(p.key)} range={hist.window} selected={selected.includes(p.key)} disabled={selected.length >= MAX_COMPARE} onToggle={() => toggle(p.key)} />
                  )),
              )}
            </tbody>
          </table>
        </div>
      ) : (
        // UI-R2 (O7): groups share the wall's rows; a small group takes the
        // columns it needs, never a whole row.
        <div className="ping-wall grid gap-x-2 gap-y-1.5" style={{ gridAutoFlow: "row dense" }}>
          {shown.map((g) => {
            const items = visible.filter((p) => gOf(p) === g);
            const span = Math.max(1, Math.min(items.length, cols));
            return (
              <section key={g} className="min-w-0" style={{ gridColumn: `span ${span} / span ${span}` }} aria-label={t(`proto.ping.group.${label(g)}` as "proto.ping.group.Core")} data-testid={`ping-section-${label(g)}`}>
                <h2 className="mb-0.5 truncate text-xs font-semibold text-slate-400">
                  {t(`proto.ping.group.${label(g)}` as "proto.ping.group.Core")}
                  <span className="ml-1 font-normal tabular-nums text-slate-500">{items.length}</span>
                </h2>
                <div className="grid gap-2" style={{ gridTemplateColumns: `repeat(${span}, minmax(0, 1fr))` }}>
                  {items.map((p) => (
                    <Card key={p.key} p={p} hist={hist.byKey.get(p.key)} range={hist.window} selected={selected.includes(p.key)} disabled={selected.length >= MAX_COMPARE} onToggle={() => toggle(p.key)} />
                  ))}
                </div>
              </section>
            );
          })}
        </div>
      )}
      {!screen ? (
        <div className="grid grid-cols-1 gap-2 2xl:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]">
          <Compare ws={ws} targets={selected.map((k) => targets.find((p) => p.key === k)).filter((p): p is PingResult => !!p)} />
          <CustomDns rows={view.body.custom ?? []} enabled={view.body.custom_enabled} />
        </div>
      ) : null}
    </div>
  );
}
