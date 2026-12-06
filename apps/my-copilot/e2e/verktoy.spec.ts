import { expect, test } from "@playwright/test";

test("closes mobile filters and focuses an inline filter at 768 px", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 });
  await page.goto("http://127.0.0.1:3995/verktoy");

  const filterButton = page.getByRole("button", { name: /^Filter \(/ });
  const dialog = page.getByRole("dialog", { name: "Filtrer verktøy" });
  await filterButton.click();
  await expect(dialog).toBeVisible();

  await page.setViewportSize({ width: 768, height: 812 });
  await expect(dialog).toBeHidden();
  await expect(page.getByRole("button", { name: "Bygge frontend med Aksel" })).toBeFocused();

  await page.setViewportSize({ width: 375, height: 812 });
  await expect(filterButton).toBeVisible();
  await expect(dialog).toBeHidden();
});
