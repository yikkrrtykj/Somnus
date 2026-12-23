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

test("by server IP: sign in, every page, save a team name, open the big screen link", async ({ browser }) => {
  test.skip(!ip || !!process.env.E2E_BASE_URL, "needs a LAN address and the local server");
  const ctx = await browser.newContext({ baseURL: base });
  const page = await ctx.newPage();
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(`${page.url()}: ${e.message}`));

  await page.goto("/");
  expect(await page.evaluate(() => window.isSecureContext)).toBe(false);
  // Nothing but the sign-in form before signing in.
  await expect(page.locator('input[name="password"]')).toBeVisible();
  expect((await page.request.get("/api/v2/workspaces")).status()).toBe(401);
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

  const csrf = await page.evaluate(() => sessionStorage.getItem("monitor.csrf"));
  const issued = await page.request.post("/api/v2/workspaces/demo/kiosk-credentials", { data: { ttl_seconds: 600 }, headers: { "X-CSRF-Token": csrf ?? "" } });
  const token = (await issued.json()).data.token as string;
  const kctx = await browser.newContext({ baseURL: base });
  const kiosk = await kctx.newPage();
  kiosk.on("pageerror", (e) => errors.push(`kiosk: ${e.message}`));
  await kiosk.goto(`/#kiosk=${token}`);
  await expect(kiosk.getByTestId("tournament-screen")).toHaveAttribute("data-kiosk", "true", { timeout: 15_000 });
  await expect(kiosk.locator("body")).toContainText("局域网战队", { timeout: 15_000 });
  await kctx.close();

  await name.fill("");
  await save(page);
  expect(errors).toEqual([]);
  await ctx.close();
});
