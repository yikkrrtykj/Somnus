import { expect, test, type Page } from "@playwright/test";
import { PASSWORD } from "./server";
import { openModule } from "./config-nav";

// UI-R2-F: the module workbench over the configuration transaction. Forms
// only edit the draft; Draft → Diff → Preflight → Apply gates stay on the
// server and in the change bar.

async function signIn(page: Page, route: string) {
  await page.goto(route);
  await page.locator('input[name="username"]').fill("oper");
  await page.locator('input[name="password"]').fill(PASSWORD);
  await page.getByTestId("login-submit").click();
  await expect(page.getByTestId("config-page")).toBeVisible();
}

test("module form edits the draft; unsaved blocks pre-flight and apply; save and pre-flight then apply", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "en-US", viewport: { width: 1920, height: 1080 } });
  const page = await ctx.newPage();
  await signIn(page, "/#/admin?tab=config&mod=basics");
  const name = page.getByTestId("form-event-name");
  // Without a draft the form shows the active configuration read-only.
  await expect(page.getByTestId("config-need-draft")).toBeVisible();
  await expect(name).toBeDisabled();
  const before = await page.getByTestId("active-revision").innerText();

  await page.getByTestId("new-draft").click();
  await expect(name).toBeEnabled();
  await name.fill("Module Form Cup");
  await expect(page.getByTestId("draft-dirty")).toBeVisible();
  await expect(page.getByTestId("run-preflight")).toBeDisabled();
  await expect(page.getByTestId("apply")).toBeDisabled();
  // The form wrote the same draft JSON the advanced editor shows.
  await openModule(page, "json");
  expect(await page.getByTestId("draft-body").inputValue()).toContain('"event_name": "Module Form Cup"');
  await page.getByTestId("config-mod-basics").click();
  await expect(name).toHaveValue("Module Form Cup");

  await page.getByTestId("save-preflight").click();
  await expect(page.getByTestId("draft-dirty")).toHaveCount(0);
  await expect(page.getByTestId("preflight-result")).toHaveAttribute("data-ok", "true");
  await expect(page.getByTestId("diff-table")).toContainText("/basics/event_name");
  // An edit after the pre-flight makes it stale again.
  await name.fill("Module Form Cup 2");
  await expect(page.getByTestId("preflight-stale")).toBeVisible();
  await expect(page.getByTestId("apply")).toBeDisabled();
  await page.getByTestId("save-preflight").click();
  await expect(page.getByTestId("preflight-result")).toHaveAttribute("data-ok", "true");
  await page.getByTestId("apply").click();
  await expect(page.getByTestId("tracked-operation")).toHaveAttribute("data-state", "applied");
  await expect(page.getByTestId("active-revision")).not.toHaveText(before);
  await ctx.close();
});

test("a failed pre-flight cannot apply and links to the module to fix", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1440, height: 900 } });
  const page = await ctx.newPage();
  await signIn(page, "/#/admin?tab=config&mod=basics");
  await page.getByTestId("new-draft").click();
  await page.locator('[data-testid="form-basics"] input').nth(1).fill("Mars/Olympus");
  await page.getByTestId("config-mod-isp").click();
  await page.getByTestId("save-preflight").click();
  await expect(page.getByTestId("preflight-result")).toHaveAttribute("data-ok", "false");
  await expect(page.getByTestId("apply")).toBeDisabled();
  await page.getByTestId("check-goto-basics.timezone").click();
  await expect(page.getByTestId("config-page")).toHaveAttribute("data-module", "basics");
  await ctx.close();
});

test("VB-11: a plain credential typed into the JSON editor is refused by the server and never stored", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "en-US", viewport: { width: 1440, height: 900 } });
  const page = await ctx.newPage();
  await signIn(page, "/#/admin?tab=config&mod=json");
  await page.getByTestId("new-draft").click();
  const body = page.getByTestId("draft-body");
  await expect(body).not.toHaveValue("");
  const plain = "E2E-PLAINTEXT-HOOK-5678";
  const obj = JSON.parse(await body.inputValue()) as { notifications?: { feishu?: Record<string, unknown> } };
  obj.notifications = { ...(obj.notifications ?? {}), feishu: { ...(obj.notifications?.feishu ?? {}), webhook: plain } };
  await body.fill(JSON.stringify(obj, null, 2));
  await page.getByTestId("save-draft").click();
  await expect(page.locator('[data-testid="config-change-bar"] [data-testid="error"]')).toHaveAttribute("data-code", "secret_plaintext");
  await expect(page.getByTestId("draft-dirty")).toBeVisible();
  const drafts = await page.request.get("/api/v2/workspaces/demo/config/drafts");
  expect(await drafts.text()).not.toContain(plain);
  await ctx.close();
});

