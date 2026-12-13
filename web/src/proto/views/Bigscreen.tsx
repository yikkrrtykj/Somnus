import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { cn } from "@/lib/utils";
import { Chart } from "../Chart";
import { fmtBps, fmtMs, fmtPct } from "../format";
import { useTime } from "../time";
import { StatePill, stateText } from "../ui";
import type { State } from "@/live/state";
import { LAYOUTS, findLayout, rowsFor as rowsForLayout, teamName, type Layout } from "@/live/layouts";
import { domainView, useLive, useNow, type DataStatus } from "@/live/live";
import { countHealth, seatHealth, statusOf, useStage, useTrend, type HealthCounts, type ProjectionSeat, type SeatHealth, type TournamentProjection, type TrendSeat } from "@/live/tournament";
import { LADDER_START, LATENCY_BAD_MS, LATENCY_WARN_MS, ladderNeed, nextLadder, sampleKind, trendStep, type LadderState } from "@/live/trendAxis";

// V2.0-D tournament screen on real data. D-R01: the stage (layout + team
// order) comes from one source, the big screen projection of the applied
// configuration, for the event view, its fullscreen and the Kiosk alike;
// there is no URL override (only the admin stage preview draws another
// stage, without data). Seats come from the tournament projection, their
// trend from the trend projection (real timestamps; the axis grows with
// the data, never capped). D-R02: only measured healthy seats count as
// healthy. D-R04: the Kiosk shows no address and links nowhere.

export { rowsForLayout as rowsFor };

export function layoutById(id: string | null | undefined): Layout {
  return findLayout(id) ?? (LAYOUTS[2] as Layout);
}

// Series colours of the seats of one team (UI-R2-A: series colours are
// never state colours; state is the reading's colour and word).
export const SEAT_COLORS = ["#38BDF8", "#F472B6", "#A3E635", "#FBBF24", "#C084FC"];

const healthState: Record<SeatHealth, State> = { normal: "normal", degraded: "degraded", critical: "critical", unknown: "unknown", unconfigured: "unconfigured" };

function useSize<T extends HTMLElement>(): [React.RefObject<T>, { w: number; h: number }] {
  const ref = useRef<T>(null);
  const [size, setSize] = useState({ w: 0, h: 0 });
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const on = () => setSize((p) => (p.w === el.clientWidth && p.h === el.clientHeight ? p : { w: el.clientWidth, h: el.clientHeight }));
    const ro = new ResizeObserver(on);
    ro.observe(el);
    on();
    return () => ro.disconnect();
  }, []);
  return [ref, size];
}

function useViewport(): { w: number; h: number } {
  const [v, setV] = useState(() => ({ w: window.innerWidth, h: window.innerHeight }));
  useEffect(() => {
    const on = () => setV({ w: window.innerWidth, h: window.innerHeight });
    window.addEventListener("resize", on);
    return () => window.removeEventListener("resize", on);
  }, []);
  return v;
}

export function useNarrow(): boolean {
  const q = "(max-width: 767px)";
  const [narrow, setNarrow] = useState(() => window.matchMedia(q).matches);
  useEffect(() => {
    const m = window.matchMedia(q);
    const on = () => setNarrow(m.matches);
    m.addEventListener("change", on);
    return () => m.removeEventListener("change", on);
  }, []);
  return narrow;
}

interface SeatData {
  team: number;
  seat: number;
  status?: string; // projection status; undefined: no projection seat
  health: SeatHealth;
  rtt: number | null;
  // VB-02: the loss of the seat's deciding entry, the same measurement its
  // status comes from (projection, 0..1); null without one.
  loss: number | null;
  values: (number | null)[];
  lossAt: boolean[];
  missingAt: boolean[];
  trend: TrendSeat["status"] | "none";
  address?: string; // operators only (identity values)
}

