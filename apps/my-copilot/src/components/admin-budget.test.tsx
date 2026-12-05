import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { AdminBudget, recentMonths } from "./admin-budget";
import { AdminBudgetOverview } from "./admin-budget-overview";

// Fake numbers and logins only.
const raise = {
  id: "0b5c6f3e-1111-4222-8333-444455556666",
  createdAt: "2026-12-03T11:22:00Z",
  githubLogin: "testbruker",
  amountUsd: 10,
  budgetSetUsd: 20,
  category: "koding",
  teamId: "team-a",
  expectedValue: "spare_tid",
  status: "failed",
  adminOverride: false,
  hasFreeText: true,
  flag: "failed",
};
const secondRaise = { ...raise, id: "second", createdAt: "2026-12-03T10:00:00Z" };
const firstTextUrl = `/api/admin/budget/raises/${raise.id}/free-text`;
const secondTextUrl = `/api/admin/budget/raises/${secondRaise.id}/free-text`;
const rowLabel = (row: typeof raise) =>
  `${row.githubLogin}, ${new Intl.DateTimeFormat("nb-NO", {
    day: "numeric",
    month: "short",
    hour: "2-digit",
    minute: "2-digit",
    timeZone: "Europe/Oslo",
  }).format(new Date(row.createdAt))}`;
const showText = (row: typeof raise) => ({ name: `Vis fritekst for ${rowLabel(row)}` });
const raises = (rows: object[]) => ({
  month: "2026-12",
  summary: { byStatus: { failed: 1, pending: 0 }, appliedUsers: 3, appliedSumUsd: 42 },
  raises: rows,
  page: 1,
  pageSize: 100,
  total: rows.length,
});
const users = {
  month: "2026-12",
  users: [{ githubLogin: "testbruker", budgetUsd: 20, raises: 1, raisesLeft: 2, adminOverride: false }],
};

