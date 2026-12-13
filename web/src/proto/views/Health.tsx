import { useTranslation } from "react-i18next";
import { domainView, useLive, useNow } from "@/live/live";
import type { State } from "@/live/state";
import { fmtBytes, fmtDuration, fmtMs, fmtPct, fmtTime } from "../format";
import { cn } from "@/lib/utils";
import { Panel, StatePill, stateText } from "../ui";
import { DataState } from "./Bigscreen";

// D5 System Health on the real system_health domain (B3-9): every value
// is read from the process; a metric V2 does not measure is "N/A" with
// its reason, never filled in. Latency kinds stay separate (never summed).

interface Latency {
  source_lag_ms: number | null;
  compute_ms: number | null;
  publication_age_ms: number | null;
  expired: boolean;
  available: boolean;
}

interface RouteStats {
  requests: number;
  p95_ms: number | null;
}

export interface HealthBody {
  computed_at: string;
  domains: Record<string, Latency>;
  delivery?: { open: number; last_delivery_ms: number | null; max_delivery_ms: number | null } | null;
  components: {
    http_api?: { routes?: Record<string, RouteStats> };
    snmp_collection?: { targets?: number };
    prometheus_query?: Record<string, number>;
    sqlite?: { wal?: { wal_bytes?: number; level?: string }; writes?: { failed?: number } };
  };
  capabilities: Record<string, unknown>;
  component_states: Record<string, { state: string; reason?: string }>;
  process: { rss_bytes: number | null; cpu_percent: number | null };
}

type Unit = "ms" | "s" | "pct" | "count" | "bytes";
export interface HealthMetric {
  id: string;
  value: number | null;
  unit: Unit;
  state: State;
}

const compState = (s?: string): State =>
  s === "ok" ? "normal" : s === "down" ? "critical" : s === "degraded" ? "degraded" : s === "stale" ? "stale" : s === "disabled" ? "unconfigured" : "unknown";

function promState(source: string | undefined, rejected: number): State {
  const s = compState(source);
  if (s === "critical" || s === "degraded" || s === "unknown" || s === "stale") return s;
  return rejected > 0 ? "degraded" : "normal";
}

// A missing or non-finite value is "no sample" (unknown), never zero.
function measured(id: string, v: number | null | undefined, unit: Unit, state: State = "normal"): HealthMetric {
  const ok = typeof v === "number" && Number.isFinite(v);
  return { id, value: ok ? v : null, unit, state: ok ? state : "unknown" };
}

export function healthMetrics(b: HealthBody): HealthMetric[] {
  const routes = Object.entries(b.components.http_api?.routes ?? {});
  const isLive = (k: string) => k.startsWith("GET ") && k.endsWith("/live");
  const p95s = routes.filter(([k, r]) => !isLive(k) && !k.endsWith("/stream") && typeof r.p95_ms === "number").map(([, r]) => r.p95_ms as number);
  const liveRoute = routes.find(([k]) => isLive(k))?.[1];
  const ping = b.domains.ping;
  const infra = b.domains.infra;
  const prom = b.components.prometheus_query;
  const rejected = prom ? (prom.capacity_rejected ?? 0) + (prom.admission_rejected ?? 0) : 0;
  const failed = b.components.sqlite?.writes?.failed;
  const sec = (ms: number | null | undefined) => (typeof ms === "number" ? ms / 1000 : null);
  const lagState = (l?: Latency): State => (!l?.available ? "unknown" : l.expired ? "stale" : "normal");
  return [
    measured("apiP95", p95s.length ? Math.max(...p95s) : null, "ms"),
    measured("snapshotP95", liveRoute?.p95_ms, "ms"),
    measured("sampleAge", sec(ping?.source_lag_ms), "s", lagState(ping)),
    measured("collectLag", sec(infra?.source_lag_ms), "s", lagState(infra)),
    measured("snmp", b.components.snmp_collection?.targets, "count"),
    // UX-04: the card follows the Prometheus source state (failed queries
    // of the runtimes), not only the template query counters.
    measured("prometheus", prom?.prometheus_requests, "count", promState(b.component_states.prometheus?.state, rejected)),
    measured("sse", b.delivery?.open, "count"),
    measured("walBytes", b.components.sqlite?.wal?.wal_bytes, "bytes", compState(b.component_states.sqlite?.state)),
    measured("writesFailed", failed, "count", failed ? "degraded" : "normal"),
    measured("cpu", b.process.cpu_percent, "pct"),
    measured("mem", b.process.rss_bytes, "bytes"),
    // Not measured by V2 (disk) or out of scope (AP auto-publish stays off,
    // Syslog is V2.1): N/A with the reason, never a value.
    { id: "disk", value: null, unit: "pct", state: "unconfigured" },
    { id: "apPing", value: null, unit: "count", state: "unconfigured" },
    { id: "syslog", value: null, unit: "count", state: "unconfigured" },
  ];
}