// The trend of every seat on one time grid (uPlot needs aligned x values),
// bucketed by the probe step of the projection (never a fixed period).
// Per bucket: the RTT, real loss (the measurement's own loss) and missing
// (no sample at all; never counted as loss).
function grid(seats: TrendSeat[], step: number, end: number, windowS: number) {
  const at = new Map<string, { v: (number | null)[]; loss: boolean[]; missing: boolean[] }>();
  if (!seats.some((s) => s.points.length)) return { t: [] as number[], at };
  const stop = Math.floor(end / step) * step;
  const start = stop - Math.floor(windowS / step) * step;
  const n = Math.min(2000, Math.floor((stop - start) / step) + 1);
  const t = Array.from({ length: n }, (_, i) => start + i * step);
  for (const s of seats) {
    const v: (number | null)[] = new Array(n).fill(null);
    const loss: boolean[] = new Array(n).fill(false);
    const seen: boolean[] = new Array(n).fill(false);
    for (const [ts, rtt, l] of s.points) {
      const i = Math.round((ts - start) / step);
      if (i < 0 || i >= n) continue;
      const kind = sampleKind(rtt, l);
      if (kind === "missing") continue;
      seen[i] = true;
      if (rtt !== null) v[i] = rtt;
      if (kind === "loss") loss[i] = true;
    }
    // Missing only inside the span the seat has data for: before its
    // first sample nothing was expected yet (a seat bound mid-window).
    const first = seen.indexOf(true);
    const missing = seen.map((x, i) => s.status === "ok" && first >= 0 && i >= first && !x);
    at.set(`${s.team}-${s.seat}`, { v, loss, missing });
  }
  return { t, at };
}

function latencyHref(ws: string | undefined, d: SeatData): string {
  const q = new URLSearchParams({ team: String(d.team), seat: String(d.seat) });
  if (ws) q.set("ws", ws);
  return `#/diag?${q.toString()}`;
}

// The reading of a seat: its RTT while it is measured, else its state in
// words (offline, stale, unbound, not discovered, conflict, unknown) —
// never a number for a seat that has none.
function readingOf(d: SeatData, t: (k: string) => string): { text: string; measured: boolean } {
  switch (d.status) {
    case "online":
    case "loss":
    case "latency":
      return { text: fmtMs(d.rtt), measured: true };
    case undefined:
    case "not_configured":
      return { text: t("proto.screen.unbound"), measured: false };
    case "offline":
      return { text: t("proto.screen.state.offline"), measured: false };
    case "stale":
      return { text: t("proto.screen.state.stale"), measured: false };
    case "not_discovered":
    case "discovered_unconfirmed":
      return { text: t("proto.screen.state.undiscovered"), measured: false };
    case "duplicate_ip":
    case "duplicate_mac":
    case "position_conflict":
      return { text: t("proto.screen.state.conflict"), measured: false };
    default:
      return { text: t("status.unknown"), measured: false };
  }
}

const lossText = (d: SeatData, measured: boolean) => (measured && d.loss !== null ? fmtPct(d.loss * 100, 0) : "—");

export type TrendShape = "seat" | "team";

interface TeamProps {
  team: number;
  data: SeatData[];
  t: number[];
  shape: TrendShape;
  narrow?: boolean;
  kiosk?: boolean;
  ws?: string;
  yMax: number;
  trendIssue?: string; // source failure / stale trend: overlay text
  density: "match" | "six" | "large";
  vh: number;
}

const THRESHOLDS = [
  { value: LATENCY_WARN_MS, color: "#F59E0B" },
  { value: LATENCY_BAD_MS, color: "#EF4444" },
];

const fontOf: Record<TeamProps["density"], string> = {
  match: "text-[clamp(13px,min(0.95vw,1.7vh),64px)]",
  six: "text-[clamp(12px,min(0.82vw,1.48vh),56px)]",
  large: "text-[clamp(11px,min(0.68vw,1.21vh),44px)]",
};

function fontPx(density: TeamProps["density"], vw: number, vh: number): number {
  const f = density === "match" ? Math.min(vw * 0.0095, vh * 0.017) : density === "six" ? Math.min(vw * 0.0082, vh * 0.0148) : Math.min(vw * 0.0068, vh * 0.0121);
  return Math.max(density === "large" ? 11 : density === "six" ? 12 : 13, f);
}

