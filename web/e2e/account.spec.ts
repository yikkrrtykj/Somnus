import { expect, test, type Page } from "@playwright/test";
import { PASSWORD } from "./server";

const NEXT = "another e2e password";

async function signIn(page: Page, password: string) {
  await page.goto("/#/admin");
  await page.locator('input[name="username"]').fill("changer");
  await page.locator('input[name="password"]').fill(password);
  await page.getByTestId("login-submit").click();
}

test("a user changes their own password: the current one is asked, other computers are signed out", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN" });
  const elsewhere = await browser.newContext({ locale: "zh-CN" });
  const [page, other] = [await ctx.newPage(), await elsewhere.newPage()];
  for (const p of [page, other]) {
    await signIn(p, PASSWORD);
    await expect(p.getByTestId("signed-in")).toBeVisible();
  }
  await page.getByTestId("signed-in").click();
  await page.getByTestId("password-current").fill("not the password");
  await page.getByTestId("password-new").fill("short");
  await expect(page.getByTestId("password-save")).toBeDisabled();
  await page.getByTestId("password-new").fill(NEXT);
  await page.getByTestId("password-again").fill(NEXT);
  await page.getByTestId("password-save").click();
  await expect(page.getByTestId("password-form").getByTestId("error")).toHaveAttribute("data-code", "password_wrong");
  await page.getByTestId("password-current").fill(PASSWORD);
  await page.getByTestId("password-save").click();
  await expect(page.getByTestId("password-changed")).toBeVisible();
  await page.reload();
  await expect(page.getByTestId("signed-in")).toBeVisible();
  await other.reload();
  await expect(other.getByTestId("login-submit")).toBeVisible();
  await signIn(other, NEXT);
  await expect(other.getByTestId("signed-in")).toBeVisible();
  await ctx.close();
  await elsewhere.close();
});

test("signing out: an answer from before it does not bring the user back", async ({ browser }) => {
  const ctx = await browser.newContext({ locale: "zh-CN" });
  const page = await ctx.newPage();
  await page.goto("/#/admin");
  await page.locator('input[name="username"]').fill("oper");
  await page.locator('input[name="password"]').fill(PASSWORD);
  await page.getByTestId("login-submit").click();
  await expect(page.getByTestId("signed-in")).toBeVisible();
  await page.goto("/#/infra");
  await expect(page.getByTestId("view-infra")).toBeVisible();
  // The configuration page asks again who is signed in; the answer is late.
  let release = () => {};
  const held = new Promise<void>((done) => (release = done));
  const asked = new Promise<void>((done) => {
    void page.route("**/api/v2/auth/session", async (route) => {
      const response = await route.fetch();
      done();
      await held;
      await route.fulfill({ response });
    });
  });
  await page.goto("/#/admin");
  await asked;
  await page.getByTestId("logout").click();
  await expect(page.getByTestId("login-submit")).toBeVisible();
  const late = page.waitForResponse("**/api/v2/auth/session");
  release();
  await late;
  await page.waitForTimeout(300);
  await expect(page.getByTestId("login-submit")).toBeVisible();
  await ctx.close();
});
