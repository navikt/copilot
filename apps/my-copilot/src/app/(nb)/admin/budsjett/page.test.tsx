import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { vi } from "vitest";
import { getUserToken, requireAdmin } from "@/lib/auth";
import { backendRequest } from "@/lib/backend-api";
import AdminBudgetPage from "./page";

vi.mock("next/navigation", () => ({ usePathname: () => "/admin/budsjett", useRouter: () => ({ replace: vi.fn() }) }));
vi.mock("@/lib/auth", () => ({ requireAdmin: vi.fn(), getUserToken: vi.fn() }));
vi.mock("@/lib/backend-api", () => ({ backendRequest: vi.fn() }));

const page = (month?: string) => AdminBudgetPage({ searchParams: Promise.resolve({ month }) });
const monthlyDetails = () =>
  within(screen.getByRole("region", { name: "Forbruk og anslag for måneden" })).getByRole("button", {
    name: "Vis mer",
  });

beforeEach(() => {
  vi.resetAllMocks();
  vi.useFakeTimers();
  vi.setSystemTime(new Date("2026-12-31T23:30:00Z"));
  vi.mocked(getUserToken).mockResolvedValue("test-token");
  vi.mocked(backendRequest).mockRejectedValue(new Error("unavailable"));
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
  vi.mocked(backendRequest).mockImplementation(async (path) => {
    if (path.includes("/monthly?")) return { months: [{ month, basis: "gross", gross_usd: 125 }] };
    if (path.includes("/cost-forecast?")) {
      return { month, headline_model: "per_user", models: [{ model: "per_user", gross_mid_usd: 250 }] };
    }
    return { asOf: `${month}-01`, total: 45, near: 12, atOrOver: 7, estimated: false };
  });
  await act(async () => render(await page(requested)));
  expect(backendRequest).toHaveBeenCalledWith(
    `/api/v1/admin/billing/monthly?year=${month.slice(0, 4)}&month=${month}`,
    "test-token"
  );
  expect(backendRequest).toHaveBeenCalledWith(`/api/v1/admin/billing/cost-forecast?month=${month}`, "test-token");
  expect(backendRequest).toHaveBeenCalledWith(`/api/v1/admin/billing/budget-pressure?month=${month}`, "test-token", {
    cache: "no-store",
  });
  expect(screen.getByLabelText("Måned")).toHaveValue(month);
  const limit = within(screen.getByRole("region", { name: "Har brukt opp budsjettet" }));
  expect(limit.getByText("7")).toBeVisible();
  expect(
    limit.getByText("Nær grensen: 12 personer har brukt minst 80 % og har fortsatt budsjett igjen.")
  ).toBeVisible();
  expect(limit.getByText(/45 personer med budsjett/)).toBeVisible();
  expect(limit.queryByRole("link")).not.toBeInTheDocument();

  expect(monthlyDetails()).toHaveAttribute("aria-expanded", "false");
  fireEvent.click(monthlyDetails());
  const gross = within(screen.getByRole("region", { name: "Brukt så langt" }));
  expect(gross.getByText("125 USD")).toBeVisible();
  expect(gross.getByText("50 % av anslaget")).toBeVisible();
  const forecast = within(screen.getByRole("region", { name: "Anslag ved månedsslutt" }));
  expect(forecast.getByText("250 USD")).toBeVisible();
  expect(forecast.getByText("Anslag (per bruker, med grenser).")).toBeVisible();
  const decemberNote = forecast.queryByText("Anslaget er usikkert i julen.");
  if (month.endsWith("-12")) expect(decemberNote).toBeVisible();
  else expect(decemberNote).not.toBeInTheDocument();
});

it("shows one alert and unknown cards when the sources fail", async () => {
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
  fireEvent.click(monthlyDetails());
  for (const name of ["Brukt så langt", "Anslag ved månedsslutt"]) {
    expect(within(screen.getByRole("region", { name })).getByText("Ukjent")).toBeVisible();
  }
});

it.each([
  [2, "2027-01-01", "2"],
  [null, "2027-01-01", "Ukjent"],
  [0, null, "Ukjent"],
  [0, "2027-01-01", "0"],
])("shows exact counts when available (%s, %s)", async (atOrOver, asOf, value) => {
  vi.mocked(backendRequest).mockImplementation(async (path) => {
    if (path.includes("/budget-pressure?")) return { asOf, atOrOver, near: null, total: null, estimated: false };
    throw new Error("unavailable");
  });
  const { container } = await act(async () => render(await page()));
  expect(within(screen.getByRole("region", { name: "Har brukt opp budsjettet" })).getByText(value)).toBeVisible();
  expect(container).not.toHaveTextContent(/under 5/i);
});
