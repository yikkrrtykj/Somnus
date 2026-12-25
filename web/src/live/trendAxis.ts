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

// The p-th percentile (0..1) of the finite values; null without any.
export function percentile(values: readonly (number | null)[], p: number): number | null {
  const xs = values.filter((v): v is number => v !== null && Number.isFinite(v)).sort((a, b) => a - b);
  if (!xs.length) return null;
  const i = Math.min(xs.length - 1, Math.max(0, Math.ceil(p * xs.length) - 1));
  return xs[i] ?? null;
}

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
    // From the moment this target is probed at: a probe a little early or
    // late stays in its own step.
    const newest = s.points.at(-1)?.[0] ?? start;
    const at0 = start + ((((newest - start) % step) + step) % step);
    for (const [ts, rtt, l] of s.points) {
      const i = Math.round((ts - at0) / step);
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
    const last = seen.lastIndexOf(true);
    const missing = seen.map((x, i) => s.status === "ok" && first >= 0 && i >= first && i <= last && !x);
    at.set(s.key, { v, loss, missing });
  }
  return { t, at };
}
