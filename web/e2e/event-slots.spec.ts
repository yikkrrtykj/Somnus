import { expect, test } from "@playwright/test";
import { sameSlots } from "../src/live/tournament";

// RC.4 R03: an event trend is drawn only on the probe slots it was read
// for. A late response from before servers or lines changed carries
// another slot ID and is dropped. No browser needed.

test("slots: equal IDs match; a stale or missing ID never does", () => {
  expect(sameSlots("slots-a", "slots-a")).toBe(true);
  // a late response read before a reorder / re-address / new generation
  expect(sameSlots("slots-old", "slots-new")).toBe(false);
  // a body without an ID (older server, not loaded yet) is never a match
  expect(sameSlots(undefined, "slots-a")).toBe(false);
  expect(sameSlots("slots-a", undefined)).toBe(false);
  expect(sameSlots(undefined, undefined)).toBe(false);
  expect(sameSlots("", "")).toBe(false);
});
