import { render, screen, within } from "@testing-library/react";
import { vi } from "vitest";
import {
  getAdminVolume,
  getBillingModelBreakdown,
  getCopilotPRsMonthly,
  getCopilotUsageMetrics,
  getRepositoryUsage,
} from "@/lib/cached-bigquery";
import AdminVerdiPage from "./page";

vi.mock("next/navigation", () => ({ usePathname: () => "/admin/verdi" }));
vi.mock("@/lib/auth", () => ({ requireAdmin: vi.fn(), getUserToken: vi.fn().mockResolvedValue("test-token") }));
vi.mock("@/lib/cached-bigquery", () => ({
  getAdminMonthlyOverview: async () => null,
  getAdminVolume: vi.fn(async () => [
    {
      month: "2026-11",
      cli_input_tokens: 100,
      cli_output_tokens: 10,
      app_input_tokens: 0,
      app_output_tokens: 0,
    },
  ]),
  getAdoptionData: async () => ({ data: null }),
  getBillingModelBreakdown: vi.fn(async () => ({ breakdown: [], error: null })),
  getCopilotPRsMonthly: vi.fn(async () => ({ months: [] })),
  getCopilotUsageMetrics: vi.fn(async () => ({ usage: null })),
  getNavPilotTelemetry: async () => ({ telemetry: null }),
  getRepositoryUsage: vi.fn(async () => ({ repositories: [], error: null })),
  getTeamGrossOverview: async () => null,
  getTeamNetOverview: async () => null,
}));

it("names rejected fetches and reported errors without showing zeros or empty data for them", async () => {
  vi.mocked(getAdminVolume).mockRejectedValueOnce(new Error("unavailable"));
  vi.mocked(getRepositoryUsage).mockRejectedValueOnce(new Error("unavailable"));
  vi.mocked(getBillingModelBreakdown).mockResolvedValueOnce({ breakdown: [], error: "unavailable" });

  render(await AdminVerdiPage());

  expect(screen.getByText(/^Tallgrunnlaget er ufullstendig\./)).toHaveTextContent(
    "Vi fikk ikke hentet modellkostnader, tokenforbruk og repodata."
  );
  const context = within(screen.getByRole("region", { name: "Kontekstforhold (inndata mot utdata)" }));
  expect(context.getByText(/^Vi fikk ikke hentet tokenforbruk\./)).toBeVisible();
  expect(context.queryByText("0")).not.toBeInTheDocument();
  expect(context.queryByText("Ingen tokentall ennå.")).not.toBeInTheDocument();
  expect(screen.queryByText("Ingen repodata tilgjengelig ennå.")).not.toBeInTheDocument();
  expect(screen.queryByText("Ingen data om kodegjennomgang ennå.")).not.toBeInTheDocument();
  expect(screen.getByText("Ingen teamkostnad tilgjengelig ennå.")).toBeVisible();
});

it("shows the empty messages when the fetches succeed without rows", async () => {
  vi.mocked(getAdminVolume).mockResolvedValueOnce([]);

  render(await AdminVerdiPage());

  expect(screen.getByText("Ingen tokentall ennå.")).toBeVisible();
  expect(screen.getByText("Ingen repodata tilgjengelig ennå.")).toBeVisible();
  expect(screen.getByText("Ingen data om kodegjennomgang ennå.")).toBeVisible();
  expect(screen.queryByText(/Vi fikk ikke hentet/)).not.toBeInTheDocument();
});

it("shows the summary first, retains help on the stat cards and collapses the method", async () => {
  render(await AdminVerdiPage());

  expect(screen.getAllByRole("heading", { level: 2 })[0]).toHaveTextContent("Kort fortalt");
  expect(screen.getAllByText(/Sist oppdatert:/)).toHaveLength(1);
  const card = screen.getByRole("region", { name: "Input-tokens i CLI" });
  expect(within(card).getByText("100")).toBeVisible();
  expect(within(card).getByRole("button", { name: "Input-tokens i CLI" })).toBeVisible();
  expect(screen.getByRole("button", { name: "Mer om kilde og metode" })).toHaveAttribute("aria-expanded", "false");
});

it("shows enterprise PR counts when the monthly repository PR fetch fails", async () => {
  vi.mocked(getCopilotPRsMonthly).mockRejectedValueOnce(new Error("unavailable"));
  vi.mocked(getCopilotUsageMetrics).mockResolvedValueOnce({
    usage: [{ day: "2026-11-15", pull_requests: { total_created: 50, total_reviewed_by_copilot: 42 } }] as NonNullable<
      Awaited<ReturnType<typeof getCopilotUsageMetrics>>["usage"]
    >,
    error: null,
  });

  render(await AdminVerdiPage());

  expect(screen.getByText(/^Tallgrunnlaget er ufullstendig\./)).toHaveTextContent(
    "Vi fikk ikke hentet månedlige PR-tall fra repoene."
  );
  const card = screen.getByRole("region", { name: "PR-er gjennomgått av Copilot" });
  expect(within(card).getByText("42")).toBeVisible();
});
