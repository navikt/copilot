import { fireEvent, render, screen } from "@testing-library/react";
import { vi } from "vitest";
import { getInactiveSeatReport } from "@/lib/cached-bigquery";
import InactiveSeatsPage from "./page";

vi.mock("next/navigation", () => ({ usePathname: () => "/admin/ubrukte-lisenser" }));
vi.mock("@/lib/auth", () => ({ requireAdmin: vi.fn(), getUserToken: vi.fn().mockResolvedValue("test-token") }));
vi.mock("@/lib/cached-bigquery", () => ({ getInactiveSeatReport: vi.fn() }));

it("shows all four classes, distinguishes suppressed and zero, and states coverage", async () => {
  vi.mocked(getInactiveSeatReport).mockResolvedValueOnce({
    org: "navikt",
    generatedAt: "2026-12-04T11:00:00Z",
    activityWindowDays: 60,
    counts: {
      active: { count: 15, suppressed: false },
      stale: { count: 5, suppressed: false },
      never_used: { count: null, suppressed: true },
      unknown: { count: 0, suppressed: false },
      total: { count: null, suppressed: true },
    },
    never_used_note: "«Aldri brukt» betyr at ingen aktivitet er registrert i Copilot-data eller hos GitHub i perioden.",
    coverage: { covered: ["navikt"], not_covered_note: "Seter i andre organisasjoner i enterprise er ikke med" },
  });
  render(await InactiveSeatsPage());

  expect(getInactiveSeatReport).toHaveBeenCalledWith("test-token");
  expect(screen.getByRole("heading", { level: 1, name: "Ubrukte lisenser" })).toBeVisible();
  expect(screen.getByText(/bare GitHub-organisasjonen navikt.+andre organisasjoner/)).toBeVisible();
  expect(screen.getByText("Periode: siste 60 dager.")).toBeVisible();
  expect(screen.getByText(/4. desember 2026.*12:00/)).toHaveAttribute("datetime", "2026-12-04T11:00:00Z");
  for (const [label, count] of [
    ["Aktive", "15"],
    ["Sist aktive før perioden", "5"],
    ["Aldri brukt", "under 5"],
    ["Ukjent aktivitet", "0"],
  ]) {
    expect(screen.getByText(label).nextElementSibling).toHaveTextContent(count);
  }
  const summary = screen.getByText("Slik teller vi lisensene");
  expect(summary.closest("details")).not.toHaveAttribute("open");
  fireEvent.click(summary);
  expect(screen.getByText(/ingen aktivitet er registrert/)).toBeVisible();
});

it("shows a fetch failure instead of an empty report", async () => {
  vi.mocked(getInactiveSeatReport).mockRejectedValueOnce(new Error("unavailable"));
  render(await InactiveSeatsPage());
  expect(screen.getByText("Kunne ikke hente rapporten om ubrukte lisenser.")).toBeVisible();
});
