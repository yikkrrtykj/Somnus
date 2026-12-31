import { expect, test, type Browser, type Page } from "./test";
import { editJSON, openModule, readJSON, revision, save } from "./config-nav";
import { INFRA, applyConfig, call, signInAdmin } from "./monitor";
import { PASSWORD } from "./server";

// The configuration pages: what is typed in is saved, checked and applied
// with one button; nothing is changed before that.

async function open(browser: Browser, mod: string, locale = "zh-CN"): Promise<{ page: Page; close: () => Promise<void> }> {
  const ctx = await browser.newContext({ locale, viewport: { width: 1440, height: 900 } });
  const page = await ctx.newPage();
  await page.goto(`/#/admin?mod=${mod}`);
  await page.locator('input[name="username"]').fill("oper");
  await page.locator('input[name="password"]').fill(PASSWORD);
  await page.getByTestId("login-submit").click();
  await expect(page.getByTestId("config-page")).toHaveAttribute("data-module", mod);
  await expect(page.getByTestId("config-page")).toHaveAttribute("data-revision", /\d+/);
  return { page, close: () => ctx.close() };
}

const status = (page: Page) => page.getByTestId("config-status");

test("one button saves, checks and applies; going back is one press", async ({ browser }) => {
  const { page, close } = await open(browser, "limits");
  const before = await revision(page);
  await expect(status(page)).toHaveAttribute("data-state", "clean");
  await expect(page.getByTestId("config-save")).toBeDisabled();
  const loss = page.getByTestId("cfg-loss");
  const rtt = page.getByTestId("cfg-rtt");
  const old = [await loss.inputValue(), await rtt.inputValue()];

  // One of the two is not enough: said at the box and in the bar, and
  // nothing is applied.
  await loss.fill("7");
  await rtt.fill("");
  await page.getByTestId("config-save").click();
  await expect(status(page)).toHaveAttribute("data-state", "bad");
  await expect(page.getByTestId("bad-rtt")).toBeVisible();
  await expect(page.getByTestId("config-fault-rtt")).toBeVisible();
  expect(await revision(page)).toBe(before);

  await rtt.fill("70");
  await expect(status(page)).toHaveAttribute("data-state", "dirty");
  await page.getByTestId("config-show-changes").click();
  await expect(page.getByTestId("change-loss")).toContainText("7");
  await save(page);
  await expect.poll(() => revision(page)).toBeGreaterThan(before);
  await page.reload();
  await expect(loss).toHaveValue("7");

  await page.getByTestId("config-undo").click();
  await expect(loss).toHaveValue(old[0] ?? "");
  await expect(rtt).toHaveValue(old[1] ?? "");
  await expect(status(page)).toHaveAttribute("data-state", "applied", { timeout: 30_000 });
  await close();
});

test("leaving while the change is checked gives it up", async ({ browser }) => {
  const { page, close } = await open(browser, "limits");
  const before = await revision(page);
  await page.getByTestId("cfg-loss").fill("9");
  await page.getByTestId("cfg-rtt").fill("90");
  let release = () => {};
  const held = new Promise<void>((done) => (release = done));
  await page.route("**/preflight", async (route) => {
    const response = await route.fetch();
    await held;
    await route.fulfill({ response });
  });
  const asked = page.waitForRequest("**/preflight");
  await page.getByTestId("config-save").click();
  await asked;
  await page.getByTestId("top-ping").click();
  await page.getByTestId("ask-yes").click();
  await expect(page.getByTestId("config-page")).toHaveCount(0);
  const dropped = page.waitForResponse((r) => /\/config\/drafts\/[^/]+$/.test(r.url()) && r.request().method() === "DELETE");
  release();
  expect((await dropped).ok()).toBe(true);
  const now = (await (await page.request.get("/api/workspaces/demo/config")).json()).data as { revision: { revision: number } };
  expect(now.revision.revision).toBe(before);
  await close();
});

