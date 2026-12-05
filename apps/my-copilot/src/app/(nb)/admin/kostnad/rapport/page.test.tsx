import { render, screen } from "@testing-library/react";
import { vi } from "vitest";
import { buildRapport } from "@/lib/rapport";
import { loadRapport } from "@/lib/rapport-load";
import RapportPage from "./page";

vi.mock("@/lib/auth", () => ({ requireAdmin: vi.fn(), getUserToken: vi.fn().mockResolvedValue("test-token") }));
vi.mock("@/lib/rapport-load", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/rapport-load")>()),
  loadRapport: vi.fn(),
}));

it.each([false, true])("shows the empty state only when the year has no data (has data: %s)", async (hasData) => {
  vi.mocked(loadRapport).mockResolvedValueOnce(
    buildRapport({
      year: 2026,
      today: "2026-12-01",
      admin: {
        year: 2026,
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
      active: hasData ? [{ month: "2026-11", active_users: 12, billed: true }] : [],
      breakdown: [],
      volume: [],
    })
  );

  render(await RapportPage({ searchParams: Promise.resolve({ year: "2026" }) }));

  expect(screen.getByRole("main")).toHaveClass("print-report");
  expect(screen.queryAllByRole("table")).toHaveLength(hasData ? 1 : 0);
  expect(screen.queryAllByText("Ingen data for året")).toHaveLength(hasData ? 0 : 1);
});
