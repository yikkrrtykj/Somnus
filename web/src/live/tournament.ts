import { useEffect, useRef } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError, api } from "@/lib/api";
import { heardFrom } from "@/lib/clock";
import { expiredAt, useLive, type DataStatus, type DomainView } from "./live";

// V2.0-D tournament data. D-R01: the event view, its fullscreen and the
// big screen take the stage (layout + team order) from one source, the big
// screen projection (bigscreen.layout / stage_groups of the applied
// configuration); seats come from the tournament projection (safe for the big screen:
// no address, MAC or port) and their trend from the trend projection.

export interface StageProjection {
  workspace_name: string;
  stage_layout: string;
  stage_groups?: number[][] | null;
  // Issue #224: players per team set for this event (0/absent: layout default).
  team_size?: number;
  language: string;
  freshness: string;
  // RC.4 F: team number ("1".."N") -> display name; absent: TEAM nn.
  team_names?: Record<string, string>;
}

export interface ProjectionSeat {
  seat: number;
  status: string;
  network?: string;
  latency_level: string;
  rtt_ms: number | null;
  // RC.4 D3: mean RTT of the successful probes of the loss window (a
  // failed probe never counts as 0 ms).
  rtt_mean_ms?: number | null;
  // VB-02: loss (0..1) of the entry the status was decided on.
  loss?: number | null;
  // Another PC is on the same seat's port of a spare switch.
  second_pc?: boolean;
  // Why an offline seat does not answer, and its last answer.
  cause?: "switch" | "cable" | "silent";
  since?: string;
}

// A switch that is down and the seats it took along.
export interface ProjectionOutage {
  name: string;
  teams: number[];
  seats: number;
  since?: string;
}

export interface TournamentProjection {
  version: number;
  computed_at: string;
  valid_until: string;
  layout: string;
  team_size: number;
  rows: number[][];
  teams: { team: number; seats: ProjectionSeat[] }[];
  // UX-03: player-ping data source: ok, error (query failed) or
  // no_samples (no probed seat has a current sample).
  source?: "ok" | "error" | "no_samples";
  counts: Record<string, number>;
  outages?: ProjectionOutage[];
}

// [unix seconds, rtt ms | null, loss 0..1 | null]
export type TrendPoint = [number, number | null, number | null];

export interface TrendSeat {
  team: number;
  seat: number;
  status: "ok" | "no_target" | "unattributed" | "unavailable";
  points: TrendPoint[];
}

export interface TrendProjection {
  start: string;
  end: string;
  range: string;
  players_version: number;
  mode: string;
  step_seconds?: number;
  seats: TrendSeat[];
  unavailable: number;
  // The last minute only: the readings the curves end with.
  projection?: TournamentProjection;
}

const wsPath = (ws: string) => `/api/v2/workspaces/${encodeURIComponent(ws)}`;

export function statusOf(q: { isLoading: boolean; error: unknown; data?: unknown }): DataStatus {
  if (q.data !== undefined) return "valid";
  if (q.isLoading) return "loading";
  const e = q.error;
  if (e instanceof ApiError) {
    if (e.status === 401 || e.status === 403 || e.status === 404) return "denied";
    if (e.status === 503) return e.reason === "workspace_unconfigured" ? "unconfigured" : "unavailable";
  }
  return e ? "error" : "loading";
}

// The stage every tournament screen draws (D-R01). Refetched so an applied
// change reaches open screens without a reload (D-R04).
// RC.4 H4: the live stream's stage domain (layout, positions, names, event
// name; safe for the big screen) announces an applied display change, so open screens
// refetch at once instead of at the next poll.
export function useStage(ws?: string) {
  const qc = useQueryClient();
  const live = useLive(ws);
  const pushed = live.snap?.domains.stage;
  const key = pushed?.available ? JSON.stringify(pushed.body) : "";
  useEffect(() => {
    if (ws && key) void qc.invalidateQueries({ queryKey: ["stage", ws] });
  }, [qc, ws, key]);
  return useQuery({
    queryKey: ["stage", ws],
    enabled: !!ws,
    refetchInterval: 10_000,
    queryFn: ({ signal }) => api<StageProjection>("GET", `${wsPath(ws ?? "")}/projections/bigscreen`, undefined, signal),
  });
}

// The seats are probed every two seconds. The screen moves on once in that
// time, whichever half of them the readings pushed in between are from.
export const BEAT_MS = 2_000;
const beatOf = (p: TournamentProjection) => Math.floor(Date.parse(p.computed_at) / BEAT_MS);

// The readings wait for their curves this long. Without curves (the history
// does not answer) they are shown alone.
export const HOLD_MS = 5_000;

// inStep chooses the readings to draw beside the curves of trend: those that
// came with them, so that a number and its curve change in one step. pushed
// are the newest readings.
export function inStep(pushed: DomainView<TournamentProjection>, trend: TrendProjection | undefined, now: number): DomainView<TournamentProjection> {
  const own = trend?.projection;
  if (!own || (pushed.status !== "valid" && pushed.status !== "stale") || !pushed.body) return pushed;
  if (pushed.body.layout !== own.layout || pushed.body.team_size !== own.team_size) return pushed;
  if (behind(pushed.body, trend)) return pushed;
  return { status: expiredAt(own.valid_until, now) ? "stale" : "valid", body: own, computedAt: own.computed_at, validUntil: own.valid_until };
}