test("a fault on another page is counted there and one click leads to it", async ({ browser }) => {
  const { page, close } = await open(browser, "switches");
  const before = await revision(page);
  await page.getByTestId("cfg-sv.add").click();
  const row = Number(await page.getByTestId("cfg-sv").getAttribute("data-rows")) - 1;
  await page.getByTestId(`cfg-sv.${row}.name`).fill("No Address");
  await openModule(page, "event");
  await page.getByTestId("config-save").click();
  await expect(status(page)).toHaveAttribute("data-state", "bad");
  await expect(page.getByTestId("config-mod-switches")).toContainText("1");
  await page.getByTestId(`config-fault-sv.${row}.address`).click();
  await expect(page.getByTestId("config-page")).toHaveAttribute("data-module", "switches");
  await expect(page.getByTestId(`cfg-sv.${row}.address`)).toBeInViewport();
  await page.getByTestId("config-drop").click();
  await page.getByTestId("ask-yes").click();
  await expect(status(page)).toHaveAttribute("data-state", "clean");
  await expect(page.getByTestId("cfg-sv")).toHaveAttribute("data-rows", String(row));
  expect(await revision(page)).toBe(before);
  await close();
});

test("a save that is refused keeps everything that was filled in, on every page", async ({ browser }) => {
  const { page, close } = await open(browser, "wan");
  const before = await revision(page);
  await page.getByTestId("cfg-line.add").click();
  const line = Number(await page.getByTestId("cfg-line").first().getAttribute("data-rows")) - 1;
  await page.getByTestId(`cfg-line.${line}.name`).fill("eth9");
  await page.getByTestId(`cfg-line.${line}.down_mbps`).fill("500");
  await page.getByTestId(`cfg-line.${line}.up_mbps`).fill("100");
  await openModule(page, "limits");
  await page.getByTestId("cfg-loss").fill("9");
  await openModule(page, "wan");
  await page.getByTestId("cfg-fw.vip").fill("10.0.0.999");
  await page.getByTestId("config-save").click();
  await expect(status(page)).toHaveAttribute("data-state", "bad");
  await expect(page.getByTestId("cfg-fw.vip")).toHaveValue("10.0.0.999");
  await expect(page.getByTestId(`cfg-line.${line}.name`)).toHaveValue("eth9");
  await expect(page.getByTestId(`cfg-line.${line}.down_mbps`)).toHaveValue("500");
  await expect(page.getByTestId(`cfg-line.${line}.up_mbps`)).toHaveValue("100");
  await openModule(page, "limits");
  await expect(page.getByTestId("cfg-loss")).toHaveValue("9");
  expect(await revision(page)).toBe(before);
  await page.getByTestId("config-drop").click();
  await page.getByTestId("ask-yes").click();
  await expect(status(page)).toHaveAttribute("data-state", "clean");
  await close();
});

test("what only the server finds wrong is refused, told and leaves nothing behind", async ({ browser }) => {
  const { page, close } = await open(browser, "json");
  await editJSON(page, (s) => {
    const c = JSON.parse(s) as { basics?: Record<string, unknown> };
    c.basics = { ...(c.basics ?? {}), timezone: "Mars/Olympus" };
    return JSON.stringify(c, null, 2);
  });
  await page.getByTestId("config-save").click();
  await expect(status(page)).toHaveAttribute("data-state", "bad");
  await page.getByTestId("config-fault-event").click();
  await expect(page.getByTestId("config-page")).toHaveAttribute("data-module", "event");
  const drafts = (await (await page.request.get("/api/workspaces/demo/config/drafts")).json()) as { data: { body: unknown }[] };
  expect(JSON.stringify(drafts)).not.toContain("Mars/Olympus");
  await close();
});

