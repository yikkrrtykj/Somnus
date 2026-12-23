import { createServer, connect, type AddressInfo, type Server } from "node:net";
import { networkInterfaces } from "node:os";
import { expect, test } from "@playwright/test";
import { save } from "./config-nav";
import { PASSWORD, PORT } from "./server";

// The console opened the way the venue does: http://<server IP>, not
// localhost. Browsers treat that as an insecure context and take away part
// of their API (crypto.randomUUID, clipboard, ...), which a test on
// 127.0.0.1 never notices. A plain TCP forward on this machine's LAN
// address stands in for the LAN listener, which the Go tests cover.
const ip = Object.values(networkInterfaces())
  .flat()
  .find((a) => a && a.family === "IPv4" && !a.internal)?.address;

let forward: Server | undefined;
let base = "";

test.beforeAll(async () => {
  if (!ip) return;
  forward = createServer((client) => {
    const upstream = connect(PORT, "127.0.0.1");
    client.on("error", () => upstream.destroy());
    upstream.on("error", () => client.destroy());
    client.pipe(upstream).pipe(client);
  });
  await new Promise<void>((done) => forward?.listen(0, ip, done));
  base = `http://${ip}:${(forward.address() as AddressInfo).port}`;
});

test.afterAll(() => {
  forward?.close();
});

test("by server IP: every page without an account, sign in at the configuration, save a team name, open the big screen", async ({ browser }) => {
  test.skip(!ip || !!process.env.E2E_BASE_URL, "needs a LAN address and the local server");
  const ctx = await browser.newContext({ baseURL: base });
  const page = await ctx.newPage();
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(`${page.url()}: ${e.message}`));

  await page.goto("/");
  expect(await page.evaluate(() => window.isSecureContext)).toBe(false);
  // Watching needs no account; the configuration asks for one.
  for (const route of ["infra", "ping", "topology", "event", "diag", "health"]) {
    await page.goto(`/#/${route}`);
    await page.waitForTimeout(300);
    await expect(page.locator('input[name="password"]')).toHaveCount(0);
  }
  expect((await page.request.get("/api/v2/workspaces/demo/config")).status()).toBe(401);
  await page.goto("/#/admin");
  await expect(page.locator('input[name="password"]')).toBeVisible();
  await page.locator('input[name="username"]').fill("admin");
  await page.locator('input[name="password"]').fill(PASSWORD);
  await page.getByTestId("login-submit").click();
  await expect(page.locator('input[name="password"]')).toHaveCount(0);

  for (const route of ["infra", "ping", "topology", "event", "diag", "health", "admin?mod=switches", "admin?mod=event"]) {
    await page.goto(`/#/${route}`);
    await page.waitForTimeout(500);
    await expect(page.locator('input[name="password"]')).toHaveCount(0);
  }

  // A write from the page, with its generated request key.
  const name = page.locator('input[data-testid^="cfg-team."]').first();
  await name.fill("局域网战队");
  await save(page);

  const kctx = await browser.newContext({ baseURL: base });
  const wall = await kctx.newPage();
  wall.on("pageerror", (e) => errors.push(`wall: ${e.message}`));
  await wall.goto("/event?ws=demo");
  await expect(wall.getByTestId("tournament-screen")).toHaveAttribute("data-wall", "true", { timeout: 15_000 });
  await expect(wall.locator("body")).toContainText("局域网战队", { timeout: 15_000 });
  await kctx.close();

  await name.fill("");
  await save(page);
  expect(errors).toEqual([]);
  await ctx.close();
});