function SeatRow({ d, i, kiosk, ws, density, ipInline }: { d: SeatData; i: number; kiosk?: boolean; ws?: string; density: TeamProps["density"]; ipInline: boolean }) {
  const { t } = useTranslation();
  const state = healthState[d.health];
  const r = readingOf(d, t as unknown as (k: string) => string);
  const label = t("proto.screen.seat", { seat: d.seat });
  const ip = !kiosk && d.address ? (
    <span className={cn("truncate text-slate-400", ipInline ? "" : "col-span-4 col-start-2 text-[0.86em] leading-tight")} data-testid={`seat-${d.team}-${d.seat}-ip`}>
      {d.address}
    </span>
  ) : !kiosk && ipInline ? (
    <span className="text-slate-600">—</span>
  ) : null;
  const cells = (
    <>
      <span className="h-[0.6em] w-[0.6em] rounded-full" style={{ background: SEAT_COLORS[i] }} aria-hidden />
      <span className={cn("leading-tight", density === "large" ? "text-slate-300" : "truncate text-slate-200")}>{density === "large" ? d.seat : label}</span>
      {ipInline ? ip : <span />}
      <span className={cn("text-right font-semibold", r.measured ? "text-[1.12em]" : "", stateText[state])} data-testid={`seat-${d.team}-${d.seat}-rtt`}>
        {r.text}
      </span>
      <span className={cn("text-right", d.loss && d.loss > 0 && r.measured ? "text-state-degraded" : "text-slate-400")} data-testid={`seat-${d.team}-${d.seat}-loss`}>
        {lossText(d, r.measured)}
      </span>
      {ipInline ? null : ip}
    </>
  );
  const cls = cn(
    "grid items-center gap-x-[0.5em] gap-y-0 rounded px-[0.35em] py-[0.1em] tabular-nums",
    ipInline || kiosk ? "grid-cols-[auto_auto_minmax(0,1fr)_auto_3.4em]" : "grid-cols-[auto_minmax(0,auto)_minmax(0,1fr)_auto_3.4em]",
    d.health === "critical" ? "bg-state-critical/15" : d.health === "degraded" ? "bg-state-degraded/10" : "",
  );
  const title = t("proto.screen.openLatency", { player: label, ip: d.address ?? "" });
  return kiosk ? (
    <div className={cls}>{cells}</div>
  ) : (
    <a className={cn(cls, "hover:bg-bg-2 focus-visible:outline focus-visible:outline-1 focus-visible:outline-sky-500")} href={latencyHref(ws, d)} title={title} aria-label={title} data-testid={`seat-${d.team}-${d.seat}-link`}>
      {cells}
    </a>
  );
}

