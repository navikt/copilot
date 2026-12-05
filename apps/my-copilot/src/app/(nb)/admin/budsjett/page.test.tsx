import { act, render, screen, within } from "@testing-library/react";
import { vi } from "vitest";
import { requestAdminBudget } from "@/app/api/admin/budget/proxy";
import { getUserToken, requireAdmin } from "@/lib/auth";
import { backendRequest } from "@/lib/backend-api";
import { getAdminMonthlyOverview, getCostForecast } from "@/lib/cached-bigquery";
import AdminBudgetPage from "./page";

vi.mock("next/navigation", () => ({ usePathname: () => "/admin/budsjett" }));
vi.mock("@/app/api/admin/budget/proxy", () => ({ requestAdminBudget: vi.fn() }));
vi.mock("@/lib/auth", () => ({ requireAdmin: vi.fn(), getUserToken: vi.fn() }));
vi.mock("@/lib/backend-api", () => ({ backendRequest: vi.fn() }));
vi.mock("@/lib/cached-bigquery", () => ({ getAdminMonthlyOverview: vi.fn(), getCostForecast: vi.fn() }));

beforeEach(() => {
  vi.resetAllMocks();
  vi.mocked(getUserToken).mockResolvedValue("test-token");
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => Response.json({ raises: [], users: [], total: 0, pageSize: 20 }))
  );
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("does not run any loader when requireAdmin rejects", async () => {
  const denied = new Error("not found");
  vi.mocked(requireAdmin).mockRejectedValueOnce(denied);

  await expect(AdminBudgetPage()).rejects.toBe(denied);

  for (const load of [getUserToken, getAdminMonthlyOverview, getCostForecast, backendRequest, requestAdminBudget]) {
    expect(load).not.toHaveBeenCalled();
  }
});

it("uses January after Oslo midnight and shows warnings when every overview loader rejects", async () => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date("2026-12-31T23:30:00Z"));
  const unavailable = new Error("no January data yet");
  vi.mocked(getAdminMonthlyOverview).mockRejectedValueOnce(unavailable);
  vi.mocked(getCostForecast).mockRejectedValueOnce(unavailable);
  vi.mocked(backendRequest).mockRejectedValueOnce(unavailable);
  vi.mocked(requestAdminBudget).mockRejectedValueOnce(unavailable);
  vi.mocked(fetch).mockImplementation(async () => Response.json({}, { status: 500 }));

  const { container } = await act(async () => render(await AdminBudgetPage()));

  expect(getAdminMonthlyOverview).toHaveBeenCalledExactlyOnceWith(2027, "test-token", "2027-01");
  expect(getCostForecast).toHaveBeenCalledExactlyOnceWith("test-token", "2027-01");
  expect(backendRequest).toHaveBeenCalledExactlyOnceWith(
    "/api/v1/admin/billing/budget-pressure?month=2027-01",
    "test-token",
    { cache: "no-store" }
  );
  expect(requestAdminBudget).toHaveBeenCalledExactlyOnceWith("/raises?month=2027-01", "test-token");
  expect(screen.getAllByRole("heading", { level: 2 })[0]).toHaveTextContent("Kort fortalt");
  expect(screen.getByRole("button", { name: "Mer om kilde og metode" })).toHaveAttribute("aria-expanded", "false");
  for (const name of ["Brukt så langt", "Anslag ved månedsslutt", "Nær grensen"]) {
    const card = within(screen.getByRole("region", { name }));
    expect(card.getByText("Ukjent")).toBeVisible();
    expect(card.getByText("Kunne ikke hentes")).toBeVisible();
  }
  expect(screen.getAllByRole("alert")).toHaveLength(1);
  expect(container.querySelectorAll(".aksel-alert")).toHaveLength(1);
  expect(screen.getByRole("alert")).toHaveTextContent(
    "Vi fikk ikke hentet forbruk hittil, anslag ved månedsslutt, tall for budsjettgrensen, påfyll i måneden, påfyllstabellen og personer med påfyll."
  );
  expect(screen.queryByText("Ikke tilgjengelig")).not.toBeInTheDocument();
  expect(screen.queryByText("Ikke nok data ennå")).not.toBeInTheDocument();
  expect(screen.getByText("Kunne ikke hente summen for påfyll i måneden.")).toBeVisible();
  expect(screen.queryByText(/^Påfyll i januar 2027:/)).not.toBeInTheDocument();
  expect(screen.getByText("Kunne ikke hente påfyll eller personer med påfyll.")).toBeVisible();
  expect(screen.queryByText("Ingen har fylt på denne måneden.")).not.toBeInTheDocument();
  expect(screen.queryByText("Ingen påfyll passer med valgene.")).not.toBeInTheDocument();
});

