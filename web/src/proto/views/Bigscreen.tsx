import { type CSSProperties, type ReactNode, createContext, useContext, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { DOWN, INK, SERIES, STATE, UP } from "@/lib/palette";
import { cn, goFull } from "@/lib/utils";
import { Chart } from "../Chart";
import { fmtAge, fmtBps, fmtMs, fmtPct } from "../format";
import { Maximize } from "lucide-react";
import { stateText } from "../ui";
import { course } from "@/live/infra";
import type { State } from "@/live/state";
import { findLayout, rowsFor as rowsForLayout, teamName, withTeamSize } from "@/live/layouts";
import { domainView, useLive, useNow, useNowFrom, type DataStatus } from "@/live/live";
import { ONLINE_STATUSES, behind, countHealth, inStep, sameSlots, seatHealth, statusOf, unread, useEventTrend, useStage, useTrend, type EventTrendSeries, type ProjectionSeat, type SeatHealth, type TournamentProjection, type TrendSeat } from "@/live/tournament";
import { LATENCY_BAD_MS, LATENCY_WARN_MS, PLAYER_TREND_MAX_MS, grid, meanOf, trendStep, upToNewest, type Point } from "@/live/trendAxis";

// 2.0-D tournament screen on real data. D-R01: the stage (layout + team
// order) comes from one source, the big screen projection of the applied
// configuration, for the event view, its fullscreen and the big screen alike;
// there is no URL override (only the admin stage preview draws another
// stage, without data). Seats come from the tournament projection, their
// trend from the trend projection (real timestamps; RC.4 D5: a fixed
// 0-10 ms axis, values over it marked with their real value). D-R02: only measured healthy seats count as
// healthy. D-R04: the big screen shows no address and links nowhere.

export { rowsForLayout as rowsFor };

// Series colours of the seats of one team (UI-R2-A: series colours are
// never state colours; state is the reading's colour and word).
export const SEAT_COLORS = SERIES;

const healthState: Record<SeatHealth, State> = { normal: "normal", degraded: "degraded", critical: "critical", unknown: "unknown", unconfigured: "unconfigured" };

// em: the font size.
function useSize<T extends HTMLElement>(): [React.RefObject<T>, { w: number; h: number; em: number }] {
  const ref = useRef<T>(null);
  const [size, setSize] = useState({ w: 0, h: 0, em: 16 });
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const on = () => {
      const now = { w: el.clientWidth, h: el.clientHeight, em: parseFloat(getComputedStyle(el).fontSize) || 16 };
      setSize((p) => (p.w === now.w && p.h === now.h && p.em === now.em ? p : now));
    };
    const ro = new ResizeObserver(on);
    ro.observe(el);
    on();
    return () => ro.disconnect();
  }, []);
  return [ref, size];
}

// The size of the screen to draw where it is not the window: the preview in the
// configuration (index.css --screen-w, --screen-h have it for the texts).
export const ScreenSize = createContext<{ w: number; h: number } | null>(null);

// 1080p, the display most events have; larger ones look the same.
export const PREVIEW = { w: 1920, h: 1080 };

export function useViewport(): { w: number; h: number } {
  const drawn = useContext(ScreenSize);
  const [v, setV] = useState(() => ({ w: window.innerWidth, h: window.innerHeight }));
  useEffect(() => {
    const on = () => setV({ w: window.innerWidth, h: window.innerHeight });
    window.addEventListener("resize", on);
    return () => window.removeEventListener("resize", on);
  }, []);
  return drawn ?? v;
}

// A phone held sideways is wide enough and far too low for the wall layout.
export const PHONE = "(max-width: 767px), (max-height: 500px)";

export function useNarrow(q = "(max-width: 767px)"): boolean {
  const [narrow, setNarrow] = useState(() => window.matchMedia(q).matches);
  useEffect(() => {
    const m = window.matchMedia(q);
    const on = () => setNarrow(m.matches);
    m.addEventListener("change", on);
    return () => m.removeEventListener("change", on);
  }, [q]);
  return narrow;
}

interface SeatData {
  team: number;
  seat: number;
  status?: string; // projection status; undefined: no projection seat
  health: SeatHealth;
  rtt: number | null;
  mean: number | null;
  // VB-02: the loss of the seat's deciding entry, the same measurement its
  // status comes from (projection, 0..1); null without one.
  loss: number | null;
  secondPC?: boolean;
  cause?: ProjectionSeat["cause"];
  since?: string;
  values: (number | null)[];
  lossAt: number[];
  missingAt: boolean[];
  trend: TrendSeat["status"] | "none";
  address?: string; // operators only (identity values)
}

// On the big screen it opens in place (pages/Screen.tsx), without the console.
function latencyHref(ws: string | undefined, d: SeatData, wall?: boolean): string {
  const q = new URLSearchParams({ team: String(d.team), seat: String(d.seat) });
  if (ws && !wall) q.set("ws", ws);
  // The hour, not the minute the screen shows.
  q.set("range", "live:3600");
  if (!wall) q.set("from", "event");
  return `#/${wall ? "seat" : "diag"}?${q.toString()}`;
}

