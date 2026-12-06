import { fireEvent, render, screen, within } from "@testing-library/react";
import { vi } from "vitest";
import { backendRequest } from "@/lib/backend-api";
import { FeedbackTable } from "./feedback-table";
import FeedbackPage from "./page";

vi.mock("next/navigation", () => ({
  usePathname: () => "/admin/tilbakemeldinger",
  useRouter: () => ({ replace: vi.fn() }),
}));
vi.mock("@/lib/auth", () => ({ requireAdmin: vi.fn(), getUserToken: vi.fn().mockResolvedValue("test-token") }));
vi.mock("@/lib/backend-api", () => ({ backendRequest: vi.fn() }));
vi.mock("@/components/charts/EventChart", () => ({
  EventChart: ({ series, "aria-label": label }: { series: { data: (number | null)[] }[]; "aria-label"?: string }) => (
    <canvas role="img" aria-label={label} data-testid="trend-series">
      {JSON.stringify(series[0].data)}
    </canvas>
  ),
}));

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(new Date("2026-11-30T23:30:00Z"));
  vi.mocked(backendRequest)
    .mockReset()
    .mockImplementation(async (path) => {
      const month = path.split("=")[1];
      if (month === "2026-10") throw new Error("unavailable");
      if (month === "2026-12") {
        return {
          month,
          oldestMonth: "2026-01",
          rows: [{ page: "/nyheter", item: "", useful: 1, notUseful: 1, usefulPct: 50 }],
        };
      }
      if (month === "2026-09") {
        return { month, rows: [{ page: "/nyheter", item: "", useful: 0, notUseful: 0, usefulPct: null }] };
      }
      if (month !== "2026-11") return { month, rows: [] };
      return {
        month,
        rows: [
          { page: "/nyheter", item: "", useful: 1, notUseful: 0, usefulPct: 100 },
          { page: "/tips", item: "tip:copilot-bruk:ny-variant", useful: 9, notUseful: 1, usefulPct: 90 },
          { page: "/hjelp", item: "veiledning", useful: 0, notUseful: 5, usefulPct: 0 },
          { page: "/nyheter/april-2026", item: "reaction:heart", useful: 2, notUseful: 0, usefulPct: null },
        ],
      };
    });
});

afterEach(() => vi.useRealTimers());

it("filters tool votes and tool text entries without fetching their content", async () => {
  const tool = { page: "/verktoy", item: "skill:klarsprak", useful: 1, notUseful: 0, usefulPct: 100 };
  const page = { ...tool, item: "" };
  vi.mocked(backendRequest).mockImplementation(async (path) =>
    path.startsWith("/api/v1/admin/feedback/entries?")
      ? [
          { ...tool, id: "tool", useful: true },
          { ...page, id: "page", useful: true },
        ]
      : { month: path.split("=")[1], rows: [tool, page] }
  );
  render(await FeedbackPage({ searchParams: Promise.resolve({ innhold: "verktoy" }) }));

  expect(screen.getByRole("combobox", { name: "Vis svar og fritekst for" })).toHaveValue("verktoy");
  const table = within(screen.getByRole("region", { name: "Tilbakemeldinger per side og innhold" })).getByRole("table");
  expect(within(table).getAllByRole("rowheader")).toHaveLength(1);
  expect(within(table).getByRole("cell", { name: "skill:klarsprak" })).toBeVisible();
  const details = within(screen.getByRole("region", { name: "Fritekst og bruksoppsummeringer" }));
  expect(details.getByText("/verktoy / skill:klarsprak (1)")).toBeVisible();
  expect(details.queryByText("/verktoy (1)")).not.toBeInTheDocument();
  expect(backendRequest).not.toHaveBeenCalledWith(
    expect.stringContaining("/details?"),
    expect.anything(),
    expect.anything()
  );
});

