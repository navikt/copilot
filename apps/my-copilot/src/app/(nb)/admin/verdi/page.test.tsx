import { fireEvent, render, screen, within } from "@testing-library/react";
import { vi } from "vitest";
import {
  getAdminMonthlyOverview,
  getAdminVolume,
  getAdoptionData,
  getBillingModelBreakdown,
  getCopilotPRsMonthly,
  getCopilotUsageMetrics,
  getNavPilotTelemetry,
  getRepositoryUsage,
  getTeamGrossOverview,
  getTeamNetOverview,
} from "@/lib/cached-bigquery";
import AdminVerdiPage from "./page";

vi.mock("next/navigation", () => ({ usePathname: () => "/admin/verdi" }));
vi.mock("@/lib/auth", () => ({ requireAdmin: vi.fn(), getUserToken: vi.fn().mockResolvedValue("test-token") }));
vi.mock("@/lib/cached-bigquery", () => ({
  getAdminMonthlyOverview: vi.fn(async () => null),
  getAdminVolume: vi.fn(async () => [
    {
      month: "2026-11",
      cli_input_tokens: 100,
      cli_output_tokens: 10,
      app_input_tokens: 0,
      app_output_tokens: 0,
    },
  ]),
  getAdoptionData: vi.fn(async () => ({ data: null })),
  getBillingModelBreakdown: vi.fn(async () => ({ breakdown: [], error: null })),
  getCopilotPRsMonthly: vi.fn(async () => ({ months: [] })),
  getCopilotUsageMetrics: vi.fn(async () => ({ usage: null })),
  getNavPilotTelemetry: vi.fn(async () => ({ telemetry: null })),
  getRepositoryUsage: vi.fn(async () => ({ repositories: [], error: null })),
  getTeamGrossOverview: vi.fn(async () => null),
  getTeamNetOverview: vi.fn(async () => null),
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
  expect(context.getByText("Kunne ikke hente alle tokentallene.")).toBeVisible();
  expect(context.queryByText("0")).not.toBeInTheDocument();
  expect(context.queryByText("Ingen tokentall ennå.")).not.toBeInTheDocument();
  expect(screen.queryByText("Ingen repodata tilgjengelig ennå.")).not.toBeInTheDocument();
  expect(screen.queryByText("Ingen data om kodegjennomgang ennå.")).not.toBeInTheDocument();
  expect(screen.getByText("Ingen teamkostnad tilgjengelig ennå.")).toBeVisible();
});

it("shows one alert and a short warning in each affected section when every loader fails", async () => {
  const unavailable = new Error("unavailable");
  for (const load of [
    getAdminMonthlyOverview,
    getAdminVolume,
    getAdoptionData,
    getBillingModelBreakdown,
    getCopilotPRsMonthly,
    getCopilotUsageMetrics,
    getNavPilotTelemetry,
    getRepositoryUsage,
    getTeamGrossOverview,
    getTeamNetOverview,
  ]) {
    vi.mocked(load).mockRejectedValueOnce(unavailable);
  }

  const { container } = render(await AdminVerdiPage());

  expect(screen.getAllByRole("alert")).toHaveLength(1);
  expect(container.querySelectorAll(".aksel-alert")).toHaveLength(1);
  expect(screen.getByRole("alert")).toHaveTextContent(
    "Vi fikk ikke hentet månedlige kostnadstall, modellkostnader, PR-tall for hele virksomheten, månedlige PR-tall fra repoene, tokenforbruk, repodata, brutto teamkostnader, netto teamkostnader, tall for KI-tilpasninger og PR-aktivitet per team og sesjonstelemetri fra nav-pilot."
  );
  for (const name of [
    "Kostnad per resultat",
    "Kodeagentens effekt",
    "Verdi av kodegjennomgang",
    "Kontekstforhold (inndata mot utdata)",
    "Kostnad og resultat per team og repo",
    "Sikkerhetskontroller og synkronisering i nav-pilot (siste 7 dager)",
  ]) {
    const section = within(screen.getByRole("region", { name }));
    expect(section.getByText(/^Kunne ikke hente/)).toBeVisible();
    expect(section.queryByText(/^0(?:\s*USD)?$/)).not.toBeInTheDocument();
    expect(section.queryByText(/^Ingen .*ennå\.$/)).not.toBeInTheDocument();
  }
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
  const source = screen.getByRole("region", { name: "Kilde og metode" });
  const toggle = within(source).getByRole("button", { name: "Mer om kilde og metode" });
  expect(toggle).toHaveAttribute("aria-expanded", "false");
  expect(screen.queryByRole("heading", { name: "Metode og kjente begrensninger" })).not.toBeInTheDocument();
  fireEvent.click(toggle);
  expect(within(source).getByText("Goodharts lov:")).toBeVisible();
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
