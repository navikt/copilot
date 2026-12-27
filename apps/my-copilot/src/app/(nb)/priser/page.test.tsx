import { act, fireEvent, render, screen, within } from "@testing-library/react";
import type { ModelPrice } from "@/lib/model-pricing";
import PriserPage from "./page";
import { ModelPricingTables } from "./model-pricing-tables";

vi.mock("next/navigation", () => ({
  usePathname: () => "/priser",
}));
vi.mock("next/server", () => ({ connection: async () => {} }));
// A fixture row next to the real prices, so GitHub retiring a model does not break these tests.
vi.mock("@/lib/model-pricing", async (importOriginal) => {
  const original = await importOriginal<typeof import("@/lib/model-pricing")>();
  const promo: ModelPrice = {
    model: "Fixture Kampanje (Default)",
    provider: "Google",
    category: "Versatile",
    status: "GA",
    input: 0.75,
    cachedInput: 0.075,
    output: 3.75,
    promotionEndsOn: "2026-12-31",
  };
  return { ...original, MODEL_PRICING: [...original.MODEL_PRICING, promo] };
});

async function renderPriserPage() {
  await act(async () => {
    render(<PriserPage />);
  });
}

function pristabell(): HTMLTableElement {
  return screen.getByRole("table") as HTMLTableElement;
}

function radFor(navn: string) {
  return within(pristabell()).getByText(navn).closest("tr")!;
}

