import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { AdminBudget } from "./admin-budget";

const replace = vi.hoisted(() => vi.fn());
vi.mock("next/navigation", () => ({ useRouter: () => ({ replace }) }));
vi.mock("@/components/charts/EventChart", () => ({
  EventChart: ({ "aria-label": label }: { "aria-label"?: string }) => <canvas role="img" aria-label={label} />,
}));

const props = {
  month: "2026-12",
  months: ["2026-12", "2026-11"],
  pressure: { asOf: "2026-12-03", total: 100, near: 12, atOrOver: 5, estimated: false },
};
const Budget = () => <AdminBudget {...props} />;

// Fake numbers and logins only.
const raise = {
  id: "0b5c6f3e-1111-4222-8333-444455556666",
  createdAt: "2026-12-03T11:22:00Z",
  githubLogin: "testbruker",
  displayName: null,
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

const openCard = (name: string) =>
  fireEvent.click(within(screen.getByRole("region", { name })).getAllByRole("button")[0]);

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("AdminBudget", () => {
  it("shows a loading state", () => {
    mockApi({ "/api/admin/budget/raises": "hang" });
    render(<Budget />);
    expect(screen.getByText("Laster påfyll")).toHaveAttribute("role", "status");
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
    mockApi({ "/api/admin/budget/raises": [200, raises(rows)] });
    render(<Budget />);
    const table = within(await screen.findByRole("region", { name: "Påfyll" }));
    expect(table.getByRole("columnheader", { name: "Påfyll igjen" })).toBeInTheDocument();
    expect(table.getByRole("columnheader", { name: "Formål" })).toBeInTheDocument();
    expect(
      table.queryByRole("columnheader", { name: /^(Påfyll|Månedsbudsjett|Team|Beløp|Kategori|Forventet verdi)$/ })
    ).toBeNull();
    const first = within(table.getAllByRole("row")[1]);
    expect(first.getByRole("cell", { name: "3.12 12:22" })).toHaveClass("whitespace-nowrap");
    const purpose = first.getByRole("cell", { name: "Koding Spare tid Team: team-a" });
    expect(within(purpose).getByText("Team: team-a")).toHaveClass("aksel-detail");
    expect(table.getByRole("table").querySelector(".wrap-anywhere")).toBeNull();
    const left = table.getAllByRole("cell")[2];
    expect(within(left).getByText(/^\+10\sUSD$/)).toHaveClass("aksel-detail");
    openCard("Påfyll brukt per person");
    for (const status of ["Feilet", "Aktiv", "Venter", "Utløpt", "Prøvekjøring", "Henger"]) {
      expect(table.getByText(status)).toHaveClass("aksel-tag");
    }
    expect(screen.getByText("3 påfyll: 1 person")).toBeInTheDocument();
    expect(screen.getByRole("button", showText(raise))).toBeInTheDocument();
  });

  it("shows the GitHub login below the name or on its own when the name is null", async () => {
    mockApi({
      "/api/admin/budget/raises": [
        200,
        raises([
          { ...raise, displayName: "Kari Test" },
          { ...secondRaise, githubLogin: "uten-navn" },
        ]),
      ],
    });
    render(<Budget />);
    const named = await screen.findByRole("cell", { name: "Kari Test testbruker" });
    expect(within(named).getByText("testbruker")).toHaveClass("aksel-detail");
    expect(screen.getByRole("cell", { name: "uten-navn" })).toHaveTextContent(/^uten-navn$/);
  });

  it("shows the empty states", async () => {
    mockApi({ "/api/admin/budget/raises": [200, raises([])] });
    render(<Budget />);
    expect(await screen.findByText("Ingen påfyll passer med valgene.")).toBeInTheDocument();
    openCard("Påfyll brukt per person");
    expect(screen.getByText("1 påfyll: 0 personer")).toBeInTheDocument();
  });

  it("counts across result pages and keeps the individual table paginated", async () => {
    mockApi({
      "/api/admin/budget/raises?month=2026-12&page=2": [
        200,
        { ...raises([secondRaise]), page: 2, pageSize: 1, total: 2 },
      ],
      "/api/admin/budget/raises?month=2026-12&page=1": [200, { ...raises([raise]), pageSize: 1, total: 2 }],
    });
    render(<Budget />);
    await screen.findByRole("region", { name: "Påfyll" });
    openCard("Påfyll brukt per person");
    expect(await screen.findByText("2 påfyll: 1 person")).toBeVisible();
    const table = within(screen.getByRole("region", { name: "Påfyll" }));
    expect(table.getByRole("button", showText(raise))).toBeVisible();
    expect(table.queryByRole("button", showText(secondRaise))).toBeNull();
    fireEvent.click(table.getByRole("button", { name: "2" }));
    expect(screen.getByRole("button", showText(secondRaise))).toBeVisible();
  });

  it("keeps the first page visible when the total changes during pagination", async () => {
    mockApi({
      "/api/admin/budget/raises?month=2026-12&page=2": [
        200,
        { ...raises([secondRaise]), page: 2, pageSize: 1, total: 3 },
      ],
      "/api/admin/budget/raises?month=2026-12&page=1": [200, { ...raises([raise]), pageSize: 1, total: 2 }],
      "/api/admin/budget/users": [
        200,
        { month: "2026-12", users: [{ githubLogin: raise.githubLogin, budgetUsd: 450, raisesLeft: 0 }] },
      ],
    });
    render(<Budget />);
    const table = within(await screen.findByRole("region", { name: "Påfyll" }));
    expect(table.getByRole("button", showText(raise))).toBeVisible();
    expect(table.getByRole("cell", { name: /^0 \+10\sUSD$/ })).toBeVisible();
    openCard("Påfyll brukt per person");
    for (const name of ["Personer med påfyll", "Påfyll brukt per person", "Påfyll per dag", "Hvorfor folk fyller på"]) {
      expect(within(screen.getByRole("region", { name })).getAllByText("Ukjent")[0]).toBeVisible();
    }
    expect(within(screen.getByRole("region", { name: "Har brukt opp budsjettet" })).getByText("5")).toBeVisible();
  });

  it("puts people with four and five qualifying raises in the same bucket", async () => {
    const rows = [4, 5].flatMap((count) =>
      Array.from({ length: count }, (_, i) => ({
        ...raise,
        id: `${count}-${i}`,
        githubLogin: `testbruker-${count}`,
        status: ["pending", "applied", "failed"][i % 3],
        hasFreeText: false,
      }))
    );
    mockApi({ "/api/admin/budget/raises": [200, raises(rows)] });
    render(<Budget />);
    await screen.findByRole("region", { name: "Påfyll" });
    openCard("Påfyll brukt per person");
    expect(await screen.findByText("4 eller flere påfyll: 2 personer")).toBeVisible();
  });

  it("offers the month's teams as filter options and shows no team chart", async () => {
    mockApi({
      "/api/admin/budget/raises": [
        200,
        raises([raise, { ...secondRaise, teamId: "team-b" }, { ...raise, id: "x", teamId: "" }]),
      ],
    });
    render(<Budget />);
    await screen.findByRole("region", { name: "Påfyll" });
    fireEvent.click(screen.getByRole("combobox", { name: "Team" }));
    expect(screen.getByRole("option", { name: "team-a" })).toBeInTheDocument();
    expect(screen.getByRole("option", { name: "team-b" })).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: /per team/ })).toBeNull();
  });

  it("shows form labels and keeps unknown benefit codes in the chart and table", async () => {
    mockApi({
      "/api/admin/budget/raises": [
        200,
        raises([
          raise,
          { ...secondRaise, expectedValue: "1_3_timer" },
          { ...secondRaise, id: "category-collision", expectedValue: "analyse_data" },
          {
            ...secondRaise,
            id: "unknown",
            expectedValue: "constructor",
          },
        ]),
      ],
    });
    render(<Budget />);
    const table = within(await screen.findByRole("region", { name: "Påfyll" }));
    const chart = within(screen.getByRole("region", { name: "Hvorfor folk fyller på" }));
    expect(chart.getByRole("button", { name: "Koding: 4" })).toBeVisible();
    for (const value of ["Spare tid", "1_3_timer", "analyse_data", "constructor"]) {
      expect(chart.getByRole("button", { name: `${value}: 1` })).toBeVisible();
      expect(table.getByRole("cell", { name: `Koding ${value} Team: team-a` })).toBeVisible();
    }
  });

  it("links the extra-budget card to the raises that make up its sum", async () => {
    const rows = ["applied", "expired", "failed"].map((status) => ({ ...raise, id: status, status }));
    mockApi({ "/api/admin/budget/raises": [200, raises(rows)] });
    render(<Budget />);
    const table = within(await screen.findByRole("region", { name: "Påfyll" }));
    expect(table.getAllByRole("row")).toHaveLength(4);
    fireEvent.click(screen.getByRole("link", { name: "Se aktive og utløpte påfyll" }));
    expect(within(screen.getByRole("region", { name: "Påfyll" })).getAllByRole("row")).toHaveLength(3);
    expect(screen.queryByRole("cell", { name: "Feilet" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("link", { name: "Se hvem som har fylt på" }));
    expect(screen.getByRole("cell", { name: "Feilet" })).toBeVisible();
  });

  it("applies every filter to the whole page while pressure follows only the month", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-12-05T12:00:00Z"));
    const match = { ...raise, status: "applied", flag: "", hasFreeText: false };
    const decoys = [
      { ...match, id: "status", status: "failed" },
      { ...match, id: "category", category: "testing" },
      { ...match, id: "benefit", expectedValue: "laere" },
      { ...match, id: "team", teamId: "annet-team" },
      { ...match, id: "login", githubLogin: "annen-bruker" },
    ];
    const fetchMock = vi.fn(async (url: string) => {
      const month = new URL(url, "http://localhost").searchParams.get("month");
      const rows =
        month === props.month
          ? [match, ...decoys]
          : [{ ...match, createdAt: "2026-11-02T23:30:00Z", amountUsd: 60, budgetSetUsd: 80 }];
      return Response.json({ ...raises(rows), month });
    });
    vi.stubGlobal("fetch", fetchMock);
    const { rerender } = render(<AdminBudget {...props} />);
    const region = (name: string) => within(screen.getByRole("region", { name }));
    const card = (name: string) => region(name).getByText(/^[0-9]+(?:\sUSD)?$/);
    const trend = region("Påfyll per dag");
    const limit = () => card("Har brukt opp budsjettet");
    await trend.findByRole("img", { name: /3\.12\.: 6/ });
    expect(screen.queryByText(/^Filtrert:/)).toBeNull();

    fireEvent.change(screen.getByLabelText("Status"), { target: { value: "applied" } });
    fireEvent.change(screen.getByLabelText("Kategori"), { target: { value: "koding" } });
    fireEvent.change(screen.getByLabelText("Forventet nytte"), { target: { value: "spare_tid" } });
    const teamBox = screen.getByRole("combobox", { name: "Team" });
    fireEvent.change(teamBox, { target: { value: "team-a" } });
    fireEvent.pointerUp(await screen.findByRole("option", { name: "team-a" }));
    fireEvent.change(screen.getByLabelText("GitHub-bruker"), { target: { value: "TESTBRUKER" } });

    await trend.findByRole("img", { name: /3\.12\.: 1/ });
    expect(card("Påfyll i måneden")).toHaveTextContent("1");
    expect(card("Personer med påfyll")).toHaveTextContent("1");
    expect(card("Ekstra budsjett")).toHaveTextContent("10 USD");
    expect(region("Hvorfor folk fyller på").getByRole("button", { name: "Koding: 1" })).toBeVisible();
    expect(region("Påfyll").getAllByRole("row")).toHaveLength(2);
    expect(limit()).toHaveTextContent("5");
    expect(screen.getByText(/^Filtrert:/)).toHaveTextContent(
      "Filtrert: Status: Aktiv · Kategori: Koding · Nytte: Spare tid · Team: team-a · GitHub-bruker: TESTBRUKER"
    );
    expect(replace).not.toHaveBeenCalled();

    fireEvent.change(screen.getByLabelText("Måned"), { target: { value: "2026-11" } });
    expect(replace).toHaveBeenCalledExactlyOnceWith("?month=2026-11", { scroll: false });
    rerender(
      <AdminBudget {...props} month="2026-11" pressure={{ ...props.pressure, asOf: "2026-11-30", atOrOver: 8 }} />
    );
    await trend.findByRole("img", { name: /2\.11\.: 0; 3\.11\.: 1/ });
    expect(card("Ekstra budsjett")).toHaveTextContent("60 USD");
    expect(limit()).toHaveTextContent("8");
    expect(fetchMock.mock.calls.filter(([url]) => url.includes("/raises?")).map(([url]) => url)).toEqual([
      "/api/admin/budget/raises?month=2026-12&page=1",
      "/api/admin/budget/raises?month=2026-11&page=1",
    ]);
    expect(fetchMock.mock.calls.filter(([url]) => url.includes("/users?"))).toEqual([
      ["/api/admin/budget/users?month=2026-12", { cache: "no-store" }],
      ["/api/admin/budget/users?month=2026-11", { cache: "no-store" }],
    ]);

    fireEvent.click(screen.getByRole("button", { name: "Nullstill" }));
    expect(screen.queryByText(/^Filtrert:/)).toBeNull();
  });

  it("filters the whole page when a bar in the distribution is chosen", async () => {
    const rows = [raise, { ...secondRaise, category: "testing", expectedValue: "laere", status: "applied" }];
    mockApi({ "/api/admin/budget/raises": [200, raises(rows)] });
    render(<Budget />);
    const chart = within(await screen.findByRole("region", { name: "Hvorfor folk fyller på" }));
    fireEvent.click(chart.getByRole("button", { name: "Testing: 1" }));
    expect(screen.getByLabelText("Kategori")).toHaveValue("testing");
    expect(screen.getByText(/^Filtrert:/)).toHaveTextContent("Filtrert: Kategori: Testing");
    expect(within(screen.getByRole("region", { name: "Påfyll i måneden" })).getByText("1")).toBeVisible();
    expect(chart.getByRole("button", { name: "Testing: 1" })).toHaveAttribute("aria-pressed", "true");
    expect(chart.getByRole("button", { name: "Koding: 1" })).toHaveAttribute("aria-pressed", "false");
    expect(chart.getByRole("button", { name: "Lære: 1" })).toBeVisible();
    expect(chart.queryByRole("button", { name: "Spare tid: 1" })).toBeNull();

    fireEvent.click(chart.getByRole("button", { name: "Koding: 1" }));
    expect(screen.getByLabelText("Kategori")).toHaveValue("koding");
    expect(chart.getByRole("button", { name: "Spare tid: 1" })).toBeVisible();
    fireEvent.click(chart.getByRole("button", { name: "Koding: 1" }));
    expect(screen.getByLabelText("Kategori")).toHaveValue("");

    fireEvent.click(chart.getByRole("button", { name: "Testing: 1" }));
    fireEvent.change(screen.getByLabelText("Status"), { target: { value: "failed" } });
    expect(screen.getByText("Ingen påfyll passer med valgene.")).toBeInTheDocument();
    fireEvent.click(chart.getByRole("button", { name: "Koding: 1" }));
    expect(screen.getByLabelText("Kategori")).toHaveValue("koding");
  });

  it("shows an error when copilot-api fails", async () => {
    mockApi({
      "/api/admin/budget/raises": [503, { error: "budget_writes_unavailable" }],
    });
    render(<Budget />);
    expect(await screen.findByRole("alert")).toHaveTextContent("Vi fikk ikke hentet påfyll.");
    expect(within(screen.getByRole("region", { name: "Påfyll i måneden" })).getByText("Ukjent")).toBeVisible();
  });

  it("shows nothing when the route answers 404 to a non-admin", async () => {
    mockApi({ "/api/admin/budget/raises": [404, { error: "not_found" }] });
    render(<Budget />);
    expect(await screen.findByRole("alert")).toHaveTextContent("Vi fikk ikke hentet påfyll.");
    expect(screen.queryByText("testbruker")).toBeNull();
    expect(screen.queryByRole("button", { name: /Last ned fritekst/ })).toBeNull();
  });

  it("asks before the free-text export and fetches nothing until confirmed", async () => {
    const fetchMock = mockApi({
      "/api/admin/budget/raises/": [200, { freeText: "=fritekst" }],
      "/api/admin/budget/raises": [200, raises([raise, { ...raise, id: "none", hasFreeText: false }])],
    });
    const blobs: Blob[] = [];
    Object.assign(URL, { createObjectURL: (b: Blob) => (blobs.push(b), "blob:x"), revokeObjectURL: () => {} });
    vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
    render(<Budget />);
    fireEvent.click(await screen.findByRole("button", { name: "Last ned fritekst for desember 2026 som CSV" }));
    const dialog = within(screen.getByRole("dialog"));
    expect(dialog.getByText(/logget som en egen lesing/)).toBeVisible();
    expect(dialog.getByText(/personopplysninger.*slett den/)).toBeVisible();
    expect(fetchMock.mock.calls.some(([u]) => String(u).includes("free-text"))).toBe(false);
    fireEvent.click(dialog.getByRole("button", { name: "Last ned" }));
    await waitFor(() => expect(blobs).toHaveLength(1));
    expect(fetchMock.mock.calls.filter(([u]) => String(u).includes("free-text"))).toHaveLength(1);
    expect(await blobs[0].text()).toContain(`"'=fritekst"`);
  });

  it("names each button by login and date and shows only one free text at a time", async () => {
    const f = mockApi({
      [firstTextUrl]: [200, { freeText: "Trenger mer til migrering" }],
      [secondTextUrl]: [200, { freeText: "Trenger mer til testing" }],
      "/api/admin/budget/raises": [200, raises([raise, secondRaise])],
    });
    render(<Budget />);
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
    });
    render(<Budget />);
    expect(await screen.findByRole("button", showText(raise))).toBeInTheDocument();
    expect(screen.getByRole("button", { name: `${showText(raise).name} (påfyll 2)` })).toBeInTheDocument();
  });

  it("ignores a free-text response from a previously opened raise", async () => {
    const first = Promise.withResolvers<Response>();
    mockApi({
      [firstTextUrl]: first.promise,
      [secondTextUrl]: [200, { freeText: "Ny tekst" }],
      "/api/admin/budget/raises": [200, raises([raise, secondRaise])],
    });
    render(<Budget />);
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
    });
    render(<Budget />);
    fireEvent.click(await screen.findByRole("button", showText(raise)));
    expect(await screen.findByText(/Teksten vises ikke/)).toBeInTheDocument();
    expect(screen.queryByText("hemmelig")).toBeNull();
  });

  it("filters by login at once, without asking the API again", async () => {
    const f = mockApi({
      "/api/admin/budget/raises": [200, raises([raise, { ...secondRaise, githubLogin: "kari-nav" }])],
    });
    render(<Budget />);
    const table = within(await screen.findByRole("region", { name: "Påfyll" }));
    const calls = f.mock.calls.length;
    fireEvent.change(screen.getByRole("textbox", { name: "GitHub-bruker" }), { target: { value: "kari" } });
    expect(table.getAllByRole("row")).toHaveLength(2);
    expect(table.getByRole("cell", { name: "kari-nav" })).toBeVisible();
    expect(f.mock.calls.length).toBe(calls);
  });
});
