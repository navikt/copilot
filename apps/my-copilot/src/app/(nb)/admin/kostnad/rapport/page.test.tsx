import { render, screen } from "@testing-library/react";
import { vi } from "vitest";
import { buildRapport } from "@/lib/rapport";
import { loadRapport } from "@/lib/rapport-load";
import RapportPage from "./page";

vi.mock("next/navigation", () => ({ useRouter: () => ({ replace: vi.fn() }) }));
vi.mock("@/lib/auth", () => ({ requireAdmin: vi.fn(), getUserToken: vi.fn().mockResolvedValue("test-token") }));
vi.mock("@/lib/rapport-load", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/rapport-load")>()),
  loadRapport: vi.fn(),
}));

it.each([
  { requested: "2026", hasData: false, year: 2026 },
  { requested: "2026", hasData: true, year: 2026 },
  { requested: "2025", hasData: true, year: 2027 },
  { requested: "0x7ea", hasData: true, year: 2027 },
  { requested: " 2026", hasData: true, year: 2027 },
  { requested: "ugyldig", hasData: true, year: 2027 },
  { requested: ["2026", "2027"], hasData: true, year: 2027 },
])("loads $year for year=$requested (has data: $hasData)", async ({ requested, hasData, year }) => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(new Date("2027-01-01T00:00:00Z"));
  vi.mocked(loadRapport).mockClear();
  vi.mocked(loadRapport).mockResolvedValueOnce(
    buildRapport({
      year,
      today: "2027-01-01",
      admin: {
        year,
        months: [],
        coverage: {
          membership_from: "",
          last_gross_day: "",
          gross_stale: false,
          last_net_month: "",
          seats_snapshot: "",
          seats_from: "",
        },
      },
      active: hasData ? [{ month: `${year}-01`, active_users: 12, billed: true }] : [],
      breakdown: [],
      volume: [],
    })
  );

  render(await RapportPage({ searchParams: Promise.resolve({ year: requested }) }));

  expect(loadRapport).toHaveBeenCalledExactlyOnceWith(year, "test-token");
  expect(screen.getByRole("combobox", { name: "Rapportår" })).toHaveValue(String(year));
  expect(screen.getByRole("link", { name: "Last ned som JSON" })).toHaveAttribute(
    "href",
    `/api/admin-rapport?year=${year}`
  );
  expect(screen.getByRole("main")).toHaveClass("print-report");
  expect(screen.queryAllByRole("table")).toHaveLength(hasData ? 1 : 0);
});

afterEach(() => vi.useRealTimers());
