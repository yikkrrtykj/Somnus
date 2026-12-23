import type { Page } from "@playwright/test";

// openModule opens a module of the configuration page; the rarely used ones
// are folded under "more".
export async function openModule(page: Page, id: string): Promise<void> {
  const item = page.getByTestId(`config-mod-${id}`);
  if (!(await item.isVisible())) await page.getByTestId("config-more").click();
  await item.click();
}
