import { expect, test, type Page } from "@playwright/test";
import { PASSWORD } from "./server";

const NEXT = "another e2e password";

async function signIn(page: Page, password: string) {
  await page.goto("/");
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
