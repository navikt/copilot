import { fireEvent, render, screen, within } from "@testing-library/react";
import { vi } from "vitest";
import { backendRequest } from "@/lib/backend-api";
import { FeedbackTable } from "./feedback-table";
import FeedbackPage from "./page";

vi.mock("next/navigation", () => ({ usePathname: () => "/admin/tilbakemeldinger" }));
vi.mock("@/lib/auth", () => ({ requireAdmin: vi.fn(), getUserToken: vi.fn().mockResolvedValue("test-token") }));
vi.mock("@/lib/backend-api", () => ({ backendRequest: vi.fn() }));
vi.mock("@/components/charts/EventChart", () => ({
  EventChart: ({ series }: { series: { data: (number | null)[] }[] }) => (
    <div data-testid="trend-series">{JSON.stringify(series[0].data)}</div>
  ),
}));

const masked = { page: "/nyheter", item: "", tooFew: true, useful: null, notUseful: null, usefulPct: null };

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(new Date("2026-11-30T23:30:00Z"));
  vi.mocked(backendRequest)
    .mockReset()
    .mockImplementation(async (path) => {
      const month = path.split("=")[1];
      if (month === "2026-10") throw new Error("unavailable");
      if (month === "2026-12") return { month, rows: [masked] };
      if (month !== "2026-11") return { month, rows: [] };
      return {
        month,
        rows: [
          { ...masked, useful: 999, notUseful: 999, usefulPct: 99 },
          { page: "/tips", item: "tip:copilot-bruk:ny-variant", tooFew: false, useful: 9, notUseful: 1, usefulPct: 90 },
          { page: "/hjelp", item: "veiledning", tooFew: false, useful: 0, notUseful: 5, usefulPct: 0 },
        ],
      };
    });
});

afterEach(() => vi.useRealTimers());

it("sums visible rows only and sorts by page and item", async () => {
  render(await FeedbackPage({ searchParams: Promise.resolve({ month: "2026-11" }) }));

  expect(backendRequest).toHaveBeenCalledTimes(6);
  expect(backendRequest).toHaveBeenCalledWith("/api/v1/admin/feedback?month=2026-11", "test-token", {
    cache: "no-store",
  });
  expect(screen.getByRole("combobox", { name: "Måned" })).toHaveValue("2026-11");
  const summary = within(screen.getByRole("region", { name: "Kort fortalt" }));
  expect(within(summary.getByRole("region", { name: "Nyttig" })).getByText("9")).toBeVisible();
  expect(within(summary.getByRole("region", { name: "Ikke nyttig" })).getByText("6")).toBeVisible();
  expect(summary.getByText(/60\s%/)).toBeVisible();

  const section = within(screen.getByRole("region", { name: "Tilbakemeldinger per side og innhold" }));
  const table = within(section.getByRole("table"));
  const pages = () => table.getAllByRole("rowheader").map((cell) => cell.textContent);
  expect(pages()).toEqual(["/hjelp", "/nyheter", "/tips"]);
  fireEvent.click(table.getByRole("button", { name: "Side" }));
  expect(pages()).toEqual(["/tips", "/nyheter", "/hjelp"]);
  fireEvent.click(table.getByRole("button", { name: "Innhold" }));
  expect(pages()).toEqual(["/nyheter", "/tips", "/hjelp"]);
  expect(table.getAllByRole("cell", { name: "Skjult" })).toHaveLength(3);
  expect(table.getByRole("cell", { name: "copilot bruk" })).toBeVisible();
  expect(table.getByRole("cell", { name: "ny variant" })).toBeVisible();
  expect(table.getByRole("cell", { name: /90\s%/ })).toBeVisible();
  expect(screen.queryByText(/999|99\s%/)).not.toBeInTheDocument();

  expect(screen.getByTestId("trend-series")).toHaveTextContent("[null,null,null,null,60,null]");
  const trend = within(screen.getByRole("region", { name: "Andel nyttige svar per måned" }));
  expect(trend.getByRole("img", { name: /okt\. 2026: Kunne ikke hente tall.*des\. 2026: Skjult/ })).toBeInTheDocument();
});

it("shows hidden instead of zero for a month with no visible answers", async () => {
  render(await FeedbackPage({ searchParams: Promise.resolve({}) }));

  expect(screen.getByRole("combobox", { name: "Måned" })).toHaveValue("2026-12");
  const summary = within(screen.getByRole("region", { name: "Kort fortalt" }));
  expect(summary.getAllByText("Skjult")).toHaveLength(3);
  expect(summary.queryByText("0")).not.toBeInTheDocument();
});

it.each([{ month: "2026-13" }, { month: "2026-05" }, { month: ["2026-11", "2026-10"] }])(
  "falls back to the current reporting month for %j",
  async (params) => {
    render(await FeedbackPage({ searchParams: Promise.resolve(params) }));

    expect(screen.getByRole("combobox", { name: "Måned" })).toHaveValue("2026-12");
    expect(backendRequest).toHaveBeenCalledTimes(6);
  }
);

it("shows bare budget tips and handles malformed tip IDs with no variant", () => {
  render(
    <FeedbackTable
      rows={[
        { page: "/tips", item: "tip::variant", counts: null },
        { page: "/min-side/budsjett", item: "near-limit", counts: null },
        { page: "/raad", item: "Råd", counts: null },
      ]}
    />
  );

  const table = within(screen.getByRole("table"));
  fireEvent.click(table.getByRole("button", { name: "Innhold" }));
  expect(table.getAllByRole("rowheader").map((cell) => cell.textContent)).toEqual([
    "/raad",
    "/min-side/budsjett",
    "/tips",
  ]);
  const cells = (page: string) =>
    within(table.getByRole("row", { name: new RegExp(`^${page} `) }))
      .getAllByRole("cell")
      .slice(0, 3)
      .map((cell) => cell.textContent);
  expect(cells("/min-side/budsjett")).toEqual(["Tips", "Nær budsjettgrensen", ""]);
  expect(cells("/tips")).toEqual(["Tips", "", ""]);
});
