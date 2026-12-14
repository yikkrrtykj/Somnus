import { expect, test } from "@playwright/test";
import { streamOf } from "../src/live/live";

// RC.4 H5 scenario 12: a restarted service begins a new event epoch whose
// sequence numbers start again; the page must take its snapshot instead of
// discarding it as older than the last one it saw.
test("event ids of one stream compare by sequence; a new epoch is a new stream", () => {
  const before = "35172bd3e967-2a97516c-1-943";
  const later = "35172bd3e967-2a97516c-1-944";
  const restarted = "9f00aa11bb22-2a97516c-1-12";
  expect(streamOf(before)).toBe(streamOf(later));
  expect(streamOf(restarted)).not.toBe(streamOf(before));
  expect(streamOf("35172bd3e967-2a97516c-2-1")).not.toBe(streamOf(before)); // Workspace recreated
  expect(streamOf(undefined)).toBe("");
});
