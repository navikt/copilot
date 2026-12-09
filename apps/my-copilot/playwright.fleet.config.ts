import { defineConfig, devices } from "@playwright/test";

// /fleet against a real fleet-control, started by apps/fleet-control/smoke
// (mise run smoke:ui there). It sets FLEET_CONTROL_URL and a free port; next dev
// keeps the existing local bypass (NODE_ENV development, no Texas).
// Not on its own: knip loads this file without the variables.
const port = process.env.FLEET_SMOKE_PORT;

export default defineConfig({
  testDir: "e2e",
  testMatch: "fleet.smoke.ts",
  workers: 1,
  timeout: 120_000,
  reporter: process.env.CI ? [["list"], ["github"]] : "list",
  use: { ...devices["Desktop Chrome"], baseURL: `http://127.0.0.1:${port}`, trace: "retain-on-failure" },
  webServer: {
    command: `pnpm exec next dev -H 127.0.0.1 -p ${port}`,
    url: `http://127.0.0.1:${port}/fleet/katalog`,
    timeout: 180_000,
  },
});
