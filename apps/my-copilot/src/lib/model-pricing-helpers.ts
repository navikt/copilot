import type { ModelPrice } from "./model-pricing";

const osloDateFormatter = new Intl.DateTimeFormat("en-CA", {
  timeZone: "Europe/Oslo",
  year: "numeric",
  month: "2-digit",
  day: "2-digit",
});

export function getOsloDate(now: Date = new Date()): string {
  return osloDateFormatter.format(now);
}

export type PromotionState = "none" | "active" | "expired-regular" | "expired-unknown";

export interface ResolvedModelPrice extends ModelPrice {
  promotionState: PromotionState;
}

/**
 * Effective price for a model on `asOfDate` (ISO YYYY-MM-DD, Oslo time).
 *
 * Promotions run through `promotionEndsOn` inclusive, so the day after:
 * - if GitHub's footnote stated `regularPrice`, switch to it;
 * - otherwise keep the listed price and mark the promotion expired without a stated regular price.
 */
export function resolveModelPrice(model: ModelPrice, asOfDate: string = getOsloDate()): ResolvedModelPrice {
  if (!model.promotionEndsOn) {
    return { ...model, promotionState: "none" };
  }

  if (model.promotionEndsOn >= asOfDate) {
    return { ...model, promotionState: "active" };
  }

  if (model.regularPrice) {
    return {
      ...model,
      input: model.regularPrice.input,
      cachedInput: model.regularPrice.cachedInput,
      cacheWrite: model.regularPrice.cacheWrite,
      output: model.regularPrice.output,
      promotionState: "expired-regular",
    };
  }

  return { ...model, promotionState: "expired-unknown" };
}

export function resolveModelPricing(
  models: readonly ModelPrice[],
  asOfDate: string = getOsloDate()
): ResolvedModelPrice[] {
  return models.map((model) => resolveModelPrice(model, asOfDate));
}