function show(m: HealthMetric, lang: string): string | null {
  if (m.value === null) return null;
  switch (m.unit) {
    case "ms":
      return fmtAge(m.value, lang);
    case "s":
      return fmtAge(m.value * 1000, lang);
    case "pct":
      return fmtPct(m.value, 0);
    case "bytes":
      return fmtBytes(m.value);
    default:
      return String(m.value);
  }
}

// VB-26: a duration in the unit that reads best (ms, s, min, h), never a
// raw millisecond count.
export function fmtAge(ms: number | null | undefined, lang: string): string {
  if (ms === null || ms === undefined || !Number.isFinite(ms)) return "—";
  const zh = lang.startsWith("zh");
  if (ms < 1000) return fmtMs(ms);
  const s = ms / 1000;
  if (s < 60) return `${s.toFixed(s < 10 ? 1 : 0)} ${zh ? "秒" : "s"}`;
  if (s < 3600) {
    const m = Math.floor(s / 60);
    const r = Math.round(s % 60);
    return zh ? `${m} 分 ${r} 秒` : `${m}m ${r}s`;
  }
  return fmtDuration(s, lang);
}

type Kind = "normal" | "abnormal" | "unconfigured" | "unavailable" | "stale";
const kindOf = (s?: string): Kind => (s === "ok" ? "normal" : s === "disabled" ? "unconfigured" : s === "stale" ? "stale" : s === "unknown" ? "unavailable" : "abnormal");
const kindState: Record<Kind, State> = { normal: "normal", abnormal: "critical", unconfigured: "unconfigured", unavailable: "unknown", stale: "stale" };

// Internal reason codes as words; the raw code stays in the technical
// detail next to it.
function useReasonText() {
  const { t, i18n } = useTranslation();
  return (raw?: string): string | null => {
    if (!raw) return null;
    const [code] = raw.split(":", 1) as [string];
    const base = code.startsWith("wal_") && code !== "wal_status_unavailable" ? "wal_level" : code;
    const k = `proto.health.code.${base}`;
    return i18n.exists(k) ? t(k as "proto.health.code.not_yet_published") : null;
  };
}

function compName(id: string, t: (k: string) => string, exists: (k: string) => boolean): string {
  const k = `proto.health.comp.${id}`;
  return exists(k) ? t(k) : id;
}