test("the wizard and module navigation keep the draft text; the credentials module never shows values", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1920, height: 1080 } });
  const page = await ctx.newPage();
  await signIn(page, "/#/admin?tab=config");
  await page.getByTestId("config-wizard-toggle").click();
  await expect(page.getByTestId("config-wizard")).toBeVisible();
  await page.getByTestId("new-draft").click();
  await page.getByTestId("wizard-isp").click();
  await expect(page.getByTestId("config-page")).toHaveAttribute("data-module", "isp");
  await page.getByTestId("form-isp-lines-add").click();
  await page.getByTestId("form-isp-lines-0-name").fill("WIZ-LINE");
  await page.getByTestId("wizard-basics").click();
  await page.getByTestId("wizard-isp").click();
  await expect(page.getByTestId("form-isp-lines-0-name")).toHaveValue("WIZ-LINE");
  await openModule(page, "credentials");
  for (const id of ["dhcpPassword", "feishuWebhook"]) await expect(page.getByTestId(`secret-${id}`)).toBeVisible();
  await expect(page.getByTestId("form-credentials")).not.toContainText("$secret");
  await ctx.close();
});

// From an empty draft: a line is a name and its bandwidth, the firewall an
// address; nothing else is needed to look for the line.
test("ISP line and firewall by hand: the search for WAN ports is on without an interface index", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1440, height: 900 } });
  const page = await ctx.newPage();
  await signIn(page, "/#/admin?tab=config&mod=json");
  await page.getByTestId("new-draft").click();
  const body = page.getByTestId("draft-body");
  await expect(body).not.toHaveValue("");
  const draft = JSON.parse(await body.inputValue()) as Record<string, unknown>;
  delete draft.infra;
  delete draft.collection;
  await body.fill(JSON.stringify(draft, null, 2));
  await openModule(page, "isp");
  await expect(page.getByTestId("form-isp-no-firewall")).toBeVisible();
  await page.getByTestId("form-isp-lines-add").click();
  await page.getByTestId("form-isp-lines-0-name").fill("eth0");
  await page.getByTestId("form-isp-lines-0-down_mbps").fill("500");
  await openModule(page, "firewall");
  await page.getByTestId("form-firewall-add").click();
  await page.getByTestId("form-fw-vip").fill("10.0.0.254");
  await openModule(page, "isp");
  await expect(page.getByTestId("form-isp-no-firewall")).toHaveCount(0);
  await expect(page.getByTestId("form-isp-lines-0-down_mbps")).toHaveValue("500");
  await page.locator('[data-testid="form-isp-manual"] summary').click();
  await expect(page.getByTestId("form-isp-auto")).toBeChecked();
  await openModule(page, "json");
  const isp = (JSON.parse(await body.inputValue()) as { infra: { isp: unknown } }).infra.isp;
  expect(isp).toEqual({ lines: [{ name: "eth0" }], capacity: [{ isp: "eth0", down_mbps: 500, source: "contract" }], auto_discovery: true, discovery_targets: ["10.0.0.254"] });
  await ctx.close();
});

