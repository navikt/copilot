import { expect, test } from "@playwright/test";

// State comes from the API smoke that runs first: team copilot has the server
// "egen" waiting for team copilot, submitted by the operator persona itself.
test("/fleet shows the team's pending server from fleet-control", async ({ page }) => {
  await page.goto("/fleet?team=copilot");
  await expect(page.getByRole("heading", { level: 1, name: "copilot" })).toBeVisible();
  const pending = page.getByRole("list", { name: "MCP-servere til godkjenning" });
  await expect(pending.getByRole("link", { name: "egen" })).toBeVisible();
  await expect(pending.getByText("Venter på team copilot")).toBeVisible();
});
