import { useQueries, useQuery } from "@tanstack/react-query";
import { api, ApiError } from "@/lib/api";
import { readQueue } from "./readQueue";

// B3-3 Ping history (GET /ping/history): raw probes up to 1 h, buckets
// beyond; one series per target and segment (a custom DNS generation is
// never merged with another). Unattributed ranges are not data (B3-R2-3).

export interface RawPoint {
  at: string;
  valid: boolean;
  ok: boolean;
  rtt_ms: number | null;
  // 0..1 since the point before, where the monitor pings densely.
  loss?: number;
}

export interface Bucket {
  from: string;
  to: string;
  probes: number;
  failures: number;
  scrape_failures: number;
  rtt_samples: number;
  rtt_min_ms: number | null;
  rtt_max_ms: number | null;
  rtt_avg_ms: number | null;
  rtt_median_ms?: number | null;
  rtt_p10_ms?: number | null;
  rtt_p90_ms?: number | null;
}

export interface Stats {
  probes: number;
  failures: number;
  loss: number | null;
  rtt_avg_ms: number | null;
  rtt_p95_ms: number | null;
  rtt_max_ms: number | null;
  percentile_source: string;
}

export interface Segment {
  generation: number;
  address: string;
  from: string;
  to: string;
  mode: "raw" | "aggregate";
  step_seconds?: number;
  stats: Stats;
  points?: RawPoint[];
  buckets?: Bucket[];
}

export interface HistorySeries {
  key: string;
  name: string;
  job: string;
  group: string;
  segments: Segment[];
  unattributed?: { from: string; to: string }[];
}

export interface HistoryResult {
  start: string;
  end: string;
  series: HistorySeries[];
}

// windowOf is the [start, end] (Unix seconds) a history result was read for.
export function windowOf(r: HistoryResult | undefined): [number, number] | undefined {
  if (!r) return undefined;
  const a = Date.parse(r.start) / 1000;
  const b = Date.parse(r.end) / 1000;
  return Number.isFinite(a) && Number.isFinite(b) && b > a ? [a, b] : undefined;
}

const iso = (s: number) => new Date(s * 1000).toISOString().replace(/\.\d{3}Z$/, "Z");

const queue = readQueue(2, (e) => e instanceof ApiError && e.status === 429);

function readHistory(ws: string | undefined, keys: string[], start: number, end: number, signal: AbortSignal): Promise<HistoryResult> {
  const q = new URLSearchParams();
  for (const k of keys) q.append("target", k);
  q.set("start", iso(start));
  q.set("end", iso(end));
  return queue(
    () => api<HistoryResult>("GET", `/api/v2/workspaces/${encodeURIComponent(ws ?? "")}/ping/history?${q.toString()}`, undefined, signal),
    () => signal.aborted,
  );
}

export function useHistory(ws: string | undefined, keys: string[], from: number, to: number, live: boolean) {
  // LIVE windows move: round to 10 s so concurrent views share the read.
  const end = live ? Math.floor(to / 10) * 10 : to;
  const start = live ? end - (to - from) : from;
  return useQuery<HistoryResult>({
    queryKey: ["ping-history", ws, keys.join(","), start, end],
    enabled: !!ws && keys.length > 0 && end > start,
    refetchInterval: live ? 15_000 : false,
    placeholderData: (prev) => prev,
    retry: false,
    queryFn: ({ signal }) => readHistory(ws, keys, start, end, signal),
  });
}

// MAX_TARGETS is the per-request target bound of GET /ping/history.
export const MAX_TARGETS = 4;