// Restore: an earlier revision becomes a new draft that still goes through
// pre-flight and apply (no shortcut around the transaction).
test("restoring a revision makes a draft that applies through the same gates", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "en-US", viewport: { width: 1920, height: 1080 } });
  const page = await ctx.newPage();
  await signIn(page, "/#/admin?tab=config&mod=basics");
  const name = page.getByTestId("form-event-name");
  const applyName = async (v: string) => {
    await page.getByTestId("new-draft").click();
    await expect(name).toBeEnabled();
    await name.fill(v);
    await page.getByTestId("save-preflight").click();
    await expect(page.getByTestId("preflight-result")).toHaveAttribute("data-ok", "true");
    await page.getByTestId("apply").click();
    await expect(page.getByTestId("tracked-operation")).toHaveAttribute("data-state", "applied");
    await expect(name).toHaveValue(v);
    return Number(((await page.getByTestId("active-revision").innerText()).match(/\d+/) ?? ["0"])[0]);
  };
  const ra = await applyName("Restore Cup A");
  const rb = await applyName("Restore Cup B");
  expect(rb).toBeGreaterThan(ra);

  await page.getByTestId("config-mod-history").click();
  await page.getByTestId(`restore-r${ra}`).click();
  // The restored body is a draft: nothing is active yet.
  await expect(page.getByTestId("active-revision")).toContainText(String(rb));
  await openModule(page, "json");
  await expect(page.getByTestId("draft-body")).toHaveValue(/"event_name": "Restore Cup A"/);
  // The server stored it as a draft; it still needs its own pre-flight.
  await expect(page.getByTestId("apply")).toBeDisabled();
  await page.getByTestId("run-preflight").click();
  await expect(page.getByTestId("preflight-result")).toHaveAttribute("data-ok", "true");
  await page.getByTestId("apply").click();
  await expect(page.getByTestId("tracked-operation")).toHaveAttribute("data-state", "applied");
  await page.getByTestId("config-mod-basics").click();
  await expect(name).toHaveValue("Restore Cup A");
  await expect(page.getByTestId("active-revision")).not.toContainText(String(rb));
  await ctx.close();
});

test("switches are filled in once, by place; half typed addresses move nothing", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1440, height: 900 } });
  const page = await ctx.newPage();
  await signIn(page, "/#/admin?tab=config&mod=switches");
  await page.getByTestId("new-draft").click();
  const core = page.getByTestId("form-sw-core-input");
  const stage = page.getByTestId("form-sw-stage-input");
  const access = page.getByTestId("form-sw-access-input");
  await expect(stage).toBeEnabled();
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
  await expect(page.getByTestId("form-sw-stage-pending")).toBeVisible();
  const read = async () => {
    await openModule(page, "json");
    return JSON.parse(await page.getByTestId("draft-body").inputValue()) as { collection: { targets: { address: string; role: string }[]; discovery?: Record<string, unknown> } };
  };
  const c = (await read()).collection;
  expect(c.targets.map((t) => `${t.role} ${t.address}`)).toEqual(["core 10.20.0.1", "core 10.20.0.2", "access 10.20.0.11"]);
  expect(c.discovery?.stage_ranges).toEqual(["10.20.0.31-34"]);
  expect(c.discovery?.ranges).toEqual(["172.16.4.0/24"]);
  await page.getByTestId("config-mod-switches").click();
  await stage.fill("10.20.0");
  await expect(page.getByTestId("form-sw-stage-bad")).toContainText("10.20.0");
  await stage.fill("");
  await access.fill("10.20.0.11");
  await access.blur();
  expect((await read()).collection.discovery).toBeUndefined();
  await ctx.close();
});

test("SNMP community: typed on the switches page, saved sealed, never shown", async ({ browser }) => {
  const word = "E2E-WRITEONLY-COMMUNITY";
  const ctx = await browser.newContext({ locale: "zh-CN", viewport: { width: 1440, height: 900 } });
  const page = await ctx.newPage();
  await signIn(page, "/#/admin?tab=config&mod=switches");
  await page.getByTestId("new-draft").click();
  const box = page.getByTestId("form-community-switch");
  await expect(box).toBeEnabled();
  await expect(box).toHaveAttribute("type", "password");
  await box.fill(word);
  await openModule(page, "json");
  await expect(page.getByTestId("draft-body")).not.toHaveValue(new RegExp(word));
  await page.getByTestId("save-draft").click();
  await expect(page.getByTestId("draft-body")).toHaveValue(/"community": \{\s*"\$secret": \{\s*"set": true/);
  await expect(page.locator("body")).not.toContainText(word);
  await page.getByTestId("config-mod-switches").click();
  await expect(box).toHaveValue("");
  await expect(box).toHaveAttribute("data-state", "set");
  await openModule(page, "credentials");
  await expect(page.getByTestId("secret-snmp")).toHaveAttribute("data-set", "true");
  await ctx.close();
});
