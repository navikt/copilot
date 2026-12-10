import { BodyShort, Link, VStack } from "@navikt/ds-react";
import { InfoCard, InfoCardContent, InfoCardHeader, InfoCardTitle } from "@navikt/ds-react/InfoCard";
import { Tilbakemelding } from "@/components/tilbakemelding";
import type { BudgetTip } from "@/lib/budget-coaching";

const tips = {
  "more-activity": {
    message: "Forbruket steg i en periode der du også brukte Copilot mer.",
    action: <Link href="/abonnement#daglig-forbruk">Se forbruket per dag</Link>,
  },
  opus: {
    message: "Opus er modellen du brukte mest.",
    action: "Prøv GPT-6.2 Sol eller standardmodellen i Navs agentpakke neste gang du gjør en rutineoppgave.",
  },
  "ask-mode": {
    message: "Når du bare trenger et svar, kan du prøve spørremodus.",
    action: "Velg Ask når Copilot ikke skal endre filer.",
  },
  "near-limit": {
    message: "Du har brukt minst 80 prosent av budsjettet før halve måneden er gått.",
    action: <Link href="#budsjettforbruk">Se brukt og gjenstående beløp</Link>,
  },
};

export function BudgetTipCard({ tip, level = "h2" }: { tip: BudgetTip; level?: "h2" | "h3" }) {
  const { message, action } = tips[tip.category];
  return (
    <InfoCard data-color="info">
      <InfoCardHeader>
        <InfoCardTitle as={level}>Råd om Copilot-bruken din</InfoCardTitle>
      </InfoCardHeader>
      <InfoCardContent>
        <VStack gap="space-12">
          <div>
            <BodyShort>{message}</BodyShort>
            <BodyShort>{action}</BodyShort>
          </div>
          <Tilbakemelding page="/min-side/budsjett" item={tip.category} usageSummary={tip.usageSummary} />
        </VStack>
      </InfoCardContent>
    </InfoCard>
  );
}