// useHistoryMany reads the history of many targets in requests of at most
// MAX_TARGETS keys (the server bound), sharing the 10 s LIVE rounding so
// every card of a wall reads one consistent window.
export function useHistoryMany(ws: string | undefined, keys: string[], from: number, to: number, live: boolean) {
  const end = live ? Math.floor(to / 10) * 10 : to;
  const start = live ? end - (to - from) : from;
  const chunks: string[][] = [];
  for (let i = 0; i < keys.length; i += MAX_TARGETS) chunks.push(keys.slice(i, i + MAX_TARGETS));
  const results = useQueries({
    queries: chunks.map((c) => ({
      queryKey: ["ping-history", ws, c.join(","), start, end],
      enabled: !!ws && end > start,
      refetchInterval: live ? 15_000 : (false as const),
      placeholderData: (prev: HistoryResult | undefined) => prev,
      retry: false,
      queryFn: ({ signal }: { signal: AbortSignal }) => readChunk((keys) => readHistory(ws, keys, start, end, signal), c),
    })),
  });
  const byKey = new Map<string, HistorySeries>();
  let loading = false;
  let failed = 0;
  for (const r of results) {
    if (r.data) for (const s of r.data.series) byKey.set(s.key, s);
    else if (r.isLoading) loading = true;
    else if (r.error) failed++;
  }
  return { byKey, loading, failed, window: end > start ? ([start, end] as [number, number]) : undefined };
}

// readChunk reads one request of keys. The server refuses a whole request
// when one key is not attributable to the Workspace (409 conflict, B3-R2-3:
// e.g. an infrastructure target whose device is not verified yet). That one
// key must not blank the trends of the others in its chunk: the chunk is
// then read key by key, and only the refused keys stay without history.
// Any other error, or every key refused, fails the chunk as before.
export async function readChunk(read: (keys: string[]) => Promise<HistoryResult>, keys: string[]): Promise<HistoryResult> {
  try {
    return await read(keys);
  } catch (e) {
    if (!(e instanceof ApiError) || e.code !== "conflict" || keys.length < 2) throw e;
  }
  const parts = await Promise.allSettled(keys.map((k) => read([k])));
  const ok = parts.filter((r): r is PromiseFulfilledResult<HistoryResult> => r.status === "fulfilled").map((r) => r.value);
  const other = parts.find((r): r is PromiseRejectedResult => r.status === "rejected" && !(r.reason instanceof ApiError && r.reason.code === "conflict"));
  if (other) throw other.reason;
  const first = ok[0];
  if (!first) throw (parts[0] as PromiseRejectedResult).reason;
  return { start: first.start, end: first.end, series: ok.flatMap((r) => r.series) };
}

export interface Flat {
  t: number[];
  rtt: (number | null)[];
  // loss per point, 0 to 1; null no valid probe / no data
  loss: (number | null)[];
  // The probe itself, or every one of a bucket, went unanswered.
  dead: boolean[];
}

// flatten: every segment's points (raw) or buckets (aggregate) on their
// own real timestamps, in time order; a gap between segments stays a gap.
export function flatten(s: HistorySeries | undefined): Flat {
  const rows: [number, number | null, number | null, boolean][] = [];
  for (const seg of s?.segments ?? []) {
    if (seg.mode === "raw") {
      for (const p of seg.points ?? []) {
        const t = Math.floor(Date.parse(p.at) / 1000);
        rows.push([t, p.valid && p.ok ? p.rtt_ms : null, p.valid ? (p.loss ?? (p.ok ? 0 : 1)) : null, p.valid && !p.ok]);
      }
    } else {
      for (const b of seg.buckets ?? []) {
        const t = Math.floor(Date.parse(b.from) / 1000);
        rows.push([t, b.rtt_avg_ms, b.probes > 0 ? b.failures / b.probes : null, b.probes > 0 && b.failures === b.probes]);
      }
    }
  }
  rows.sort((a, b) => a[0] - b[0]);
  return { t: rows.map((r) => r[0]), rtt: rows.map((r) => r[1]), loss: rows.map((r) => r[2]), dead: rows.map((r) => r[3]) };
}

// Smoke is the latency as SmokePing draws it: the median of the answers, with
// where the others lay behind it. One slow answer shows as smoke and leaves
// the line where it is; when most are slow, the line rises.
export interface Smoke {
  t: number[]; // the middle of each step
  // The median of the last minute (of the step, if that is longer), which is
  // the number beside the chart too: a switch that answers pings only every
  // 10 ms makes a shorter one jump.
  mid: (number | null)[];
  // Seconds per step; 0: too few probes to a step, every one has a moment of
  // its own and there is no smoke.
  step: number;
  // Every answer itself, with step 0.
  own: (number | null)[];
  lo: (number | null)[];
  hi: (number | null)[];
  // Eight of ten answers lie between these.
  p10: (number | null)[];
  p90: (number | null)[];
  loss: (number | null)[];
}

