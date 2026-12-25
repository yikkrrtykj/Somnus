import { expect, test } from "@playwright/test";
import { align } from "../src/live/history";
import { LATENCY_BAD_MS, LATENCY_WARN_MS, PLAYER_TREND_MAX_MS, grid, meanOf, percentile, sampleKind, trendStep } from "../src/live/trendAxis";

// RC.4 D5: pure rules of the event trend axis. No browser needed.

test("axis: fixed 0-10 ms for players; thresholds stay the product's", () => {
  expect(PLAYER_TREND_MAX_MS).toBe(10);
  // the axis is a drawing range only: the health levels are unchanged
  expect(LATENCY_WARN_MS).toBe(40);
  expect(LATENCY_BAD_MS).toBe(80);
  expect(percentile([null, null], 0.95)).toBeNull();
});

test("mean: measured values only, a failed probe never counts as 0 ms", () => {
  expect(meanOf([])).toBeNull();
  expect(meanOf([null, null])).toBeNull();
  expect(meanOf([2, null, 4])).toBe(3);
  // negative control: treating the null as 0 would give 2
  expect(meanOf([2, null, 4])).not.toBe(2);
});

test("samples: loss only from the measured loss, never from a null RTT", () => {
  expect(sampleKind(12, 0)).toBe("ok");
  expect(sampleKind(null, 1)).toBe("loss");
  expect(sampleKind(30, 0.25)).toBe("loss");
  expect(sampleKind(null, null)).toBe("missing");
  // a reply without a loss value is a measurement, not loss
  expect(sampleKind(15, null)).toBe("ok");
});

test("step: the projection's step_seconds, else the data spacing; never a fixed 5 s", () => {
  expect(trendStep(2, [])).toBe(2);
  expect(trendStep(5, [[0, 2, 4]])).toBe(5);
  expect(trendStep(undefined, [[10, 12, 14, 18]])).toBe(2);
  expect(trendStep(0, [[10, 15, 20]])).toBe(5);
  expect(trendStep(undefined, [])).toBe(1);
});

// On site every chart was grey and no latency was to be seen: the seats are
// probed every 2 s, each at its own moment, and the step was taken from the
// times of all of them together.
test("seats probed at different moments: every one has its line, nothing is missing", () => {
  const end = 1_800_000_000;
  const at = (offset: number, skip: (i: number) => boolean = () => false) =>
    Array.from({ length: 450 }, (_, i) => i).filter((i) => !skip(i)).map((i): [number, number | null, number | null] => [end - 900 + offset + i * 2 + (i % 3) * 0.001, 1 + offset, 0]);
  const seats = [0, 0.4, 0.9995, 1, 1.0005, 1.7].map((o, i) => ({ key: `1-${i}`, status: "ok", points: at(o) }));
  const step = trendStep(undefined, seats.map((s) => s.points.map((p) => p[0])));
  expect(step).toBe(2);
  const g = grid(seats, step, end, 900);
  for (const s of seats) {
    const line = g.at.get(s.key);
    expect(line?.missing.filter(Boolean)).toHaveLength(0);
    expect(line?.v.filter((v) => v !== null).length).toBeGreaterThan(445);
  }
  // Ten probes that really are missing are shown as such.
  const holed = grid([{ key: "a", status: "ok", points: at(1, (i) => i >= 100 && i < 110) }], step, end, 900).at.get("a");
  expect(holed?.missing.filter(Boolean)).toHaveLength(10);
});

test("compared targets probed at different moments: no line is broken by another one's moments", () => {
  const a = { t: [1, 3, 5], v: [2, null, 4] };
  const b = { t: [2, 4, 6], v: [7, 8, 9] };
  const axis = [1, 2, 3, 4, 5, 6];
  expect(align(axis, a.t, a.v)).toEqual([2, undefined, null, undefined, 4, undefined]);
  expect(align(axis, b.t, b.v)).toEqual([undefined, 7, undefined, 8, undefined, 9]);
});
