import { expect, test } from "@playwright/test";
import { perSecond, portStatus, portTraffic, trafficStep, type InspectorPort } from "../src/live/topology";

// Port state and traffic of the topology Inspector: pure rules, no browser.

const port = (live: string | null, read: string) =>
  ({ live: live === null ? null : { status: live }, operational: { status: read } }) as unknown as InspectorPort;

test("a state one source knows is not hidden by the other's unknown", () => {
  expect(portStatus(port("unknown", "up"))).toBe("up");
  expect(portStatus(port(null, "down"))).toBe("down");
  // The counters are newer (30 s) than the collector's state (minutes).
  expect(portStatus(port("down", "up"))).toBe("down");
  expect(portStatus(port("unknown", "unknown"))).toBe("unknown");
});

test("errors: both directions together, unknown only when neither is known", () => {
  expect(perSecond(null, undefined)).toBeNull();
  expect(perSecond(null, 2)).toBe(2);
  expect(perSecond(1, 2)).toBe(3);
});

test("traffic: a missing instant is a gap, never zero", () => {
  const at = (s: number) => new Date(1_700_000_000_000 + s * 1000).toISOString();
  const r = portTraffic({
    start: at(0),
    end: at(90),
    step_seconds: 30,
    series: [
      { name: "in", points: [{ t: at(0), v: 5 }, { t: at(60), v: 7 }] },
      { name: "out", points: [{ t: at(90), v: 1 }] },
      { name: "in_raw", points: [{ t: at(30), v: 99 }] },
    ],
  });
  expect(r.t).toHaveLength(4);
  expect(r.in).toEqual([5, null, 7, null]);
  expect(r.out).toEqual([null, null, null, 1]);
  expect(portTraffic({ start: at(0), end: at(90), step_seconds: 30, series: [] }).t).toHaveLength(0);
});

test("traffic: nothing is made up for a port without a link, and one not read is another gap", () => {
  const at = (s: number) => new Date(1_700_000_000_000 + s * 1000).toISOString();
  const r = portTraffic({
    start: at(0),
    end: at(120),
    step_seconds: 30,
    series: [
      { name: "in", points: [{ t: at(0), v: 5 }, { t: at(120), v: 7 }] },
      { name: "out", points: [] },
      { name: "status", points: [{ t: at(0), v: 1 }, { t: at(30), v: 2 }, { t: at(60), v: 7 }, { t: at(120), v: 2 }] },
    ],
  });
  expect(r.in).toEqual([5, null, null, null, 7]);
  expect(r.out).toEqual([null, null, null, null, null]);
  // What was read in the last step is shown, whatever the link did in it.
  expect(r.off).toEqual([false, true, true, false, false]);
});

test("step: every scrape for 15 minutes, at most 240 points for a day", () => {
  expect(trafficStep(900)).toBe(30);
  expect(trafficStep(86400)).toBe(360);
});
