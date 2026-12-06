import { defineConfig, devices } from "@playwright/test";

// Runs against two production builds made by hack/e2e-build.sh (mise run e2e).
export default defineConfig({
  testDir: "e2e",
  workers: 1,
  timeout: 60_000,
  reporter: process.env.CI ? [["list"], ["github"]] : "list",
  use: { ...devices["Desktop Chrome"], trace: "retain-on-failure" },
  webServer: [
    {
      command: "node e2e/fixtures/mcp-registry.mjs",
      url: "http://127.0.0.1:3996/v0.1/servers",
    },
    {
      command: "node .e2e/a/server.js",
      env: { HOSTNAME: "127.0.0.1", PORT: "3995", MCP_REGISTRY_URL: "http://127.0.0.1:3996" },
      url: "http://127.0.0.1:3995/verktoy",
    },
  ],
});
