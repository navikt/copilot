import { describe, it, expect } from "vitest";
import { MODEL_PRICING } from "./model-pricing";
import type { ModelPrice } from "./model-pricing";
import { resolveModelPrice, resolveModelPricing } from "./model-pricing-helpers";

describe("promotionEndsOn og regularPrice", () => {
  // Utledet fra dataene, ikke fra modellnavn: GitHub fjerner modeller jevnlig,
  // og en test som navngir rader brekker den daglige prissynken hver gang.
  const throughDate = (note?: string) => {
    const starting = note?.match(/Starting (\w+ \d{1,2}, \d{4})/i);
    if (starting) {
      const start = new Date(`${starting[1]} UTC`);
      start.setUTCDate(start.getUTCDate() - 1);
      return start.toISOString().slice(0, 10);
    }
    const match = note?.match(/(?:through|until) (\w+ \d{1,2}, \d{4})/i);
    if (!match) return undefined;
    const date = new Date(`${match[1]} UTC`);
    return date.toISOString().slice(0, 10);
  };

  const hasStartingPrice = (note?: string) => Boolean(note && /Starting \w+ \d{1,2}, \d{4}, pricing is /i.test(note));

  it("har rader å sjekke", () => {
    expect(MODEL_PRICING.length).toBeGreaterThan(0);
  });

  it("merker nøyaktig radene med kampanjefotnote hos GitHub, med sluttdatoen fra fotnoten", () => {
    for (const m of MODEL_PRICING) {
      expect(m.promotionEndsOn, m.model).toBe(throughDate(m.note));
    }
  });

  it("parser ordinær pris for nøyaktig de radene der fotnoten oppgir 'Starting <dato>, pricing is ...'", () => {
    for (const m of MODEL_PRICING) {
      if (hasStartingPrice(m.note)) {
        expect(m.regularPrice, m.model).toBeDefined();
        expect(m.regularPrice!.input, m.model).toBeGreaterThan(0);
        expect(m.regularPrice!.output, m.model).toBeGreaterThan(0);
      } else {
        expect(m.regularPrice, m.model).toBeUndefined();
      }
    }
  });

  it("leser sluttdatoen fra fotnoteteksten", () => {
    expect(throughDate("promotional pricing through December 31, 2026.")).toBe("2026-12-31");
    expect(throughDate("Through december 31, 2026.")).toBe("2026-12-31");
    expect(throughDate("no end date here")).toBeUndefined();
  });
});

describe("resolveModelPrice", () => {
  const withRegular: ModelPrice = {
    model: "Test Model A (Default)",
    provider: "Google",
    category: "Powerful",
    status: "GA",
    input: 2,
    cachedInput: 0.1,
    output: 10,
    promotionEndsOn: "2026-12-01",
    regularPrice: {
      input: 4,
      cachedInput: 0.2,
      output: 20,
    },
  };

  const withoutRegular: ModelPrice = {
    model: "Test Model B (Default)",
    provider: "Google",
    category: "Powerful",
    status: "GA",
    input: 2,
    cachedInput: 0.1,
    output: 10,
    promotionEndsOn: "2026-12-01",
  };

  const permanent: ModelPrice = {
    model: "Test Model C (Default)",
    provider: "Google",
    category: "Versatile",
    status: "GA",
    input: 1.5,
    cachedInput: 0.075,
    output: 7.5,
  };

  it("bruker kampanjepris til og med promotionEndsOn", () => {
    const onEndDay = resolveModelPrice(withRegular, "2026-12-01");
    expect(onEndDay.promotionState).toBe("active");
    expect(onEndDay.input).toBe(2);
    expect(onEndDay.cachedInput).toBe(0.1);
    expect(onEndDay.output).toBe(10);
  });

  it("bytter til ordinær pris dagen etter promotionEndsOn når den er oppgitt", () => {
    const dayAfter = resolveModelPrice(withRegular, "2026-12-02");
    expect(dayAfter.promotionState).toBe("expired-regular");
    expect(dayAfter.input).toBe(4);
    expect(dayAfter.cachedInput).toBe(0.2);
    expect(dayAfter.output).toBe(20);
  });

  it("beholder oppgitt pris og markerer utløpt uten ordinær pris når regularPrice mangler", () => {
    const dayAfter = resolveModelPrice(withoutRegular, "2026-12-02");
    expect(dayAfter.promotionState).toBe("expired-unknown");
    expect(dayAfter.input).toBe(2);
    expect(dayAfter.cachedInput).toBe(0.1);
    expect(dayAfter.output).toBe(10);
  });

  it("lar modeller uten kampanje være uendret", () => {
    const resolved = resolveModelPrice(permanent, "2026-12-02");
    expect(resolved.promotionState).toBe("none");
    expect(resolved.input).toBe(1.5);
    expect(resolved.output).toBe(7.5);
  });

  it("viser aldri en kampanje som aktiv etter sluttdatoen i katalogen", () => {
    const farFuture = resolveModelPricing(MODEL_PRICING, "2099-01-01");
    expect(farFuture.filter((m) => m.promotionState === "active")).toEqual([]);
    for (const m of farFuture) {
      if (m.promotionEndsOn && m.regularPrice) {
        expect(m.promotionState, m.model).toBe("expired-regular");
        expect(m.input, m.model).toBe(m.regularPrice.input);
        expect(m.output, m.model).toBe(m.regularPrice.output);
      } else if (m.promotionEndsOn) {
        expect(m.promotionState, m.model).toBe("expired-unknown");
      }
    }
  });
});
