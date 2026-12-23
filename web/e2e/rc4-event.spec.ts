import { expect, test, type Page } from "@playwright/test";
import { PASSWORD } from "./server";
import { DEVICE_TARGETS, INFRA, applyConfig, call, signInAdmin } from "./monitor";

// RC.4 E3/G1: game servers are edited in 管理 (name, address, order) and
// shown on the event screen in that order; the event name is the Workspace
// name, renamed in 管理 → 本场布局 and followed by open screens.

async function signIn(page: Page, route: string, user = "admin") {
  await page.goto(route);
  await page.locator('input[name="username"]').fill(user);
  await page.locator('input[name="password"]').fill(PASSWORD);
  await page.getByTestId("login-submit").click();
}

const SERVERS = [
  ["GS-Shanghai", "198.51.100.11"],
  ["GS-Hangzhou", "198.51.100.12"],
  ["GS-Shenzhen", "198.51.100.13"],
  ["GS-Beijing", "198.51.100.14"],
  ["GS-Chengdu", "198.51.100.15"],
] as const;

test("game servers: five added, reordered and removed in 管理; the event screen lists them in that order", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1920, height: 1080 } });
  const page = await ctx.newPage();
  await signIn(page, "/#/admin?tab=config&mod=switches", "oper");
  await expect(page.getByTestId("config-page")).toBeVisible();
  await page.getByTestId("new-draft").click();
  const list = page.getByTestId("form-server-list");
  // The demo's log server is written in the Ping section only: a server
  // like any other, and removed like one.
  await expect(list).toHaveAttribute("data-rows", "1");
  await expect(page.getByTestId("form-server-list-0-address")).toHaveValue("192.0.2.60");
  await page.getByTestId("form-server-list-0-remove").click();
  await expect(list).toHaveAttribute("data-rows", "0");
  for (const [i, [name, ip]] of SERVERS.entries()) {
    await page.getByTestId("form-server-list-add").click();
    await page.getByTestId(`form-server-list-${i}-name`).fill(name);
    await page.getByTestId(`form-server-list-${i}-address`).fill(ip);
  }
  await expect(list).toHaveAttribute("data-rows", "5");
  // Order: Chengdu moves to the top; the first row cannot move up.
  for (let k = 0; k < 4; k++) await page.getByTestId(`form-server-list-${4 - k}-up`).click();
  await expect(page.getByTestId("form-server-list-0-name")).toHaveValue("GS-Chengdu");
  await expect(page.getByTestId("form-server-list-0-up")).toBeDisabled();
  // The core gateway is a switch and stays in its box.
  await expect(page.getByTestId("form-sw-core-input")).toHaveValue("192.0.2.1");

  await page.getByTestId("save-preflight").click();
  await expect(page.getByTestId("preflight-result")).toHaveAttribute("data-ok", "true");
  await expect(page.getByTestId("diff-table")).toContainText("/infra/gateways");
  await page.getByTestId("apply").click();
  await expect(page.getByTestId("tracked-operation")).toHaveAttribute("data-state", "applied", { timeout: 30_000 });

  const want = ["GS-Chengdu", "GS-Shanghai", "GS-Hangzhou", "GS-Shenzhen", "GS-Beijing"];
  const cfg = (await (await page.request.get("/api/v2/workspaces/demo/config")).json()).data.config;
  expect((cfg.infra.gateways as { kind: string; name: string }[]).filter((g) => g.kind === "server").map((g) => g.name)).toEqual(want);
  // Removed everywhere: nothing goes on being pinged without a page.
  expect(JSON.stringify(cfg)).not.toContain("192.0.2.60");
  // No primary / backup role anywhere.
  expect(JSON.stringify(cfg.infra.gateways)).not.toMatch(/primary|backup|standby/);

  await page.goto("/#/event");
  const servers = page.getByTestId("screen-servers");
  await expect(servers).toBeVisible({ timeout: 30_000 });
  for (const [i, n] of want.entries()) await expect(page.getByTestId(`screen-server-${i}`)).toContainText(n, { timeout: 30_000 });
  await expect(servers).not.toContainText("198.51.100.");
  await expect(page.getByTestId("screen-server-0-chart")).toBeVisible();
  await page.screenshot({ path: "test-results/rc4-event-five-servers.png" });

  // Restore the demo infrastructure for the other tests.
  const sess = await signInAdmin();
  await applyConfig(sess, (c) => {
    c.infra = INFRA;
    c.monitor = { ...(c.monitor ?? {}), targets: DEVICE_TARGETS };
  });
  await ctx.close();
});

test("event name: the Workspace name, renamed by an administrator in 管理 → 本场布局; open screens and the title follow", async ({ browser }) => {
  const sess = await signInAdmin();
  const before = ((await call("GET", "/api/v2/workspaces/demo", sess)).workspace as { name: string }).name;
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1920, height: 1080 } });
  const page = await ctx.newPage();
  await signIn(page, "/#/admin?tab=stage");
  await expect(page.getByTestId("event-name-input")).toHaveValue(before);
  const screen = await ctx.newPage();
  await screen.goto("/#/event");
  await expect(screen.getByTestId("screen-title")).toHaveText(before);

  await page.getByTestId("event-name-input").fill("  RC4 杯 总决赛  ");
  const t0 = Date.now();
  await page.getByTestId("event-name-save").click();
  await expect(screen.getByTestId("screen-title")).toHaveText("RC4 杯 总决赛", { timeout: 5_000 });
  console.log(`RC4-G event name reached the open screen in ${Date.now() - t0} ms`);
  await expect(screen).toHaveTitle(/RC4 杯 总决赛/);
  await expect(page.getByTestId("event-name-save")).toBeDisabled();
  // The id is unchanged; the selector lists the new name.
  const detail = await call("GET", "/api/v2/workspaces/demo", sess);
  expect((detail.workspace as { id: string; name: string }).id).toBe("demo");
  const list = (await (await page.request.get("/api/v2/workspaces")).json()).data as { id: string; name: string }[];
  expect(list.find((w) => w.id === "demo")?.name).toBe("RC4 杯 总决赛");

  // An operator sees the name but cannot rename (workspace.manage).
  const octx = await browser.newContext({ locale: "zh-CN" });
  const op = await octx.newPage();
  await signIn(op, "/#/admin?tab=stage", "oper");
  await expect(op.getByTestId("event-name-input")).toBeDisabled();
  await expect(op.getByTestId("event-name-admin-only")).toBeVisible();
  await expect(op.getByTestId("event-name-save")).toHaveCount(0);
  await octx.close();

  await page.getByTestId("event-name-input").fill(before);
  const t1 = Date.now();
  await page.getByTestId("event-name-save").click();
  await expect(screen.getByTestId("screen-title")).toHaveText(before, { timeout: 5_000 });
  console.log(`RC4-G renamed back on the open screen in ${Date.now() - t1} ms`);
  await ctx.close();
});
