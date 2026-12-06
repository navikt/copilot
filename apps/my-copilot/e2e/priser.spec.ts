import { expect, test } from "@playwright/test";

test("viser en rullbar pristabell og beholder fokus når mobilfiltrene lukkes", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 });
  await page.goto("http://127.0.0.1:3995/priser");

  const table = page.getByRole("region", { name: "Tabell: modellpriser" });
  await expect(table.getByRole("table")).toBeVisible();
  expect(await table.evaluate((element) => element.scrollWidth)).toBeGreaterThan(
    await table.evaluate((element) => element.clientWidth)
  );
  const firstCell = table.getByRole("cell").first();
  await expect(firstCell).toHaveCSS("position", "sticky");
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(375);

  const filter = page.getByRole("button", { name: /^Filter \(/ });
  const dialog = page.getByRole("dialog", { name: "Filter" });
  await filter.click();
  await expect(dialog).toBeVisible();
  const search = dialog.getByRole("searchbox", { name: "Filtrer modeller" });
  await search.fill("   ");
  await page.keyboard.press("Escape");
  await expect(search).toHaveValue("");
  await page.keyboard.press("Escape");
  await expect(dialog).toBeHidden();
  await expect(filter).toHaveText("Filter (0)");
  await expect(filter).toBeFocused();

  await filter.click();
  await search.fill("  ikke en modell  ");
  await dialog.getByRole("button", { name: "Vis resultat" }).click();
  await expect(filter).toHaveText("Filter (1)");
  await expect(page.getByText("Ingen modeller funnet for søket ditt.")).toBeVisible();
  await page.getByRole("button", { name: /Søk: ikke en modell/ }).click();
  await expect(filter).toHaveText("Filter (0)");
  await expect(filter).toBeFocused();
  await expect(table.getByRole("table")).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(375);

  await filter.click();
  await expect(dialog).toBeVisible();
  await page.setViewportSize({ width: 768, height: 812 });
  await expect(dialog).toBeHidden();
  await expect(page.getByRole("searchbox", { name: "Filtrer modeller" })).toBeFocused();
  await page.getByText("Cached: Alle", { exact: true }).click();
  await expect(page.getByRole("spinbutton", { name: "Cached maks" })).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(768);
});
