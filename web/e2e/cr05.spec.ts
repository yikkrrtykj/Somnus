import { expect, test, type Browser, type Page } from "@playwright/test";
import { PASSWORD } from "./server";
import { editJSON, openModule, revision, save } from "./config-nav";

// C-R05: configuration UI functional closure on the real binary.

async function signIn(page: Page, user: string) {
  // V2.0-D: monitoring views are the landing page; configuration lives in
  // the Admin view.
  await page.goto("/#/admin");
  await page.locator('input[name="username"]').fill(user);
  await page.locator('input[name="password"]').fill(PASSWORD);
  await page.getByTestId("login-submit").click();
  await expect(page.getByTestId("signed-in")).toBeVisible();
}

async function fresh(browser: Browser, locale = "en-US") {
  const ctx = await browser.newContext({ locale, viewport: { width: 1440, height: 900 } });
  return { ctx, page: await ctx.newPage() };
}

const eventName = (name: string) => (s: string) => s.replace(/"event_name": "[^"]*"/, `"event_name": "${name}"`);

test("unsaved changes: leaving asks first, and leaving drops them", async ({ browser }) => {
  const { ctx, page } = await fresh(browser);
  await signIn(page, "oper");
  await editJSON(page, eventName("Unsaved Guard Cup"));
  const box = page.getByTestId("cfg-json");
  const edited = await box.inputValue();
  const before = await revision(page);
  // Another page of the configuration keeps the change.
  await openModule(page, "event");
  await openModule(page, "json");
  await expect(box).toHaveValue(edited);

  // Leaving: dismissed keeps the page and the change; accepted leaves.
  page.once("dialog", (d) => void d.dismiss());
  await page.getByTestId("top-infra").click();
  await expect(box).toHaveValue(edited);
  page.once("dialog", (d) => void d.accept());
  await page.getByTestId("top-infra").click();
  await expect(page.getByTestId("config-page")).toHaveCount(0);

  await page.getByTestId("top-admin").click();
  await expect(page.getByTestId("config-status")).toHaveAttribute("data-state", "clean");
  expect(await revision(page)).toBe(before);
  await openModule(page, "json");
  await expect(box).not.toHaveValue(/Unsaved Guard Cup/);
  await ctx.close();
});

test("Apply retries reuse the request key; the operation is restored by id after a refresh", async ({ browser }) => {
  const { ctx, page } = await fresh(browser);
  await signIn(page, "oper");
  await editJSON(page, eventName("Retry Key Cup"));

  // The first Apply reaches the server, but its answer is lost.
  const keys: string[] = [];
  let firstOp = "";
  await page.route("**/config/apply", async (route) => {
    keys.push(JSON.parse(route.request().postData() ?? "{}").request_key);
    const r = await route.fetch();
    firstOp = (await r.json()).data.operation.id;
    await route.abort("connectionreset");
  });
  await page.getByTestId("config-save").click();
  const pending = page.getByTestId("apply-pending");
  await expect(pending).toBeVisible();
  await page.unroute("**/config/apply");
  const key = await pending.getAttribute("data-request-key");
  expect(key).toBe(keys[0]);

  // A refresh keeps the pending request; the retry sends the same key and
  // gets the same operation (idempotent), not a second Apply.
  await page.reload();
  await expect(page.getByTestId("apply-pending")).toHaveAttribute("data-request-key", key ?? "");
  const [retried] = await Promise.all([page.waitForRequest("**/config/apply"), page.getByTestId("apply-retry").click()]);
  expect(JSON.parse(retried.postData() ?? "{}").request_key).toBe(key);
  const tracked = page.getByTestId("config-status");
  await expect(tracked).toHaveAttribute("data-op-id", firstOp);
  await expect(page.getByTestId("apply-pending")).toHaveCount(0);

  // After another refresh the same operation is restored by its id.
  await page.reload();
  await expect(page.getByTestId("config-status")).toHaveAttribute("data-op-id", firstOp);
  await expect(page.getByTestId("config-status")).toHaveAttribute("data-state", "applied", { timeout: 30_000 });
  const ops = await (await page.request.get("/api/v2/workspaces/demo/config/operations?limit=50")).json();
  expect((ops.data as { request_key?: string; id: string }[]).filter((o) => o.id === firstOp)).toHaveLength(1);
  await ctx.close();
});