// behind: the curves of trend stopped while the readings went on.
export function behind(p: TournamentProjection | undefined, trend: TrendProjection | undefined): boolean {
  return !!p && !!trend?.projection && Date.parse(p.computed_at) - Date.parse(trend.projection.computed_at) > HOLD_MS;
}

// useTrend reads the last minute of the seats with every beat of the pushed
// readings, and by itself while none are pushed.
export function useTrend(ws: string | undefined, pushed: TournamentProjection | undefined, live: boolean) {
  const q = useQuery({
    queryKey: ["trend", ws, "1m"],
    enabled: !!ws,
    refetchInterval: live ? HOLD_MS : BEAT_MS,
    retry: false,
    queryFn: async ({ signal }) => {
      const r = await fetch(`${wsPath(ws ?? "")}/projections/tournament/trend?range=1m`, { credentials: "same-origin", signal, headers: { Accept: "application/json" } });
      heardFrom(r);
      const j = (await r.json().catch(() => null)) as { data?: TrendProjection; expired?: boolean; error?: { code?: string; reason?: string } } | null;
      if (!r.ok || !j?.data) throw new ApiError(r.status, j?.error?.code ?? "internal", j?.error?.reason, null);
      return { ...j.data, expired: !!j.expired };
    },
  });
  // One read a beat, and none while one is under way.
  const asked = useRef<number>();
  const { refetch, isFetching } = q;
  const beat = pushed ? beatOf(pushed) : undefined;
  const shown = q.data?.projection ? beatOf(q.data.projection) : undefined;
  useEffect(() => {
    if (!live || !ws || beat === undefined || isFetching || document.hidden || beat === asked.current || (shown !== undefined && shown === beat)) return;
    asked.current = beat;
    void refetch();
  }, [live, ws, beat, shown, isFetching, refetch]);
  return q;
}

// RC.4 E1/E4: the Ping history of the event screen's ISP gateway probes
// and game servers, by screen slot (safe for the big screen: no address or key).
export interface EventTrendSeries {
  slot: number;
  status: "ok" | "no_target" | "unattributed" | "unavailable";
  points: TrendPoint[];
}

export interface EventTrend {
  probe_slots_id?: string;
  start: string;
  end: string;
  step_seconds?: number;
  lines: EventTrendSeries[];
  servers: EventTrendSeries[];
}

// R03: an event trend belongs to the slots of one probe set; both IDs must
// be present and equal (a missing ID is never a match).
export function sameSlots(trend: string | undefined, wan: string | undefined): boolean {
  return !!trend && !!wan && trend === wan;
}

export function useEventTrend(ws: string | undefined, enabled = true) {
  return useQuery({
    queryKey: ["event-trend", ws],
    enabled: !!ws && enabled,
    refetchInterval: 15_000,
    retry: false,
    queryFn: async ({ signal }) => {
      const r = await fetch(`${wsPath(ws ?? "")}/projections/event/trend?range=15m`, { credentials: "same-origin", signal, headers: { Accept: "application/json" } });
      heardFrom(r);
      const j = (await r.json().catch(() => null)) as { data?: EventTrend; error?: { code?: string; reason?: string } } | null;
      if (!r.ok || !j?.data) throw new ApiError(r.status, j?.error?.code ?? "internal", j?.error?.reason, null);
      return j.data;
    },
  });
}

// RC.4 D2: a seat is online while it is measured as reachable (online,
// loss or high latency); every other status (red grace, long offline,
// unbound, unconfirmed, conflict, stale) is not.
export const ONLINE_STATUSES = new Set(["online", "loss", "latency"]);

// Nothing was measured: seats that should answer have no reading, and no seat
// has one. Their count is unknown then, not 0.
export function unread(statuses: (string | undefined)[]): boolean {
  return statuses.includes("stale") && !statuses.some((s) => s === "offline" || s === "offline_expired" || (s !== undefined && ONLINE_STATUSES.has(s)));
}

// Seat health for the counts and colours (D-R02). Only an online seat with
// a measured good RTT is healthy: unknown, stale, unbound, unconfirmed and
// not configured seats are never counted as healthy.
export type SeatHealth = "normal" | "degraded" | "critical" | "unknown" | "unconfigured";

export function seatHealth(status: string | undefined, latency: string | undefined): SeatHealth {
  switch (status) {
    case "online":
      return latency === "good" ? "normal" : latency === "warn" ? "degraded" : latency === "bad" ? "critical" : "unknown";
    case "loss":
      return "degraded";
    case "latency":
    case "offline":
    case "duplicate_ip":
    case "duplicate_mac":
    case "position_conflict":
      return "critical";
    case "not_configured":
      return "unconfigured";
    default:
      // stale, discovered_unconfirmed, not_discovered, unknown statuses
      return "unknown";
  }
}

export interface HealthCounts {
  normal: number;
  degraded: number;
  critical: number;
  unknown: number;
  unconfigured: number;
}

export function countHealth(xs: SeatHealth[]): HealthCounts {
  const c: HealthCounts = { normal: 0, degraded: 0, critical: 0, unknown: 0, unconfigured: 0 };
  for (const x of xs) c[x]++;
  return c;
}