function Team({ team, data, t: times, shape, narrow, kiosk, ws, yMax, trendIssue, density, vh }: TeamProps) {
  const { t } = useTranslation();
  const [body, size] = useSize<HTMLDivElement>();
  const [rowRef, row] = useSize<HTMLDivElement>();
  const worst: State = data.some((d) => d.health === "critical") ? "critical" : data.some((d) => d.health === "degraded") ? "degraded" : data.every((d) => d.health === "normal") ? "normal" : "unknown";
  const label = (d: SeatData) => t("proto.screen.seat", { seat: d.seat });
  const f = fontPx(density, window.innerWidth, vh);
  // Full IP on one line with the reading when the card is wide enough,
  // else on a second line: never hidden (operators), never truncated.
  const ipInline = kiosk || size.w >= f * (density === "large" ? 19 : 24);
  const n = Math.max(1, data.length);
  // O11 / O4 / O5: the trend height is bounded by the screen, never the
  // rest of the card: per seat ≈ 7.4 % of the height (80 px at 1080p),
  // a team chart at most 22 % (18 % in a 64-player row).
  let chartH: number;
  if (narrow) chartH = shape === "seat" ? 64 : 110;
  else if (shape === "seat") {
    const avail = size.h / n - row.h - 6;
    chartH = Math.round(Math.min(Math.max(avail, vh * 0.055), vh * 0.074 * 1.25));
  } else {
    const avail = size.h - n * row.h - 8;
    chartH = Math.round(Math.min(Math.max(avail, 48), vh * (density === "large" ? 0.18 : 0.22)));
  }
  const ready = narrow || size.h > 0;
  const lossAtTeam = useMemo(() => times.map((_, i) => data.some((d) => d.lossAt[i])), [times, data]);
  const missAtTeam = useMemo(() => times.map((_, i) => data.length > 0 && data.every((d) => d.missingAt[i] || d.trend !== "ok") && data.some((d) => d.missingAt[i])), [times, data]);
  return (
    <section
      className={cn("flex min-w-0 flex-col rounded-md border bg-bg-1", !narrow && "min-h-0", fontOf[density], worst === "critical" ? "border-state-critical" : worst === "degraded" ? "border-state-degraded/80" : "border-bg-3")}
      data-testid={`team-${team}`}
      data-state={worst}
      data-ip-inline={ipInline ? "true" : "false"}
    >
      <header className="flex items-center justify-between gap-1 border-b border-bg-3 px-[0.5em] py-[0.15em]">
        <h3 className="truncate text-[1.05em] font-semibold text-slate-100">{teamName(team)}</h3>
        <StatePill state={worst} hideText={worst === "normal"} />
      </header>
      <div ref={body} className={cn("flex flex-col px-1 py-0.5", !narrow && "min-h-0 flex-1", shape === "seat" ? "justify-evenly gap-1" : "gap-0.5")}>
        {shape === "seat" ? (
          <ul className="contents">
            {data.map((d, i) => (
              <li key={d.seat} className="min-w-0" data-testid={`seat-${team}-${d.seat}`} data-state={healthState[d.health]} data-status={d.status ?? "none"} data-trend={d.trend}>
                <div ref={i === 0 ? rowRef : undefined}>
                  <SeatRow d={d} i={i} kiosk={kiosk} ws={ws} density={density} ipInline={ipInline} />
                </div>
                <div className="mt-0.5" data-testid={i === 0 ? `trend-team-${team}` : undefined}>
                  {ready ? (
                    <Chart
                      testId={`trend-${team}-${d.seat}`}
                      t={times}
                      unit="ms"
                      compact
                      yAxis
                      tooltip={!narrow}
                      height={chartH}
                      yMax={yMax}
                      thresholds={THRESHOLDS}
                      lossAt={d.lossAt}
                      missingAt={d.missingAt}
                      failed={!!trendIssue}
                      failedText={trendIssue}
                      series={[{ label: label(d), color: SEAT_COLORS[i] ?? "#94A3B8", values: d.values }]}
                    />
                  ) : null}
                </div>
              </li>
            ))}
          </ul>
        ) : (
          <>
            <ul className={cn("grid gap-px", !narrow && "flex-1 content-evenly")}>
              {data.map((d, i) => (
                <li key={d.seat} className="min-w-0" data-testid={`seat-${team}-${d.seat}`} data-state={healthState[d.health]} data-status={d.status ?? "none"} data-trend={d.trend}>
                  <div ref={i === 0 ? rowRef : undefined}>
                    <SeatRow d={d} i={i} kiosk={kiosk} ws={ws} density={density} ipInline={ipInline} />
                  </div>
                </li>
              ))}
            </ul>
            <div className="flex-none" data-testid={`trend-team-${team}`}>
              {ready ? (
                <Chart
                  testId={`team-${team}-chart`}
                  t={times}
                  unit="ms"
                  compact
                  yAxis
                  tooltip={!narrow}
                  height={chartH}
                  yMax={yMax}
                  thresholds={THRESHOLDS}
                  lossAt={lossAtTeam}
                  missingAt={missAtTeam}
                  failed={!!trendIssue}
                  failedText={trendIssue}
                  series={data.map((d, i) => ({ label: label(d), color: SEAT_COLORS[i] ?? "#94A3B8", values: d.values }))}
                />
              ) : null}
            </div>
          </>
        )}
      </div>
    </section>
  );
}

// D-F01: the event screen's WAN panel reads the event_wan projection, the
// only WAN data a Kiosk token receives (name, role, RX/TX, state, trend;
// no line key, address, device or port). Logged-in screens use the same
// projection so both show one thing.
export interface EventWANLine {
  name: string;
  role?: string;
  state: "ok" | "stale" | "unknown";
  rx_bps: number | null;
  tx_bps: number | null;
  rx_trend: { t: string; bps: number | null }[];
  tx_trend: { t: string; bps: number | null }[];
  // VB-03: the line's ISP gateway probe (up, degraded, down, stale,
  // unknown; none without a gateway probe). Traffic can still flow on a
  // line whose gateway does not answer: the line state shows both.
  probe?: "up" | "degraded" | "down" | "stale" | "unknown" | "none";
}

