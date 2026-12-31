import { expect, test, type Page, type Browser } from "./test";
import { mkdirSync } from "node:fs";
import { PASSWORD } from "./server";
import { editJSON, openModule, save } from "./config-nav";

const SHOTS = process.env.E2E_SCREENSHOTS;
if (SHOTS) mkdirSync(SHOTS, { recursive: true });
async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage: true });
}

async function signIn(page: Page, user: string) {
  // 2.0-D: monitoring views are the landing page; configuration lives in
  // the Admin view.
  await page.goto("/#/admin");
  await page.locator('input[name="username"]').fill(user);
  await page.locator('input[name="password"]').fill(PASSWORD);
  await page.getByTestId("login-submit").click();
  await expect(page.getByTestId("signed-in")).toBeVisible();
}

async function chooseLanguage(page: Page, lang: "zh-CN" | "en-US") {
  await page.getByTestId("language-select").click();
  await page.getByTestId(`language-select-${lang}`).click();
}

async function newContext(browser: Browser, locale: string) {
  return browser.newContext({ locale, viewport: { width: 1440, height: 900 }, deviceScaleFactor: SHOTS ? 2 : 1 });
}

test("first visit follows the browser language; zh* → zh-CN, en* → en-US, other → zh-CN", async ({ browser }) => {
  for (const [locale, label] of [["zh-TW", "登录"], ["en-GB", "Sign in"], ["fr-FR", "登录"]] as const) {
    const ctx = await newContext(browser, locale);
    const page = await ctx.newPage();
    await page.goto("/#/admin");
    await expect(page.getByTestId("login-submit")).toHaveText(label);
    if (locale === "zh-TW") await shot(page, "login-zh-CN");
    if (locale === "en-GB") await shot(page, "login-en-US");
    await ctx.close();
  }
});

test("what a browser remembers from 2.3.1 goes along", async ({ browser }) => {
  const ctx = await newContext(browser, "zh-CN");
  const page = await ctx.newPage();
  await page.goto("/#/admin");
  await expect(page.getByTestId("login-submit")).toHaveText("登录");
  await page.evaluate(() => {
    localStorage.clear();
    localStorage.setItem("monitor.language", "en-US");
    localStorage.setItem("monitor.inspector.portwidth", "300");
    localStorage.setItem("somnus.inspector.portwidth", "200");
  });
  await page.reload();
  await expect(page.getByTestId("login-submit")).toHaveText("Sign in");
  expect(await page.evaluate(() => Object.fromEntries(Object.entries(localStorage)))).toEqual({ "somnus.workspace": "demo", "somnus.language": "en-US", "somnus.inspector.portwidth": "200" });
  await ctx.close();
});

