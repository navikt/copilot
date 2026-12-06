import { BodyLong, BodyShort, Box, ReadMore, VStack } from "@navikt/ds-react";
import { Suspense, type ReactNode } from "react";
import { formatDate } from "@/lib/format";
import { LinkableHeading } from "@/components/linkable-heading";
import { PageHero } from "@/components/page-hero";
import { TilbakemeldingAv } from "@/components/tilbakemelding";

// One layout for the pages under /innsikt, /priser and /reisen: hero, intro, «Sist oppdatert», a single column of
// sections and a «Kilde og metode» footer. Keep each section to at most four MetricCards and one chart.

export function InsightSection({ id, title, children }: { id: string; title: string; children: ReactNode }) {
  return (
    // Named regions are deliberate: each section is a landmark screen readers can jump to.
    <section aria-labelledby={id} className="min-w-0">
      <VStack gap="space-16" className="min-w-0">
        <LinkableHeading id={id} size="medium" level="2">
          {title}
        </LinkableHeading>
        {children}
      </VStack>
    </section>
  );
}

async function UpdatedDate({ date }: { date: () => Promise<string | null | undefined> }) {
  const value = await date().catch(() => null);
  return value ? formatDate(value) : "kunne ikke hentes";
}

export function InsightPage({
  title,
  description,
  label,
  actions,
  intro,
  updated,
  hourly = false,
  source,
  collapseSource = false,
  width = "wide",
  className,
  printHeader,
  feedback = true,
  children,
}: {
  title: string;
  description: string;
  /** Passed to PageHero. */
  label?: string;
  /** Passed to PageHero, e.g. a print button. */
  actions?: ReactNode;
  intro?: ReactNode;
  /** Resolves to the date the numbers are from (ISO date or timestamp). Shown as «Sist oppdatert: 3. oktober 2026.» Leave out on pages without data. */
  updated?: () => Promise<string | null | undefined>;
  /** Adds «Tallene hentes på nytt hver time.» */
  hourly?: boolean;
  /** Data view or endpoint and time window, or where the text comes from. */
  source?: ReactNode;
  collapseSource?: boolean;
  /** «prose» narrows the content column for long reading text; the hero keeps its width. */
  width?: "prose" | "wide";
  /** Classes on <main>, e.g. a print shell. */
  className?: string;
  /** Shown in print instead of the hero. Pass null if the print header is rendered in the content. */
  printHeader?: ReactNode;
  /** Set to false to hide the shared page-level Tilbakemelding widget. */
  feedback?: boolean;
  children: ReactNode;
}) {
  const hero = <PageHero label={label} title={title} description={description} actions={actions} />;
  return (
    <main id="hovedinnhold" tabIndex={-1} className={className}>
      {feedback === false && <TilbakemeldingAv />}
      {printHeader !== undefined ? (
        <>
          <div className="print-hidden">{hero}</div>
          {printHeader}
        </>
      ) : (
        hero
      )}
      <div className={width === "prose" ? "max-w-3xl mx-auto" : "max-w-7xl mx-auto"}>
        <Box
          paddingBlock={{ xs: "space-16", sm: "space-20", md: "space-24" }}
          paddingInline={{ xs: "space-16", sm: "space-20", md: "space-32", lg: "space-40" }}
        >
          <VStack gap="space-40">
            {(intro || updated) && (
              <VStack gap="space-8">
                {intro && <BodyLong>{intro}</BodyLong>}
                {updated && (
                  <BodyShort size="small" textColor="subtle">
                    Sist oppdatert:{" "}
                    <Suspense fallback="henter …">
                      <UpdatedDate date={updated} />
                    </Suspense>
                    .{hourly && " Tallene hentes på nytt hver time."}
                  </BodyShort>
                )}
              </VStack>
            )}
            {children}
            {source && (
              <InsightSection id="kilde-og-metode" title="Kilde og metode">
                {collapseSource ? (
                  <ReadMore header="Mer om kilde og metode" variant="moderate">
                    {source}
                  </ReadMore>
                ) : (
                  <BodyLong as="div">{source}</BodyLong>
                )}
              </InsightSection>
            )}
          </VStack>
        </Box>
      </div>
    </main>
  );
}
