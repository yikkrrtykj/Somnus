import { expect, test } from "@playwright/test";
import { PASSWORD } from "./server";

// A blank installation has an administrator and nothing else: the first page
// asks for the event name and nothing has to be typed on the server. Runs
// last (file name): it adds a Workspace to the shared server.
test("a blank installation creates its first event on the page and opens its configuration", async ({ page }) => {
  // The shared server already has the demo Workspace: hide the list until
  // the page has created its own.
  let created = "";
  await page.route("**/api/v2/workspaces", async (route) => {
    if (route.request().method() === "GET" && !created) return route.fulfill({ json: { data: [] } });
    const res = await route.fetch();
    if (route.request().method() === "POST" && res.ok()) created = ((await res.json()) as { data: { id: string } }).data.id;
    return route.fulfill({ response: res });
  });

  await page.goto("/");
  await page.locator('input[name="username"]').fill("admin");
  await page.locator('input[name="password"]').fill(PASSWORD);
  await page.getByTestId("login-submit").click();
  await expect(page.getByTestId("first-event")).toBeVisible();
  await expect(page.getByTestId("event-create-submit")).toBeDisabled();
  await page.getByTestId("event-create-name").fill("新建测试赛");
  await page.getByTestId("event-create-submit").click();

  // Selected, enabled, and on its configuration page.
  await expect(page.getByTestId("workspace-select")).toHaveText(/新建测试赛/);
  await expect(page).toHaveURL(/#\/admin\?tab=config/);
  await expect(page.getByTestId("nav-config")).toHaveAttribute("aria-current", "page");
  expect(created).toMatch(/^event-\d{8}(-\d+)?$/);
  await page.getByTestId("nav-workspaces").click();
  await expect(page.getByTestId(`ws-disable-${created}`)).toBeVisible();

  // A second event of the same day gets the next identifier.
  await page.getByTestId("event-create-name").fill("同一天第二场");
  const second = page.waitForResponse((r) => r.url().endsWith("/api/v2/workspaces") && r.request().method() === "POST" && r.ok());
  await page.getByTestId("event-create-submit").click();
  const id = ((await (await second).json()) as { data: { id: string } }).data.id;
  expect(id).toMatch(/^event-\d{8}-\d+$/);
  await expect(page.getByTestId("workspace-select")).toHaveText(/同一天第二场/);

  // Leave the shared account on the demo Workspace.
  await page.getByTestId("workspace-select").click();
  await page.getByTestId("workspace-select-demo").click();
  await expect(page.getByTestId("workspace-select")).not.toHaveText(/同一天第二场/);
});