export interface EventWAN {
  lines: EventWANLine[];
  total_rx_bps: number | null;
  total_tx_bps: number | null;
  complete: boolean;
  built_at: string;
  // UX-02: infrastructure counts of the snapshot the infrastructure view
  // reads; UX-03: its Prometheus source state.
  infra_health?: { total: number; normal: number; down: number; unknown: number; valid_until?: string };
  source?: "ok" | "partial" | "error" | "unconfigured";
}

function WanStrip({ line, index }: { line: EventWANLine; index: number }) {
  const { t } = useTranslation();
  const rx = line.rx_trend;
  const tx = new Map(line.tx_trend.map((p) => [p.t, p.bps]));
  const times = rx.map((p) => Math.floor(Date.parse(p.t) / 1000));
  const probe = line.probe ?? "none";
  const fault = probe === "down" ? "critical" : probe === "degraded" ? "degraded" : null;
  return (
    <div
      className={cn("grid min-w-0 grid-cols-[auto_minmax(0,1fr)] items-center gap-x-2 rounded-md border bg-bg-1 px-2 py-0.5", fault === "critical" ? "border-state-critical bg-state-critical/10" : fault === "degraded" ? "border-state-degraded/80" : "border-bg-3")}
      data-testid={`screen-wan-${index}`}
      data-state={line.state}
      data-probe={probe}
    >
      <div className="text-[clamp(11px,min(0.72vw,1.28vh),40px)] tabular-nums">
        <div className="flex items-center gap-1.5 font-semibold text-slate-100">
          {line.name}
          {fault ? (
            <span className={cn("rounded px-1 text-[0.9em]", fault === "critical" ? "bg-state-critical/20 text-state-critical" : "text-state-degraded")} data-testid={`screen-wan-${index}-probe`}>
              {t(`proto.screen.probe.${probe}` as "proto.screen.probe.down")}
            </span>
          ) : null}
        </div>
        <div className={line.state === "ok" ? "text-slate-300" : "text-state-stale"}>
          <span className="text-sky-400">{t("proto.infra.rx")}</span> {fmtBps(line.rx_bps)} <span className="text-pink-400">{t("proto.infra.tx")}</span> {fmtBps(line.tx_bps)}
          {line.state !== "ok" ? <span className="ml-1">{line.state === "stale" ? t("live.status.stale") : t("status.unknown")}</span> : null}
        </div>
      </div>
      <Chart t={times} unit="bps" compact height={34} series={[{ label: t("proto.infra.rx"), color: "#38BDF8", values: rx.map((p) => p.bps) }, { label: t("proto.infra.tx"), color: "#F472B6", values: rx.map((p) => tx.get(p.t) ?? null) }]} />
    </div>
  );
}

// A data state as one explicit, translated panel (never sample data).
export function DataState({ status, testId, children }: { status: DataStatus | "unconfigured"; testId?: string; children?: ReactNode }) {
  const { t } = useTranslation();
  return (
    <div className="flex h-full min-h-[12rem] flex-col items-center justify-center gap-2 p-6 text-center text-sm text-slate-400" data-testid={testId ?? "data-state"} data-status={status}>
      <span className={cn("font-medium", status === "error" || status === "unavailable" ? "text-state-critical" : status === "stale" ? "text-state-stale" : "text-slate-300")}>{t(`live.status.${status}`)}</span>
      {children ??
        (status === "unconfigured" ? (
          // UX-09: not configured is a next step, not a failure.
          <span className="text-xs" data-testid="unconfigured-hint">
            {t("live.unconfiguredHint")}{" "}
            <a className="text-sky-400 underline-offset-2 hover:underline" href="#/admin?tab=config" data-testid="unconfigured-go-config">
              {t("live.goConfig")}
            </a>
          </span>
        ) : null)}
    </div>
  );
}

function Counts({ label, c, testId }: { label: string; c: HealthCounts; testId: string }) {
  const { t } = useTranslation();
  return (
    <span className="text-[clamp(11px,min(0.75vw,1.33vh),40px)] text-slate-400" data-testid={testId} data-normal={c.normal} data-degraded={c.degraded} data-critical={c.critical} data-unknown={c.unknown}>
      {label} <span className="text-state-normal" title={t("status.normal")}>{c.normal}</span>
      {" / "}
      <span className="text-state-degraded" title={t("status.degraded")}>{c.degraded}</span>
      {" / "}
      <span className="text-state-critical" title={t("status.critical")}>{c.critical}</span>
      {" / "}
      <span className="text-slate-400" title={t("status.unknown")}>{c.unknown}</span>
    </span>
  );
}

