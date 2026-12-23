import { expect, test } from "@playwright/test";
import { readQueue } from "../src/live/readQueue";

// The history reads of a page of many cards. Pure rules, no browser.

test("history reads: only so many at once, all answered, in turn", async () => {
  const run = readQueue(2, () => false);
  let now = 0;
  let most = 0;
  const order: number[] = [];
  const got = await Promise.all(
    Array.from({ length: 9 }, (_, i) =>
      run(async () => {
        now++;
        most = Math.max(most, now);
        order.push(i);
        await new Promise((r) => setTimeout(r, 2));
        now--;
        return i;
      }),
    ),
  );
  expect(most).toBe(2);
  expect(order).toEqual([0, 1, 2, 3, 4, 5, 6, 7, 8]);
  expect(got).toEqual([0, 1, 2, 3, 4, 5, 6, 7, 8]);
});

test("history reads: a busy server is asked again, any other error is not, and none keeps its place", async () => {
  const waits: number[] = [];
  const run = readQueue(1, (e) => e === "busy", 3, async (ms) => void waits.push(ms));
  let n = 0;
  expect(await run(async () => (++n < 3 ? Promise.reject("busy") : "ok"))).toBe("ok");
  expect(waits).toEqual([300, 600]);
  const fails = async (e: string, gone = false) => {
    let asked = 0;
    const r = await run(async () => (asked++, Promise.reject(e)), () => gone).catch((x) => x);
    return `${r} ${asked}`;
  };
  expect(await fails("busy")).toBe("busy 3");
  expect(await fails("conflict")).toBe("conflict 1");
  expect(await fails("busy", true)).toBe("busy 1"); // the page is gone
  expect(await run(async () => "free")).toBe("free");
});