test("VB-11: a plain credential typed into the JSON is refused by the server and never stored", async ({ browser }) => {
  const { page, close } = await open(browser, "json", "en-US");
  const plain = "E2E-PLAINTEXT-HOOK-5678";
  await editJSON(page, (s) => {
    const c = JSON.parse(s) as { notifications?: { feishu?: Record<string, unknown> } };
    c.notifications = { ...(c.notifications ?? {}), feishu: { ...(c.notifications?.feishu ?? {}), webhook: plain } };
    return JSON.stringify(c, null, 2);
  });
  await page.getByTestId("config-save").click();
  await expect(page.locator('[data-testid="config-change-bar"] [data-testid="error"]')).toHaveAttribute("data-code", "secret_plaintext");
  await expect(status(page)).toHaveAttribute("data-state", "dirty");
  expect(await (await page.request.get("/api/workspaces/demo/config/drafts")).text()).not.toContain(plain);
  // Text that is no JSON cannot be saved, and leaving the page asks.
  await page.getByTestId("cfg-json").fill("{");
  await expect(status(page)).toHaveAttribute("data-state", "bad");
  await page.getByTestId("config-mod-event").click();
  await page.getByTestId("ask-no").click();
  await expect(page.getByTestId("cfg-json")).toHaveValue("{");
  await close();
});

// From an empty configuration: a line is a name and its bandwidth, the
// firewall an address; nothing else is needed to look for the line.
test("ISP line and firewall by hand: the search for WAN ports is on without an interface index", async ({ browser }) => {
  const { page, close } = await open(browser, "json");
  await editJSON(page, (s) => {
    const c = JSON.parse(s) as Record<string, unknown>;
    delete c.infra;
    delete c.collection;
    return JSON.stringify(c, null, 2);
  });
  await openModule(page, "wan");
  await page.getByTestId("cfg-line.add").click();
  await expect(page.getByTestId("cfg-lines-no-firewall")).toBeVisible();
  await page.getByTestId("cfg-line.0.name").fill("eth0");
  await page.getByTestId("cfg-line.0.down_mbps").fill("500");
  await page.getByTestId("cfg-fw.vip").fill("10.0.0.254");
  await expect(page.getByTestId("cfg-lines-no-firewall")).toHaveCount(0);
  await expect(page.getByTestId("cfg-line.0.down_mbps")).toHaveValue("500");
  await page.locator('[data-testid="cfg-lines-fold"] summary').click();
  await expect(page.getByTestId("cfg-lineSearch")).toBeChecked();
  const isp = (JSON.parse(await readJSON(page)) as { infra: { isp: unknown } }).infra.isp;
  expect(isp).toEqual({ lines: [{ name: "eth0" }], capacity: [{ isp: "eth0", down_mbps: 500, source: "contract" }], auto_discovery: true, discovery_targets: ["10.0.0.254"] });
  await close();
});

// What the firewall reported is put into the live snapshot; the page then
// lives on reads alone.
async function reported(page: Page, interfaces: object[]): Promise<void> {
  await page.route(/\/workspaces\/demo\/stream/, (r) => r.abort());
  await page.route(/\/workspaces\/demo\/live/, async (r) => {
    const res = await r.fetch();
    const json = (await res.json()) as { data?: { domains?: Record<string, { body?: { snapshot?: Record<string, unknown> } }> } };
    const snapshot = json.data?.domains?.infra?.body?.snapshot;
    if (snapshot) snapshot.discovery = [{ target: INFRA.firewall.vip, status: "ok", lines: [], interfaces }];
    await r.fulfill({ response: res, json });
  });
}