// The reading of a seat: its RTT while it is measured, else its state in
// words (offline, stale, unbound, not discovered, conflict, unknown) —
// never a number for a seat that has none.
function readingOf(d: SeatData, t: (k: string) => string): { text: string; measured: boolean } {
  if (d.cause) return { text: t(`proto.screen.cause.${d.cause}`), measured: false };
  switch (d.status) {
    case "online":
    case "loss":
    case "latency":
      return { text: fmtMs(d.rtt), measured: true };
    case undefined:
    case "not_configured":
      return { text: t("proto.screen.unbound"), measured: false };
    case "offline":
      // RC.4 B3: unreachable within the grace window (red).
      return { text: t("proto.screen.state.dropped"), measured: false };
    case "offline_expired":
      // RC.4 B3: no trusted success for the grace window (grey).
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

// How long ago the last answer was, counting on.
function Since({ at }: { at: string }) {
  const { i18n } = useTranslation();
  const now = useNow(1000);
  return <>{fmtAge(Math.max(1, Math.floor((now - Date.parse(at)) / 1000)) * 1000, i18n.language)}</>;
}

export type TrendShape = "seat" | "team";
type Density = "match" | "six" | "large";

interface TeamProps {
  team: number;
  name?: string;
  data: SeatData[];
  t: number[];
  shape: TrendShape;
  narrow?: boolean;
  wall?: boolean;
  preview?: boolean; // the seats lead nowhere
  ws?: string;
  trendIssue?: string; // source failure / stale trend: overlay text
  counted: boolean; // the readings are current
  density: Density;
  vw: number;
  vh: number;
}

// The health levels drawn as reference lines only when inside the axis
// (with the fixed 0-10 ms axis they are above it and not drawn).
const THRESHOLDS = [
  { value: LATENCY_WARN_MS, color: STATE.degraded },
  { value: LATENCY_BAD_MS, color: STATE.critical },
];

const fontOf: Record<Density, string> = {
  match: "text-[clamp(13px,min(0.95*var(--screen-w),1.7*var(--screen-h)),64px)]",
  six: "text-[clamp(12px,min(0.82*var(--screen-w),1.48*var(--screen-h)),56px)]",
  large: "text-[clamp(11px,min(0.68*var(--screen-w),1.21*var(--screen-h)),44px)]",
};

function fontPx(density: Density, vw: number, vh: number): number {
  const f = density === "match" ? Math.min(vw * 0.0095, vh * 0.017) : density === "six" ? Math.min(vw * 0.0082, vh * 0.0148) : Math.min(vw * 0.0068, vh * 0.0121);
  return Math.max(density === "large" ? 11 : density === "six" ? 12 : 13, f);
}

// One seat: number, full IP (operators), RTT, average, loss, in the state
// colour of its status (RC.4 D3).
function SeatRow({ d, i, wall, preview, ws, density, ipInline, cramped }: { d: SeatData; i: number; wall?: boolean; preview?: boolean; ws?: string; density: Density; ipInline: boolean; cramped: boolean }) {
  const { t } = useTranslation();
  const state = healthState[d.health];
  const r = readingOf(d, t as unknown as (k: string) => string);
  const label = t("proto.screen.seat", { seat: d.seat });
  // Six teams side by side: the longest address and a three-digit latency
  // still fit on one line.
  const tight = density === "large" && ipInline;
  // Eight teams side by side in a small window: the loss, or how long a seat
  // is offline, goes to the line of the address.
  const below = cramped && !ipInline && !wall;
  const since = r.measured ? undefined : d.since;
  const small = since ? "text-[0.8em] leading-tight" : "text-[0.86em] leading-tight";
  const ip = !wall && d.address ? (
    <span className={cn("truncate text-slate-400", below ? small : ipInline ? tight && "text-[0.92em]" : "col-span-5 col-start-2 text-[0.86em] leading-tight")} data-testid={`seat-${d.team}-${d.seat}-ip`}>
      {d.address}
    </span>
  ) : !wall && ipInline ? (
    <span className="text-slate-600">—</span>
  ) : null;
  const offline = since ? (
    <span className={cn("text-right", below ? ["whitespace-nowrap", small, stateText[state]] : "min-w-[4em]")} data-testid={`seat-${d.team}-${d.seat}-since`}>
      <Since at={since} />
    </span>
  ) : null;
  const loss = (
    <span className={cn("text-right", below && small, d.status === "loss" && d.loss && r.measured ? "text-state-degraded" : "text-slate-400")} data-testid={`seat-${d.team}-${d.seat}-loss`}>
      {lossText(d, r.measured)}
    </span>
  );
  const cells = (
    <>
      <span className="h-[0.6em] w-[0.6em] rounded-full" style={{ background: SEAT_COLORS[i] }} aria-hidden />
      <span className={cn("leading-tight", density === "large" ? "text-slate-300" : "truncate text-slate-200")}>{density === "large" ? d.seat : label}
        {d.secondPC ? (
          <span className="ml-[0.3em] text-[0.8em] text-state-degraded" title={t("proto.screen.state.secondPC")} data-testid={`seat-${d.team}-${d.seat}-second`}>
            {t("proto.screen.state.conflict")}
          </span>
        ) : null}
      </span>
      {/* A cell of its own also without an address: the figures keep their
          columns. */}
      {(ipInline && ip) || <span />}
      {offline ? (
        // One cell for both, so that a long reason takes no width from the
        // address.
        <span className={cn(below ? "col-span-2" : "col-span-3", "flex justify-end gap-[0.5em] whitespace-nowrap", stateText[state])}>
          <span className="font-semibold" data-testid={`seat-${d.team}-${d.seat}-rtt`}>
            {r.text}
          </span>
          {below ? null : offline}
        </span>
      ) : (
        <>
          {/* The larger figure makes the row no higher: the chart below is
              sized from the first row, whatever it shows. */}
          <span className={cn("whitespace-nowrap text-right font-semibold", r.measured ? "text-[1.12em] leading-none" : "", stateText[state])} data-testid={`seat-${d.team}-${d.seat}-rtt`}>
            {r.text}
          </span>
          <span className="whitespace-nowrap text-right text-slate-400" title={t("proto.screen.avgTitle")} data-testid={`seat-${d.team}-${d.seat}-avg`}>
            {r.measured ? fmtMs(d.mean) : "—"}
          </span>
          {below ? null : loss}
        </>
      )}
      {below ? (
        <span className="col-span-4 col-start-2 flex min-w-0 items-center justify-between gap-[0.2em]">
          {ip ?? <span />}
          {offline ?? loss}
        </span>
      ) : ipInline ? null : (
        ip
      )}
    </>
  );
  const cls = cn(
    "grid items-center gap-y-0 rounded px-[0.35em] py-[0.1em] tabular-nums",
    tight || cramped ? "gap-x-[0.4em]" : "gap-x-[0.5em]",
    below ? "grid-cols-[auto_auto_minmax(0,1fr)_auto_3.6em]" : cramped ? "grid-cols-[auto_auto_minmax(0,1fr)_auto_3.6em_2.6em]" : tight ? "grid-cols-[auto_auto_minmax(0,1fr)_auto_4.2em_2.6em]" : ipInline || wall ? "grid-cols-[auto_auto_minmax(0,1fr)_auto_4.2em_3.2em]" : "grid-cols-[auto_minmax(0,auto)_minmax(0,1fr)_auto_4.2em_3.2em]",
    d.health === "critical" ? "bg-state-critical/15" : d.health === "degraded" ? "bg-state-degraded/10" : "",
  );
  const title = d.address ? t("proto.screen.openLatency", { player: label, ip: d.address }) : `${label} · ${t("proto.diag.latency")}`;
  return preview ? (
    <div className={cls}>{cells}</div>
  ) : (
    <a className={cn(cls, "max-md:min-h-10 hover:bg-bg-2 focus-visible:outline focus-visible:outline-1 focus-visible:outline-sky-500")} href={latencyHref(ws, d, wall)} title={title} aria-label={title} data-testid={`seat-${d.team}-${d.seat}-link`}>
      {cells}
    </a>
  );
}

const isOnline = (d: SeatData) => d.status !== undefined && ONLINE_STATUSES.has(d.status) && d.health !== "unknown";

function Team({ team, name, data, t: times, shape, narrow, wall, preview, ws, trendIssue, counted, density, vw, vh }: TeamProps) {
  const { t } = useTranslation();
  const [body, size] = useSize<HTMLDivElement>();
  const [rowRef, row] = useSize<HTMLDivElement>();
  const worst: State = data.some((d) => d.health === "critical") ? "critical" : data.some((d) => d.health === "degraded") ? "degraded" : data.every((d) => d.health === "normal") ? "normal" : "unknown";
  const label = (d: SeatData) => t("proto.screen.seat", { seat: d.seat });
  const f = fontPx(density, vw, vh);
  // Full IP on one line with the reading when the card is wide enough,
  // else on a second line: never hidden (operators), never truncated.
  const ipInline = wall || size.w >= f * (density === "large" ? 23.8 : 27);
  const cramped = density === "large" && size.w < f * 16.5;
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
  const lossAtTeam = useMemo(() => times.map((_, i) => Math.max(0, ...data.map((d) => d.lossAt[i] ?? 0))), [times, data]);
  const missAtTeam = useMemo(() => times.map((_, i) => data.length > 0 && data.every((d) => d.missingAt[i] || d.trend !== "ok") && data.some((d) => d.missingAt[i])), [times, data]);
  // RC.4 D3: online seats and their average RTT (online / seats and the
  // mean of the online seats' latency).
  const online = data.filter(isOnline);
  const avg = meanOf(online.map((d) => d.rtt));
  const title = name ? name : teamName(team);
  return (
    <section
      className={cn("flex min-w-0 flex-col border", !narrow && "min-h-0", fontOf[density], worst === "critical" ? "rounded border-state-critical" : worst === "degraded" ? "rounded border-state-degraded/80" : "border-transparent border-t-bg-3")}
      data-testid={`team-${team}`}
      data-team={team}
      data-state={worst}
      data-ip-inline={ipInline ? "true" : "false"}
    >
      <header className="flex items-center gap-[0.5em] border-b border-bg-3 px-[0.5em] py-[0.15em] tabular-nums">
        <h3 className="min-w-0 truncate text-[1.05em] font-semibold text-slate-100" title={title} data-testid={`team-${team}-name`}>
          {title}
        </h3>
        {name ? (
          <span className="shrink-0 text-[0.8em] text-slate-500" data-testid={`team-${team}-number`}>
            {teamName(team)}
          </span>
        ) : null}
        <span className="ml-auto shrink-0 text-slate-300" title={t("proto.screen.online")} data-testid={`team-${team}-online`}>
          {counted && !unread(data.map((d) => d.status)) ? online.length : "—"}/{data.length}
        </span>
        <span className="shrink-0 text-slate-400" title={t("proto.screen.teamAvg")} data-testid={`team-${team}-avg`}>
          {fmtMs(avg)}
        </span>
      </header>
      <div ref={body} className={cn("flex flex-col px-1 py-0.5", !narrow && "min-h-0 flex-1", shape === "seat" ? "justify-evenly gap-1" : "gap-0.5")}>
        {shape === "seat" ? (
          <ul className="contents">
            {data.map((d, i) => (
              <li key={d.seat} className="min-w-0" data-testid={`seat-${team}-${d.seat}`} data-state={healthState[d.health]} data-status={d.status ?? "none"} data-trend={d.trend}>
                <div ref={i === 0 ? rowRef : undefined}>
                  <SeatRow d={d} i={i} wall={wall} preview={preview} ws={ws} density={density} ipInline={ipInline} cramped={cramped} />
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
                      yMax={PLAYER_TREND_MAX_MS}
                      thresholds={THRESHOLDS}
                      lossAt={d.lossAt}
                      missingAt={d.missingAt}
                      failed={!!trendIssue}
                      failedText={trendIssue}
                      series={[{ label: label(d), color: SEAT_COLORS[i] ?? INK.quiet, values: d.values }]}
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
                    <SeatRow d={d} i={i} wall={wall} preview={preview} ws={ws} density={density} ipInline={ipInline} cramped={cramped} />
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
                  yMax={PLAYER_TREND_MAX_MS}
                  thresholds={THRESHOLDS}
                  lossAt={lossAtTeam}
                  missingAt={missAtTeam}
                  failed={!!trendIssue}
                  failedText={trendIssue}
                  series={data.map((d, i) => ({ label: label(d), color: SEAT_COLORS[i] ?? INK.quiet, values: d.values }))}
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
// only WAN data the big screen receives (name, role, RX/TX, state, trend,
// RC.4: gateway Ping and utilization; no line key, address, device or
// port). Logged-in screens use the same projection so both show one thing.
export interface EventWANLine {
  name: string;
  role?: string;
  state: "ok" | "stale" | "unknown";
  rx_bps: number | null;
  tx_bps: number | null;
  // When both were read.
  sample_at?: string | null;
  rx_trend: { t: string; bps: number | null }[];
  tx_trend: { t: string; bps: number | null }[];
  // VB-03: the line's ISP gateway probe (up, degraded, down, stale,
  // unknown; none without a gateway probe). Traffic can still flow on a
  // line whose gateway does not answer: the line state shows both.
  probe?: "up" | "degraded" | "down" | "stale" | "unknown" | "none";
  has_probe?: boolean;
  probe_rtt_ms?: number | null;
  probe_rtt_mean_ms?: number | null;
  probe_loss?: number | null;
  // The probes probe_rtt_ms ends with.
  probe_newest?: Point[];
  // Fractions of the trusted capacity; null when it is unknown.
  rx_utilization?: number | null;
  tx_utilization?: number | null;
}

// RC.4 E4: a game server (configured name only, never its address). The
// target chosen on the Ping page is the last one, without a name when it was
// given an address only.
export interface EventServer {
  name: string;
  state: "up" | "degraded" | "down" | "stale" | "unknown";
  rtt_ms: number | null;
  rtt_mean_ms: number | null;
  loss: number | null;
  // The probes rtt_ms ends with.
  newest?: Point[];
}

export interface EventWAN {
  lines: EventWANLine[];
  servers?: EventServer[];
  total_rx_bps: number | null;
  total_tx_bps: number | null;
  complete: boolean;
  built_at: string;
  // UX-02: infrastructure counts of the snapshot the infrastructure view
  // reads; UX-03: its Prometheus source state.
  infra_health?: { total: number; normal: number; down: number; unknown: number; valid_until?: string };
  source?: "ok" | "partial" | "error" | "unconfigured";
  // R03: the probes behind the line and server slots (keyed digest).
  probe_slots_id?: string;
}

const probeState: Record<string, State> = { up: "normal", degraded: "degraded", down: "critical", stale: "stale" as State, unknown: "unknown", none: "unknown" };

// A probe's 15-minute Ping history on its own time grid. It is read now and
// then; the newest probes come with the number, so both move together.
interface ProbeSeries {
  t: number[];
  v: (number | null)[];
  loss: number[];
  missing: boolean[];
  status: EventTrendSeries["status"] | "none";
}

function probeSeries(all: EventTrendSeries[] | undefined, slot: number, newest: Point[] | undefined, stepSeconds: number | undefined, end: number, start: number): ProbeSeries {
  const s = all?.find((x) => x.slot === slot);
  if (!s) return { t: [], v: [], loss: [], missing: [], status: "none" };
  const points = upToNewest(s.points, newest);
  const step = trendStep(stepSeconds, [points.map((p) => p[0])]);
  const g = grid([{ key: "p", status: s.status, points }], step, newest?.at(-1)?.[0] ?? end, Math.max(60, end - start || TREND_WINDOW_S));
  const a = g.at.get("p");
  return { t: g.t, v: a?.v ?? [], loss: a?.loss ?? [], missing: a?.missing ?? [], status: s.status };
}

function lossFmt(l: number | null | undefined): string {
  return l === null || l === undefined ? "—" : fmtPct(l * 100, l > 0 && l < 0.01 ? 1 : 0);
}

function utilFmt(u: number | null | undefined): string {
  return u === null || u === undefined ? "—" : fmtPct(u * 100, 0);
}

// RC.4 E1: one ISP line: RX/TX now and over 15 minutes (one axis, bps),
// utilization of the trusted capacity, gateway Ping now / mean / loss and
// its history. Gateway down is shown on the line; it is not proof of an
// end-to-end Internet outage, and traffic is not proof of health.
function IspCard({ line, index, ping, chartH }: { line: EventWANLine; index: number; ping: ProbeSeries; chartH: number }) {
  const { t } = useTranslation();
  const [ref, size] = useSize<HTMLDivElement>();
  const traffic = course({ bps: line.rx_bps, sample_at: line.sample_at, points: line.rx_trend }, { bps: line.tx_bps, sample_at: line.sample_at, points: line.tx_trend });
  const probe = line.probe ?? "none";
  const fault = probe === "down" ? "critical" : probe === "degraded" ? "degraded" : null;
  const side = size.w >= 360;
  const h = side ? chartH : Math.max(24, Math.round(chartH * 0.7));
  return (
    <div
      ref={ref}
      className={cn("flex min-w-0 flex-col gap-0.5 border px-2 py-1 tabular-nums", fault === "critical" ? "rounded border-state-critical bg-state-critical/10" : fault === "degraded" ? "rounded border-state-degraded/80" : "border-transparent border-t-bg-3")}
      data-testid={`screen-wan-${index}`}
      data-state={line.state}
      data-probe={probe}
    >
      <div className="flex min-w-0 items-center gap-1.5">
        <span className="truncate font-semibold text-slate-100" title={line.name}>
          {line.name}
        </span>
        {fault || probe === "stale" ? (
          <span className={cn("shrink-0 rounded px-1 text-[0.9em]", fault === "critical" ? "bg-state-critical/20 text-state-critical" : fault === "degraded" ? "text-state-degraded" : "text-state-stale")} data-testid={`screen-wan-${index}-probe`}>
            {t(`proto.screen.probe.${probe}` as "proto.screen.probe.down")}
          </span>
        ) : null}
        {line.state !== "ok" ? <span className="shrink-0 text-state-stale">{line.state === "stale" ? t("live.status.stale") : t("status.unknown")}</span> : null}
      </div>
      <div className="flex flex-wrap items-baseline gap-x-3 text-slate-300">
        <span data-testid={`screen-wan-${index}-rx`}>
          <span className="text-traffic-down">{t("proto.infra.rx")}</span> {fmtBps(line.rx_bps)}
          <span className="text-slate-500" title={t("proto.screen.util")}> {utilFmt(line.rx_utilization)}</span>
        </span>
        <span data-testid={`screen-wan-${index}-tx`}>
          <span className="text-traffic-up">{t("proto.infra.tx")}</span> {fmtBps(line.tx_bps)}
          <span className="text-slate-500" title={t("proto.screen.util")}> {utilFmt(line.tx_utilization)}</span>
        </span>
        {line.has_probe ? (
          <span className={cn(stateText[probeState[probe] ?? "unknown"])} data-testid={`screen-wan-${index}-ping`}>
            {t("proto.screen.gwPing")} {fmtMs(line.probe_rtt_ms)}
            <span className="text-slate-500" title={t("proto.screen.avgTitle")}>
              {" "}
              {t("proto.screen.avg")} {fmtMs(line.probe_rtt_mean_ms)}
            </span>
            <span className={cn(line.probe_loss ? "text-state-degraded" : "text-slate-500")}>
              {" "}
              {t("proto.screen.loss")} {lossFmt(line.probe_loss)}
            </span>
          </span>
        ) : null}
      </div>
      <div className={cn("grid gap-1", side && line.has_probe ? "grid-cols-2" : "grid-cols-1")}>
        <Chart testId={`screen-wan-${index}-traffic-chart`} t={traffic.t} unit="bps" compact height={h} series={[{ label: t("proto.infra.rx"), color: DOWN, values: traffic.values[0] ?? [] }, { label: t("proto.infra.tx"), color: UP, values: traffic.values[1] ?? [] }]} />
        {line.has_probe ? <Chart testId={`screen-wan-${index}-ping-chart`} t={ping.t} unit="ms" compact height={h} lossAt={ping.loss} missingAt={ping.missing} series={[{ label: t("proto.screen.gwPing"), color: SERIES[2], values: ping.v }]} /> : null}
      </div>
    </div>
  );
}

// RC.4 E3/E4: the game servers, in configuration order: name, Ping now,
// mean, loss and the 15-minute history. A server that stays down stays
// red (no player grace). No primary / backup roles. The figures of all rows
// stand in the same columns, so their widths are given and not those of the
// text.
function ServerList({ servers, trend, step, end, start, rowH }: { servers: EventServer[]; trend?: EventTrendSeries[]; step?: number; end: number; start: number; rowH: number }) {
  const { t } = useTranslation();
  const [ref, size] = useSize<HTMLDivElement>();
  // Beside each other only where both have room for a name, the figures and
  // a curve.
  const cols = servers.length > 5 && size.w >= 50 * size.em ? 2 : 1;
  return (
    <div ref={ref} className="min-w-0 border-t border-bg-3 px-2 py-1" data-testid="screen-servers" aria-label={t("proto.screen.servers")}>
      <div className="grid gap-x-3" style={{ gridTemplateColumns: `repeat(${cols}, minmax(0, 1fr))` }}>
        {servers.map((s, i) => {
          const st = probeState[s.state] ?? "unknown";
          const p = probeSeries(trend, i, s.newest, step, end, start);
          const down = s.state === "down";
          return (
            <div
              key={`${i}-${s.name}`}
              className={cn("grid min-w-0 grid-cols-[minmax(5em,1fr)_4.6em_4.6em_3.2em_minmax(3rem,40%)] items-center gap-x-2 max-md:grid-cols-[4.6em_4.6em_3.2em_minmax(4rem,1fr)] rounded px-1 tabular-nums", down ? "bg-state-critical/15" : s.state === "degraded" ? "bg-state-degraded/10" : "")}
              data-testid={`screen-server-${i}`}
              data-state={s.state}
            >
              <span className="truncate text-slate-200 max-md:col-span-full" title={s.name}>
                {s.name}
              </span>
              <span className={cn("whitespace-nowrap text-right font-semibold", down && "col-span-2", stateText[st])} data-testid={`screen-server-${i}-rtt`}>
                {down ? t("proto.screen.state.unreachable") : fmtMs(s.rtt_ms)}
              </span>
              {down ? null : (
                <span className="whitespace-nowrap text-right text-slate-400" title={t("proto.screen.avgTitle")} data-testid={`screen-server-${i}-mean`}>
                  {fmtMs(s.rtt_mean_ms)}
                </span>
              )}
              <span className={cn("text-right", s.loss && s.state === "degraded" ? "text-state-degraded" : "text-slate-400")} data-testid={`screen-server-${i}-loss`}>
                {lossFmt(s.loss)}
              </span>
              <Chart testId={`screen-server-${i}-chart`} t={p.t} unit="ms" compact height={rowH} lossAt={p.loss} missingAt={p.missing} series={[{ label: s.name, color: INK.quiet, values: p.v }]} />
            </div>
          );
        })}
      </div>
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
            <a className="text-sky-400 underline-offset-2 hover:underline" href="#/admin?mod=event" data-testid="unconfigured-go-config">
              {t("live.goConfig")}
            </a>
          </span>
        ) : null)}
    </div>
  );
}

// UX-03: the source notice states a failed data source instead of a
// constant "live": a failed query (players or infrastructure) is
// "disconnected", a player source without current samples "no live data",
// a partly failed infrastructure source "partial". Nothing is shown while
// every source is fine (RC.4 D1).
export type ScreenSource = "ok" | "error" | "no_samples" | "partial";
export function screenSource(seats: DataStatus, players?: string, infra?: string): ScreenSource | null {
  if (seats !== "valid") return null;
  if (players === "error" || infra === "error") return "error";
  if (players === "no_samples") return "no_samples";
  if (infra === "partial") return "partial";
  return "ok";
}

const sourceTone: Record<ScreenSource, string> = {
  ok: "border-bg-3 text-state-normal",
  error: "border-state-critical/70 bg-state-critical/15 font-semibold text-state-critical",
  no_samples: "border-state-stale/60 text-state-stale",
  partial: "border-state-degraded/60 text-state-degraded",
};

// The seats show the last minute; what was before is one click away.
const TREND_WINDOW_S = 60;

export interface PreviewStage {
  layoutId: string;
  groups: number[][];
  teamNames?: Record<string, string>;
  // Issue #224: players per team being set (0/absent: layout default).
  teamSize?: number;
}

// RC.4 D1: the immersive event page. The header holds only `lead` (the
// way back to the console; none on the big screen) and the event name (the
// Workspace name); then the online count, ISP lines, game servers and the
// seats. A data source failure is the only notice.
export function TournamentScreen({ ws, wall, lead, preview }: { ws?: string; wall?: boolean; lead?: ReactNode; preview?: PreviewStage }) {
  const { t } = useTranslation();
  const now = useNow();
  const stage = useStage(preview ? undefined : ws);
  const live = useLive(preview ? undefined : ws);
  const evTrend = useEventTrend(preview ? undefined : ws);
  const phone = useNarrow(PHONE);
  const narrow = phone && !useContext(ScreenSize);

  const layoutId = preview ? preview.layoutId : (stage.data?.stage_layout ?? null);
  const base = findLayout(layoutId);
  const sizeWanted = preview ? preview.teamSize : stage.data?.team_size;
  const layout = useMemo(() => (base ? withTeamSize(base, sizeWanted) : null), [base, sizeWanted]);
  const rows = layout ? rowsForLayout(layout, preview ? preview.groups : stage.data?.stage_groups) : [];
  const names = (preview ? preview.teamNames : stage.data?.team_names) ?? {};
  const pushed = domainView<TournamentProjection>(live, "tournament", now);
  const trend = useTrend(preview ? undefined : ws, pushed.body, live.connected);
  // Without the server the numbers and the curves stop together and are both
  // marked the moment they run out.
  const seatsNow = useNowFrom(now, inStep(pushed, trend.data, now).validUntil);
  const tour = inStep(domainView<TournamentProjection>(live, "tournament", seatsNow), trend.data, seatsNow);
  const players = wall ? undefined : domainView<{ teams?: { team: number; seats: { seat: number; status: string; entries: { address?: string; status: string }[] }[] }[] }>(live, "players", now);
  const wanNow = useNowFrom(now, live.snap?.domains.event_wan?.valid_until);
  const eventWAN = domainView<EventWAN>(live, "event_wan", wanNow);
  const eventName = stage.data?.workspace_name ?? "";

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
    const step = trendStep(trend.data?.step_seconds, ts.map((s) => s.points.map((p) => p[0])));
    const end = trend.data ? Date.parse(trend.data.end) / 1000 : 0;
    const start = trend.data ? Date.parse(trend.data.start) / 1000 : 0;
    const g = grid(
      ts.map((s) => ({ key: `${s.team}-${s.seat}`, status: s.status, points: s.points })),
      step,
      end,
      Math.max(60, end - start || TREND_WINDOW_S),
    );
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
          mean: p?.rtt_mean_ms ?? null,
          loss: p?.loss ?? null,
          secondPC: p?.second_pc,
          cause: p?.cause,
          since: p?.since,
          values: gs?.v ?? new Array(g.t.length).fill(null),
          lossAt: gs?.loss ?? new Array(g.t.length).fill(0),
          missingAt: gs?.missing ?? new Array(g.t.length).fill(false),
          trend: tr?.status ?? "none",
          address: addr.get(k),
        });
      }
      map.set(team, list);
    }
    return { map, t: g.t, step };
  }, [layout, tour.body, tour.status, players?.body, trend.data]);

  const trendStatus = statusOf(trend);
  const trendIssue = preview
    ? undefined
    : trendStatus === "error" || trendStatus === "unavailable" || tour.body?.source === "error"
      ? t("proto.screen.trendIssue.source")
      : trend.data?.expired || tour.status === "stale" || behind(tour.body, trend.data)
        ? t("proto.screen.trendIssue.stale")
        : undefined;
  const vp = useViewport();

  const all = [...data.map.values()].flat();
  const seatCounts = countHealth(all.map((d) => d.health));
  const source = screenSource(tour.status, tour.body?.source, eventWAN.body?.source);
  // RC.4 D2: the online count over the unique seats of the layout. Unknown
  // (source failure, stale projection) is never shown as 0.
  const current = !preview && tour.status === "valid" && tour.body?.source !== "error";
  const countKnown = current && !unread(all.map((d) => d.status));
  const onlineSeats = all.filter(isOnline);
  const eventAvg = meanOf(onlineSeats.map((d) => d.rtt));
  // So are those of the lines and servers.
  const wanStale = eventWAN.status === "stale";
  const lines = (!preview ? (eventWAN.body?.lines ?? []) : []).map((l) => (wanStale && l.state === "ok" ? { ...l, state: "stale" as const } : l));
  const servers = (!preview ? (eventWAN.body?.servers ?? []) : []).map((s) => ({ ...s, name: s.name || t("proto.screen.chosenPing"), ...(wanStale ? { state: "stale" as const } : {}) }));
  // R03: a trend is drawn only for the probes the slots show now; after
  // servers or lines were added, removed, reordered or re-addressed an
  // older (or late) trend response is dropped, never drawn on another slot.
  const evData = sameSlots(evTrend.data?.probe_slots_id, eventWAN.body?.probe_slots_id) ? evTrend.data : undefined;
  const evEnd = evData ? Date.parse(evData.end) / 1000 : 0;
  const evStart = evData ? Date.parse(evData.start) / 1000 : 0;
  // The top band is bounded: about 4.5 % of the height per chart (48 px at
  // 1080p), server rows ≈ 2.2 %; more lines or servers make the cards
  // narrower, never the seats shorter.
  const bandChartH = Math.round(Math.min(120, Math.max(28, vp.h * 0.045)));
  const serverRowH = Math.round(Math.min(48, Math.max(16, vp.h * (servers.length > 5 ? 0.017 : 0.022))));

  const stageStatus = preview ? "valid" : statusOf(stage);
  if (!preview && stageStatus !== "valid") return <DataState status={stageStatus} testId="tournament-state" />;
  const header = (
    <header className="flex min-w-0 items-center gap-2 px-1" data-testid="screen-header">
      {lead}
      <h1 className="min-w-0 truncate text-[clamp(15px,min(1.15*var(--screen-w),2*var(--screen-h)),64px)] font-semibold text-slate-100" title={eventName} data-testid="screen-title">
        {preview ? (
          t(`proto.layouts.${layout?.id ?? "match-5v5"}` as "proto.layouts.match-5v5")
        ) : lead ? (
          <a className="hover:underline" href="#/infra" title={t("proto.nav.home")} data-testid="screen-exit">
            {eventName}
          </a>
        ) : (
          eventName
        )}
      </h1>
      {preview ? (
        <span className="rounded border border-sky-500/50 px-1.5 text-xs text-sky-300" data-testid="screen-preview">
          {t("live.stage.preview")}
        </span>
      ) : null}
      <span className="ml-auto inline-flex items-center gap-2">
        {!preview && live.polling && live.snap ? (
          <span className="rounded border border-bg-3 px-1.5 text-[clamp(11px,min(0.7*var(--screen-w),1.24*var(--screen-h)),36px)] text-slate-400" data-testid="screen-polling">
            {t("proto.screen.polling")}
          </span>
        ) : null}
        {!preview && tour.status !== "valid" ? (
          <span className="rounded border border-state-stale/60 px-1.5 text-[clamp(11px,min(0.7*var(--screen-w),1.24*var(--screen-h)),36px)] text-state-stale" data-testid="screen-seats-status" data-status={tour.status}>
            {t(`live.status.${tour.status}`)}
          </span>
        ) : null}
        {!preview && source && source !== "ok" ? (
          <span className={cn("rounded border px-1.5 text-[clamp(11px,min(0.7*var(--screen-w),1.24*var(--screen-h)),36px)]", sourceTone[source])} data-testid="screen-source" data-source={source}>
            {t(`proto.screen.source.${source}`)}
          </span>
        ) : !preview && source === "ok" ? (
          // Healthy source: nothing to read on the screen, the state stays
          // machine-readable for checks.
          <span hidden data-testid="screen-source" data-source="ok" />
        ) : null}
      </span>
    </header>
  );
  // With the addresses below the readings a small window has no room for three
  // rows of teams: they keep their height and the page scrolls.
  const rowMin = !wall && !preview && layout && layout.kind !== "match" ? Math.round(fontPx(layout.groups.flat().length <= 6 ? "six" : "large", vp.w, vp.h) * (2 + 2.8 * layout.teamSize) + 70) : 0;
  if (!layout) {
    return (
      <div className="flex h-full min-h-0 flex-col p-1.5" data-testid="tournament-screen" data-screen="event" data-layout="" data-wall={wall ? "true" : "false"}>
        {header}
        <DataState status="unconfigured" testId="tournament-unconfigured">
          <span className="text-xs">{t("live.stage.unconfiguredHint")}</span>
        </DataState>
      </div>
    );
  }
  // The seat runtime has another stage than the event (D-R03 blocks this at
  // Apply; seen only while a change is being applied).
  const mismatch = !preview && tour.body && tour.body.layout !== layout.id;
  const total = layout.groups.flat().length * layout.teamSize;
  return (
    <div
      className={cn("flex flex-col gap-1 p-1.5", !narrow && "h-full min-h-0")}
      data-testid="tournament-screen" data-screen="event"
      data-layout={layout.id}
      data-wall={wall ? "true" : "false"}
      data-seats={tour.status}
      data-trend={statusOf(trend)}
      data-step={data.step || undefined}
      data-ymax={PLAYER_TREND_MAX_MS}
      data-normal={seatCounts.normal}
      data-degraded={seatCounts.degraded}
      data-critical={seatCounts.critical}
      data-unknown={seatCounts.unknown}
    >
      {header}
      {mismatch ? (
        <p className="rounded border border-state-degraded/60 px-2 py-0.5 text-xs text-state-degraded" data-testid="screen-stage-mismatch">
          {t("live.stage.mismatch")}
        </p>
      ) : null}
      {!preview ? (
        <div className={cn("grid gap-1 text-[clamp(11px,min(0.72*var(--screen-w),1.28*var(--screen-h)),40px)]", narrow ? "grid-cols-1" : "items-stretch")} style={narrow ? undefined : { gridTemplateColumns: `auto ${lines.length ? `minmax(0, ${Math.max(1, lines.length) * 3}fr)` : ""} ${servers.length ? `minmax(0, ${servers.length > 5 ? 6 : 4}fr)` : ""}` }} data-testid="screen-band">
          {/* D2: the online count stands alone ("64 / 64"); the event
              average is its own compact figure, never inside the count. */}
          <div className="flex flex-col gap-1 tabular-nums">
            <div className="flex flex-1 flex-col justify-center border-t border-bg-3 px-3 py-1" data-testid="screen-online" data-online={countKnown ? onlineSeats.length : undefined} data-total={total}>
              <span className="text-slate-400">{t("proto.screen.online")}</span>
              {/* Both figures keep their room whatever they read: a wider one
                  would push the lines and servers and draw their curves anew. */}
              <span className="whitespace-nowrap text-[2.2em] font-semibold leading-tight text-slate-50" style={{ minWidth: `${2 * String(total).length + 2}ch` }} data-testid="screen-online-count">
                {countKnown ? onlineSeats.length : "—"}
                <span className="text-slate-500"> / {total}</span>
              </span>
            </div>
            <div className="flex items-baseline justify-between gap-2 whitespace-nowrap border-t border-bg-3 px-3 py-0.5" data-testid="screen-avg">
              <span className="text-slate-400">{t("proto.screen.eventAvg")}</span>
              <span className="min-w-[4.6em] text-right text-[1.15em] font-semibold text-slate-100" data-testid="screen-avg-value">{countKnown ? fmtMs(eventAvg) : "—"}</span>
            </div>
          </div>
          {lines.length ? (
            <div className="grid min-w-0 gap-1" style={{ gridTemplateColumns: `repeat(${narrow ? 1 : lines.length}, minmax(0, 1fr))` }} data-testid="screen-traffic" data-status={eventWAN.status} aria-label={t("proto.screen.traffic")}>
              {lines.map((l, i) => (
                <IspCard key={`${i}-${l.name}`} line={l} index={i} chartH={bandChartH} ping={probeSeries(evData?.lines, i, l.probe_newest, evData?.step_seconds, evEnd, evStart)} />
              ))}
            </div>
          ) : null}
          {servers.length ? <ServerList servers={servers} trend={evData?.servers} step={evData?.step_seconds} end={evEnd} start={evStart} rowH={serverRowH} /> : null}
        </div>
      ) : null}
      <div className={cn("grid gap-1", !narrow && "min-h-0 flex-1")} style={narrow ? undefined : { gridTemplateRows: `repeat(${rows.length}, minmax(${rowMin}px, 1fr))` }}>
        {rows.map((row, ri) => (
          <div key={ri} className={cn("grid gap-1", narrow ? "grid-cols-1 landscape:grid-cols-2" : "min-h-0")} style={narrow ? undefined : { gridTemplateColumns: `repeat(${row.length}, minmax(0, 1fr))` }} data-testid={`screen-row-${ri}`}>
            {row.map((team) => (
              <Team
                key={team}
                team={team}
                name={names[String(team)]}
                data={data.map.get(team) ?? []}
                t={data.t}
                shape={layout.kind === "match" ? "seat" : "team"}
                density={layout.kind === "match" ? "match" : layout.groups.flat().length <= 6 ? "six" : "large"}
                narrow={narrow}
                wall={wall || !!preview}
                preview={!!preview}
                ws={ws}
                trendIssue={trendIssue}
                counted={current}
                vw={vp.w}
                vh={vp.h}
              />
            ))}
          </div>
        ))}
      </div>
    </div>
  );
}

