import { expect, test, type Page } from "./test";
import { PASSWORD } from "./server";

// The route to a game server beside the one of a good day: the page says from
// which hop on they differ and which WAN line was used, blames no hop, and
// the text for the carrier says the same. The comparison itself is the
// server's (internal/routetrace); here its answers are made up.

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type Any = any;

const KEY = "custom:tokyo";
const TARGETS = [
  { key: "server:demo", name: "游戏服 上海", group: "server", address: "203.0.113.20" },
  { key: KEY, name: "游戏服 东京", group: "custom", address: "203.0.113.10" },
  { key: "isp:a", name: "电信 1000M", group: "isp", address: "198.51.100.1" },
];

const hop = (n: number, addresses: string | string[], rtt_ms: number | null, answered = rtt_ms === null ? 0 : 5, more: Any = {}) => ({ n, addresses: rtt_ms === null ? [] : [addresses].flat(), sent: 5, answered, rtt_ms, ...more });
const LINE = { name: "电信 1000M", gateway: "198.51.100.1", address: "198.51.100.10" };
const run = (id: string, at: string, hops: Any[], more: Any = {}) => ({ id, at, name: "游戏服 东京", address: "203.0.113.10", hops, line_state: "seen", line: LINE, ...more });

const head = [hop(1, "10.10.0.1", 0.4), hop(2, "198.51.100.1", 2.1), hop(3, "192.0.2.17", 3.6)];
const normal = run("n1", "2027-01-02T06:10:05Z", [...head, hop(4, "", null), hop(5, ["192.0.2.41", "192.0.2.45"], 9.8), hop(6, "192.0.2.130", 28.9), hop(7, "203.0.113.10", 31.2, 5, { target: true })]);
const slow = run("s1", "2027-01-02T11:32:40Z", [
  ...head,
  hop(4, "", null),
  hop(5, "192.0.2.77", 24.5),
  hop(6, "192.0.2.81", 61.2, 3),
  hop(7, "192.0.2.130", 75.4),
  hop(8, "203.0.113.10", 78.9, 4, { target: true }),
]);
// Another good way of the carrier, kept by the server as well.
const other = run("n2", "2027-01-02T08:05:00Z", [...head, hop(4, "", null), hop(5, "192.0.2.49", 9.9), hop(6, "192.0.2.130", 29.3), hop(7, "203.0.113.10", 31.6, 5, { target: true })]);
const same = run("o1", "2027-01-02T09:00:00Z", normal.hops);
const lost = run("x1", "2027-01-02T10:15:00Z", [...head, hop(4, "", null), hop(5, "", null)]);
const D = { different: [], first: 0, unseen: 0, slower: false, slower_from: 0, moved: false, other_line: false };
const slowDiff = { ...D, different: [5, 6, 7], first: 5, unseen: 1, slower: true, slower_from: 5 };

const NONE = { normals: [], auto: true, stale: false, runs: [] };

async function mock(page: Page, view: Any, status: Any = {}) {
  const asked: { method: string; body: Any }[] = [];
  const state = { view };
  await page.route("**/api/workspaces/demo/diagnostics/route**", async (r) => {
    const q = r.request();
    if (q.method() !== "GET") asked.push({ method: q.method(), body: q.postDataJSON() });
    const key = new URL(q.url()).searchParams.get("target");
    if (q.method() === "POST") {
      await new Promise((ok) => setTimeout(ok, 300));
      state.view = { ...state.view, runs: [{ ...slow, against: "n1", diff: slowDiff }, ...state.view.runs] };
      return r.fulfill({ json: { data: slow } });
    }
    if (q.method() === "PUT") {
      const id = q.postDataJSON().run as string;
      const of = [...state.view.runs, ...state.view.normals];
      state.view = { ...state.view, auto: !id, normals: id ? [of.find((x: Any) => x.id === id)] : [] };
      return r.fulfill({ json: { data: state.view } });
    }
    return r.fulfill({ json: { data: { targets: TARGETS, lines: 2, busy: false, target: key ? (key === KEY ? state.view : NONE) : null, ...status } } });
  });
  return asked;
}