test("a WAN port of the firewall is listed by itself: nothing is changed until its bandwidth is typed, and once removed it stays away", async ({ browser }) => {
  const sess = await signInAdmin();
  const held = (await call("GET", "/api/workspaces/demo/config", sess)) as { config?: { infra?: { firewall?: { vip?: string } } } };
  if (held.config?.infra?.firewall?.vip !== INFRA.firewall.vip) await applyConfig(sess, (c) => void (c.infra = structuredClone(INFRA)));
  const { page, close } = await open(browser, "event");
  await reported(page, [
    { name: "MGT0", up: true },
    { name: "ethernet0/2", alias: "unicom-100M", address: "203.0.113.60", up: true },
    { name: "ethernet0/4", alias: "telcom-1000M", up: true },
  ]);
  await page.reload();
  await openModule(page, "wan");
  const rows = page.getByTestId("cfg-line").first();
  await expect(rows).toHaveAttribute("data-rows", "4", { timeout: 30_000 });
  await expect(page.getByTestId("cfg-line-auto")).toHaveCount(2);
  await expect(page.getByTestId("cfg-line-auto").nth(0)).toContainText("203.0.113.60");
  await expect(page.getByTestId("cfg-line-auto").nth(1)).toContainText("接口无 IP");
  await expect(page.getByTestId("cfg-line.3.name")).toHaveValue("telcom-1000M");
  await expect(page.getByTestId("cfg-line.3.interface")).toHaveValue("ethernet0/4");
  await expect(status(page)).toHaveAttribute("data-state", "clean");
  // The second one first: it is typed through although the row moves up.
  await page.getByTestId("cfg-line.3.down_mbps").focus();
  await page.keyboard.type("1000");
  await expect(page.getByTestId("cfg-line.2.down_mbps")).toHaveValue("1000");
  await expect(page.getByTestId("cfg-line.2.down_mbps")).toBeFocused();
  await expect(status(page)).toHaveAttribute("data-state", "dirty");
  await expect(page.getByTestId("cfg-line-auto")).toHaveCount(1);
  // Emptied again it is an offer as before.
  await page.getByTestId("cfg-line.2.down_mbps").fill("");
  await expect(page.getByTestId("cfg-line-auto")).toHaveCount(2);
  await page.getByTestId("cfg-line.3.down_mbps").fill("1000");
  // Taken away: the filled one and the one never touched.
  await page.getByTestId("cfg-line.3.remove").click();
  await expect(rows).toHaveAttribute("data-rows", "3");
  await page.getByTestId("cfg-line.2.remove").click();
  await expect(rows).toHaveAttribute("data-rows", "2");
  const isp = (JSON.parse(await readJSON(page)) as { infra: { isp: { lines: unknown; hidden_interfaces?: string[] } } }).infra.isp;
  expect(isp.lines).toEqual(INFRA.isp.lines);
  expect(isp.hidden_interfaces).toEqual(["ethernet0/2", "ethernet0/4"]);
  await openModule(page, "wan");
  await expect(rows).toHaveAttribute("data-rows", "2");
  await page.getByTestId("config-drop").click();
  await page.getByTestId("ask-yes").click();
  await expect(rows).toHaveAttribute("data-rows", "4");
  await close();
});

test("a number box has no arrows and takes whole numbers of its range only", async ({ browser }) => {
  const { page, close } = await open(browser, "wan");
  await expect(page.locator('input[type="number"]')).toHaveCount(0);
  await page.getByTestId("cfg-line.add").click();
  const at = Number(await page.getByTestId("cfg-line").first().getAttribute("data-rows")) - 1;
  const box = page.getByTestId(`cfg-line.${at}.down_mbps`);
  const hint = page.getByTestId(`cfg-line.${at}.down_mbps-hint`);
  await box.fill("100");
  await box.press("ArrowUp");
  await box.press("ArrowDown");
  await box.hover();
  await page.mouse.wheel(0, 120);
  await expect(box).toHaveValue("100");
  for (const wrong of ["-2", "1.5", "1e3", "abc", "１２"]) {
    await box.fill(wrong);
    await expect(box).toHaveValue("100");
    await expect(hint).toHaveText("只能填整数");
  }
  await box.fill("0");
  await expect(hint).toHaveText("要在 1 到 1000000 之间");
  await box.fill("200");
  await expect(hint).toHaveCount(0);
  await openModule(page, "feishu");
  await page.getByTestId("cfg-sustain_seconds").fill("3");
  await expect(page.getByTestId("cfg-sustain_seconds-hint")).toHaveText("要在 4 到 3600 之间");
  await expect(page.locator('input[type="number"]')).toHaveCount(0);
  await openModule(page, "wan");
  await page.getByTestId("config-drop").click();
  await page.getByTestId("ask-yes").click();
  await close();
});