// Reading is a pushed result: the newest probe of a target.
export interface Reading {
  t: number; // Unix seconds
  rtt: number | null;
}

// lastMinutes is the course of a list row: SPARK steps of SPARK_S seconds, the
// last of them the one the newest reading of the screen (end) is in. What was
// pushed since the history was read goes on from it.
export const SPARK = 60;
export const SPARK_S = 15;
export interface Course {
  rtt: number[][];
  lost: boolean[];
}
export function lastMinutes(past: Flat, own: readonly Reading[], end: number): Course {
  const c: Course = { rtt: Array.from({ length: SPARK }, () => []), lost: new Array(SPARK).fill(false) };
  const first = Math.floor(end / SPARK_S) - SPARK + 1;
  const put = (t: number, rtt: number | null, lost: boolean) => {
    const i = Math.floor(t / SPARK_S) - first;
    if (t > end || i < 0) return;
    if (rtt !== null) c.rtt[i]?.push(rtt);
    if (lost) c.lost[i] = true;
  };
  past.t.forEach((t, i) => put(t, past.rtt[i] ?? null, (past.loss[i] ?? 0) > 0));
  const read = past.t.at(-1) ?? -Infinity;
  for (const r of own) if (r.t > read) put(r.t, r.rtt, r.rtt === null);
  return c;
}

const STEPS = [10, 15, 20, 30, 60];
// At most this many steps to a chart, at least this many probes to a step.
const MAX_STEPS = 120;
const MIN_PROBES = 4;

// smokeStep is the step for probes every so many seconds over span seconds,
// 0 to draw them as they are.
export function smokeStep(span: number, every: number): number {
  const step = STEPS.find((x) => span / x <= MAX_STEPS) ?? 60;
  return span >= 600 && every > 0 && step / every >= MIN_PROBES ? step : 0;
}

// recent: the loss of the ten seconds up to every point, as the pages tell it
// beside the chart. A single lost ping is a low bar, not a tall one.
function recent(f: Flat): (number | null)[] {
  let from = 0;
  return f.loss.map((l, i) => {
    if (l === null) return null;
    while ((f.t[from] ?? 0) <= (f.t[i] ?? 0) - 10) from++;
    const w = f.loss.slice(from, i + 1).filter((x): x is number => x !== null);
    return w.reduce((a, b) => a + b, 0) / w.length;
  });
}

const MINUTE = 60;

// lastMinute: the median of the answers of the minute up to every moment. The
// first minute read, and a step only just begun, have the whole minute too.
function lastMinute(f: Flat, until: number[]): (number | null)[] {
  let [from, to] = [0, 0];
  const [first, last] = [(f.t[0] ?? 0) + MINUTE - 1, f.t.at(-1) ?? 0];
  return until.map((x) => {
    const end = Math.min(Math.max(x, first), last);
    while (to < f.t.length && (f.t[to] ?? 0) <= end) to++;
    while (from < to && (f.t[from] ?? 0) <= end - MINUTE) from++;
    return rank(f.rtt.slice(from, to).filter((x): x is number => x !== null).sort((a, b) => a - b), 0.5);
  });
}

const rank = (sorted: number[], q: number) => sorted[Math.max(0, Math.ceil(q * sorted.length) - 1)] ?? null;