async function signIn(page: Page, hash: string, user = "oper") {
  await page.goto(hash);
  await page.locator('input[name="username"]').fill(user);
  await page.locator('input[name="password"]').fill(PASSWORD);
  await page.getByTestId("login-submit").click();
}

const noScroll = async (page: Page) => expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
const shot = async (page: Page, name: string) => {
  if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/${name}.png` });
};

const WORDS = {
  "zh-CN": {
    says: "从第 5 跳开始不同（第 4 跳无应答，可能更早）；延迟 31.2 ms → 78.9 ms，从第 5 跳开始升高；目标丢包 1/5",
    line: "外网线路：电信 1000M（第 2 跳为该线路网关）",
    same: "路由与正常时一致",
    unreached: "未到目标，第 3 跳之后无应答",
    normal: ["正常时 01/02 14:10:05", "· 自动 · 电信 1000M"],
    byHand: "正常路由（手动）",
    back: "改回自动",
    told: "31.2 ms，电信 1000M",
  },
  "en-US": {
    says: "Different from hop 5 on (hop 4 did not answer, it may begin earlier). Latency 31.2 ms → 78.9 ms, higher from hop 5 on. Target lost 1/5",
    line: "WAN line: 电信 1000M (hop 2 is its gateway)",
    same: "Same route as normal",
    unreached: "Target not reached, no answer after hop 3",
    normal: ["Normal ", "· automatic · 电信 1000M"],
    byHand: "Normal route (set by hand)",
    back: "Back to automatic",
    told: "31.2 ms, 电信 1000M",
  },
} as const;

for (const lang of ["zh-CN", "en-US"] as const)
  test(`traced, compared and copied (${lang})`, async ({ browser }) => {
    for (const width of [1440, 390]) {
      const ctx = await browser.newContext({ locale: lang, timezoneId: "Asia/Shanghai", viewport: { width, height: 900 } });
      await ctx.grantPermissions(["clipboard-read", "clipboard-write"]);
      const page = await ctx.newPage();
      const asked = await mock(page, { normals: [other, normal], auto: true, stale: false, runs: [{ ...lost, against: "n2", diff: D }, { ...same, against: "n1", diff: D }] });
      await signIn(page, `/#/diag?tool=route&target=${encodeURIComponent(KEY)}`);
      await expect(page.getByTestId("route-target")).toHaveValue(KEY);
      await expect(page.getByTestId("route-says")).toContainText(WORDS[lang].unreached);
      await expect(page.getByTestId("route-set-normal")).toBeDisabled();

      await page.getByTestId("route-run").click();
      await expect(page.getByTestId("route-run")).toBeDisabled();
      await expect(page.getByTestId("route-says")).toHaveText(WORDS[lang].says);
      expect(asked).toEqual([{ method: "POST", body: { target: KEY } }]);
      await expect(page.getByTestId("route-line")).toHaveText(WORDS[lang].line);
      // Which day, kept by whom, over which line; the nearest of the two.
      for (const part of WORDS[lang].normal) await expect(page.getByTestId("route-normal")).toContainText(part);
      for (const [n, other] of [[3, false], [4, false], [5, true], [7, true], [8, false]] as const) await expect(page.getByTestId(`route-hop-${n}`)).toHaveAttribute("data-different", String(other));
      await noScroll(page);
      await shot(page, `route-${width}-${lang}`);

      await page.getByTestId("route-copy").click();
      const text = await page.evaluate(() => navigator.clipboard.readText());
      for (const part of ["203.0.113.10", "198.51.100.10", "2027-01-02 14:10:05 UTC+8", "2027-01-02 19:32:40 UTC+8", WORDS[lang].line, WORDS[lang].says, WORDS[lang].told, "192.0.2.41/192.0.2.45 9.8 ms | 192.0.2.77 24.5 ms"]) expect(text).toContain(part);
      if (process.env.SHOTS) console.log(text);

      await page.getByTestId("route-record-o1").click();
      await expect(page.getByTestId("route-says")).toContainText(WORDS[lang].same);
      await expect(page.getByTestId("route-hops").locator('[data-different="true"]')).toHaveCount(0);

      // One kept by the server, alone; marked, it stays; then back again.
      await page.getByTestId("route-record-n1").click();
      await expect(page.getByTestId("route-hops").locator("th")).toHaveCount(2);
      await page.getByTestId("route-set-normal").click();
      await expect(page.getByTestId("route-says")).toHaveText(WORDS[lang].byHand);
      await expect(page.getByTestId("route-record-n2")).toHaveCount(0);
      expect(asked.at(-1)).toEqual({ method: "PUT", body: { target: KEY, run: "n1" } });
      await expect(page.getByTestId("route-set-normal")).toHaveText(WORDS[lang].back);
      await page.getByTestId("route-set-normal").click();
      await expect(page.getByTestId("route-no-normal")).toBeVisible();
      expect(asked.at(-1)).toEqual({ method: "PUT", body: { target: KEY, run: "" } });
      await ctx.close();
    }
  });