test("the history tells what changed; an earlier one is applied again", async ({ browser }) => {
  const { page, close } = await open(browser, "limits");
  const loss = page.getByTestId("cfg-loss");
  const apply = async (v: string) => {
    await openModule(page, "limits");
    await loss.fill(v);
    await page.getByTestId("cfg-rtt").fill("60");
    await save(page);
    return revision(page);
  };
  const a = await apply("6");
  const b = await apply("8");
  expect(b).toBeGreaterThan(a);
  await openModule(page, "history");
  await expect(page.getByTestId(`cfg-rev-${b}`)).toContainText("丢包");
  await expect(page.getByTestId(`cfg-restore-${b}`)).toHaveCount(0);
  await page.getByTestId(`cfg-restore-${a}`).click();
  await expect.poll(() => revision(page)).toBeGreaterThan(b);
  await expect(status(page)).toHaveAttribute("data-state", "applied", { timeout: 30_000 });
  await openModule(page, "limits");
  await expect(loss).toHaveValue("6");
  await close();
});

test("switches are filled in once, by place; half typed addresses move nothing", async ({ browser }) => {
  const { page, close } = await open(browser, "switches");
  const core = page.getByTestId("cfg-sw.core");
  const stage = page.getByTestId("cfg-sw.stage");
  const access = page.getByTestId("cfg-sw.access");
  await core.fill("");
  await core.pressSequentially("10.20.0.1, 10.20.0.2");
  // On the way to .11 the text is the address of the core switch.
  await access.fill("");
  await access.pressSequentially("10.20.0.11，172.16.4.0/24");
  await stage.fill("10.20.0.31 - 34");
  await stage.blur();
  await expect(core).toHaveValue("10.20.0.1, 10.20.0.2");
  await expect(stage).toHaveValue("10.20.0.31-34");
  // Nothing is applied yet: the page says so instead of an empty list.
  await expect(page.getByTestId("cfg-sw.stage.head")).toContainText("应用后");
  type Collection = { targets: { address: string; role: string }[]; discovery?: Record<string, unknown> };
  const read = async () => (JSON.parse(await readJSON(page)) as { collection: Collection }).collection;
  const c = await read();
  expect(c.targets.map((t) => `${t.role} ${t.address}`)).toEqual(["core 10.20.0.1", "core 10.20.0.2", "access 10.20.0.11"]);
  expect(c.discovery?.stage_ranges).toEqual(["10.20.0.31-34"]);
  expect(c.discovery?.ranges).toEqual(["172.16.4.0/24"]);
  await openModule(page, "switches");
  await stage.fill("10.20.0");
  await stage.blur();
  await page.getByTestId("config-save").click();
  await expect(page.getByTestId("bad-sw.stage")).toContainText("10.20.0");
  await stage.fill("");
  await access.fill("10.20.0.11");
  await access.blur();
  expect((await read()).discovery).toBeUndefined();
  await close();
});

