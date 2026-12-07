import type { Metadata } from "next";
import { getAllCustomizations } from "@/lib/customizations";
import { loadGoldenSummary } from "@/lib/golden-summary-file";
import { getNewsItems } from "@/lib/news";
import { NAV_PILOT_DEFAULT_MODEL, NAV_PILOT_MODEL_CHOICES } from "@/lib/model-policy";
import { CurrentModelPricingTables } from "../priser/current-model-pricing-tables";
import { ModellerContent } from "./modeller-content";

export const metadata: Metadata = {
  title: "Modellvalg: hvilke modeller agentene bruker og hvorfor",
  description:
    "Hvilken modell hver agent og prompt i Nav bruker, hvorfor, hva målingene viser og hva modellene koster.",
};

/** Who uses each primary model: the frontmatter pins from the manifest, plus @nav-pilot's pack default. */
function usersOf(model: string): string[] {
  const pinned = getAllCustomizations()
    .filter((item) => (item.type === "agent" || item.type === "prompt") && item.model?.[0] === model)
    .map((item) => (item.type === "agent" ? `@${item.name.replace(/-agent$/, "")}` : item.name));
  return model === NAV_PILOT_DEFAULT_MODEL ? ["@nav-pilot", ...pinned] : pinned;
}

// Read per request: the build only compiles, and the image copies the summary in (see Dockerfile).
export default function ModellerPage() {
  const claimed = new Set(NAV_PILOT_MODEL_CHOICES.flatMap((c) => c.users ?? []));
  const users = Object.fromEntries(
    NAV_PILOT_MODEL_CHOICES.map((c) => [
      c.purpose,
      usersOf(c.primary).filter((u) => (c.users ? c.users.includes(u) : !claimed.has(u))),
    ])
  );
  const selected = [...new Set(NAV_PILOT_MODEL_CHOICES.flatMap((c) => [c.primary, ...c.fallbacks]))];
  return (
    <ModellerContent
      summary={loadGoldenSummary()}
      users={users}
      analyses={getNewsItems().filter((item) => item.tags.includes("modellanalyse"))}
      pricingTable={<CurrentModelPricingTables only={selected} />}
    />
  );
}
