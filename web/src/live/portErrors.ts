import type { PortSeries, Trouble } from "./ports";

// What kind of errors a port counted, from the reads of its error counters
// (internal/porterrors): only what the switch said, the rest is unknown.

export interface ErrorRead {
  at: string;
  in: number;
  out: number;
  kinds?: Record<string, number>;
}

export interface ErrorSource {
  port_id: string;
  port: string;
  member: boolean;
  total?: number | null;
  reads: ErrorRead[];
}

// The kinds in the order in which they explain an error; a symbol error can
// be the same packet as a checksum error, so it comes last.
const RX = ["fcs", "alignment", "too_long", "internal_rx", "symbol"] as const;
const TX = ["late", "excessive", "carrier", "internal_tx"] as const;
export type ErrorKind = (typeof RX)[number] | (typeof TX)[number];

// The remedy the kind points to.
export const CAUSE: Record<ErrorKind, "cable" | "duplex" | "mtu" | "switch"> = {
  fcs: "cable",
  alignment: "cable",
  symbol: "cable",
  too_long: "mtu",
  internal_rx: "switch",
  internal_tx: "switch",
  late: "duplex",
  excessive: "duplex",
  carrier: "duplex",
};

// Why errors have no kind: the switch counts them under none of its kinds,
// has no such counters, was not read before the errors, or is being read.
export type Unknown = "other" | "unsupported" | "unread" | "reading";

export interface Errors {
  rx: number;
  tx: number;
  kinds: { kind: ErrorKind; n: number }[];
  unknown: number;
  why?: Unknown;
  // No checksum error among them: the cable is not the likely cause.
  noFCS: boolean;
}

const sec = (r: ErrorRead) => Date.parse(r.at) / 1000;
// The series lags the switch by up to a poll; a read this much before the
// period surely has none of its errors.
const LAG = 60;
const zero: ErrorRead = { at: "", in: 0, out: 0, kinds: {} };

// The reads around a period: the last one before and the first one after it.
// A counter that went back was reset: it counted from zero.
export function around(reads: ErrorRead[], from: number, to: number): { before?: ErrorRead; after?: ErrorRead } {
  const before = reads.filter((r) => sec(r) <= from - LAG).at(-1);
  const after = reads.find((r) => sec(r) >= to) ?? reads.filter((r) => sec(r) > from - LAG).at(-1);
  if (before && after && (after.in < before.in || after.out < before.out)) return { before: zero, after };
  return { before, after };
}

export function errorsOf(x: { from: number; to: number; inErrors: number; outErrors: number }, reads: ErrorRead[], now: number): Errors {
  const none = (why: Unknown): Errors => ({ rx: x.inErrors, tx: x.outErrors, kinds: [], unknown: x.inErrors + x.outErrors, why, noFCS: false });
  const { before, after } = around(reads, x.from, x.to);
  const late = now - x.to < 180;
  if (!after) return none(late ? "reading" : "unread");
  if (!after.kinds || !Object.keys(after.kinds).length) return none("unsupported");
  const kinds = after.kinds;
  let was = before;
  if (!was) {
    // Not read before the errors: the counters still tell when these are
    // all errors the port ever counted, or all it counted are of one kind.
    const one = (list: readonly ErrorKind[], n: number) => n === 0 || list.some((k) => kinds[k] === n);
    if (after.in === x.inErrors && after.out === x.outErrors) was = zero;
    else if (after.in >= x.inErrors && after.out >= x.outErrors && one(RX, x.inErrors && after.in) && one(TX, x.outErrors && after.out)) {
      const pick = (list: readonly ErrorKind[], n: number, all: number) => list.filter((k) => n > 0 && kinds[k] === all).slice(0, 1).map((kind) => ({ kind, n }));
      return { rx: x.inErrors, tx: x.outErrors, kinds: [...pick(RX, x.inErrors, after.in), ...pick(TX, x.outErrors, after.out)], unknown: 0, noFCS: false };
    } else return none("unread");
  }
  const since = was;
  if (after.in - since.in + (after.out - since.out) < x.inErrors + x.outErrors && sec(after) < x.to) return none(late ? "reading" : "unread");
  const found: Errors["kinds"] = [];
  const take = (list: readonly ErrorKind[], left: number) => {
    for (const kind of list) {
      const n = Math.min(left, Math.max(0, (kinds[kind] ?? 0) - (since.kinds?.[kind] ?? 0)));
      if (n > 0) found.push({ kind, n });
      left -= n;
    }
    return left;
  };
  const unknown = take(RX, x.inErrors) + take(TX, x.outErrors);
  found.sort((a, b) => b.n - a.n);
  return { rx: x.inErrors, tx: x.outErrors, kinds: found, unknown, why: unknown ? "other" : undefined, noFCS: x.inErrors > 0 && kinds.fcs !== undefined && !found.some((k) => CAUSE[k.kind] === "cable") };
}

// Three errors in a quarter of an hour are the least that count as lasting,
// a hundred at once are worth a look (internal/infra LastingErrors).
export const LASTING = 3;
export const MANY = 100;

// courseOf: errors go on when they were counted in at least two thirds of
// the quarter of an hour that ends with the trouble.
export function courseOf(s: Pick<PortSeries, "t" | "step">, values: (number | null)[], x: Trouble): "lasting" | "many" | "single" {
  const span = Math.max(900, 3 * s.step);
  const thirds = [0, 0, 0];
  let inside = 0;
  s.t.forEach((t, i) => {
    const n = values[i] ?? 0;
    if (t > x.from && t <= x.to) inside += n;
    const age = x.to - t;
    if (n > 0 && age >= 0 && age < span) thirds[Math.min(2, Math.floor(age / (span / 3)))]! += n;
  });
  // A long trouble is judged as a whole as well: its end may be quiet.
  const long = x.to - x.from >= (2 * span) / 3 && inside >= LASTING;
  if (long || (thirds.filter((n) => n > 0).length >= 2 && thirds.reduce((a, b) => a + b, 0) >= LASTING)) return "lasting";
  return inside >= MANY ? "many" : "single";
}