test("a password is sent once, kept sealed and never shown; a configuration left over can be opened or dropped", async ({ browser }) => {
  const word = "E2E-WRITEONLY-COMMUNITY";
  const { page, close } = await open(browser, "switches");
  const box = page.getByTestId("cfg-snmp");
  await expect(box).toHaveAttribute("type", "password");
  await box.fill(word);
  expect(await readJSON(page)).not.toContain(word);
  // The check never answers: nothing is applied, nothing is left behind.
  const sent = page.waitForRequest((r) => r.url().endsWith("/config/drafts") && r.method() === "POST");
  await page.route("**/preflight", (route) => route.abort("connectionreset"));
  await page.getByTestId("config-save").click();
  expect((await sent).postData()).toContain(word);
  const stored = await (await sent).response();
  expect(await stored?.text()).not.toContain(word);
  await expect(page.locator('[data-testid="config-change-bar"] [data-testid="error"]')).toBeVisible();
  await page.unroute("**/preflight");

  // One that was made elsewhere and not applied.
  const base = "/api/workspaces/demo/config";
  const active = (await (await page.request.get(base)).json()).data as { revision: { revision: number }; config: { collection?: Record<string, unknown> } };
  const csrf = await page.evaluate(() => sessionStorage.getItem("somnus.csrf"));
  const body = { ...active.config, collection: { ...(active.config.collection ?? {}), credentials: { main: { version: "2c", community: { $secret: { value: word } } } } } };
  const made = await page.request.post(`${base}/drafts`, { data: { expected_version: 0, base_revision: active.revision.revision, body }, headers: { "X-CSRF-Token": csrf ?? "" } });
  expect(made.status()).toBe(201);
  await page.reload();
  await expect(page.getByTestId("config-waiting")).toHaveCount(1);
  await page.getByTestId("config-waiting-open").click();
  await expect(status(page)).toHaveAttribute("data-state", "dirty");
  await openModule(page, "switches");
  await expect(box).toHaveValue("");
  await expect(box).toHaveAttribute("placeholder", /已填/);
  const text = await readJSON(page);
  expect(text).toMatch(/"community": \{\s*"\$secret": \{\s*"set": true/);
  expect(text).not.toContain(word);
  await page.getByTestId("config-drop").click();
  await page.getByTestId("ask-yes").click();
  await page.getByTestId("config-waiting-drop").click();
  await page.getByTestId("ask-yes").click();
  await expect(page.getByTestId("config-waiting")).toHaveCount(0);
  await close();
});

test("someone else applied meanwhile: their change is shown, and both are kept", async ({ browser }) => {
  const { page, close } = await open(browser, "limits");
  await page.getByTestId("cfg-loss").fill("9");
  await page.getByTestId("cfg-rtt").fill("90");
  const sess = await signInAdmin();
  const before = structuredClone(((await call("GET", "/api/workspaces/demo/config", sess)).config as { basics?: Record<string, unknown> }).basics ?? {});
  await applyConfig(sess, (c) => {
    c.basics = { ...before, timezone: "Asia/Tokyo" };
  });
  await page.getByTestId("config-save").click();
  await expect(page.getByTestId("config-behind").getByTestId("change-timezone")).toContainText("Asia/Tokyo");
  await page.getByTestId("config-take-over").click();
  await expect(page.getByTestId("config-merged")).toBeVisible();
  await save(page);
  const now = (await call("GET", "/api/workspaces/demo/config", sess)).config as { basics: Record<string, unknown>; monitor: Record<string, unknown> };
  expect([now.basics.timezone, now.monitor.loss_pct, now.monitor.rtt_ms]).toEqual(["Asia/Tokyo", 9, 90]);
  await applyConfig(sess, (c) => {
    c.basics = before;
    delete c.monitor?.loss_pct;
    delete c.monitor?.rtt_ms;
  });
  await close();
});

test("nothing can be typed while a change is being saved, so nothing typed is lost", async ({ browser }) => {
  const { page, close } = await open(browser, "limits");
  const loss = page.getByTestId("cfg-loss");
  const old = await loss.inputValue();
  let release = () => {};
  const held = new Promise<void>((ok) => (release = ok));
  await page.route("**/preflight", async (route) => {
    await held;
    await route.continue();
  });
  await loss.fill("7");
  await page.getByTestId("cfg-rtt").fill("70");
  await page.getByTestId("config-save").click();
  await expect(loss).toBeDisabled();
  await openModule(page, "wireless");
  await expect(page.getByTestId("cfg-unifi.url")).toBeDisabled();
  release();
  await expect(status(page)).toHaveAttribute("data-state", "applied", { timeout: 30_000 });
  await openModule(page, "limits");
  await expect(loss).toBeEnabled();
  await expect(loss).toHaveValue("7");
  await page.unroute("**/preflight");
  await page.getByTestId("config-undo").click();
  await expect(loss).toHaveValue(old);
  await expect(status(page)).toHaveAttribute("data-state", "applied", { timeout: 30_000 });
  await close();
});

test("the name of a site may hold spaces", async ({ browser }) => {
  const { page, close } = await open(browser, "wireless");
  await page.getByTestId("cfg-unifi.sites").fill("Main Hall，北区 2");
  await page.getByTestId("cfg-unifi.sites").blur();
  await expect(page.getByTestId("cfg-unifi.sites")).toHaveValue("Main Hall, 北区 2");
  expect(JSON.parse(await readJSON(page)).integrations.unifi.sites).toEqual(["Main Hall", "北区 2"]);
  await openModule(page, "wireless");
  await page.getByTestId("config-drop").click();
  await page.getByTestId("ask-yes").click();
  await close();
});

test("taking a device away says which one stops being watched", async ({ browser }) => {
  const { page, close } = await open(browser, "switches");
  const before = await revision(page);
  await expect(page.getByTestId("cfg-sv.0.address")).toHaveValue("192.0.2.60");
  await page.getByTestId("cfg-sv.0.remove").click();
  await page.getByTestId("config-save").click();
  await expect(page.getByTestId("config-stops")).toContainText("192.0.2.60");
  // Keeping it is the way back; nothing was applied.
  await page.getByTestId("config-drop").click();
  await expect(page.getByTestId("config-stops")).toHaveCount(0);
  expect(await revision(page)).toBe(before);
  await close();
});

test("a new event: named, filled in and applied, all on the pages", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1440, height: 900 } });
  const page = await ctx.newPage();
  await page.goto("/#/admin?mod=workspaces");
  await page.locator('input[name="username"]').fill("admin");
  await page.locator('input[name="password"]').fill(PASSWORD);
  await page.getByTestId("login-submit").click();
  await page.getByTestId("ws-new-name").fill("E2E 新赛事");
  await page.getByTestId("ws-new").click();
  // It opens at once and is on: nothing else has to be enabled.
  await expect(page.getByTestId("workspace-select")).toContainText("E2E 新赛事");
  await expect(page.getByTestId("cfg-event_name")).toHaveValue("E2E 新赛事");
  await expect(page.getByTestId("config-disabled")).toHaveCount(0);
  await openModule(page, "switches");
  await page.getByTestId("cfg-sv.add").click();
  await page.getByTestId("cfg-sv.0.name").fill("Recorder");
  await page.getByTestId("cfg-sv.0.address").fill("198.51.100.61");
  await save(page);
  await page.getByTestId("top-ping").click();
  await expect(page.getByTestId("view-ping")).toContainText("Recorder", { timeout: 30_000 });
  // Deleted: only while it is off, and only by its name.
  const idOf = async () => {
    const list = (await (await page.request.get("/api/workspaces")).json()).data as { id: string; name: string }[];
    return list.find((w) => w.name === "E2E 新赛事")?.id ?? "";
  };
  const remove = async (id: string) => {
    await page.goto("/#/admin?mod=workspaces");
    await page.getByTestId(`ws-delete-${id}`).click();
    await expect(page.getByTestId(`ws-delete-why-${id}`)).toHaveText("赛事启用中，请先停用再删除。");
    await page.getByTestId(`ws-disable-${id}`).click();
    await expect(page.getByTestId(`ws-enable-${id}`)).toBeVisible();
    await page.getByTestId(`ws-delete-${id}`).click();
    await page.getByTestId("ws-delete-name").fill("E2E");
    await expect(page.getByTestId("ws-delete-confirm")).toBeDisabled();
    await page.getByTestId("ws-delete-name").fill("E2E 新赛事");
    await page.getByTestId("ws-delete-confirm").click();
    // Another event is opened in its place.
    await expect(page.getByTestId("workspace-select")).not.toContainText("E2E 新赛事");
    expect(await idOf()).toBe("");
  };
  const first = await idOf();
  expect(first).toMatch(/^event-\d{8}/);
  await remove(first);
  // One of the same name starts empty.
  await page.goto("/#/admin?mod=workspaces");
  await page.getByTestId("ws-new-name").fill("E2E 新赛事");
  await page.getByTestId("ws-new").click();
  await expect(page.getByTestId("cfg-event_name")).toHaveValue("E2E 新赛事");
  const second = await idOf();
  expect(second).not.toBe(first);
  await openModule(page, "switches");
  await expect(page.getByTestId("cfg-sv")).toHaveAttribute("data-rows", "0");
  await remove(second);
  // Back to the event of the other tests.
  await page.goto("/#/admin?mod=workspaces");
  await page.getByTestId("ws-open-demo").click();
  await expect(page.getByTestId("cfg-event_name")).not.toHaveValue("E2E 新赛事");
  await ctx.close();
});