test("a normal route of another venue is told from today's", async ({ browser }) => {
  for (const auto of [true, false]) {
    const ctx = await browser.newContext({ locale: "zh-CN", timezoneId: "Asia/Shanghai", viewport: { width: 1440, height: 900 } });
    const page = await ctx.newPage();
    await mock(page, { normals: [{ ...normal, line: { name: "上一场 联通", gateway: "198.51.100.77" } }], auto, stale: true, runs: [{ ...slow, against: "n1", diff: { ...slowDiff, other_line: true } }] });
    await signIn(page, `/#/diag?tool=route&target=${encodeURIComponent(KEY)}`);
    await expect(page.getByTestId("route-stale")).toContainText(auto ? "自动更新" : "请重新设置");
    await expect(page.getByTestId("route-says")).toContainText("外网线路不同：正常时 上一场 联通，本次 电信 1000M");
    await shot(page, `route-stale-${auto}`);
    await ctx.close();
  }
});

test("nothing traced yet, no targets, another target, and who may", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1440, height: 900 } });
  const page = await ctx.newPage();
  await mock(page, NONE);
  await signIn(page, "/#/diag?tool=route");
  // Without one in the address, the first is shown and put there.
  await expect(page.getByTestId("route-target")).toHaveValue("server:demo");
  await expect(page).toHaveURL(/target=server%3Ademo/);
  await expect(page.getByTestId("route-no-runs")).toBeVisible();
  await expect(page.getByTestId("route-copy")).toHaveCount(0);
  await shot(page, "route-empty");
  await page.unrouteAll({ behavior: "wait" });
  await mock(page, NONE, { targets: [], target: null });
  await page.reload();
  await expect(page.getByTestId("route-none")).toBeVisible();
  await ctx.close();

  const other = await browser.newContext({ locale: "zh-CN" });
  const viewer = await other.newPage();
  const asked = await mock(viewer, NONE);
  await signIn(viewer, "/#/diag?tool=route", "view");
  await expect(viewer.getByTestId("diag-route")).toContainText("仅限管理员和运维");
  await expect(viewer.getByTestId("route-run")).toHaveCount(0);
  expect(asked).toEqual([]);
  await other.close();
});

test("the real server: its own targets, linked from the Ping page, and no probe to trace with", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1440, height: 900 } });
  const page = await ctx.newPage();
  await signIn(page, "/#/diag?tool=route");
  const options = page.getByTestId("route-target").locator("option");
  await expect(options.first()).toBeAttached();
  const key = (await options.first().getAttribute("value")) as string;
  await page.getByTestId("route-run").click();
  await expect(page.getByTestId("diag-route")).toContainText("探测程序无应答");
  // One target in the curves: its route is a click away.
  await page.goto(`/#/ping?sel=${encodeURIComponent(key)}`);
  await page.getByTestId("ping-route").click();
  await expect(page).toHaveURL(/tool=route/);
  await expect(page.getByTestId("route-target")).toHaveValue(key);
  await ctx.close();
});
