import { BodyShort } from "@navikt/ds-react";
import type { FeedbackUsageSummary } from "@/lib/feedback-details";
import { FAMILY_LABELS } from "@/lib/model-family";
import { EXPENSIVE_MODELS } from "@/lib/model-policy";

export function FeedbackUsageSummaryView({ summary, preview }: { summary: FeedbackUsageSummary; preview?: boolean }) {
  return (
    <div>
      <BodyShort size="small">
        Modeller i bruksrapporten for de siste 30 dagene:{" "}
        {summary.models.map((model) => FAMILY_LABELS[model]).join(", ")}
      </BodyShort>
      <BodyShort size="small">Andel bruk av dyre modeller: {summary.expensiveShare} %</BodyShort>
      {preview && EXPENSIVE_MODELS.length > 0 && (
        <BodyShort size="small">Modeller som regnes som dyre: {EXPENSIVE_MODELS.join(", ")}</BodyShort>
      )}
      <BodyShort size="small">Gjennomførte påfyll denne måneden: {summary.raisesThisMonth}</BodyShort>
    </div>
  );
}
