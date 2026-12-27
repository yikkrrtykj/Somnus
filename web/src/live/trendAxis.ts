// RC.4 D5: the player trend axis is fixed at 0-10 ms for every seat and
// team of the event screen (LAN events: normal latency is a few ms). It
// replaces the RC.3 ladder. Values over the top are only clipped when
// drawn: they stay visible as markers with their real value (Chart
// overLimit) and every statistic uses the real samples.
//
// Pure functions: no React, no clock of their own (tested in
// e2e/trend-axis.spec.ts).

export const PLAYER_TREND_MAX_MS = 10;
// The product's latency levels (internal/players/seats.go LatencyWarnMs /
// LatencyBadMs). Health comes from the projection, never from the axis;
// lines above the axis top are not drawn.
export const LATENCY_WARN_MS = 40;
export const LATENCY_BAD_MS = 80;

// The mean of the measured values (null without any): failed probes have
// no RTT and never count as 0 ms.
export function meanOf(values: readonly (number | null)[]): number | null {
  let sum = 0;
  let n = 0;
  for (const v of values) {
    if (v === null || !Number.isFinite(v)) continue;
    sum += v;
    n++;
  }
  return n ? sum / n : null;
}

// One aligned point of a seat on the trend grid.
//   rtt: measured round trip (null: no reply or no sample)
//   loss: 0..1 measured loss of the bucket (null: no sample)
// Real loss is loss > 0 from the measurement itself; a missing sample has
// neither value and is never counted as loss (a null RTT alone says
// nothing about loss).
export type SampleKind = "ok" | "loss" | "missing";

export function sampleKind(rtt: number | null, loss: number | null): SampleKind {
  if (loss !== null && loss > 0) return "loss";
  if (rtt === null && loss === null) return "missing";
  return "ok";
}

// The probe step to grid the trend on: the projection's step_seconds; with
// none, the usual spacing within one series, never a fixed period. Every
// target is probed at its own moment, so the times of two series say nothing
// about the step. 1 s is the floor.
export function trendStep(stepSeconds: number | undefined, series: readonly (readonly number[])[]): number {
  if (stepSeconds && stepSeconds > 0) return Math.max(1, Math.round(stepSeconds));
  const steps = series.flatMap((times) => {
    const ts = [...times].sort((a, b) => a - b);
    const gaps = ts.slice(1).map((x, i) => x - (ts[i] ?? x)).filter((d) => d > 0).sort((a, b) => a - b);
    return gaps.length ? [gaps[(gaps.length - 1) >> 1] ?? 1] : [];
  });
  return steps.length ? Math.max(1, Math.round(Math.min(...steps))) : 1;
}

// The trends of several targets on one time grid: a value per step, the
// steps with a loss, and the steps without any sample (never counted as
// loss).
export interface GridSeries {
  key: string;
  status: string;
  points: readonly (readonly [number, number | null, number | null])[];
}
export interface GridLine {
  v: (number | null)[];
  // How much was lost in the step, 0 to 1.
  loss: number[];
  missing: boolean[];
}

export function grid(seats: GridSeries[], step: number, end: number, windowS: number) {
  const at = new Map<string, GridLine>();
  if (!seats.some((s) => s.points.length)) return { t: [] as number[], at };
  const stop = Math.floor(end / step) * step;
  const start = stop - Math.floor(windowS / step) * step;
  const n = Math.min(2000, Math.floor((stop - start) / step) + 1);
  const t = Array.from({ length: n }, (_, i) => start + i * step);
  for (const s of seats) {
    const v: (number | null)[] = new Array(n).fill(null);
    const loss: number[] = new Array(n).fill(0);
    const seen: boolean[] = new Array(n).fill(false);
    // Counted back from the newest probe, which stands in the last step while
    // no other one is due: a probe a little early or late stays in its own.
    const newest = s.points.at(-1)?.[0] ?? start;
    const last = n - 1 - Math.max(0, Math.floor((end - newest) / step));
    for (const [ts, rtt, l] of s.points) {
      const i = last - Math.round((newest - ts) / step);
      if (i < 0 || i >= n) continue;
      const kind = sampleKind(rtt, l);
      if (kind === "missing") continue;
      seen[i] = true;
      if (rtt !== null) v[i] = rtt;
      if (kind === "loss") loss[i] = Math.max(loss[i] ?? 0, l ?? 0);
    }
    // Missing only inside the span the series has data for: before its
    // first sample nothing was expected yet (a seat bound mid-window), and
    // after its last one the history is not written yet (the series' own
    // state says when it stopped: stale, offline, source failure).
    const first = seen.indexOf(true);
    const until = seen.lastIndexOf(true);
    const missing = seen.map((x, i) => s.status === "ok" && first >= 0 && i >= first && i <= until && !x);
    at.set(s.key, { v, loss, missing });
  }
  return { t, at };
}

export type Point = readonly [number, number | null, number | null];

// upToNewest continues a history that was read some time ago with the newest
// probes, those the number beside the curve is from, and ends it with them.
export function upToNewest(points: readonly Point[], newest: readonly Point[] | undefined): readonly Point[] {
  const end = newest?.at(-1)?.[0];
  if (!newest || end === undefined) return points;
  const own = points.filter((p) => p[0] <= end + 0.0005);
  const read = own.at(-1)?.[0] ?? -Infinity;
  return [...own, ...newest.filter((p) => p[0] > read + 0.0005)];
}
