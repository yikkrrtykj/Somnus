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
// none, the spacing of the data itself (smallest positive gap), never a
// fixed period. 1 s is the floor.
export function trendStep(stepSeconds: number | undefined, times: readonly number[]): number {
  if (stepSeconds && stepSeconds > 0) return Math.max(1, Math.round(stepSeconds));
  let best = Infinity;
  const ts = [...times].sort((a, b) => a - b);
  for (let i = 1; i < ts.length; i++) {
    const d = (ts[i] ?? 0) - (ts[i - 1] ?? 0);
    if (d > 0 && d < best) best = d;
  }
  return Number.isFinite(best) ? Math.max(1, Math.round(best)) : 1;
}