it("keeps the empty forecast message when the forecast request succeeds without models", async () => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date("2027-01-01T12:00:00Z"));
  const unavailable = new Error("unavailable");
  vi.mocked(getAdminMonthlyOverview).mockRejectedValueOnce(unavailable);
  vi.mocked(backendRequest).mockRejectedValueOnce(unavailable);
  vi.mocked(requestAdminBudget).mockRejectedValueOnce(unavailable);
  vi.mocked(getCostForecast).mockResolvedValueOnce({
    month: "2027-01",
    days_elapsed: 1,
    days_in_month: 31,
    allowance_used_up: false,
    net_to_date_usd: 0,
    budget_status: "missing",
    models: [],
  });

  await act(async () => render(await AdminBudgetPage()));

  const forecast = within(screen.getByRole("region", { name: "Anslag ved månedsslutt" }));
  expect(forecast.getByText("Ikke nok data ennå")).toBeVisible();
  expect(screen.getByText(/^Tallgrunnlaget er ufullstendig\./)).not.toHaveTextContent("anslag ved månedsslutt");
});

it.each([false, true])("shows January figures after Oslo midnight (users table fails: %s)", async (usersFail) => {
  if (usersFail)
    vi.mocked(fetch).mockImplementation(async (url) =>
      String(url).startsWith("/api/admin/budget/users")
        ? Response.json({}, { status: 500 })
        : Response.json({ raises: [], total: 0, pageSize: 20 })
    );
  vi.useFakeTimers();
  vi.setSystemTime(new Date("2026-12-31T23:05:00Z"));
  const month = "2027-01";
  vi.mocked(getAdminMonthlyOverview).mockResolvedValueOnce({
    year: 2027,
    coverage: {
      membership_from: "",
      last_gross_day: "2027-01-01",
      gross_stale: false,
      last_net_month: "",
      seats_snapshot: "",
      seats_from: "",
    },
    months: [
      {
        month,
        basis: "gross",
        enterprise_net_usd: null,
        assigned_net_usd: null,
        residual_net_usd: null,
        residual_pct: null,
        no_team_net_usd: null,
        no_usage_net_usd: null,
        gross_usd: 125,
        estimated_net_usd: null,
        seats: null,
        licence_usd_estimate: null,
        total_usd: null,
        loaded_at: "",
      },
    ],
  });
  vi.mocked(getCostForecast).mockResolvedValueOnce({
    month,
    days_elapsed: 1,
    days_in_month: 31,
    allowance_used_up: false,
    net_to_date_usd: 0,
    budget_status: "missing",
    headline_model: "per_user",
    models: [
      {
        model: "trend",
        gross_mid_usd: 500,
        net_low_usd: 300,
        net_mid_usd: 400,
        net_high_usd: 500,
        range_pct: 25,
        backtest_error_pct: 25,
        backtest_months: null,
        budget_pct: 0,
        over_budget: false,
      },
      {
        model: "per_user",
        gross_mid_usd: 250,
        net_low_usd: 150,
        net_mid_usd: 200,
        net_high_usd: 250,
        range_pct: 25,
        backtest_error_pct: 25,
        backtest_months: null,
        budget_pct: 0,
        over_budget: false,
      },
    ],
  });
  vi.mocked(backendRequest).mockResolvedValueOnce({
    asOf: "2027-01-01",
    total: 15,
    near: 6,
    atOrOver: 5,
    estimated: false,
  });
  vi.mocked(requestAdminBudget).mockResolvedValueOnce({
    month,
    summary: { byStatus: { applied: 7 }, appliedUsers: 7, appliedSumUsd: 70 },
    raises: [],
    page: 1,
    pageSize: 20,
    total: 0,
  });

  await act(async () => render(await AdminBudgetPage()));

  if (usersFail) {
    expect(screen.getByRole("alert")).toHaveTextContent("Vi fikk ikke hentet personer med påfyll.");
  } else {
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  }
  expect(screen.getByText("125 USD")).toBeInTheDocument();
  expect(screen.getByText("250 USD")).toBeInTheDocument();
  expect(screen.getByText(/50\s% av anslaget/)).toBeInTheDocument();
  expect(screen.queryByText(/usikkert i julen/)).not.toBeInTheDocument();
  expect(screen.getByText("6 fra 80 % til under 100 % · 5 har brukt opp")).toBeInTheDocument();
  expect(screen.getByText(/^Påfyll i januar 2027: 70 USD · 7 personer/)).toBeInTheDocument();
});