// smoke: one series over the window it was read for. Steps begin at whole
// multiples of their length, so a live chart moves on without its bygone
// steps changing.
export function smoke(s: HistorySeries | undefined, window: [number, number] | undefined): Smoke {
  const segs = s?.segments ?? [];
  const f = flatten(s);
  const out: Smoke = { t: [], mid: [], step: 0, own: [], lo: [], hi: [], p10: [], p90: [], loss: [] };
  const push = (t: number, v: [number | null, number | null, number | null, number | null, number | null], loss: number | null) => {
    out.t.push(t);
    [out.mid, out.lo, out.hi, out.p10, out.p90].forEach((a, i) => a.push(v[i] ?? null));
    out.loss.push(loss);
  };
  const buckets = segs.some((x) => x.mode !== "raw") ? segs.flatMap((x) => (x.buckets ?? []).map((b) => ({ b, step: x.step_seconds ?? 60 }))) : null;
  if (buckets) {
    // A short segment (an address that was only just resolved) beside long
    // ones comes as probes: they are not drawn on the coarse steps.
    for (const { b, step } of buckets) {
      out.step = step;
      push((Date.parse(b.from) + Date.parse(b.to)) / 2000, [b.rtt_median_ms ?? b.rtt_avg_ms, b.rtt_min_ms, b.rtt_max_ms, b.rtt_p10_ms ?? null, b.rtt_p90_ms ?? null], b.probes > 0 ? b.failures / b.probes : null);
    }
    return out;
  }
  const span = window ? window[1] - window[0] : (f.t[f.t.length - 1] ?? 0) - (f.t[0] ?? 0);
  const every = f.t.slice(1).map((x, i) => x - (f.t[i] ?? 0)).sort((a, b) => a - b);
  const step = smokeStep(span, every[every.length >> 1] ?? 0);
  if (!step) return { ...out, t: f.t, mid: lastMinute(f, f.t).map((m, i) => (f.rtt[i] === null ? null : m)), own: f.rtt, loss: segs.some((x) => x.points?.some((p) => p.loss !== undefined)) ? recent(f) : f.loss };
  out.step = step;
  for (let i = 0; i < f.t.length; ) {
    const k = Math.floor((f.t[i] ?? 0) / step);
    const rtt: number[] = [];
    let probes = 0;
    let lost = 0;
    for (; i < f.t.length && Math.floor((f.t[i] ?? 0) / step) === k; i++) {
      const [v, l] = [f.rtt[i] ?? null, f.loss[i] ?? null];
      if (v !== null) rtt.push(v);
      if (l !== null) probes++;
      if (l) lost += l;
    }
    rtt.sort((a, b) => a - b);
    // A step without a probe that ended before the next one is a gap.
    const last = out.t[out.t.length - 1];
    if (last !== undefined && k * step + step / 2 - last > step * 1.5) push(last + step, [null, null, null, null, null], null);
    push(k * step + step / 2, [null, rtt[0] ?? null, rtt[rtt.length - 1] ?? null, rank(rtt, 0.1), rank(rtt, 0.9)], probes ? lost / probes : null);
  }
  // A step without an answer has no line, whatever came before it.
  out.mid = lastMinute(f, out.t.map((x) => x + step / 2 - 0.001)).map((m, i) => (out.lo[i] === null ? null : m));
  return out;
}

// align puts the values of several targets, each probed at moments of its
// own, on one time axis. A moment of another target is undefined: the line
// goes on across it. null stays a gap.
export function align(axis: number[], own: number[], values: (number | null)[]): (number | null | undefined)[] {
  const at = new Map(own.map((x, i) => [x, values[i] ?? null]));
  return axis.map((x) => at.get(x));
}

// outages: runs of at least `min` lost probes in a row (a fully lost
// bucket counts as lost), with their real start and end. By the probes, not
// the dense pings: those also tell the part of a step before the cable was
// out, and one of them may get through.
export function outages(f: Flat, min = 3): { from: number; to: number; n: number }[] {
  const out: { from: number; to: number; n: number }[] = [];
  let start = -1;
  const close = (i: number) => {
    if (start >= 0 && i - start >= min) out.push({ from: f.t[start] ?? 0, to: f.t[i - 1] ?? 0, n: i - start });
    start = -1;
  };
  f.dead.forEach((x, i) => {
    if (x) {
      if (start < 0) start = i;
    } else close(i);
  });
  close(f.dead.length);
  return out;
}