// UX-02: the header counts come from the infrastructure snapshot (the
// event_wan projection carries its counts, Kiosk-safe), the same source as
// the infrastructure view. Past the gateway verdict's validity nothing
// counts as healthy. The stage projection's counts are the fallback
// without an infrastructure runtime.
export function screenInfraCounts(
  ih: EventWAN["infra_health"] | undefined,
  nowMs: number,
  stage?: { infra_up: number; infra_down: number; infra_unknown: number },
): HealthCounts {
  if (ih) {
    const until = ih.valid_until ? Date.parse(ih.valid_until) : NaN;
    if (Number.isFinite(until) && nowMs > until) return { normal: 0, degraded: 0, critical: 0, unknown: ih.total, unconfigured: 0 };
    return { normal: ih.normal, degraded: 0, critical: ih.down, unknown: ih.unknown, unconfigured: 0 };
  }
  return { normal: stage?.infra_up ?? 0, degraded: 0, critical: stage?.infra_down ?? 0, unknown: stage?.infra_unknown ?? 0, unconfigured: 0 };
}

// UX-03: the header badge states the data source instead of a constant
// "live": a failed query (players or infrastructure) is "disconnected",
// a player source without current samples "no live data", a partly failed
// infrastructure source "partial". While the seat projection itself is not
// valid, its own status badge is shown instead (null here).
export type ScreenSource = "ok" | "error" | "no_samples" | "partial";
export function screenSource(seats: DataStatus, players?: string, infra?: string): ScreenSource | null {
  if (seats !== "valid") return null;
  if (players === "error" || infra === "error") return "error";
  if (players === "no_samples") return "no_samples";
  if (infra === "partial") return "partial";
  return "ok";
}

const sourceTone: Record<ScreenSource, string> = {
  ok: "border-state-normal/50 text-state-normal",
  error: "border-state-critical/70 bg-state-critical/15 font-semibold text-state-critical",
  no_samples: "border-state-stale/60 text-state-stale",
  partial: "border-state-degraded/60 text-state-degraded",
};

// O2: the event trend window (the trend projection's 15m range).
const TREND_WINDOW_S = 900;

export interface PreviewStage {
  layoutId: string;
  groups: number[][];
}

