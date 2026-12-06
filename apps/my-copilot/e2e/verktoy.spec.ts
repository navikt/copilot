import { expect, test, type Page } from "@playwright/test";

const catalog = "http://127.0.0.1:3995/verktoy";

test("closes mobile filters and focuses an inline filter at 768 px", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 });
  await page.goto(catalog);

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

const totalsPath = "**/api/feedback?page=%2Fverktoy";
const postPath = "**/api/feedback";
const agent = "agent:accessibility-agent";
const skill = "skill:aksel-builder";
const instruction = "instruction:accessibility";
const storageKey = `ki-utvikling:tilbakemelding:/verktoy:${agent}`;
const toolFeedback = (page: Page) => page.getByRole("group", { name: "Tilbakemelding på verktøy" });

async function openTool(page: Page, key = agent) {
  await page.goto(`${catalog}?${new URLSearchParams({ item: key })}`);
  return toolFeedback(page);
}

test.describe("tool feedback", () => {
  test.beforeEach(async ({ page }) => {
    await page.route(totalsPath, (route) => route.fulfill({ json: { [agent]: { useful: 12345, notUseful: 0 } } }));
    await page.route(postPath, (route) => route.fulfill({ status: 201, json: { ok: true } }));
  });

  test("sends the stable key for each supported tool type", async ({ page }) => {
    for (const item of [agent, skill, instruction]) {
      const feedback = await openTool(page, item);
      await feedback.getByRole("button", { name: /^Nei / }).click();
      const request = page.waitForRequest((request) => request.url().endsWith("/api/feedback"));
      await feedback.getByRole("button", { name: "Send tilbakemelding" }).click();
      expect((await request).postDataJSON()).toEqual({ page: "/verktoy", item, useful: false });
      await expect(feedback.getByRole("status")).toHaveText("Takk");
    }
  });

  test("persists and increments only after a 2xx response", async ({ page }) => {
    const mayRespond = Promise.withResolvers<void>();
    await page.route(postPath, async (route) => {
      await mayRespond.promise;
      await route.fulfill({ status: 201, json: { ok: true } });
    });
    const feedback = await openTool(page);
    await feedback.getByRole("button", { name: "Ja 12345" }).click();
    const request = page.waitForRequest((request) => request.url().endsWith("/api/feedback"));
    await feedback.getByRole("button", { name: "Send tilbakemelding" }).click();
    try {
      await request;
      expect(await page.evaluate((key) => localStorage.getItem(key), storageKey)).toBeNull();
      await expect(feedback.getByRole("button", { name: "Ja 12345" })).toBeVisible();
    } finally {
      mayRespond.resolve();
    }
    await expect(feedback.getByRole("status")).toHaveText("Takk");
    expect(await page.evaluate((key) => localStorage.getItem(key), storageKey)).toBe("1");
    await expect(feedback.getByText("Ja 12346", { exact: true })).toBeVisible();
    await expect(feedback.getByText("Nei 0", { exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Lukk panel" }).click();
    await page.getByRole("button", { name: "@accessibility-agent", exact: true }).click();
    await expect(feedback.getByRole("status")).toHaveText("Takk");
    await expect(feedback.getByText("Ja 12346", { exact: true })).toBeVisible();
    await expect(feedback.getByRole("button")).toHaveCount(0);
  });

  test("unpresses the choice and shows an error when sending fails", async ({ page }) => {
    await page.route(postPath, (route) => route.fulfill({ status: 503 }));
    const feedback = await openTool(page);
    const yes = feedback.getByRole("button", { name: "Ja 12345" });
    await yes.click();
    await expect(yes).toHaveAttribute("aria-pressed", "true");
    await feedback.getByRole("button", { name: "Send tilbakemelding" }).click();
    await expect(feedback.getByRole("alert")).toHaveText("Kunne ikke sende tilbakemelding. Prøv igjen.");
    await expect(yes).toHaveAttribute("aria-pressed", "false");
    expect(await page.evaluate((key) => localStorage.getItem(key), storageKey)).toBeNull();
  });

  test("loads totals once and distinguishes missing counts from zero", async ({ page }) => {
    let gets = 0;
    await page.route(totalsPath, (route) => {
      gets++;
      return route.fallback();
    });
    const feedback = await openTool(page);
    await expect(feedback.getByRole("button", { name: "Nei 0" })).toBeVisible();
    await page.getByRole("button", { name: "Lukk panel" }).click();
    const search = page.getByRole("searchbox", { name: "Søk i verktøykatalogen" });
    await search.fill("aksel-builder");
    await page.getByRole("button", { name: "aksel-builder", exact: true }).click();
    await expect(feedback.getByRole("button", { name: "Ja –" })).toBeVisible();
    await expect(feedback.getByRole("button", { name: "Nei –" })).toBeVisible();
    expect(gets).toBe(1);
  });

  test("keeps counts unknown when the GET fails and still accepts votes", async ({ page }) => {
    await page.route(totalsPath, (route) => route.fulfill({ status: 503 }));
    const feedback = await openTool(page);
    await feedback.getByRole("button", { name: "Ja –" }).click();
    await feedback.getByRole("button", { name: "Send tilbakemelding" }).click();
    await expect(feedback.getByRole("status")).toHaveText("Takk");
    await expect(feedback.getByText("Ja –", { exact: true })).toBeVisible();
    await expect(feedback.getByText("Nei –", { exact: true })).toBeVisible();
  });

  test("limits the optional text to 1000 characters in the UI", async ({ page }) => {
    const feedback = await openTool(page);
    await feedback.getByRole("button", { name: "Ja 12345" }).click();
    const comment = feedback.getByRole("textbox", { name: "Vil du si mer? (valgfritt)" });
    await comment.fill("ø".repeat(999));
    await comment.press("a");
    await comment.press("b");
    const freeText = `${"ø".repeat(999)}a`;
    await expect(comment).toHaveValue(freeText);
    const request = page.waitForRequest((request) => request.url().endsWith("/api/feedback"));
    await feedback.getByRole("button", { name: "Send tilbakemelding" }).click();
    expect((await request).postDataJSON()).toMatchObject({ freeText });
  });

  test("has no horizontal overflow at 375 px with the text field open", async ({ page }) => {
    await page.setViewportSize({ width: 375, height: 812 });
    const feedback = await openTool(page);
    await feedback.getByRole("button", { name: "Ja 12345" }).click();
    await expect(feedback.getByRole("textbox")).toBeVisible();
    const panel = page.getByRole("dialog").locator(".verktoy-drawer-panel");
    expect(await panel.evaluate((element) => element.scrollWidth - element.clientWidth)).toBe(0);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(375);
  });
});
