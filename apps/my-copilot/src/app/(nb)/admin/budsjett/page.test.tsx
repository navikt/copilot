import { act, render, screen, within } from "@testing-library/react";
import { vi } from "vitest";
import { getUserToken, requireAdmin } from "@/lib/auth";
import { backendRequest } from "@/lib/backend-api";
import AdminBudgetPage from "./page";

vi.mock("next/navigation", () => ({ usePathname: () => "/admin/budsjett", useRouter: () => ({ replace: vi.fn() }) }));
vi.mock("@/lib/auth", () => ({ requireAdmin: vi.fn(), getUserToken: vi.fn() }));
vi.mock("@/lib/backend-api", () => ({ backendRequest: vi.fn() }));

const page = (month?: string) => AdminBudgetPage({ searchParams: Promise.resolve({ month }) });

beforeEach(() => {
  vi.resetAllMocks();
  vi.useFakeTimers();
  vi.setSystemTime(new Date("2026-12-31T23:30:00Z"));
  vi.mocked(getUserToken).mockResolvedValue("test-token");
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      const month = new URL(url, "http://localhost").searchParams.get("month");
      return Response.json({ month, page: 1, raises: [], total: 0, pageSize: 100 });
    })
  );
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("does not run any loader when requireAdmin rejects", async () => {
  const denied = new Error("not found");
  vi.mocked(requireAdmin).mockRejectedValueOnce(denied);
  await expect(page()).rejects.toBe(denied);
  for (const load of [getUserToken, backendRequest, fetch]) expect(load).not.toHaveBeenCalled();
});

it.each([
  [undefined, "2027-01"],
  ["2026-12", "2026-12"],
  ["2027-13", "2027-01"],
])("uses the selected month or the current Oslo month (%s)", async (requested, month) => {
  vi.mocked(backendRequest).mockResolvedValueOnce({ asOf: `${month}-01`, atOrOver: 7, estimated: false });
  await act(async () => render(await page(requested)));
  expect(backendRequest).toHaveBeenCalledExactlyOnceWith(
    `/api/v1/admin/billing/budget-pressure?month=${month}`,
    "test-token",
    { cache: "no-store" }
  );
  expect(screen.getByLabelText("Måned")).toHaveValue(month);
  expect(within(screen.getByRole("region", { name: "Har brukt opp budsjettet" })).getByText("7")).toBeVisible();
});

it("shows one alert and unknown cards when both sources fail", async () => {
  vi.mocked(backendRequest).mockRejectedValueOnce(new Error("unavailable"));
  vi.mocked(fetch).mockResolvedValueOnce(Response.json({}, { status: 500 }));
  await act(async () => render(await page()));

  expect(screen.getByRole("region", { name: "Kort fortalt" })).toBeVisible();
  expect(screen.getByRole("button", { name: "Mer om kilde og metode" })).toHaveAttribute("aria-expanded", "false");
  for (const name of ["Påfyll i måneden", "Personer med påfyll", "Ekstra budsjett", "Har brukt opp budsjettet"]) {
    expect(within(screen.getByRole("region", { name })).getByText("Ukjent")).toBeVisible();
  }
  expect(screen.getAllByRole("alert")).toHaveLength(1);
  expect(screen.getByRole("alert")).toHaveTextContent("Vi fikk ikke hentet påfyll og tall for budsjettgrensen.");
  expect(screen.queryByText("Ingen påfyll passer med valgene.")).not.toBeInTheDocument();
});

it.each([
  [null, "2027-01-01", "Under 5"],
  [0, null, "Ukjent"],
  [0, "2027-01-01", "0"],
])("distinguishes suppressed counts, missing data, and a known zero (%s, %s)", async (atOrOver, asOf, value) => {
  vi.mocked(backendRequest).mockResolvedValueOnce({ asOf, atOrOver, estimated: false });
  await act(async () => render(await page()));
  expect(within(screen.getByRole("region", { name: "Har brukt opp budsjettet" })).getByText(value)).toBeVisible();
});
