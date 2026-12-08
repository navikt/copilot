import type { Metadata } from "next";
import { notFound } from "next/navigation";
import NextLink from "next/link";
import { BodyLong, BodyShort, Box, Heading, HStack, VStack } from "@navikt/ds-react";
import { fleetApi, fleetLoad, requireFleet } from "@/lib/fleet-control";
import { FleetFrame, fleetRobots } from "../frame";
import { FleetProblemAlert, KortFortalt, StatusTag, linkClass } from "../fleet-ui";
import { bindingState, isExpired, person } from "../app-tilgang-state";
import { ENV_LABEL } from "../fleet-status";
import { ProfileQueue } from "../profile-queue";

const TITLE = "App-tilgang til godkjenning";
const DESCRIPTION = "Apper som er nye i Fleet, og agentprofiler, som venter på team copilot. Bare for team copilot.";

export const metadata: Metadata = { title: `${TITLE} – Fleet`, robots: fleetRobots };

/** Team copilot's queue. fleet-control decides access from the groups claim, like /fleet/runtime; others get 404. */
export default async function BindingQueuePage() {
  requireFleet();
  const [result, profiles] = await Promise.all([
    fleetLoad(() => fleetApi.bindingQueue()),
    fleetLoad(() => fleetApi.operatorQueue()),
  ]);
  if ("problem" in result && result.problem === "forbidden") notFound();
  if ("problem" in result)
    return (
      <FleetFrame title={TITLE} description={DESCRIPTION}>
        <FleetProblemAlert problem={result.problem} />
      </FleetFrame>
    );
  // An expired version has no approval page left.
  const items = result.data.items.filter((b) => b.status.pending && !isExpired(b));
  return (
    <FleetFrame title={TITLE} description={DESCRIPTION}>
      <KortFortalt>
        <BodyLong>
          Når et team gir App-tilgang til en app eller klient-ID som er ny i Fleet, godkjenner team copilot etter
          teamet. Den som sendte inn eller godkjente for teamet, kan ikke godkjenne for team copilot.
        </BodyLong>
        <BodyLong>
          {items.length === 0
            ? "Ingen App-tilgang venter på team copilot."
            : `${items.length === 1 ? "Én App-tilgang venter" : `${items.length} App-tilganger venter`} på team copilot.`}
        </BodyLong>
      </KortFortalt>
      {items.length > 0 && (
        <VStack as="ul" gap="space-12" aria-label="Venter på team copilot">
          {items.map((b) => {
            const p = b.status.pending!;
            return (
              <Box
                as="li"
                key={`${b.metadata.namespace}/${b.metadata.name}`}
                padding="space-16"
                borderWidth="1"
                borderColor="neutral-subtle"
                borderRadius="12"
              >
                <VStack gap="space-4">
                  <HStack gap="space-8" align="center" wrap>
                    <Heading level="2" size="xsmall">
                      <NextLink
                        className={linkClass}
                        href={`/fleet/app-tilgang/${b.metadata.namespace}/${b.metadata.name}`}
                      >
                        {b.metadata.namespace}/{b.metadata.name}
                      </NextLink>
                    </Heading>
                    <StatusTag s={bindingState(b)} />
                  </HStack>
                  <BodyShort size="small">
                    Versjon {p.generation}, sendt inn av {person(p.submittedBy)}. Agentprofil: {p.spec?.profileRef.name}
                  </BodyShort>
                  <BodyShort size="small">
                    Apper:{" "}
                    {(b.status.pendingWorkloads ?? [])
                      .map((w) => `${w.app} (${ENV_LABEL[w.cluster] ?? w.cluster})`)
                      .join(", ")}
                  </BodyShort>
                </VStack>
              </Box>
            );
          })}
        </VStack>
      )}
      <ProfileQueue result={profiles} />
    </FleetFrame>
  );
}