test("Workspace switch cancels the old scope; the stored Workspace survives a slow preference load; a new user starts clean", async ({ browser }) => {
  const { ctx, page } = await fresh(browser);
  await signIn(page, "admin");
  const csrf = await page.evaluate(() => sessionStorage.getItem("monitor.csrf"));
  const created = await page.request.post("/api/v2/workspaces", { data: { id: "e2e-b", name: "E2E B" }, headers: { "X-CSRF-Token": csrf ?? "" } });
  expect([201, 409]).toContain(created.status());
  await page.reload();
  await expect(page.getByTestId("config-page")).toHaveAttribute("data-revision", /\d+/);
  const demoRevision = await revision(page);

  // demo's configuration answers slowly; the switch must not let it land.
  let released = false;
  await page.route("**/api/v2/workspaces/demo/config", async (route) => {
    await new Promise((r) => setTimeout(r, 1500));
    released = true;
    await route.continue().catch(() => undefined);
  });
  await page.getByTestId("top-infra").click();
  await page.getByTestId("top-admin").click();
  await page.getByTestId("workspace-select").click();
  await page.getByTestId("workspace-select-e2e-b").click();
  // e2e-b is at revision 1; demo is further along (earlier Applies).
  expect(demoRevision).toBeGreaterThan(1);
  await expect(page.getByTestId("config-page")).toHaveAttribute("data-revision", "1");
  await expect.poll(() => released, { timeout: 5000 }).toBe(true);
  await page.waitForTimeout(300);
  await expect(page.getByTestId("config-page")).toHaveAttribute("data-revision", "1");
  await page.unroute("**/api/v2/workspaces/demo/config");

  // The preference (e2e-b) arrives after the Workspace list: it still wins.
  await page.route("**/api/v2/me/preferences", async (route) => {
    if (route.request().method() === "GET") await new Promise((r) => setTimeout(r, 1200));
    await route.continue();
  });
  await page.reload();
  await expect(page.getByTestId("workspace-select")).toHaveText(/E2E B/);
  await page.unroute("**/api/v2/me/preferences");

  // Another user in the same tab never sees the previous user's scope.
  await page.getByTestId("logout").click();
  await signIn(page, "oper");
  await expect(page.getByTestId("workspace-select")).not.toHaveText(/E2E B/);
  await page.getByTestId("workspace-select").click();
  await expect(page.getByTestId("workspace-select-e2e-b")).toHaveCount(0);
  await ctx.close();
});

test("big-screen language through a real Apply, Kiosk read and refresh", async ({ browser }) => {
  const { ctx, page } = await fresh(browser, "zh-CN");
  await signIn(page, "admin");
  // The admin's stored Workspace may be another one (previous test).
  await page.getByTestId("workspace-select").click();
  await page.getByTestId("workspace-select-demo").click();
  const setLanguage = async (lang: "en-US" | "zh-CN") => {
    await openModule(page, "event");
    await page.getByTestId("cfg-language").selectOption(lang);
    await save(page);
  };
  await setLanguage("en-US");
  const csrf = await page.evaluate(() => sessionStorage.getItem("monitor.csrf"));
  const issued = await page.request.post("/api/v2/workspaces/demo/kiosk-credentials", { data: { ttl_seconds: 3600 }, headers: { "X-CSRF-Token": csrf ?? "" } });
  const token = (await issued.json()).data.token as string;
  const kctx = await browser.newContext({ locale: "zh-CN" });
  const kiosk = await kctx.newPage();
  await kiosk.goto(`/#kiosk=${token}`);
  // The applied revision is already published (measured 3-27 ms after the
  // Apply); the bound covers the Kiosk's first load of the event screen.
  await expect(kiosk.getByTestId("screen-online")).toContainText("Online", { timeout: 15_000 });
  // D-R04: the Kiosk is a restricted projection: seats are shown (real
  // statuses) but carry no address and link nowhere.
  await expect(kiosk.getByTestId("tournament-screen")).toHaveAttribute("data-kiosk", "true");
  await expect(kiosk.locator("li[data-testid^=seat-]").first()).toBeVisible();
  await expect(kiosk.locator("[data-testid$=-ip]")).toHaveCount(0);
  await expect(kiosk.locator("[data-testid^=seat-][data-testid$=-link]")).toHaveCount(0);
  await expect(kiosk.locator("body")).not.toContainText(/\b10\.99\.\d+\.\d+\b/);
  const shown = await (await kiosk.request.get("/api/v2/workspaces/demo/projections/bigscreen")).json();
  expect(shown.data.language).toBe("en-US");
  await kiosk.reload();
  await expect(kiosk.getByTestId("screen-online")).toContainText("Online");
  // The operator's own language is unaffected; restore the screen language.
  await expect(page.getByTestId("config-mod-event")).toHaveText(/赛事和选手/);
  await setLanguage("zh-CN");
  await expect(kiosk.getByTestId("screen-online")).toContainText("在线", { timeout: 15_000 });
  await kiosk.reload();
  await expect(kiosk.getByTestId("screen-online")).toContainText("在线");
  await kctx.close();
  await ctx.close();
});
