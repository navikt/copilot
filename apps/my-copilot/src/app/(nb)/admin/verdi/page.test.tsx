import { render, screen, within } from "@testing-library/react";
import { vi } from "vitest";
import AdminVerdiPage from "./page";

vi.mock("next/navigation", () => ({ usePathname: () => "/admin/verdi" }));
vi.mock("@/lib/auth", () => ({ requireAdmin: vi.fn(), getUserToken: vi.fn().mockResolvedValue("test-token") }));
vi.mock("@/lib/cached-bigquery", () => ({
  getAdminMonthlyOverview: async () => null,
  getAdminVolume: async () => [
    {
      month: "2026-11",
      cli_input_tokens: 100,
      cli_output_tokens: 10,
      app_input_tokens: 0,
      app_output_tokens: 0,
    },
  ],
  getAdoptionData: async () => ({ data: null }),
  getBillingModelBreakdown: async () => ({ breakdown: [] }),
  getCopilotPRsMonthly: async () => ({ months: [] }),
  getCopilotUsageMetrics: async () => ({ usage: null }),
  getNavPilotTelemetry: async () => ({ telemetry: null }),
  getRepositoryUsage: async () => ({ repositories: [] }),
  getTeamGrossOverview: async () => null,
  getTeamNetOverview: async () => null,
}));

it("shows the summary first, retains help on the stat cards and collapses the method", async () => {
  render(await AdminVerdiPage());

  expect(screen.getAllByRole("heading", { level: 2 })[0]).toHaveTextContent("Kort fortalt");
  expect(screen.getAllByText(/Sist oppdatert:/)).toHaveLength(1);
  const card = screen.getByRole("region", { name: "Input-tokens i CLI" });
  expect(within(card).getByText("100")).toBeVisible();
  expect(within(card).getByRole("button", { name: "Input-tokens i CLI" })).toBeVisible();
  expect(screen.getByRole("button", { name: "Mer om kilde og metode" })).toHaveAttribute("aria-expanded", "false");
});
