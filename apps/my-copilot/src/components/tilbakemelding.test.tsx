import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const usePathnameMock = vi.fn(() => "/retningslinjer");
vi.mock("next/navigation", () => ({
  usePathname: () => usePathnameMock(),
}));

import { BudgetTipCard } from "./budget-tip";
import {
  PageFeedbackShell,
  Tilbakemelding,
  TilbakemeldingAv,
  _resetTilbakemeldingMemoryForTest,
} from "./tilbakemelding";

beforeEach(() => {
  localStorage.clear();
  _resetTilbakemeldingMemoryForTest();
  usePathnameMock.mockReturnValue("/retningslinjer");
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("Tilbakemelding", () => {
  it("renders page prompt with accessible names, sends once, remembers in localStorage and shows Takk", async () => {
    const fetchMock = vi.fn().mockResolvedValue(Response.json({ ok: true }));
    vi.stubGlobal("fetch", fetchMock);

    const { unmount } = render(<Tilbakemelding page="/retningslinjer" />);

    expect(screen.getByRole("complementary", { name: "Tilbakemelding på siden" })).toBeInTheDocument();
    expect(screen.getByText("Var dette nyttig?")).toBeInTheDocument();
    const yes = screen.getByRole("button", { name: "Ja" });
    const no = screen.getByRole("button", { name: "Nei" });
    expect(yes).toHaveAccessibleDescription("Var dette nyttig?");
    expect(no).toHaveAccessibleDescription("Var dette nyttig?");

    fireEvent.click(yes);
    expect(screen.getByRole("status")).toHaveTextContent("Takk");
    expect(screen.queryByRole("button", { name: "Ja" })).not.toBeInTheDocument();
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/feedback",
      expect.objectContaining({
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ page: "/retningslinjer", item: "", useful: true }),
      })
    );

    // Simulates a full page reload: in-memory cache cleared, localStorage persists.
    unmount();
    _resetTilbakemeldingMemoryForTest();
    render(<Tilbakemelding page="/retningslinjer" />);
    expect(screen.getByRole("status")).toHaveTextContent("Takk");
    expect(screen.queryByRole("button", { name: "Ja" })).not.toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("uses tip wording and synchronizes duplicate instances so it never sends twice", async () => {
    const fetchMock = vi.fn().mockResolvedValue(Response.json({ ok: true }));
    vi.stubGlobal("fetch", fetchMock);

    render(
      <>
        <BudgetTipCard tip="opus" />
        <BudgetTipCard tip="opus" level="h3" />
      </>
    );

    const groups = screen.getAllByRole("group", { name: "Tilbakemelding på råd" });
    expect(groups).toHaveLength(2);
    expect(screen.getAllByText("Var dette relevant for deg?")).toHaveLength(2);

    const [firstNo] = screen.getAllByRole("button", { name: "Nei" });
    expect(firstNo).toHaveAccessibleDescription("Var dette relevant for deg?");
    fireEvent.click(firstNo);

    expect(screen.getAllByRole("status")).toHaveLength(2);
    expect(screen.queryByRole("button", { name: "Nei" })).not.toBeInTheDocument();
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/feedback",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({ page: "/min-side/budsjett", item: "opus", useful: false }),
      })
    );
  });
});

describe("PageFeedbackShell", () => {
  it("shows Tilbakemelding for content pages and can be switched off per page", () => {
    usePathnameMock.mockReturnValue("/nyheter/en-ny-artikkel");
    const { rerender } = render(
      <PageFeedbackShell>
        <main>Innhold</main>
      </PageFeedbackShell>
    );
    expect(screen.getByText("Var dette nyttig?")).toBeInTheDocument();

    rerender(
      <PageFeedbackShell>
        <main>
          <TilbakemeldingAv />
          Innhold uten tilbakemelding
        </main>
      </PageFeedbackShell>
    );
    expect(screen.queryByText("Var dette nyttig?")).not.toBeInTheDocument();
  });

  it("hides Tilbakemelding on admin routes", () => {
    usePathnameMock.mockReturnValue("/admin/kostnad");
    render(
      <PageFeedbackShell>
        <main>Admin</main>
      </PageFeedbackShell>
    );
    expect(screen.queryByText("Var dette nyttig?")).not.toBeInTheDocument();
  });
});
