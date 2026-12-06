import { spawn } from "node:child_process";
import { once } from "node:events";
import { createServer } from "node:http";
import type { AddressInfo } from "node:net";
import { expect, test } from "@playwright/test";

const headers = { Authorization: "Bearer e2e" };

test.use({ javaScriptEnabled: false, viewport: { width: 375, height: 812 }, extraHTTPHeaders: headers });

test("submits the Fleet owner filter on mobile without JavaScript", async ({ page }) => {
  const servers = ["team-a", "team-b"].map((namespace) => ({
    metadata: { namespace, name: `${namespace}-docs` },
    status: { pending: { generation: 1, contentHash: "demo" } },
  }));
  const mock = createServer((req, res) => {
    const path = req.url?.split("?")[0];
    const data =
      path === "/introspect"
        ? { active: true, name: "E2E, Test", preferred_username: "e2e@nav.no", groups: [] }
        : path?.endsWith("/whoami")
          ? { name: "A123456", teams: ["copilot"] }
          : { items: path?.endsWith("/mcpservers") ? servers : [] };
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify(data));
  });
  mock.listen(0, "127.0.0.1");
  await once(mock, "listening");
  const port = (mock.address() as AddressInfo).port;
  const url = "http://127.0.0.1:3996/fleet/godkjenning";
  const app = spawn("node", [".e2e/a/server.js"], {
    env: {
      ...process.env,
      HOSTNAME: "127.0.0.1",
      PORT: "3996",
      FLEET_CONTROL_URL: `http://127.0.0.1:${port}`,
      NAIS_TOKEN_INTROSPECTION_ENDPOINT: `http://127.0.0.1:${port}/introspect`,
    },
    stdio: "inherit",
  });

  try {
    await expect
      .poll(async () => (await fetch(url, { headers }).catch(() => null))?.status, { timeout: 15_000 })
      .toBe(200);
    await page.goto(`${url}?team=copilot&behold=1&behold=2`);
    const owner = page.getByRole("combobox", { name: "Vis team" });
    const submit = page.getByRole("button", { name: "Vis", exact: true });
    await expect(owner).toBeVisible({ timeout: 5_000 });
    await expect(page.getByRole("button", { name: "Filter (0)" })).toBeHidden();
    expect((await submit.boundingBox())!.height).toBeGreaterThanOrEqual(44);
    await owner.selectOption("team-b");
    await submit.click();
    await expect(page).toHaveURL(/eier=team-b/);
    expect(new URL(page.url()).searchParams.getAll("behold")).toEqual(["1", "2"]);
    await expect(owner).toHaveValue("team-b");
    await expect(page.getByRole("link", { name: "team-b-docs" })).toBeVisible();
    await expect(page.getByRole("link", { name: "team-a-docs" })).toHaveCount(0);
  } finally {
    if (app.exitCode === null && app.signalCode === null) {
      const exited = once(app, "exit");
      app.kill();
      await exited;
    }
    mock.close();
  }
});