export function HealthView({ ws }: { ws?: string }) {
  const { t, i18n } = useTranslation();
  const reasonText = useReasonText();
  const now = useNow();
  const live = useLive(ws);
  const view = domainView<HealthBody>(live, "system_health", now);
  const b = view.body;
  if (!b)
    return (
      <div className="grid gap-2" data-testid="view-health">
        <h1 className="text-sm font-semibold text-slate-100">{t("proto.nav.health")}</h1>
        <DataState status={view.status} testId="health-state" />
      </div>
    );
  const tt = t as unknown as (k: string) => string;
  const ex = (k: string) => i18n.exists(k);
  const metrics = healthMetrics(b);
  const order: Record<Kind, number> = { abnormal: 0, stale: 1, unavailable: 2, normal: 3, unconfigured: 4 };
  const comps = Object.entries(b.component_states).sort(([a, x], [c, y]) => order[kindOf(x.state)] - order[kindOf(y.state)] || a.localeCompare(c));
  const reasons = comps.filter(([, c]) => c.state !== "ok" && c.state !== "disabled");
  const counts = comps.reduce((m, [, c]) => ((m[kindOf(c.state)] += 1), m), { normal: 0, abnormal: 0, unconfigured: 0, unavailable: 0, stale: 0 } as Record<Kind, number>);
  const measuredM = metrics.filter((m) => m.state !== "unconfigured" || m.value !== null);
  const notMeasured = metrics.filter((m) => m.state === "unconfigured" && m.value === null);
  return (
    <div className="grid grid-cols-1 gap-2" data-testid="view-health" data-status={view.status}>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 rounded-md border border-bg-3 bg-bg-1 px-3 py-1.5">
        <h1 className="text-sm font-semibold text-slate-100">{t("proto.nav.health")}</h1>
        <span className="flex flex-wrap items-center gap-x-3 text-xs tabular-nums" data-testid="health-counts">
          {(["abnormal", "stale", "unavailable", "normal", "unconfigured"] as Kind[]).map((k) => (
            <span key={k} className={cn(counts[k] ? stateText[kindState[k]] : "text-slate-500")} data-kind={k} data-n={counts[k]}>
              {t(`proto.health.kind.${k}` as "proto.health.kind.normal")} {counts[k]}
            </span>
          ))}
        </span>
        <span className="ml-auto flex items-center gap-2 text-xs text-slate-400" data-testid="health-computed">
          {view.status === "stale" ? <StatePill state="stale" /> : null}
          {t("proto.health.computedAt", { time: fmtTime(Date.parse(b.computed_at) / 1000, i18n.language) })}
        </span>
      </div>
      <div className="grid grid-cols-1 items-start gap-2 xl:grid-cols-[minmax(0,1.15fr)_minmax(0,1fr)]">
        <Panel title={t("proto.health.components")} testId="health-components">
          <table className="w-full text-xs">
            <thead className="text-slate-400">
              <tr>
                <th className="py-0.5 text-left font-normal">{t("proto.health.component")}</th>
                <th className="text-left font-normal">{t("proto.health.state")}</th>
                <th className="text-left font-normal">{t("proto.health.explain")}</th>
                <th className="text-left font-normal">{t("proto.health.technical")}</th>
              </tr>
            </thead>
            <tbody>
              {comps.map(([id, c]) => {
                const k = kindOf(c.state);
                return (
                  <tr key={id} className="border-t border-bg-3" data-testid={`health-comp-${id}`} data-state={c.state}>
                    <td className="py-1 pr-2 text-slate-200">{compName(id, tt, ex)}</td>
                    <td className="pr-2">
                      <span className={cn("inline-flex items-center gap-1", stateText[kindState[k]])}>{t(`proto.health.kind.${k}` as "proto.health.kind.normal")}</span>
                    </td>
                    <td className="pr-2 text-slate-400">{reasonText(c.reason) ?? (c.reason ? t("proto.health.code.other") : "—")}</td>
                    <td className="font-mono text-[11px] text-slate-500">{c.reason ?? id}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </Panel>
        <div className="grid gap-2">
          <Panel title={t("proto.health.reasons")} testId="health-reasons" state={reasons.length ? "degraded" : undefined}>
            {reasons.length ? (
              <ul className="space-y-1 text-xs">
                {reasons.map(([id, c]) => {
                  const k = kindOf(c.state);
                  return (
                    <li key={id} className="flex flex-wrap items-center gap-2" data-testid={`health-reason-${id}`} data-state={c.state}>
                      <StatePill state={kindState[k]} />
                      <span className="text-slate-200">{compName(id, tt, ex)}</span>
                      <span className="text-slate-400">{reasonText(c.reason) ?? t(`proto.health.reason.${k === "abnormal" ? "critical" : k === "stale" ? "stale" : "unknown"}` as "proto.health.reason.critical")}</span>
                    </li>
                  );
                })}
              </ul>
            ) : (
              <p className="text-xs text-slate-400">{t("proto.health.allNormal")}</p>
            )}
          </Panel>
          <Panel title={t("proto.health.latency")} testId="health-latency">
            <table className="w-full text-xs tabular-nums">
              <thead className="text-slate-400">
                <tr>
                  <th className="text-left font-normal">{t("proto.health.domain")}</th>
                  <th className="text-left font-normal">{t("proto.health.state")}</th>
                  <th className="text-right font-normal">{t("proto.health.sourceLag")}</th>
                  <th className="text-right font-normal">{t("proto.health.compute")}</th>
                  <th className="text-right font-normal">{t("proto.health.pubAge")}</th>
                </tr>
              </thead>
              <tbody className="text-slate-200">
                {Object.entries(b.domains)
                  .sort(([a], [c]) => a.localeCompare(c))
                  .map(([id, l]) => {
                    const k: Kind = !l.available ? "unavailable" : l.expired ? "stale" : "normal";
                    return (
                      <tr key={id} className="border-t border-bg-3" data-testid={`health-domain-${id}`} data-kind={k}>
                        <td className="py-0.5" title={id}>
                          {compName(id, tt, ex)}
                        </td>
                        <td className={stateText[kindState[k]]}>{t(`proto.health.kind.${k}` as "proto.health.kind.normal")}</td>
                        <td className="text-right">{fmtAge(l.source_lag_ms, i18n.language)}</td>
                        <td className="text-right">{fmtAge(l.compute_ms, i18n.language)}</td>
                        <td className="text-right">{fmtAge(l.publication_age_ms, i18n.language)}</td>
                      </tr>
                    );
                  })}
              </tbody>
            </table>
          </Panel>
        </div>
      </div>
      <Panel title={t("proto.health.resources")} testId="health-resources">
        <div className="grid grid-cols-2 gap-x-3 gap-y-2 sm:grid-cols-3 lg:grid-cols-4 2xl:grid-cols-6">
          {measuredM.map((m) => {
            const v = show(m, i18n.language);
            return (
              <section key={m.id} className="min-w-0 border-l-2 border-bg-3 pl-2" data-testid={`health-${m.id}`} data-state={m.state}>
                <div className="flex items-center justify-between gap-1">
                  <h2 className="min-w-0 truncate text-xs text-slate-400">{t(`proto.health.metric.${m.id}` as "proto.health.metric.apiP95")}</h2>
                  <StatePill state={m.state} hideText />
                </div>
                <div className="text-base font-semibold tabular-nums text-slate-100">{v ?? t("proto.common.na")}</div>
                <p className="text-[11px] leading-tight text-slate-500">{v === null ? t("proto.health.noSample") : t(`proto.health.hint.${m.id}` as "proto.health.hint.apiP95")}</p>
              </section>
            );
          })}
        </div>
        <ul className="mt-2 flex flex-wrap gap-x-4 gap-y-1 border-t border-bg-3 pt-1.5 text-[11px] text-slate-500" aria-label={t("proto.health.notMeasured")}>
          <li className="text-slate-400">{t("proto.health.notMeasured")}</li>
          {notMeasured.map((m) => (
            <li key={m.id} data-testid={`health-${m.id}`} data-state={m.state}>
              {t(`proto.health.metric.${m.id}` as "proto.health.metric.apiP95")}: {t("proto.common.na")} · {t(`proto.health.hint.${m.id}` as "proto.health.hint.apiP95")}
            </li>
          ))}
        </ul>
      </Panel>
    </div>
  );
}
