import { expect, test } from "@playwright/test";
import { LATENCY_BAD_MS, LATENCY_WARN_MS, PLAYER_TREND_MAX_MS, meanOf, percentile, sampleKind, trendStep } from "../src/live/trendAxis";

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
  expect(trendStep(5, [0, 2, 4])).toBe(5);
  expect(trendStep(undefined, [10, 12, 14, 18])).toBe(2);
  expect(trendStep(0, [10, 15, 20])).toBe(5);
  expect(trendStep(undefined, [])).toBe(1);
});
