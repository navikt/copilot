import { render, screen } from "@testing-library/react";
import { prerender } from "react-dom/static";
import { backendRequest } from "@/lib/backend-api";
import { getUsageDistribution, getUserDailyCredits } from "@/lib/cached-bigquery";
import type { DailyCredits } from "@/lib/types";
import AbonnementPage from "./page";

vi.mock("@/lib/auth", () => ({
  getUser: async () => ({ email: "test@example.com" }),
  getUserToken: async () => "test-token",
}));
vi.mock("@/lib/backend-api", () => ({ backendRequest: vi.fn() }));
vi.mock("@/lib/cached-bigquery", () => ({ getUsageDistribution: vi.fn(), getUserDailyCredits: vi.fn() }));
vi.mock("@/components/subscription", () => ({ default: () => null }));
vi.mock("next/navigation", () => ({ usePathname: () => "/abonnement" }));
vi.mock("react-chartjs-2", () => ({
  Bar: ({ "aria-label": label }: { "aria-label": string }) => <canvas role="img" aria-label={label} />,
}));

function dailyCredits(day: string, credits: number): DailyCredits {
  return { day, credits, generations: 0, acceptances: 0, interactions: 0, cli_requests: 0 };
}

async function renderPage(credits: DailyCredits[], budget?: { budgetAmount: number; budgetKnown?: boolean }) {
  vi.mocked(getUserDailyCredits).mockResolvedValue({ credits, error: null });
  vi.mocked(getUsageDistribution).mockResolvedValue({
    error: null,
    distribution: {
      month: "2026-07",
      num_users: 24,
      total_licensed_seats: 30,
      budget_credits: 1000,
      credits_deciles: [],
      interactions_deciles: [],
      acceptances_deciles: [],
      credits_histogram: [
        { bucket: "0%", num_users: 5 },
        { bucket: "50-74%", num_users: 8 },
        { bucket: "100%+", num_users: 11 },
      ],
    },
  });
  vi.mocked(backendRequest).mockImplementation(async (path) => {
    if (path === "/api/v1/copilot/budget" && budget) return budget;
    if (path.startsWith("/api/v1/copilot/saml/")) return { username: "test-user" };
    throw new Error("Unavailable");
  });

  const { prelude } = await prerender(await AbonnementPage());
  const html = await new Response(prelude).text();
  render(<div dangerouslySetInnerHTML={{ __html: html }} />);
}

describe("Din plassering i Nav", () => {
  afterEach(() => vi.useRealTimers());

  it("hides the marker when the month starts in Oslo before a row is reported", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-06-30T22:30:00Z"));
    await renderPage([dailyCredits("2026-06-30", 1300)]);

    expect(screen.getByRole("img")).not.toHaveAccessibleName(/her er du/);
    expect(screen.queryByText(/Du er i intervallet/)).not.toBeInTheDocument();
    expect(getUsageDistribution).toHaveBeenLastCalledWith("test-token", "2026-07");
  });

  it("places a reported zero in the 0% interval", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-07-04T12:00:00Z"));
    await renderPage([dailyCredits("2026-06-30", 1300), dailyCredits("2026-07-01", 0)]);

    expect(screen.getByRole("img")).toHaveAccessibleName(/0\s*%: 5 brukere, her er du/);
  });

  it("places someone with a raised limit by their effective budget without moving the bars", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-07-31T12:00:00Z"));
    await renderPage([dailyCredits("2026-07-01", 1300)], { budgetAmount: 20, budgetKnown: true });

    expect(screen.getByRole("img")).toHaveAccessibleName(/50-74\s*%: 8 brukere, her er du\. 100\s*%\+: 11 brukere\.$/);
    expect(getUserDailyCredits).toHaveBeenLastCalledWith("test-user", "test-token", 31);
  });

  // The backend falls back to a fixed amount when the global budget lookup fails,
  // so the text may only call it the comparison basis, never a verified limit.
  it("describes the budget as the bars' comparison basis, not as the standard limit", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-07-04T12:00:00Z"));
    await renderPage([dailyCredits("2026-07-01", 0)]);

    expect(
      screen.getByText(/Søylene viser hvor mange brukere som ligger i hvert intervall, regnet mot/)
    ).toBeInTheDocument();
    expect(screen.queryByText(/Standardgrensen er/)).not.toBeInTheDocument();
  });

  it.each([false, undefined])("uses the standard budget for zero when budgetKnown is %s", async (budgetKnown) => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-07-04T12:00:00Z"));
    await renderPage([dailyCredits("2026-07-01", 650)], { budgetAmount: 0, budgetKnown });

    expect(screen.getByRole("img")).toHaveAccessibleName(/50-74\s*%: 8 brukere, her er du/);
  });

  it("preserves an explicitly known zero budget", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-07-04T12:00:00Z"));
    await renderPage([dailyCredits("2026-07-01", 650)], { budgetAmount: 0, budgetKnown: true });

    expect(screen.getByRole("img")).toHaveAccessibleName(/100\s*%\+: 11 brukere, her er du/);
  });
});
