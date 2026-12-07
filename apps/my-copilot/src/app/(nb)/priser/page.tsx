import type { Metadata } from "next";
import { Box, VStack, Heading, BodyShort, Link } from "@navikt/ds-react";
import { PRICING_SOURCE_URL, PRICING_LAST_UPDATED } from "@/lib/model-pricing";
import { InsightPage } from "@/components/insight-page";
import { CurrentModelPricingTables } from "./current-model-pricing-tables";
import styles from "@/components/admin/admin-responsive.module.css";

export const metadata: Metadata = {
  title: "Modellpriser — Token-priser for GitHub Copilot",
  description:
    "Oppdatert pristabell for modellene Nav har aktivert i GitHub Copilot. Pris per million tokens for input, cached input og output.",
  openGraph: {
    title: "Modellpriser — Token-priser for GitHub Copilot",
    description:
      "Oppdatert pristabell for modellene Nav har aktivert i GitHub Copilot. Se hva de koster per million tokens.",
    type: "website",
  },
  twitter: {
    card: "summary_large_image",
    title: "Modellpriser — Token-priser for GitHub Copilot",
    description: "Se hva ulike modeller koster per million tokens i GitHub Copilot.",
  },
};

export default function PriserPage() {
  return (
    <InsightPage
      className={styles.layout}
      title="Modellpriser"
      description="Pris per million tokens for modellene Nav har aktivert i GitHub Copilot. 1 AI Credit = $0.01."
      source={
        <>
          Kilde:{" "}
          <Link href={PRICING_SOURCE_URL} target="_blank" rel="noopener noreferrer">
            GitHub Copilot Models and Pricing
          </Link>
          {" · "}Sist oppdatert: {PRICING_LAST_UPDATED}
        </>
      }
    >
      <VStack gap={{ xs: "space-24", md: "space-32" }}>
        <CurrentModelPricingTables />

        {/* Context section */}
        <Box
          padding={{ xs: "space-16", md: "space-20" }}
          borderRadius="12"
          borderWidth="1"
          borderColor="neutral-subtle"
          background="neutral-soft"
        >
          <VStack gap="space-12">
            <Heading size="xsmall" level="2">
              Hva betyr dette i praksis?
            </Heading>
            <BodyShort
              as="ul"
              size="small"
              textColor="subtle"
              style={{ display: "grid", gap: "var(--ax-space-8)", paddingInlineStart: "var(--ax-space-20)" }}
            >
              <li>
                <strong>Nav Business-kvote:</strong> 1 900 credits/bruker/mnd ($19), poolet på org-nivå
              </li>
              <li>
                <strong>Cached tokens koster 90 % mindre</strong>, så fokuserte sesjoner utnytter caching bedre
              </li>
              <li>
                <strong>Auto-modus</strong> velger modell etter oppgave og gir innebygd rabatt
              </li>
              <li>
                <strong>Code completions</strong> (ghost text) er gratis og teller ikke mot kvoten
              </li>
              <li>
                Rader merket <strong>Long context</strong> er ikke egne modeller, men en høyere sats som slår inn når
                konteksten passerer terskelen i navnet
              </li>
              <li>
                <strong>Kampanjepris</strong> betyr at prisen i tabellen gjelder til og med datoen i merket. Dagen etter
                går tabellen over til ordinær pris dersom GitHub oppgir den i fotnoten; ellers merkes modellen med at
                kampanjen er utløpt og at ordinær pris ikke er oppgitt.
              </li>
              <li>Opus er 67 % dyrere enn Sonnet. Bruk Opus kun for komplekse arkitekturbeslutninger</li>
            </BodyShort>
          </VStack>
        </Box>
      </VStack>
    </InsightPage>
  );
}