function mockApi(routes: Record<string, [number, object] | Promise<Response> | "hang">) {
  const fetchMock = vi.fn(async (url: string) => {
    const key = Object.keys(routes).find((k) => url.startsWith(k));
    const r = key ? routes[key] : ([404, {}] as const);
    if (r === "hang") return new Promise<Response>(() => {});
    if (r instanceof Promise) return r;
    return new Response(JSON.stringify(r[1]), { status: r[0] });
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("AdminBudgetOverview", () => {
  const props = {
    month: "2026-12",
    gross: 250,
    forecast: { model: "per_user", gross_mid_usd: 500 } as const,
    pressure: { asOf: "2026-12-03", total: 25, near: 10, atOrOver: 5, estimated: false },
    summary: raises([]).summary,
  };

  it("shows current-month figures independently of the table's month and filters", async () => {
    mockApi({ "/api/admin/budget/raises": [200, raises([])], "/api/admin/budget/users": [200, users] });
    render(
      <>
        <AdminBudgetOverview {...props} />
        <AdminBudget />
      </>
    );
    const used = within(screen.getByRole("region", { name: "Brukt så langt" }));
    expect(used.getByText(/250\sUSD/)).toBeInTheDocument();
    expect(used.getByText(/50\s% av anslaget/)).toBeInTheDocument();
    expect(used.getByRole("progressbar", { hidden: true })).toHaveAttribute("aria-valuenow", "50");
    expect(screen.getByText(/500\sUSD/)).toBeInTheDocument();
    expect(screen.getByText("Anslag (per bruker, med grenser).")).toBeInTheDocument();
    expect(screen.getByText("Anslaget er usikkert i julen.")).toBeInTheDocument();
    expect(screen.getByText("10 fra 80 % til under 100 % · 5 har brukt opp")).toBeInTheDocument();
    expect(screen.getByText("av 25 med budsjett")).toBeInTheDocument();
    expect(screen.getByText(/^Data til og med /)).toHaveTextContent(/^Data til og med 3\. desember 2026\.$/);
    expect(screen.getByText("1 feilet")).toHaveClass("text-[var(--ax-text-danger)]");

    await screen.findByText("Ingen påfyll passer med valgene.");
    const monthPicker = screen.getByLabelText("Måned");
    const previousMonth = within(monthPicker).getAllByRole<HTMLOptionElement>("option")[1].value;
    fireEvent.change(monthPicker, { target: { value: previousMonth } });
    fireEvent.change(screen.getByLabelText("Status"), { target: { value: "pending" } });
    await screen.findByText("Ingen påfyll passer med valgene.");
    expect(screen.getByText(/^Påfyll i desember 2026/)).toHaveTextContent(
      "Påfyll i desember 2026: 42 USD · 3 personer · 0 venter · 1 feilet"
    );
    expect(
      screen.getByText(/^Beløpet og antallet personer gjelder bare aktive og utløpte påfyll\./)
    ).toBeInTheDocument();
  });

  it.each([
    ["gross", "Brukt så langt", "forbruk hittil"],
    ["forecast", "Anslag ved månedsslutt", "anslag ved månedsslutt"],
    ["pressure", "Nær grensen", "tall for budsjettgrensen"],
  ] as const)("shows an unknown value only in the affected cell (%s)", (key, name, source) => {
    render(<AdminBudgetOverview {...props} {...{ [key]: undefined }} />);
    expect(screen.getByRole("alert")).toHaveTextContent(`Vi fikk ikke hentet ${source}.`);
    expect(screen.getAllByText("Ukjent")).toHaveLength(1);
    expect(within(screen.getByRole("region", { name })).getByText("Ukjent")).toBeVisible();
  });

  it("shows suppressed counts, an estimate, and insufficient forecast data", () => {
    render(
      <AdminBudgetOverview
        {...props}
        forecast={null}
        pressure={{ ...props.pressure, total: null, near: null, atOrOver: null, estimated: true }}
        summary={{ ...props.summary, byStatus: { failed: 0 } }}
      />
    );
    expect(screen.getByText("under 5 fra 80 % til under 100 % · under 5 har brukt opp")).toBeInTheDocument();
    expect(screen.queryByText(/^av /)).not.toBeInTheDocument();
    expect(screen.getByText(/^Data til og med /)).toHaveTextContent("(anslag).");
    expect(screen.getByText("Ikke nok data ennå")).toBeInTheDocument();
    expect(screen.queryByRole("progressbar", { hidden: true })).not.toBeInTheDocument();
    expect(screen.getByText("0 feilet")).not.toHaveClass("text-[var(--ax-text-danger)]");
  });

  it("labels an estimated denominator as the people covered by the data", () => {
    render(<AdminBudgetOverview {...props} pressure={{ ...props.pressure, estimated: true }} />);
    expect(screen.getByText("av 25 vi har tall for")).toBeInTheDocument();
    expect(screen.getByText(/^Data til og med /)).toHaveTextContent("(anslag).");
  });
});

describe("AdminBudget", () => {
  it("shows a loading state", () => {
    mockApi({ "/api/admin/budget/raises": "hang", "/api/admin/budget/users": "hang" });
    render(<AdminBudget />);
    expect(screen.getByRole("status")).toHaveTextContent("Laster påfyll");
  });

  it("shows merged columns, status tags, flags and the people", async () => {
    const rows = [
      raise,
      ...["applied", "pending", "expired", "dry_run"].map((status) => ({
        ...raise,
        id: status,
        status,
        flag: status === "pending" ? "stuck" : "",
        hasFreeText: false,
      })),
    ];
    mockApi({ "/api/admin/budget/raises": [200, raises(rows)], "/api/admin/budget/users": [200, users] });
    render(<AdminBudget />);
    const table = within(await screen.findByRole("region", { name: "Påfyll" }));
    expect(table.getByRole("columnheader", { name: "Påfyll" })).toBeInTheDocument();
    expect(table.getByRole("columnheader", { name: "Formål" })).toBeInTheDocument();
    expect(table.queryByRole("columnheader", { name: /Beløp|Budsjett etter|Kategori|Forventet verdi/ })).toBeNull();
    const first = within(table.getAllByRole("row")[1]);
    expect(first.getByRole("cell", { name: "+10 USD, mål 20 USD" })).toHaveClass("whitespace-nowrap");
    expect(first.getByRole("cell", { name: "3.12 12:22" })).toHaveClass("whitespace-nowrap");
    expect(first.getByRole("cell", { name: "Koding Spare tid" })).toBeInTheDocument();
    for (const status of ["Feilet", "Aktiv", "Venter", "Utløpt", "Prøvekjøring", "Henger"]) {
      expect(table.getByText(status)).toHaveClass("aksel-tag");
    }
    expect(
      await within(screen.getByRole("region", { name: "Personer med påfyll" })).findByText("testbruker")
    ).toBeInTheDocument();
    expect(screen.getByRole("button", showText(raise))).toBeInTheDocument();
  });

  it("shows the empty states", async () => {
    mockApi({ "/api/admin/budget/raises": [200, raises([])], "/api/admin/budget/users": [200, { users: [] }] });
    render(<AdminBudget />);
    expect(await screen.findByText("Ingen påfyll passer med valgene.")).toBeInTheDocument();
    expect(await screen.findByText("Ingen har fylt på denne måneden.")).toBeInTheDocument();
  });

  it("shows an error when copilot-api fails", async () => {
    mockApi({
      "/api/admin/budget/raises": [503, { error: "budget_writes_unavailable" }],
      "/api/admin/budget/users": [502, {}],
    });
    render(<AdminBudget />);
    expect(await screen.findByText("Kunne ikke hente påfyll eller personer med påfyll.")).toBeVisible();
  });

  it("shows nothing when the route answers 404 to a non-admin", async () => {
    mockApi({ "/api/admin/budget/raises": [404, { error: "not_found" }], "/api/admin/budget/users": [404, {}] });
    render(<AdminBudget />);
    expect(await screen.findByText("Kunne ikke hente påfyll eller personer med påfyll.")).toBeVisible();
    expect(screen.queryByText("testbruker")).toBeNull();
  });

  it("names each button by login and date and shows only one free text at a time", async () => {
    const f = mockApi({
      [firstTextUrl]: [200, { freeText: "Trenger mer til migrering" }],
      [secondTextUrl]: [200, { freeText: "Trenger mer til testing" }],
      "/api/admin/budget/raises": [200, raises([raise, secondRaise])],
      "/api/admin/budget/users": [200, users],
    });
    render(<AdminBudget />);
    fireEvent.click(await screen.findByRole("button", showText(raise)));
    const first = await screen.findByRole("dialog", { name: `Fritekst for ${rowLabel(raise)}` });
    expect(await within(first).findByText("Trenger mer til migrering")).toBeInTheDocument();
    expect(within(screen.getByRole("region", { name: "Påfyll" })).queryByText("Trenger mer til migrering")).toBeNull();
    expect(f).toHaveBeenCalledWith(firstTextUrl, { cache: "no-store" });

    fireEvent.click(within(first).getByRole("button", { name: /Lukk/ }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(screen.queryByText("Trenger mer til migrering")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", showText(secondRaise)));
    expect(await screen.findByText("Trenger mer til testing")).toBeInTheDocument();
    expect(screen.getAllByRole("dialog")).toHaveLength(1);
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: /Lukk/ }));
    await waitFor(() => expect(screen.queryByText("Trenger mer til testing")).not.toBeInTheDocument());
    fireEvent.click(screen.getByRole("button", showText(secondRaise)));
    expect(await screen.findByText("Trenger mer til testing")).toBeInTheDocument();
    expect(f.mock.calls.filter(([url]) => url === secondTextUrl)).toHaveLength(2);
  });

  it("gives raises from the same login and minute different accessible names", async () => {
    mockApi({
      "/api/admin/budget/raises": [200, raises([raise, { ...raise, id: secondRaise.id }])],
      "/api/admin/budget/users": [200, users],
    });
    render(<AdminBudget />);
    expect(await screen.findByRole("button", showText(raise))).toBeInTheDocument();
    expect(screen.getByRole("button", { name: `${showText(raise).name} (påfyll 2)` })).toBeInTheDocument();
  });

  it("ignores a free-text response from a previously opened raise", async () => {
    const first = Promise.withResolvers<Response>();
    mockApi({
      [firstTextUrl]: first.promise,
      [secondTextUrl]: [200, { freeText: "Ny tekst" }],
      "/api/admin/budget/raises": [200, raises([raise, secondRaise])],
      "/api/admin/budget/users": [200, users],
    });
    render(<AdminBudget />);
    fireEvent.click(await screen.findByRole("button", showText(raise)));
    fireEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: /Lukk/ }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    fireEvent.click(screen.getByRole("button", showText(secondRaise)));
    expect(await screen.findByText("Ny tekst")).toBeInTheDocument();

    await act(async () => first.resolve(Response.json({ freeText: "Gammel tekst" })));
    expect(screen.queryByText("Gammel tekst")).not.toBeInTheDocument();
    expect(screen.getByText("Ny tekst")).toBeInTheDocument();
  });

  it("never shows the free text when the audit row cannot be written", async () => {
    mockApi({
      "/api/admin/budget/raises/": [503, { error: "budget_writes_unavailable", freeText: "hemmelig" }],
      "/api/admin/budget/raises": [200, raises([raise])],
      "/api/admin/budget/users": [200, users],
    });
    render(<AdminBudget />);
    fireEvent.click(await screen.findByRole("button", showText(raise)));
    expect(await screen.findByText(/Teksten vises ikke/)).toBeInTheDocument();
    expect(screen.queryByText("hemmelig")).toBeNull();
  });

  it("sends filters as query parameters and resets the page", async () => {
    const f = mockApi({ "/api/admin/budget/raises": [200, raises([])], "/api/admin/budget/users": [200, users] });
    render(<AdminBudget />);
    fireEvent.change(screen.getByLabelText("Status"), { target: { value: "pending" } });
    await waitFor(() =>
      expect(f.mock.calls.some(([u]) => String(u).includes("status=pending") && String(u).includes("page=1"))).toBe(
        true
      )
    );
  });

  it("waits 400 ms after the last edit and skips invalid login filters", async () => {
    const f = mockApi({ "/api/admin/budget/raises": [200, raises([])], "/api/admin/budget/users": [200, users] });
    render(<AdminBudget />);
    await screen.findByText("Ingen påfyll passer med valgene.");
    vi.useFakeTimers();
    f.mockClear();
    const login = screen.getByRole("textbox", { name: "GitHub-bruker" });

    fireEvent.change(login, { target: { value: "-" } });
    await act(() => vi.advanceTimersByTimeAsync(400));
    fireEvent.change(login, { target: { value: "kari_" } });
    await act(() => vi.advanceTimersByTimeAsync(400));
    expect(f).not.toHaveBeenCalled();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();

    fireEvent.change(login, { target: { value: "kari" } });
    await act(() => vi.advanceTimersByTimeAsync(200));
    fireEvent.change(login, { target: { value: "kari-nav" } });
    await act(() => vi.advanceTimersByTimeAsync(399));
    expect(f).not.toHaveBeenCalled();
    await act(() => vi.advanceTimersByTimeAsync(1));
    expect(f).toHaveBeenCalledTimes(1);
    expect(f).toHaveBeenCalledWith(expect.stringContaining("page=1&login=kari-nav"), { cache: "no-store" });
  });
});

describe("recentMonths", () => {
  it("lists twelve months back across the year boundary", () => {
    const m = recentMonths(new Date(2026, 0, 15));
    expect(m[0]).toBe("2026-01");
    expect(m[1]).toBe("2025-12");
    expect(m).toHaveLength(12);
  });
});
