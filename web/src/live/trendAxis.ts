// UI-R2 (O1/O2): the tournament trend axis. One value axis for every seat
// and team of the event screen, so a taller line always means a higher
// latency; its top is a step of a fixed ladder chosen from the data, and
// it rises at once but falls only after the lower step has sufficed for a
// hold time (no flapping on a single spike). Values over the top stay
// visible as clipped markers with their real value (Chart overLimit).
//
// Pure functions: no React, no clock of their own (tested in
// e2e/trend-axis.spec.ts).

export const LADDER_MS = [100, 150, 200, 300, 500] as const;
export const LADDER_HOLD_S = 300;
// The product's latency levels (internal/players/seats.go LatencyWarnMs /
// LatencyBadMs). Drawn as reference lines; health itself comes from the
// projection, never from these lines.
export const LATENCY_WARN_MS = 40;
export const LATENCY_BAD_MS = 80;
// Headroom over the robust peak so a line does not sit on the frame.
const HEADROOM = 1.15;

// The p-th percentile (0..1) of the finite values; null without any.
export function percentile(values: readonly (number | null)[], p: number): number | null {
  const xs = values.filter((v): v is number => v !== null && Number.isFinite(v)).sort((a, b) => a - b);
  if (!xs.length) return null;
  const i = Math.min(xs.length - 1, Math.max(0, Math.ceil(p * xs.length) - 1));
  return xs[i] ?? null;
}

// The axis top the data needs: the largest per-seat P95, with headroom,
// rounded up to a ladder step (the top step when even that is exceeded;
// the excess is then shown as markers). Per-seat P95 keeps one spike from
// moving the whole event's axis; a seat that is high most of the time
// does move it.
export function ladderNeed(seats: readonly (readonly (number | null)[])[]): number {
  let peak = 0;
  for (const s of seats) {
    const p = percentile(s, 0.95);
    if (p !== null && p > peak) peak = p;
  }
  const want = peak * HEADROOM;
  return LADDER_MS.find((v) => v >= want) ?? 500;
}

export interface LadderState {
  top: number;
  // since: when the data first needed less than `top` without interruption
  // (null while the current top is still needed).
  lowerSince: number | null;
}

export const LADDER_START: LadderState = { top: LADDER_MS[0], lowerSince: null };

// Next axis state at `now` (unix seconds): up at once, down to the needed
// step only after it has sufficed for LADDER_HOLD_S.
export function nextLadder(prev: LadderState, need: number, now: number, holdS = LADDER_HOLD_S): LadderState {
  if (need >= prev.top) return { top: need, lowerSince: null };
  const since = prev.lowerSince ?? now;
  if (now - since >= holdS) return { top: need, lowerSince: null };
  return { top: prev.top, lowerSince: since };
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
