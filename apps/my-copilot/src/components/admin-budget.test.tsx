import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { AdminBudget, recentMonths } from "./admin-budget";

// Fake numbers and logins only.
const raise = {
  id: "0b5c6f3e-1111-4222-8333-444455556666",
  createdAt: "2026-12-02T10:00:00Z",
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
const showText = (row: typeof raise) => ({
  name: `Vis fritekst for ${row.githubLogin}, ${new Intl.DateTimeFormat("nb-NO", {
    day: "numeric",
    month: "short",
    hour: "2-digit",
    minute: "2-digit",
  }).format(new Date(row.createdAt))}`,
});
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

describe("AdminBudget", () => {
  it("shows a loading state", () => {
    mockApi({ "/api/admin/budget/raises": "hang", "/api/admin/budget/users": "hang" });
    render(<AdminBudget />);
    expect(screen.getByRole("status")).toHaveTextContent("Laster påfyll");
  });

  it("shows key figures, the list with flags and the people", async () => {
    mockApi({ "/api/admin/budget/raises": [200, raises([raise])], "/api/admin/budget/users": [200, users] });
    render(<AdminBudget />);
    expect(await screen.findByText("42 USD")).toBeInTheDocument();
    expect(screen.getAllByText("testbruker")).toHaveLength(2);
    expect(screen.getAllByText("Feilet").length).toBeGreaterThan(0);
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
    await waitFor(() => expect(screen.getAllByText(/Vi får ikke hentet påfyllene nå/)).toHaveLength(2));
  });

  it("shows nothing when the route answers 404 to a non-admin", async () => {
    mockApi({ "/api/admin/budget/raises": [404, { error: "not_found" }], "/api/admin/budget/users": [404, {}] });
    render(<AdminBudget />);
    await waitFor(() => expect(screen.getAllByText(/Vi får ikke hentet påfyllene nå/)).toHaveLength(2));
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
    expect(await screen.findByText("Trenger mer til migrering")).toBeInTheDocument();
    expect(f).toHaveBeenCalledWith(firstTextUrl, { cache: "no-store" });

    fireEvent.click(screen.getByRole("button", showText(secondRaise)));
    expect(screen.queryByText("Trenger mer til migrering")).not.toBeInTheDocument();
    expect(await screen.findByText("Trenger mer til testing")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /^Skjul fritekst for / }));
    expect(screen.queryByText("Trenger mer til testing")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", showText(secondRaise)));
    expect(await screen.findByText("Trenger mer til testing")).toBeInTheDocument();
    expect(f.mock.calls.filter(([url]) => url === secondTextUrl)).toHaveLength(2);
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