export function TournamentScreen({ ws, kiosk, actions, preview }: { ws?: string; kiosk?: boolean; actions?: ReactNode; preview?: PreviewStage }) {
  const { t, i18n } = useTranslation();
  const time = useTime();
  const now = useNow();
  const stage = useStage(preview ? undefined : ws);
  const live = useLive(preview ? undefined : ws);
  const trend = useTrend(preview ? undefined : ws, "15m");
  const narrow = useNarrow();

  const layoutId = preview ? preview.layoutId : (stage.data?.stage_layout ?? null);
  const layout = findLayout(layoutId);
  const rows = layout ? rowsForLayout(layout, preview ? preview.groups : stage.data?.stage_groups) : [];
  const tour = domainView<TournamentProjection>(live, "tournament", now);
  const players = kiosk ? undefined : domainView<{ teams?: { team: number; seats: { seat: number; status: string; entries: { address?: string; status: string }[] }[] }[] }>(live, "players", now);
  const eventWAN = domainView<EventWAN>(live, "event_wan", now);

  const data = useMemo(() => {
    const map = new Map<number, SeatData[]>();
    if (!layout) return { map, t: [] as number[], step: 0 };
    const proj = new Map<string, ProjectionSeat>();
    for (const tm of tour.body?.teams ?? []) for (const s of tm.seats) proj.set(`${tm.team}-${s.seat}`, s);
    const addr = new Map<string, string>();
    for (const tm of players?.body?.teams ?? [])
      for (const s of tm.seats) {
        const e = s.entries.find((x) => x.status === s.status && x.address) ?? s.entries.find((x) => x.address);
        if (e?.address) addr.set(`${tm.team}-${s.seat}`, e.address);
      }
    const ts = trend.data?.seats ?? [];
    const byKey = new Map(ts.map((s) => [`${s.team}-${s.seat}`, s]));
    const step = trendStep(trend.data?.step_seconds, ts.flatMap((s) => s.points.map((p) => p[0])));
    const end = trend.data ? Date.parse(trend.data.end) / 1000 : 0;
    const start = trend.data ? Date.parse(trend.data.start) / 1000 : 0;
    const g = grid(ts, step, end, Math.max(60, end - start || TREND_WINDOW_S));
    // Stale projection: shown as last known, but no seat counts as healthy.
    const stale = tour.status !== "valid";
    for (const team of layout.groups.flat()) {
      const list: SeatData[] = [];
      for (let seat = 1; seat <= layout.teamSize; seat++) {
        const k = `${team}-${seat}`;
        const p = proj.get(k);
        const tr = byKey.get(k);
        const h = seatHealth(p?.status, p?.latency_level);
        const gs = g.at.get(k);
        list.push({
          team,
          seat,
          status: p?.status,
          health: !p ? "unknown" : stale && h === "normal" ? "unknown" : h,
          rtt: p?.rtt_ms ?? null,
          loss: p?.loss ?? null,
          values: gs?.v ?? new Array(g.t.length).fill(null),
          lossAt: gs?.loss ?? new Array(g.t.length).fill(false),
          missingAt: gs?.missing ?? new Array(g.t.length).fill(false),
          trend: tr?.status ?? "none",
          address: addr.get(k),
        });
      }
      map.set(team, list);
    }
    return { map, t: g.t, step };
  }, [layout, tour.body, tour.status, players?.body, trend.data]);

  // O1: one axis for the whole event, a ladder step with hysteresis.
  const ladder = useRef<LadderState>(LADDER_START);
  const yMax = useMemo(() => {
    const need = ladderNeed([...data.map.values()].flat().map((d) => d.values));
    ladder.current = nextLadder(ladder.current, need, Date.now() / 1000);
    return ladder.current.top;
  }, [data]);
  const trendStatus = statusOf(trend);
  const trendIssue = preview
    ? undefined
    : trendStatus === "error" || trendStatus === "unavailable" || tour.body?.source === "error"
      ? t("proto.screen.trendIssue.source")
      : (trend.data as { expired?: boolean } | undefined)?.expired
        ? t("proto.screen.trendIssue.stale")
        : undefined;
  const vp = useViewport();

  const seatCounts = countHealth([...data.map.values()].flat().map((d) => d.health));
  const infraCounts = screenInfraCounts(eventWAN.body?.infra_health, now, stage.data);
  const source = screenSource(tour.status, tour.body?.source, eventWAN.body?.source);
  const clock = new Date(time.now * 1000).toLocaleTimeString(i18n.language, { hour12: false });

  const stageStatus = preview ? "valid" : statusOf(stage);
  if (!preview && stageStatus !== "valid") return <DataState status={stageStatus} testId="tournament-state" />;
  if (!layout) {
    return (
      <div className="flex h-full min-h-0 flex-col" data-testid="tournament-screen" data-layout="" data-kiosk={kiosk ? "true" : "false"}>
        {actions ? <div className="flex justify-end p-1.5">{actions}</div> : null}
        <DataState status="unconfigured" testId="tournament-unconfigured">
          <span className="text-xs">{t("live.stage.unconfiguredHint")}</span>
        </DataState>
      </div>
    );
  }
  // The seat runtime has another stage than the event (D-R03 blocks this at
  // Apply; seen only while a change is being applied).
  const mismatch = !preview && tour.body && tour.body.layout !== layout.id;
  return (
    <div className={cn("flex flex-col gap-1 p-1.5", !narrow && "h-full min-h-0")} data-testid="tournament-screen" data-layout={layout.id} data-kiosk={kiosk ? "true" : "false"} data-seats={tour.status} data-trend={statusOf(trend)}>
      <header className="flex flex-wrap items-center gap-x-4 gap-y-1 rounded-md border border-bg-3 bg-bg-1 px-3 py-1">
        <h1 className="text-[clamp(14px,min(1.1vw,1.96vh),64px)] font-semibold text-slate-100" data-testid="screen-title">
          {t(`proto.layouts.${layout.id}` as "proto.layouts.match-5v5")}
        </h1>
        {preview ? (
          <span className="rounded border border-sky-500/50 px-1.5 text-xs text-sky-300" data-testid="screen-preview">
            {t("live.stage.preview")}
          </span>
        ) : (
          <>
            <Counts label={t("proto.screen.infraHealth")} c={infraCounts} testId="screen-infra-health" />
            <Counts label={t("proto.screen.playerHealth")} c={seatCounts} testId="screen-player-health" />
          </>
        )}
        <span className="inline-flex flex-wrap items-center gap-x-2 text-[clamp(11px,min(0.66vw,1.18vh),36px)] text-slate-400" data-testid="screen-trend-meta" data-step={data.step || undefined} data-ymax={yMax}>
          <span>{t("proto.screen.trendMeta", { min: TREND_WINDOW_S / 60, step: data.step ? `${data.step}s` : "—", max: yMax })}</span>
          <span className="inline-flex items-center gap-1">
            <span className="text-slate-200" aria-hidden>
              {"\u25B2"}
            </span>
            {t("proto.screen.key.over")}
          </span>
          <span className="inline-flex items-center gap-1">
            <span className="inline-block h-[0.7em] w-[0.35em] bg-state-critical" aria-hidden />
            {t("proto.screen.key.loss")}
          </span>
          <span className="inline-flex items-center gap-1">
            <span className="inline-block h-[0.7em] w-[0.7em] bg-slate-500/40" aria-hidden />
            {t("proto.screen.key.missing")}
          </span>
        </span>
        <span className="ml-auto inline-flex items-center gap-2">
          {!preview && tour.status !== "valid" ? (
            <span className="rounded border border-state-stale/60 px-1.5 text-[clamp(11px,min(0.7vw,1.24vh),36px)] text-state-stale" data-testid="screen-seats-status" data-status={tour.status}>
              {t(`live.status.${tour.status}`)}
            </span>
          ) : null}
          {!preview && source ? (
            <span className={cn("rounded border px-1.5 text-[clamp(11px,min(0.7vw,1.24vh),36px)]", sourceTone[source])} data-testid="screen-source" data-source={source}>
              {source === "ok" ? t("proto.time.live") : t(`proto.screen.source.${source}`)}
            </span>
          ) : null}
          <span className="text-[clamp(13px,min(1vw,1.78vh),56px)] font-semibold tabular-nums text-slate-100" data-testid="screen-clock">
            {clock}
          </span>
          {actions}
        </span>
      </header>
      {mismatch ? (
        <p className="rounded border border-state-degraded/60 px-2 py-0.5 text-xs text-state-degraded" data-testid="screen-stage-mismatch">
          {t("live.stage.mismatch")}
        </p>
      ) : null}
      {!preview && eventWAN.body?.lines?.length ? (
        <div className="grid gap-1" style={{ gridTemplateColumns: `repeat(${narrow ? 1 : eventWAN.body.lines.length}, minmax(0, 1fr))` }} data-testid="screen-traffic" data-status={eventWAN.status} aria-label={t("proto.screen.traffic")}>
          {eventWAN.body.lines.map((l, i) => (
            <WanStrip key={`${i}-${l.name}`} line={l} index={i} />
          ))}
        </div>
      ) : null}
      <div className={cn("grid gap-1", !narrow && "min-h-0 flex-1")} style={narrow ? undefined : { gridTemplateRows: `repeat(${rows.length}, minmax(0, 1fr))` }}>
        {rows.map((row, ri) => (
          <div key={ri} className={cn("grid gap-1", narrow ? "grid-cols-1" : "min-h-0")} style={narrow ? undefined : { gridTemplateColumns: `repeat(${row.length}, minmax(0, 1fr))` }} data-testid={`screen-row-${ri}`}>
            {row.map((team) => (
              <Team
                key={team}
                team={team}
                data={data.map.get(team) ?? []}
                t={data.t}
                shape={layout.kind === "match" ? "seat" : "team"}
                density={layout.kind === "match" ? "match" : layout.teamSize === 3 ? "six" : "large"}
                narrow={narrow}
                kiosk={kiosk || !!preview}
                ws={ws}
                yMax={yMax}
                trendIssue={trendIssue}
                vh={vp.h}
              />
            ))}
          </div>
        ))}
      </div>
    </div>
  );
}
