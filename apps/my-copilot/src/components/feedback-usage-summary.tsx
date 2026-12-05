import { BodyShort } from "@navikt/ds-react";
import type { FeedbackUsageSummary } from "@/lib/feedback-details";
import { FAMILY_LABELS } from "@/lib/model-family";

export function FeedbackUsageSummaryView({ summary }: { summary: FeedbackUsageSummary }) {
  return (
    <div>
      <BodyShort size="small">
        Modeller i bruksrapporten for de siste 30 dagene:{" "}
        {summary.models.map((model) => FAMILY_LABELS[model]).join(", ")}
      </BodyShort>
      <BodyShort size="small">
        Andel bruk av dyre modeller (Claude Opus og Claude Fable): {summary.expensiveShare} %
      </BodyShort>
      <BodyShort size="small">Gjennomførte påfyll denne måneden: {summary.raisesThisMonth}</BodyShort>
    </div>
  );
}
