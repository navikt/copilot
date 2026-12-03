import type { CostForecast, CostForecastModel } from "@/lib/types";

export const headlineForecast = (data: CostForecast) =>
  data.models.find((m) => m.model === (data.headline_model ?? "trend"));

export const forecastMethodLabel: Record<CostForecastModel["model"], string> = {
  trend: "trend",
  per_user: "per bruker, med grenser",
};

export const christmasForecastNote = "Anslaget er usikkert i julen.";
