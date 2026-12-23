import { expect, type Page } from "@playwright/test";

// openModule opens a page of the configuration; the rarely used ones are
// folded under "more".
export async function openModule(page: Page, id: string): Promise<void> {
  const item = page.getByTestId(`config-mod-${id}`);
  await expect(page.getByTestId("config-page")).toHaveAttribute("data-revision", /\d+/);
  if (!(await item.isVisible())) await page.getByTestId("config-more").click();
  await item.click();
  await expect(page.getByTestId("config-page")).toHaveAttribute("data-module", id);
}

export const revision = async (page: Page): Promise<number> => Number(await page.getByTestId("config-page").getAttribute("data-revision"));

// readJSON is the configuration with the changes made so far.
export async function readJSON(page: Page): Promise<string> {
  await openModule(page, "json");
  return page.getByTestId("cfg-json").inputValue();
}

export async function editJSON(page: Page, edit: (s: string) => string): Promise<void> {
  await openModule(page, "json");
  const box = page.getByTestId("cfg-json");
  await expect(box).not.toHaveValue("");
  await box.fill(edit(await box.inputValue()));
}

// save presses the one button and waits until the change is in effect.
export async function save(page: Page): Promise<void> {
  await expect(page.getByTestId("config-status")).toHaveAttribute("data-state", "dirty");
  await page.getByTestId("config-save").click();
  // Taking devices away is asked about first.
  await expect(page.getByTestId("config-stops").or(page.locator('[data-testid="config-page"][data-dirty="false"]'))).toBeVisible({ timeout: 30_000 });
  if (await page.getByTestId("config-stops").count()) await page.getByTestId("config-save").click();
  await expect(page.getByTestId("config-status")).toHaveAttribute("data-state", "applied", { timeout: 30_000 });
}
