import { fireEvent, render, screen, waitFor } from "@testing-library/react";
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

function mockApi(routes: Record<string, [number, object] | "hang">) {
  const fetchMock = vi.fn(async (url: string) => {
    const key = Object.keys(routes).find((k) => url.startsWith(k));
    const r: [number, object] | "hang" = key ? routes[key] : [404, {}];
    if (r === "hang") return new Promise<Response>(() => {});
    return new Response(JSON.stringify(r[1]), { status: r[0] });
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

afterEach(() => vi.unstubAllGlobals());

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
    expect(screen.getByRole("button", { name: "Vis fritekst" })).toBeInTheDocument();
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

  it("shows the free text after a logged read", async () => {
    const f = mockApi({
      "/api/admin/budget/raises/": [200, { id: raise.id, freeText: "Trenger mer til migrering" }],
      "/api/admin/budget/raises": [200, raises([raise])],
      "/api/admin/budget/users": [200, users],
    });
    render(<AdminBudget />);
    fireEvent.click(await screen.findByRole("button", { name: "Vis fritekst" }));
    expect(await screen.findByText("Trenger mer til migrering")).toBeInTheDocument();
    expect(f).toHaveBeenCalledWith(`/api/admin/budget/raises/${raise.id}/free-text`, { cache: "no-store" });
  });

  it("never shows the free text when the audit row cannot be written", async () => {
    mockApi({
      "/api/admin/budget/raises/": [503, { error: "budget_writes_unavailable", freeText: "hemmelig" }],
      "/api/admin/budget/raises": [200, raises([raise])],
      "/api/admin/budget/users": [200, users],
    });
    render(<AdminBudget />);
    fireEvent.click(await screen.findByRole("button", { name: "Vis fritekst" }));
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
});

describe("recentMonths", () => {
  it("lists twelve months back across the year boundary", () => {
    const m = recentMonths(new Date(2026, 0, 15));
    expect(m[0]).toBe("2026-01");
    expect(m[1]).toBe("2025-12");
    expect(m).toHaveLength(12);
  });
});
