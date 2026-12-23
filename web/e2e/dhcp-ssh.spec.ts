import { createServer } from "node:net";
import { expect, test, type Page } from "@playwright/test";
import { PASSWORD } from "./server";
import { openModule, readJSON, save } from "./config-nav";

async function signInAdminConfig(page: Page) {
  await page.goto("/#/admin?mod=switches");
  await page.locator('input[name="username"]').fill("oper");
  await page.locator('input[name="password"]').fill(PASSWORD);
  const prefs = page.waitForResponse((r) => r.url().endsWith("/api/v2/me/preferences") && r.request().method() === "GET");
  await page.getByTestId("login-submit").click();
  await prefs;
  await expect(page.getByTestId("signed-in")).toBeVisible();
  await expect(page.getByTestId("config-page")).toBeVisible();
}

async function setLanguage(page: Page, lang: "zh-CN" | "en-US") {
  const want = lang === "zh-CN" ? "中文" : "English";
  await expect(async () => {
    if (!((await page.getByTestId("language-select").textContent()) ?? "").includes(want)) {
      await page.getByTestId("language-select").click();
      await page.getByTestId(`language-select-${lang}`).click();
    }
    await expect(page.getByTestId("language-select")).toContainText(want, { timeout: 1000 });
    await page.waitForTimeout(300);
    await expect(page.getByTestId("language-select")).toContainText(want, { timeout: 100 });
  }).toPass({ timeout: 10_000 });
}

const kind = (page: Page, v: "" | "cisco_ssh" | "cisco_telnet" | "kea") => page.getByTestId("cfg-dhcp.kind").selectOption(v);

async function unusedLoopbackPort(): Promise<number> {
  return await new Promise((resolve, reject) => {
    const srv = createServer();
    srv.on("error", reject);
    srv.listen(0, "127.0.0.1", () => {
      const addr = srv.address();
      const port = typeof addr === "object" && addr ? addr.port : 0;
      srv.close(() => resolve(port));
    });
  });
}

test("DHCP over SSH: the form follows the kind, the password is write-only, and Diagnostics shows it in zh-CN and en-US", async ({ browser }) => {
  // The device rests 30 seconds between two logins, and there are two here.
  test.setTimeout(150_000);
  const port = await unusedLoopbackPort();
  const hostKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl";
  const secretPw = "E2E-WRITEONLY-SSH-PW";

  const ctx = await browser.newContext({ locale: "en-US", viewport: { width: 1440, height: 900 } });
  const page = await ctx.newPage();
  try {
    await signInAdminConfig(page);
    await setLanguage(page, "en-US");
    const fold = page.locator('[data-testid="cfg-dhcp-fold"] summary');

    await kind(page, "kea");
    await expect(page.getByTestId("cfg-dhcp.url")).toBeVisible();
    await expect(page.getByTestId("cfg-hostkey")).toHaveCount(0);

    // The core switch is taken for the login; another device can be typed.
    await kind(page, "cisco_telnet");
    await expect(page.getByTestId("cfg-dhcp.address")).toHaveValue("192.0.2.1");
    await fold.click();
    await expect(page.getByTestId("cfg-dhcp.port")).toHaveAttribute("placeholder", "23");
    await expect(page.getByTestId("cfg-hostkey")).toHaveCount(0);

    await kind(page, "cisco_ssh");
    await expect(page.getByTestId("cfg-dhcp.port")).toHaveAttribute("placeholder", "22");
    await expect(page.getByTestId("cfg-hostkey-read")).toBeEnabled();
    await expect(page.getByTestId("cfg-dhcp.legacy")).not.toBeChecked();

    await page.getByTestId("cfg-dhcp.address").selectOption("*");
    await page.getByTestId("cfg-dhcp.address.other").fill("127.0.0.1");
    await page.getByTestId("cfg-dhcp.port").fill(String(port));
    await page.getByTestId("cfg-dhcp.username").fill("netops");
    await page.getByTestId("cfg-dhcp.password").fill(secretPw);
    await page.getByTestId("cfg-dhcp.key").fill(hostKey);
    // Not what runs yet: the button saves and applies first.
    await expect(page.getByTestId("cfg-dhcp-test")).toHaveText("Save, apply and try the login");

    // The password never enters the JSON or the list of changes.
    expect(await readJSON(page)).not.toContain(secretPw);
    await page.getByTestId("config-show-changes").click();
    await expect(page.getByTestId("change-secret.dhcp")).toBeVisible();
    await expect(page.getByTestId("config-changes")).not.toContainText(secretPw);
    await openModule(page, "switches");
    const tried = page.waitForResponse((r) => r.url().endsWith("/diagnostics/dhcp/test"), { timeout: 60_000 });
    await page.getByTestId("cfg-dhcp-test").click();
    // Nothing listens there, so the login itself fails, and says so.
    expect((await tried).status()).toBe(503);
    await expect(page.getByTestId("cfg-sec-dhcp").getByTestId("error")).toBeVisible();
    await expect(page.getByTestId("cfg-dhcp-test")).toHaveText("Try the login");
    await expect(page.getByTestId("config-page")).toHaveAttribute("data-dirty", "false");
    const text = await readJSON(page);
    expect(text).not.toContain(secretPw);
    expect(text).toContain('"kind": "cisco_ssh"');
    await openModule(page, "switches");
    await expect(page.getByTestId("cfg-dhcp.password")).toHaveValue("");
    await expect(page.getByTestId("cfg-dhcp-test")).toBeEnabled();

    // Diagnostics shows the login and the trusted key in both languages.
    await page.goto("/#/diag?tool=dhcp");
    await expect(page.getByTestId("dhcp-kind")).toContainText("Cisco IOS (SSH)", { timeout: 45_000 });
    await expect(page.getByTestId("dhcp-ssh-hostkey-status")).toHaveAttribute("data-status", "trusted");

    await setLanguage(page, "zh-CN");
    await expect(page.getByTestId("dhcp-kind")).toContainText("Cisco IOS（SSH）");
    await expect(page.getByTestId("dhcp-ssh-hostkey-status")).toHaveAttribute("data-status", "trusted");
    await expect(page.getByTestId("dhcp-ssh-hostkey-status")).toContainText("SSH 密钥已确认");
  } finally {
    // The other tests expect a Workspace without DHCP.
    await page.goto("/#/admin?mod=switches");
    await page.reload();
    await expect(page.getByTestId("cfg-dhcp.kind")).toBeVisible();
    if (await page.getByTestId("cfg-dhcp.kind").inputValue()) {
      await kind(page, "");
      await save(page);
    }
    await ctx.close();
  }
});
