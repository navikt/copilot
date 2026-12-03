import { render, screen } from "@testing-library/react";
import { vi } from "vitest";
import { requestAdminBudget } from "@/app/api/admin/budget/proxy";
import { getUserToken, requireAdmin } from "@/lib/auth";
import { backendRequest } from "@/lib/backend-api";
import { getAdminMonthlyOverview, getCostForecast } from "@/lib/cached-bigquery";
import AdminBudgetPage from "./page";

vi.mock("next/navigation", () => ({ usePathname: () => "/admin/budsjett" }));
vi.mock("@/app/api/admin/budget/proxy", () => ({ requestAdminBudget: vi.fn() }));
vi.mock("@/components/admin-budget", () => ({ AdminBudget: () => null }));
vi.mock("@/lib/auth", () => ({ requireAdmin: vi.fn(), getUserToken: vi.fn() }));
vi.mock("@/lib/backend-api", () => ({ backendRequest: vi.fn() }));
vi.mock("@/lib/cached-bigquery", () => ({ getAdminMonthlyOverview: vi.fn(), getCostForecast: vi.fn() }));

beforeEach(() => {
  vi.resetAllMocks();
  vi.mocked(getUserToken).mockResolvedValue("test-token");
});

afterEach(() => vi.useRealTimers());

it("does not run any loader when requireAdmin rejects", async () => {
  const denied = new Error("not found");
  vi.mocked(requireAdmin).mockRejectedValueOnce(denied);

  await expect(AdminBudgetPage()).rejects.toBe(denied);

  for (const load of [getUserToken, getAdminMonthlyOverview, getCostForecast, backendRequest, requestAdminBudget]) {
    expect(load).not.toHaveBeenCalled();
  }
});

it("uses January for every overview loader after Oslo midnight on New Year's Day", async () => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date("2026-12-31T23:30:00Z"));
  const unavailable = new Error("no January data yet");
  vi.mocked(getAdminMonthlyOverview).mockRejectedValueOnce(unavailable);
  vi.mocked(getCostForecast).mockRejectedValueOnce(unavailable);
  vi.mocked(backendRequest).mockRejectedValueOnce(unavailable);
  vi.mocked(requestAdminBudget).mockRejectedValueOnce(unavailable);

  render(await AdminBudgetPage());

  expect(getAdminMonthlyOverview).toHaveBeenCalledExactlyOnceWith(2027, "test-token");
  expect(getCostForecast).toHaveBeenCalledExactlyOnceWith("test-token", "2027-01");
  expect(backendRequest).toHaveBeenCalledExactlyOnceWith(
    "/api/v1/admin/billing/budget-pressure?month=2027-01",
    "test-token",
    { cache: "no-store" }
  );
  expect(requestAdminBudget).toHaveBeenCalledExactlyOnceWith("/raises?month=2027-01", "test-token");
  expect(screen.getByText(/^Påfyll i januar 2027:/)).toBeInTheDocument();
});
