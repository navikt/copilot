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
  it("renders page prompt with accessible names, sends once, remembers in localStorage and shows Takk only after 2xx", async () => {
    let resolveFetch!: (res: Response) => void;
    const fetchMock = vi.fn().mockReturnValue(
      new Promise<Response>((resolve) => {
        resolveFetch = resolve;
      })
    );
    vi.stubGlobal("fetch", fetchMock);

    const { unmount } = render(<Tilbakemelding page="/retningslinjer" />);

    expect(screen.getByRole("complementary", { name: "Tilbakemelding på siden" })).toBeInTheDocument();
    expect(screen.getByText("Var dette nyttig?")).toBeInTheDocument();
    const yes = screen.getByRole("button", { name: "Ja" });
    const no = screen.getByRole("button", { name: "Nei" });
    expect(yes).toHaveAccessibleDescription("Var dette nyttig?");
    expect(no).toHaveAccessibleDescription("Var dette nyttig?");

    fireEvent.click(yes);
    expect(fetchMock).not.toHaveBeenCalled();
    expect(screen.getByRole("textbox", { name: "Vil du si mer? (valgfritt)" })).toHaveAccessibleDescription(
      "Ikke skriv personopplysninger eller saksopplysninger. Maks 1 000 tegn."
    );
    fireEvent.click(screen.getByRole("button", { name: "Send tilbakemelding" }));
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    expect(localStorage.length).toBe(0);

    resolveFetch(Response.json({ ok: true }));
    expect(await screen.findByRole("status")).toHaveTextContent("Takk");
    expect(screen.queryByRole("button", { name: "Ja" })).not.toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledTimes(1);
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
        <BudgetTipCard tip={{ category: "opus" }} />
        <BudgetTipCard tip={{ category: "opus" }} level="h3" />
      </>
    );

    const groups = screen.getAllByRole("group", { name: "Tilbakemelding på råd" });
    expect(groups).toHaveLength(2);
    expect(screen.getAllByText("Var dette relevant for deg?")).toHaveLength(2);

    const [firstNo, secondNo] = screen.getAllByRole("button", { name: "Nei" });
    expect(firstNo).toHaveAccessibleDescription("Var dette relevant for deg?");
    fireEvent.click(firstNo);
    fireEvent.click(secondNo);
    const [firstSend, secondSend] = screen.getAllByRole("button", { name: "Send tilbakemelding" });
    fireEvent.click(firstSend);
    fireEvent.click(secondSend);

    await waitFor(() => expect(screen.getAllByRole("status")).toHaveLength(2));
    expect(screen.queryByRole("button", { name: "Nei" })).not.toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/feedback",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({ page: "/min-side/budsjett", item: "opus", useful: false }),
      })
    );
  });

  it("does not mark answered on 429, shows a message, and allows retry", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(Response.json({ error: "rate_limited" }, { status: 429 }))
      .mockResolvedValueOnce(Response.json({ ok: true }));
    vi.stubGlobal("fetch", fetchMock);

    render(<Tilbakemelding page="/retningslinjer" />);
    fireEvent.click(screen.getByRole("button", { name: "Ja" }));
    fireEvent.click(screen.getByRole("button", { name: "Send tilbakemelding" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(/prøv igjen/i);
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    expect(localStorage.length).toBe(0);

    fireEvent.click(screen.getByRole("button", { name: "Send tilbakemelding" }));
    expect(await screen.findByRole("status")).toHaveTextContent("Takk");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it("does not mark answered on network error and allows retry", async () => {
    const fetchMock = vi
      .fn()
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce(Response.json({ ok: true }));
    vi.stubGlobal("fetch", fetchMock);

    render(<Tilbakemelding page="/retningslinjer" />);
    fireEvent.click(screen.getByRole("button", { name: "Nei" }));
    fireEvent.click(screen.getByRole("button", { name: "Send tilbakemelding" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(/prøv igjen/i);
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    expect(localStorage.length).toBe(0);

    fireEvent.click(screen.getByRole("button", { name: "Send tilbakemelding" }));
    expect(await screen.findByRole("status")).toHaveTextContent("Takk");
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it.each([false, true])("sends the previewed usage summary only with consent (%s)", async (shareUsage) => {
    const fetchMock = vi.fn().mockResolvedValue(Response.json({ ok: true }));
    vi.stubGlobal("fetch", fetchMock);
    const usageSummary = { models: ["claude_opus"] as const, expensiveShare: 70, raisesThisMonth: 2 };
    render(
      <BudgetTipCard tip={{ category: "opus", usageSummary: { ...usageSummary, models: [...usageSummary.models] } }} />
    );
    fireEvent.click(screen.getByRole("button", { name: "Ja" }));
    expect(screen.getByText(/siste 30 dagene: Claude Opus/)).toBeVisible();
    expect(screen.getByText("Andel bruk av dyre modeller: 70 %")).toBeVisible();
    expect(screen.getByText(/Modeller som regnes som dyre:.*GPT-6\.2 Astra.*Claude Opus/)).toBeVisible();
    expect(screen.getByText("Gjennomførte påfyll denne måneden: 2")).toBeVisible();
    const checkbox = screen.getByRole("checkbox", { name: "Del dette sammendraget av bruken min" });
    expect(checkbox).not.toBeChecked();
    if (shareUsage) fireEvent.click(checkbox);
    const text = screen.getByRole("textbox");
    fireEvent.change(text, { target: { value: "👍".repeat(1001) } });
    fireEvent.click(screen.getByRole("button", { name: "Send tilbakemelding" }));
    expect(await screen.findByRole("status")).toHaveTextContent("Takk");
    expect(JSON.parse(fetchMock.mock.calls[0][1].body)).toEqual({
      page: "/min-side/budsjett",
      item: "opus",
      useful: true,
      freeText: "👍".repeat(1000),
      ...(shareUsage ? { shareUsage, usageSummary } : {}),
    });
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
