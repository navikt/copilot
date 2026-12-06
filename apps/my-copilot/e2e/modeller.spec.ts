import { expect, test } from "@playwright/test";

const url = "http://127.0.0.1:3995/modeller";

test.use({ viewport: { width: 375, height: 812 } });

test("scrolls to an inactive measurement from the mobile contents", async ({ page }) => {
  await page.goto(url);
  const scrolls = await page.evaluateHandle(() => {
    const calls: { id: string; visible: boolean }[] = [];
    const scroll = HTMLElement.prototype.scrollIntoView;
    HTMLElement.prototype.scrollIntoView = function (options) {
      if (this.id.startsWith("maling-") && typeof options === "object" && options.behavior === "smooth") {
        calls.push({ id: this.id, visible: this.getClientRects().length > 0 });
      }
      scroll.call(this, options);
    };
    return calls;
  });
  await page.getByText("Innhold på siden", { exact: true }).filter({ visible: true }).click();
  const contents = page.getByRole("navigation", { name: "Innholdsfortegnelse" });
  const suite = page.locator("#maling-review");
  await expect(suite).toBeHidden();
  await contents.getByRole("link", { name: "Kodegjennomgang" }).click();
  await expect(page).toHaveURL(/#maling-review$/);
  await expect(suite).toBeVisible();
  await expect.poll(() => suite.evaluate((section) => Math.abs(section.getBoundingClientRect().top))).toBeLessThan(160);

  const coding = page.locator("#maling-coding");
  await expect(coding).toBeHidden();
  await page.getByRole("link", { name: "Se Koding" }).click();
  await expect(page).toHaveURL(/#maling-coding$/);
  await expect(coding).toBeVisible();
  await expect
    .poll(() => coding.evaluate((section) => Math.abs(section.getBoundingClientRect().top)))
    .toBeLessThan(160);
  expect(await scrolls.jsonValue()).toEqual([
    { id: "maling-review", visible: true },
    { id: "maling-coding", visible: true },
  ]);
});

test("counts earlier measurements as a removable mobile filter", async ({ page }) => {
  await page.goto(`${url}#maling-planning`);
  const suite = page.getByRole("region", { name: "Planlegging" });
  const rows = suite.getByRole("row");
  await expect(rows.first()).toBeVisible();
  const initialCount = await rows.count();

  await expect(suite.getByLabel(/Vis tidligere målinger/)).toBeHidden();
  await page.getByRole("button", { name: "Filter (0)" }).click();
  const dialog = page.getByRole("dialog", { name: "Filter" });
  await dialog.getByLabel(/Vis tidligere målinger/).click();
  await dialog.getByRole("button", { name: "Vis resultat" }).click();
  await expect(page.getByRole("button", { name: "Filter (1)" })).toBeFocused();
  await expect.poll(() => rows.count()).toBeGreaterThan(initialCount);
  await page.getByRole("button", { name: /Viser tidligere målinger/ }).click();
  await expect(page.getByRole("button", { name: "Filter (0)" })).toBeFocused();
  await expect(rows).toHaveCount(initialCount);

  await page.setViewportSize({ width: 1280, height: 812 });
  await expect(suite.getByLabel(/Vis tidligere målinger/)).toBeVisible();
});

test("keeps the task and expander visible when the model-choice table scrolls", async ({ page }) => {
  await page.goto(url);
  const region = page.getByRole("region", { name: "Tabell: modellvalg per oppgave" });
  const row = region.getByRole("row").nth(1);
  const expander = row.getByRole("button");
  const task = row.getByRole("cell", { name: /^Planlegging og koding med @nav-pilot/ });
  await expect(task).toBeVisible();
  const xBefore = (await task.boundingBox())!.x;
  const expanderBefore = (await expander.boundingBox())!;
  expect(expanderBefore.width).toBeGreaterThanOrEqual(44);
  expect(expanderBefore.height).toBeGreaterThanOrEqual(44);
  await region.evaluate((element) => (element.scrollLeft = element.scrollWidth));
  expect(await region.evaluate((element) => element.scrollLeft)).toBeGreaterThan(0);
  expect((await task.boundingBox())!.x).toBeCloseTo(xBefore, 0);
  expect((await expander.boundingBox())!.x).toBeCloseTo(expanderBefore.x, 0);
  await expander.click();
  await expect(expander).toHaveAttribute("aria-expanded", "true");
});