test("the language preference is stored on the server; switching keeps Workspace, page and unsaved changes", async ({ browser }) => {
  const ctx = await newContext(browser, "zh-CN");
  const page = await ctx.newPage();
  await signIn(page, "oper");
  const tab = page.getByTestId("config-mod-event");
  await expect(tab).toHaveText(/赛事和选手/);
  await editJSON(page, (s) => s.replace(/"event_name": "[^"]*"/, '"event_name": "Language Switch Cup"'));
  const box = page.getByTestId("cfg-json");
  const edited = await box.inputValue();
  expect(edited).toContain("Language Switch Cup");
  // The UI switches at once and saves the preference in the background:
  // wait for the save before the reload below, or the reload can read the
  // old preference.
  const saved = page.waitForResponse((r) => r.url().endsWith("/api/me/preferences") && r.request().method() === "PUT" && r.ok());
  await chooseLanguage(page, "en-US");
  await saved;
  await expect(tab).toHaveText(/Event and players/);
  // Unsaved changes and the current page survive the switch.
  await expect(box).toHaveValue(edited);
  await expect(page.getByTestId("workspace-select")).toBeVisible();
  // Persisted server-side: a reload and a new sign-in keep English.
  await page.reload();
  await expect(tab).toHaveText(/Event and players/);
  await page.getByTestId("logout").click();
  await signIn(page, "oper");
  await expect(tab).toHaveText(/Event and players/);
  const prefs = await page.request.get("/api/me/preferences");
  expect((await prefs.json()).data.language).toBe("en-US");
  await chooseLanguage(page, "zh-CN");
  await expect(tab).toHaveText(/赛事和选手/);
  await ctx.close();
});

test("configuration through the UI: a change is saved, applied and in the history", async ({ browser }) => {
  for (const lang of ["zh-CN", "en-US"] as const) {
    const ctx = await newContext(browser, lang);
    const page = await ctx.newPage();
    await signIn(page, "oper");
    await chooseLanguage(page, lang);
    await editJSON(page, (s) => s.replace(/"event_name": "[^"]*"/, `"event_name": "E2E ${lang}"`));
    await page.getByTestId("config-show-changes").click();
    await expect(page.getByTestId("change-event_name")).toContainText(`E2E ${lang}`);
    await shot(page, `config-changes-${lang}`);
    const applied = page.waitForResponse((r) => r.url().endsWith("/config/apply") && r.status() === 202);
    await save(page);
    const opId = (await (await applied).json()).data.operation.id as string;
    await openModule(page, "history");
    await page.getByTestId("cfg-operations").locator("summary").click();
    await expect(page.locator(`[data-testid="operation"][data-op-id="${opId}"]`)).toHaveAttribute("data-state", "applied", { timeout: 30_000 });
    await shot(page, `config-applied-${lang}`);
    const ws = await (await page.request.get("/api/workspaces/demo")).json();
    expect(ws.data.event_name).toBe(`E2E ${lang}`);
    await ctx.close();
  }
});

test("identity review decision through the UI", async ({ browser }) => {
  const ctx = await newContext(browser, "en-US");
  const page = await ctx.newPage();
  await signIn(page, "oper");
  // A device that only a person can tell shows above the configuration, with
  // its address and what it was, and is answered there.
  const rows = page.getByTestId("identity-question");
  const asked = rows.filter({ hasText: "192.0.2.199" });
  await expect(asked).toBeVisible();
  const before = await rows.count();
  await shot(page, "identity-en-US");
  await chooseLanguage(page, "zh-CN");
  await expect(asked).toContainText("edge-e2e");
  await shot(page, "identity-zh-CN");
  await expect(asked.getByTestId("identity-keep")).toHaveText("保持原样");
  await asked.getByTestId("identity-new").click();
  await expect(rows).toHaveCount(before - 1);
  await ctx.close();
});

test("RBAC: Admin and Operator configure; a Viewer and who is not signed in cannot; the big screen keeps its own language", async ({ browser }) => {
  const admin = await (await newContext(browser, "en-US")).newPage();
  await signIn(admin, "admin");
  await expect(admin.getByTestId("config-page")).toBeVisible();
  expect((await admin.request.get("/api/workspaces/demo/config")).status()).toBe(200);

  const viewer = await (await newContext(browser, "zh-CN")).newPage();
  await signIn(viewer, "view");
  await expect(viewer.getByTestId("control-workspaces")).toBeVisible();
  await expect(viewer.getByTestId("config-page")).toHaveCount(0);
  for (const path of ["/api/workspaces/demo/config", "/api/workspaces/demo/identity-reviews"]) {
    const r = await viewer.request.get(path);
    expect(r.status()).toBe(403);
    expect((await r.json()).error.code).toBe("forbidden");
  }
  await shot(viewer, "viewer-zh-CN");

  // The admin prefers English; the big screen still follows its own
  // configuration (zh-CN by default).
  const wall = await (await newContext(browser, "en-US")).newPage();
  await wall.goto("/event?ws=demo");
  await expect(wall.getByTestId("screen-online")).toContainText("在线");
  expect((await wall.request.get("/api/workspaces/demo/config")).status()).toBe(401);
  // Its own page of the configuration asks for an account.
  await wall.goto("/#/admin");
  await expect(wall.getByTestId("login-submit")).toBeVisible();
  await expect(wall.getByTestId("config-page")).toHaveCount(0);
  await wall.goto("/event?ws=demo");
  await expect(wall.getByTestId("screen-online")).toBeVisible();
  await shot(wall, "big-screen-zh-CN");
});

test("no external request; error codes are language neutral", async ({ browser }) => {
  const ctx = await newContext(browser, "en-US");
  const page = await ctx.newPage();
  const external: string[] = [];
  const csp: string[] = [];
  page.on("console", (m) => {
    if (/Content Security Policy|Refused to/.test(m.text())) csp.push(m.text());
  });
  page.on("request", (r) => {
    if (!r.url().startsWith("http://127.0.0.1:")) external.push(r.url());
  });
  await signIn(page, "oper");
  await page.goto("/#/admin");
  await openModule(page, "workspaces");
  expect(external).toEqual([]);
  expect(csp).toEqual([]);
  const bad = await page.request.post("/api/auth/login", { data: { username: "oper", password: "wrong" } });
  const body = await bad.json();
  expect(body.error.code).toMatch(/^[a-z_]+$/);
  await ctx.close();
});
