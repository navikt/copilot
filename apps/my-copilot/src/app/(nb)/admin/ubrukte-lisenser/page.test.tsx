import { fireEvent, render, screen, within } from "@testing-library/react";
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
      active: { count: 12, suppressed: false },
      stale: { count: null, suppressed: true },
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
  const summary = screen.getByRole("region", { name: "Kort fortalt" });
  expect(within(summary).getByText(/bare GitHub-organisasjonen navikt.*Andre organisasjoner/)).toBeVisible();
  const activity = screen.getByRole("region", { name: "Aktivitet per lisens" });
  const metadata = within(activity).getByText(/Periode: siste 60 dager · Rapport laget/);
  const timestamp = within(metadata).getByText(/4. desember 2026.*12:00/);
  expect(timestamp).toHaveAttribute("datetime", "2026-12-04T11:00:00Z");
  expect(within(activity).getByText(/k ≥ 5/)).toBeVisible();
  for (const [label, count] of [
    ["Aktive", "12"],
    ["Sist aktive før perioden", "Skjult"],
    ["Aldri brukt", "Skjult"],
    ["Ukjent aktivitet", "0"],
  ]) {
    const card = within(activity).getByRole("region", { name: label });
    expect(within(card).getByText(count)).toBeVisible();
  }
  const method = screen.getByRole("button", { name: "Kilde og metode" });
  expect(method).toHaveAttribute("aria-expanded", "false");
  fireEvent.click(method);
  expect(method).toHaveAttribute("aria-expanded", "true");
  expect(screen.getByText(/ingen aktivitet er registrert/)).toBeVisible();
});

it("shows the unavailable state instead of an empty report", async () => {
  vi.mocked(getInactiveSeatReport).mockRejectedValueOnce(new Error("unavailable"));
  render(await InactiveSeatsPage());
  expect(screen.getByText("Rapporten er ikke tilgjengelig nå")).toBeVisible();
});