test("an edit shows what runs now beside it and is taken back alone", async ({ browser }) => {
  const { page, close } = await open(browser, "limits");
  const loss = page.getByTestId("cfg-loss");
  const old = await loss.inputValue();
  await loss.fill("9");
  await openModule(page, "switches");
  // A server renamed, one taken out and one put in.
  const servers = page.getByTestId("cfg-sv");
  const rows = Number(await servers.getAttribute("data-rows"));
  const name = await page.getByTestId("cfg-sv.0.name").inputValue();
  await page.getByTestId("cfg-sv.0.name").fill("Renamed");
  await expect(servers.getByTestId("cfg-was")).toContainText(`原 ${name}`);
  await servers.getByTestId("cfg-undo").click();
  await expect(page.getByTestId("cfg-sv.0.name")).toHaveValue(name);
  await expect(servers.getByTestId("cfg-was")).toHaveCount(0);
  await page.getByTestId("cfg-sv.0.remove").click();
  await expect(servers).toHaveAttribute("data-rows", String(rows - 1));
  await expect(servers.getByTestId("cfg-gone")).toContainText(name);
  await page.getByTestId("cfg-sv.add").click();
  await page.getByTestId(`cfg-sv.${rows - 1}.name`).fill("New");
  await page.getByTestId(`cfg-sv.${rows - 1}.address`).fill("198.51.100.62");
  await expect(servers.getByTestId("cfg-new")).toHaveCount(1);
  // The menu counts what was changed, by page and by part.
  await expect(page.getByTestId("config-mod-switches")).toContainText("改 2");
  await expect(page.getByTestId("config-part-servers")).toContainText("改 2");
  await expect(page.getByTestId("config-mod-event")).not.toContainText("改");
  // Back in its place, with its address.
  await servers.getByTestId("cfg-gone").getByTestId("cfg-undo").click();
  await expect(page.getByTestId("cfg-sv.0.name")).toHaveValue(name);
  await expect(page.getByTestId("cfg-sv.0.address")).toHaveValue("192.0.2.60");
  await page.getByTestId(`cfg-sv.${rows}.remove`).click();
  await expect(page.getByTestId("config-mod-switches")).not.toContainText("改");
  // The other page kept its own edit; typed back, nothing is left to apply.
  await openModule(page, "limits");
  await expect(loss).toHaveValue("9");
  await loss.fill(old);
  await expect(page.getByTestId("config-save")).toBeDisabled();
  await close();
});

test("the menu leads to the parts of a long page and stays clear of the top bar", async ({ browser }) => {
  const { page, close } = await open(browser, "switches");
  // What is at the top of an element is itself, not the bar over it.
  const clear = (id: string) =>
    page.getByTestId(id).evaluate((e) => {
      const b = e.getBoundingClientRect();
      return e.contains(document.elementFromPoint(b.left + 20, b.top + 6));
    });
  for (const part of ["vlans", "dhcp", "core"]) {
    await page.getByTestId(`config-part-${part}`).click();
    await expect(page.getByTestId(`cfg-sec-${part}`)).toBeInViewport();
    await expect.poll(() => clear(`cfg-sec-${part}`)).toBe(true);
    await expect.poll(() => clear("config-mod-event")).toBe(true);
  }
  // A phone has the parts in a row under the list of pages.
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.getByTestId("config-parts")).toBeHidden();
  await page.getByTestId("config-parts-row").getByRole("button").last().click();
  await expect.poll(() => clear("cfg-sec-dhcp")).toBe(true);
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
  await close();
});