// The event screen as it will look, before the stage is applied: a whole 1080p
// screen made smaller, so every row, card and text has the place and the
// proportions it has there. A phone shows its own list.
export function StagePreview({ stage }: { stage: PreviewStage }) {
  return useNarrow() ? <TournamentScreen preview={stage} /> : <SmallScreen stage={stage} />;
}

function SmallScreen({ stage }: { stage: PreviewStage }) {
  const [box, { w }] = useSize<HTMLDivElement>();
  const k = w / PREVIEW.w;
  return (
    <div ref={box} className="relative w-full overflow-hidden rounded border border-bg-3" style={{ height: Math.round(k * PREVIEW.h) }} data-testid="stage-preview">
      <div
        className="absolute left-0 top-0 origin-top-left"
        style={{ width: PREVIEW.w, height: PREVIEW.h, transform: `scale(${k})`, "--screen-w": `${PREVIEW.w / 100}px`, "--screen-h": `${PREVIEW.h / 100}px` } as CSSProperties}
      >
        <ScreenSize.Provider value={PREVIEW}>
          <TournamentScreen preview={stage} />
        </ScreenSize.Provider>
      </div>
    </div>
  );
}

// The fullscreen switch (hidden while fullscreen): with the event name,
// which leads back to the console, the only controls of the event page.
export function EventLead() {
  const { t } = useTranslation();
  const [full, setFull] = useState(!!document.fullscreenElement);
  useEffect(() => {
    const on = () => setFull(!!document.fullscreenElement);
    document.addEventListener("fullscreenchange", on);
    return () => document.removeEventListener("fullscreenchange", on);
  }, []);
  if (full) return null;
  return (
    <span className="inline-flex shrink-0 items-center gap-1">
      <button
        type="button"
        className="inline-flex h-7 w-7 items-center justify-center text-slate-400 hover:bg-bg-2"
        onClick={goFull}
        title={t("proto.screen.enterFullscreen")}
        aria-label={t("proto.screen.enterFullscreen")}
        data-testid="screen-fullscreen"
      >
        <Maximize className="h-3.5 w-3.5" aria-hidden />
      </button>
    </span>
  );
}
