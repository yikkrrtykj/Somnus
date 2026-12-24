import { expect, test } from "@playwright/test";
import { courseOf, errorsOf, type ErrorRead } from "../src/live/portErrors";
import { portSeries, troubles } from "../src/live/ports";

// What kind of errors a port counted (no browser).

const T = 1_700_000_000;
const read = (at: number, n: number, kinds?: Record<string, number>, out = 0): ErrorRead => ({ at: new Date((T + at) * 1000).toISOString(), in: n, out, kinds });
const none = { fcs: 0, alignment: 0, too_long: 0, internal_rx: 0, symbol: 0, late: 0, excessive: 0, carrier: 0, internal_tx: 0 };
const x = (n: number, out = 0) => ({ from: T + 600, to: T + 660, inErrors: n, outErrors: out });
const later = T + 3600;

test("the kind comes from what the counters did across the trouble", () => {
  // Read before and after.
  expect(errorsOf(x(5), [read(500, 10, { ...none, fcs: 10 }), read(700, 15, { ...none, fcs: 14 })], later)).toEqual({ rx: 5, tx: 0, kinds: [{ kind: "fcs", n: 4 }], unknown: 1, why: "other", noFCS: false });
  expect(errorsOf(x(0, 3), [read(500, 0, none), read(700, 0, { ...none, late: 3 }, 3)], later)).toMatchObject({ tx: 3, kinds: [{ kind: "late", n: 3 }], unknown: 0 });
  // A symbol error is the same packet as a checksum error.
  expect(errorsOf(x(5), [read(500, 0, none), read(700, 5, { ...none, fcs: 5, symbol: 9 })], later)).toMatchObject({ kinds: [{ kind: "fcs", n: 5 }], unknown: 0 });
  // The counters were cleared: they count from zero.
  expect(errorsOf(x(2), [read(500, 900, { ...none, fcs: 900 }), read(700, 2, { ...none, alignment: 2 })], later)).toMatchObject({ kinds: [{ kind: "alignment", n: 2 }], unknown: 0 });
});

test("one received error that the switch counts under no kind", () => {
  // The port was not read before its first error, but counted nothing else.
  expect(errorsOf(x(1), [read(700, 1, none)], later)).toEqual({ rx: 1, tx: 0, kinds: [], unknown: 1, why: "other", noFCS: true });
});

test("not read before the errors: only what is certain", () => {
  // All errors it ever counted are of one kind, so these are too.
  expect(errorsOf(x(3), [read(700, 50, { ...none, fcs: 50 })], later)).toMatchObject({ kinds: [{ kind: "fcs", n: 3 }], unknown: 0 });
  expect(errorsOf(x(3), [read(700, 50, { ...none, fcs: 40 })], later)).toMatchObject({ kinds: [], unknown: 3, why: "unread" });
  expect(errorsOf(x(3), [], later)).toMatchObject({ why: "unread" });
  expect(errorsOf(x(3), [], T + 700)).toMatchObject({ why: "reading" });
  expect(errorsOf(x(3), [read(700, 3)], later)).toMatchObject({ why: "unsupported" });
});

test("lasting, many at once, or a single one", () => {
  const course = (errors: number[]) => {
    let sum = 0;
    const at = (i: number) => new Date((T + i * 30) * 1000).toISOString();
    const v = errors.map((n, i) => ({ t: at(i), v: (sum += n) }));
    const s = portSeries({ start: at(0), end: at(errors.length - 1), step_seconds: 30, series: [{ name: "in_errors", points: v }] });
    return troubles(s).map((t) => courseOf(s, s.errors, t));
  };
  const quiet = Array<number>(40).fill(0);
  const with_ = (...at: [number, number][]) => quiet.map((_, i) => at.find((a) => a[0] === i)?.[1] ?? 0);
  expect(course(with_([20, 1]))).toEqual(["single"]);
  expect(course(with_([20, 40], [21, 20]))).toEqual(["single"]);
  expect(course(with_([20, 400]))).toEqual(["many"]);
  expect(course(with_([10, 1], [38, 1]))).toEqual(["single", "single"]);
  expect(course(with_([10, 2], [30, 2]))).toEqual(["single", "lasting"]);
  expect(course(quiet.map((_, i) => (i > 5 ? 1 : 0)))).toEqual(["lasting"]);
});