describe("prissiden", () => {
  it("beholder kampanjeprisen når nettleserens klokke passerer midnatt i Oslo", async () => {
    vi.setSystemTime(new Date("2026-12-31T22:59:59Z"));
    try {
      await renderPriserPage();
      const row = within(radFor("Fixture Kampanje (Default)"));
      expect(row.getByText("Kampanjepris t.o.m. 31. desember 2026")).toBeInTheDocument();

      vi.setSystemTime(new Date("2026-12-31T23:00:00Z"));
      const sort = screen.getByRole("button", { name: /Sorter etter Input/ });
      fireEvent.click(sort);

      expect(sort.closest("th")).toHaveAttribute("aria-sort", "ascending");
      expect(row.getByText("Kampanjepris t.o.m. 31. desember 2026")).toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it("viser bare modeller Nav har aktivert uten status- eller nav-pilot-kolonner", async () => {
    await renderPriserPage();

    expect(radFor("GPT-6 Sol (Default, ≤ 272K)")).toBeInTheDocument();
    expect(radFor("Fixture Kampanje (Default)")).toBeInTheDocument();
    expect(within(pristabell()).queryByText("GPT-5.4 (Default, ≤ 272K)")).toBeNull();
    expect(within(pristabell()).queryByRole("columnheader", { name: "Nav-status" })).toBeNull();
    expect(within(pristabell()).queryByRole("columnheader", { name: "nav-pilot" })).toBeNull();
    expect(screen.queryByRole("heading", { name: "nav-pilots modellvalg" })).toBeNull();
    expect(screen.queryByText("Aktivert i Nav")).toBeNull();
    expect(screen.queryByText("Ikke aktivert i Nav")).toBeNull();
  });

  it("beholder filtrering og sortering for modellene som vises", async () => {
    await renderPriserPage();

    fireEvent.click(screen.getByText("Kategori: Alle"));
    const versatileToggle = screen.getByRole("checkbox", { name: "Versatile" });
    fireEvent.click(versatileToggle);

    expect(within(pristabell()).queryByText("Claude Sonnet 5.5 (Default)")).toBeNull();
    expect(radFor("GPT-6 Sol (Default, ≤ 272K)")).toBeInTheDocument();

    fireEvent.click(versatileToggle);
    expect(radFor("Claude Sonnet 5.5 (Default)")).toBeInTheDocument();

    const cacheWriteSort = screen.getByRole("button", { name: /Sorter etter Cache write/ });
    fireEvent.click(cacheWriteSort);
    expect(cacheWriteSort).toHaveAccessibleName("Sorter etter Cache write, stigende");
    expect(screen.getByRole("columnheader", { name: "Cache write" })).toHaveAttribute("aria-sort", "ascending");
    fireEvent.click(cacheWriteSort);
    expect(screen.getByRole("columnheader", { name: "Cache write" })).toHaveAttribute("aria-sort", "descending");
  });

  it("filtrerer på prisintervall og søk", async () => {
    await renderPriserPage();

    fireEvent.change(screen.getByRole("spinbutton", { name: "Cache write min" }), {
      target: { value: "0.2" },
    });

    expect(radFor("GPT-6.1 Terra (Default, ≤ 272K)")).toBeInTheDocument();
    expect(within(pristabell()).queryByText("GPT-6 Luna (Default, ≤ 272K)")).toBeNull();
    expect(within(pristabell()).queryByText("GPT-5.3-Codex (Default)")).toBeNull();

    fireEvent.change(screen.getByRole("spinbutton", { name: "Cache write min" }), {
      target: { value: "" },
    });
    fireEvent.change(screen.getByRole("searchbox", { name: "Filtrer modeller" }), {
      target: { value: "Fixture Kamp" },
    });
    expect(radFor("Fixture Kampanje (Default)")).toBeInTheDocument();
    expect(within(pristabell()).queryByText("GPT-6.1 Terra (Default, ≤ 272K)")).toBeNull();

    fireEvent.change(screen.getByRole("searchbox", { name: "Filtrer modeller" }), {
      target: { value: "" },
    });
    expect(radFor("GPT-6.1 Terra (Default, ≤ 272K)")).toBeInTheDocument();
  });

  it("viser kampanjepris og cache write for synlige modeller", () => {
    const fixtures: ModelPrice[] = [
      {
        model: "Fixture Promo (Default)",
        provider: "Google",
        category: "Lightweight",
        status: "GA",
        input: 0.25,
        cachedInput: 0.025,
        output: 1.5,
        promotionEndsOn: "2026-12-31",
        note: "Fixture Promo is available at promotional pricing through December 31, 2026.",
      },
      {
        model: "Fixture Cache (Default, ≤ 272K)",
        provider: "OpenAI",
        category: "Powerful",
        status: "GA",
        input: 2,
        cachedInput: 0.2,
        cacheWrite: 2.5,
        output: 12,
      },
      {
        model: "Fixture Cache (Long context, 272K)",
        provider: "OpenAI",
        category: "Powerful",
        status: "GA",
        input: 4,
        cachedInput: 0.4,
        cacheWrite: 5,
        output: 24,
      },
      {
        model: "Fixture No Cache Write (Default)",
        provider: "OpenAI",
        category: "Powerful",
        status: "GA",
        input: 1.75,
        cachedInput: 0.175,
        output: 14,
      },
    ];

    render(<ModelPricingTables models={fixtures} asOfDate="2026-12-02" />);

    const promotion = screen.getByText("Kampanjepris t.o.m. 31. desember 2026");
    expect(promotion.closest("td")).toHaveAccessibleName(
      "Fixture Promo (Default) Kampanjepris t.o.m. 31. desember 2026"
    );
    expect(promotion).not.toHaveAttribute("title");
    expect(promotion).not.toHaveAttribute("aria-label");
    expect(promotion).not.toHaveAttribute("aria-describedby");
    expect(promotion).toHaveAccessibleDescription("");
    expect(document.body.textContent).not.toContain("promotional pricing");
    expect(within(radFor("Fixture Cache (Default, ≤ 272K)")).getByText("$2.50")).toBeInTheDocument();
    expect(within(radFor("Fixture Cache (Long context, 272K)")).getByText("$5.00")).toBeInTheDocument();
    expect(within(radFor("Fixture No Cache Write (Default)")).getByText("—")).toBeInTheDocument();
  });

  it("bytter til ordinær pris dagen etter utløpt kampanje når den er oppgitt, og merker modeller uten", () => {
    const fixtures: ModelPrice[] = [
      {
        model: "Fixture Regular (Default)",
        provider: "Google",
        category: "Powerful",
        status: "GA",
        input: 2,
        cachedInput: 0.1,
        output: 10,
        // "until December 1, 2026. Starting December 1, 2026, pricing is ..." ends on November 30.
        promotionEndsOn: "2026-11-30",
        regularPrice: { input: 4, cachedInput: 0.2, output: 20 },
      },
      {
        model: "Fixture Unknown (Default)",
        provider: "Google",
        category: "Versatile",
        status: "GA",
        input: 2,
        cachedInput: 0.1,
        output: 10,
        promotionEndsOn: "2026-11-30",
      },
    ];

    const { rerender } = render(<ModelPricingTables models={fixtures} asOfDate="2026-11-30" />);

    const regularBefore = radFor("Fixture Regular (Default)");
    expect(within(regularBefore).getByText("Kampanjepris t.o.m. 30. november 2026")).toBeInTheDocument();
    expect(within(regularBefore).getByText("$2.00")).toBeInTheDocument();
    expect(within(regularBefore).getByText("$10.00")).toBeInTheDocument();

    rerender(<ModelPricingTables models={fixtures} asOfDate="2026-12-01" />);

    const regularAfter = radFor("Fixture Regular (Default)");
    expect(within(regularAfter).queryByText(/Kampanje/)).toBeNull();
    expect(within(regularAfter).getByText("$4.00")).toBeInTheDocument();
    expect(within(regularAfter).getByText("$0.20")).toBeInTheDocument();
    expect(within(regularAfter).getByText("$20.00")).toBeInTheDocument();

    const unknownAfter = radFor("Fixture Unknown (Default)");
    expect(within(unknownAfter).getByText("Kampanje utløpt, ordinær pris ikke oppgitt")).toBeInTheDocument();
    expect(within(unknownAfter).getByText("$2.00")).toBeInTheDocument();
    expect(within(unknownAfter).getByText("$10.00")).toBeInTheDocument();
  });
});
