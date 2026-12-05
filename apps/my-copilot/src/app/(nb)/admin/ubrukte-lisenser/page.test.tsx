import { fireEvent, render, screen, within } from "@testing-library/react";
import { vi } from "vitest";
import { getInactiveSeatReport } from "@/lib/cached-bigquery";
import InactiveSeatsPage from "./page";

vi.mock("next/navigation", () => ({ usePathname: () => "/admin/ubrukte-lisenser" }));
vi.mock("@/lib/auth", () => ({ requireAdmin: vi.fn(), getUserToken: vi.fn().mockResolvedValue("test-token") }));
vi.mock("@/lib/cached-bigquery", () => ({ getInactiveSeatReport: vi.fn() }));

const report = {
  org: "navikt",
  generatedAt: "2026-12-04T11:00:00Z",
  activityWindowDays: 60,
  never_used_note: "«Aldri brukt» betyr at ingen aktivitet er registrert i Copilot-data eller hos GitHub i perioden.",
  coverage: { covered: ["navikt"], not_covered_note: "Seter i andre organisasjoner i enterprise er ikke med" },
};

it("shows all four classes as hidden when the report suppresses counts", async () => {
  const hidden = { count: null, suppressed: true };
  vi.mocked(getInactiveSeatReport).mockResolvedValueOnce({
    ...report,
    counts: {
      active: hidden,
      stale: hidden,
      never_used: hidden,
      unknown: hidden,
      total: hidden,
    },
  });
  render(await InactiveSeatsPage());

  const activity = screen.getByRole("region", { name: "Aktivitet per lisens" });
  for (const name of ["Aktive", "Sist aktive før perioden", "Aldri brukt", "Ukjent aktivitet"]) {
    const card = within(activity).getByRole("region", { name });
    expect(within(card).getByText("Skjult")).toBeVisible();
  }
  expect(within(activity).getByText(/k ≥ 5/)).toBeVisible();
});

it("shows zero and counts of at least five, with coverage and methodology", async () => {
  vi.mocked(getInactiveSeatReport).mockResolvedValueOnce({
    ...report,
    counts: {
      active: { count: 12, suppressed: false },
      stale: { count: 5, suppressed: false },
      never_used: { count: 7, suppressed: false },
      unknown: { count: 0, suppressed: false },
      total: { count: 24, suppressed: false },
    },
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
  for (const [label, count] of [
    ["Aktive", "12"],
    ["Sist aktive før perioden", "5"],
    ["Aldri brukt", "7"],
    ["Ukjent aktivitet", "0"],
  ]) {
    const card = within(activity).getByRole("region", { name: label });
    expect(within(card).getByText(count)).toBeVisible();
  }
  const source = within(screen.getByRole("region", { name: "Kilde og metode" }));
  expect(source.getByRole("heading", { level: 2, name: "Kilde og metode" })).toBeVisible();
  const method = source.getByRole("button", { name: "Mer om kilde og metode" });
  expect(method).toHaveAttribute("aria-expanded", "false");
  fireEvent.click(method);
  expect(method).toHaveAttribute("aria-expanded", "true");
  expect(source.getByText(/ingen aktivitet er registrert/)).toBeVisible();
});

it("shows the unavailable state instead of an empty report", async () => {
  vi.mocked(getInactiveSeatReport).mockRejectedValueOnce(new Error("unavailable"));
  render(await InactiveSeatsPage());
  expect(screen.getByText("Rapporten er ikke tilgjengelig nå")).toBeVisible();
});