it("includes small counts in the table, summary and trend, and sorts by page and item", async () => {
  render(await FeedbackPage({ searchParams: Promise.resolve({ month: "2026-11" }) }));

  expect(backendRequest).toHaveBeenCalledTimes(7);
  expect(backendRequest).toHaveBeenCalledWith("/api/v1/admin/feedback?month=2026-11", "test-token", {
    cache: "no-store",
  });
  expect(screen.getByRole("combobox", { name: "Måned" })).toHaveValue("2026-11");
  const summary = within(screen.getByRole("region", { name: "Kort fortalt" }));
  expect(within(summary.getByRole("region", { name: "Nyttig" })).getByText("10")).toBeVisible();
  expect(within(summary.getByRole("region", { name: "Ikke nyttig" })).getByText("6")).toBeVisible();
  expect(summary.getByText(/63\s%/)).toBeVisible();

  const section = within(screen.getByRole("region", { name: "Tilbakemeldinger per side og innhold" }));
  const table = within(section.getByRole("table"));
  const pages = () => table.getAllByRole("rowheader").map((cell) => cell.textContent);
  expect(pages()).toEqual(["/hjelp", "/nyheter", "/tips"]);
  fireEvent.click(table.getByRole("button", { name: "Side" }));
  expect(pages()).toEqual(["/tips", "/nyheter", "/hjelp"]);
  fireEvent.click(table.getByRole("button", { name: "Innhold" }));
  expect(pages()).toEqual(["/nyheter", "/tips", "/hjelp"]);
  const smallRow = within(table.getByRole("row", { name: /^\/nyheter / }));
  expect(smallRow.getByRole("cell", { name: "1" })).toBeVisible();
  expect(smallRow.getByRole("cell", { name: "0" })).toBeVisible();
  expect(smallRow.getByRole("cell", { name: /100\s%/ })).toBeVisible();
  expect(table.getByRole("cell", { name: "copilot bruk" })).toBeVisible();
  expect(table.getByRole("cell", { name: "ny variant" })).toBeVisible();
  expect(table.getByRole("cell", { name: /90\s%/ })).toBeVisible();
  expect(screen.getByTestId("trend-series")).toHaveTextContent("[null,null,null,null,62.5,50]");
  const reactions = within(screen.getByRole("region", { name: "Reaksjoner per nyhetsartikkel" }));
  const article = reactions.getByRole("row", { name: /^\/nyheter\/april-2026 / });
  expect(
    within(article)
      .getAllByRole("cell")
      .map((cell) => cell.textContent)
  ).toEqual(["0", "0", "0", "2"]);
  const trend = within(screen.getByRole("region", { name: "Andel nyttige svar per måned" }));
  expect(
    trend.getByRole("img", { name: /sep\. 2026: –.*okt\. 2026: Kunne ikke hente tall.*des\. 2026: 50\s%/ })
  ).toBeInTheDocument();
});

it("shows zero counts and no share for a month with no answers", async () => {
  render(await FeedbackPage({ searchParams: Promise.resolve({ month: "2026-09" }) }));

  const summary = within(screen.getByRole("region", { name: "Kort fortalt" }));
  expect(summary.getAllByText("0")).toHaveLength(2);
  expect(within(summary.getByRole("region", { name: "Andel nyttige svar" })).getByText("–")).toBeVisible();
  const row = within(screen.getByRole("row", { name: /^\/nyheter / }));
  expect(
    row
      .getAllByRole("cell")
      .slice(-3)
      .map((cell) => cell.textContent)
  ).toEqual(["0", "0", "–"]);
});

it("keeps the oldest retained month selected when the current report fails", async () => {
  vi.mocked(backendRequest).mockRejectedValueOnce(new Error("unavailable"));

  render(await FeedbackPage({ searchParams: Promise.resolve({ month: "2026-01" }) }));

  expect(screen.getByRole("combobox", { name: "Måned" })).toHaveValue("2026-01");
  expect(screen.getByText("Nøkkeltall for jan. 2026.")).toBeVisible();
});

it.each([{ month: "2026-13" }, { month: "2025-12" }, { month: ["2026-11", "2026-10"] }])(
  "falls back to the current reporting month for %j",
  async (params) => {
    render(await FeedbackPage({ searchParams: Promise.resolve(params) }));

    const picker = screen.getByRole("combobox", { name: "Måned" });
    expect(picker).toHaveValue("2026-12");
    const options = within(picker).getAllByRole("option");
    expect(options).toHaveLength(12);
    expect(options.at(-1)).toHaveValue("2026-01");
    expect(backendRequest).toHaveBeenCalledTimes(7);
  }
);

it("shows bare budget tips and handles malformed tip IDs with no variant", () => {
  render(
    <FeedbackTable
      rows={[
        { page: "/tips", item: "tip::variant", useful: 0, notUseful: 0, usefulPct: null },
        { page: "/min-side/budsjett", item: "near-limit", useful: 0, notUseful: 0, usefulPct: null },
        { page: "/raad", item: "Råd", useful: 0, notUseful: 0, usefulPct: null },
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
