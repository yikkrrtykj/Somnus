import { expect, test } from "@playwright/test";
import { LADDER_HOLD_S, LADDER_START, ladderNeed, nextLadder, percentile, sampleKind, trendStep } from "../src/live/trendAxis";

// UI-R2 (O1/O2): pure rules of the event trend axis. No browser needed.

test("ladder: the top step the data needs, from the per-seat P95 with headroom", () => {
  expect(ladderNeed([])).toBe(100);
  expect(ladderNeed([[10, 20, null, 30]])).toBe(100);
  // 90 ms × 1.15 = 103.5 → 150
  expect(ladderNeed([[90, 90, 90, 90]])).toBe(150);
  // one spike in twenty samples is under P95: the axis does not move
  expect(ladderNeed([[...new Array(19).fill(20), 900]])).toBe(100);
  // a seat that is high most of the time does move it; beyond the top step
  // the axis stays at 500 (the excess is marked, never rescaled)
  expect(ladderNeed([[20, 20], new Array(20).fill(260)])).toBe(300);
  expect(ladderNeed([new Array(20).fill(2000)])).toBe(500);
  expect(percentile([null, null], 0.95)).toBeNull();
});

test("ladder: rises at once, falls only after the hold time", () => {
  let s = nextLadder(LADDER_START, 300, 1000);
  expect(s.top).toBe(300);
  s = nextLadder(s, 100, 1010);
  expect(s.top).toBe(300);
  s = nextLadder(s, 100, 1010 + LADDER_HOLD_S - 1);
  expect(s.top).toBe(300);
  // a new need for the high step restarts the hold
  s = nextLadder(s, 300, 1200);
  s = nextLadder(s, 100, 1210);
  s = nextLadder(s, 100, 1210 + LADDER_HOLD_S - 1);
  expect(s.top).toBe(300);
  s = nextLadder(s, 100, 1210 + LADDER_HOLD_S);
  expect(s).toEqual({ top: 100, lowerSince: null });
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
