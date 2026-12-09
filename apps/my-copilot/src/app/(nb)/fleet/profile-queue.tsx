"use client";

import NextLink from "next/link";
import { BodyShort, Box, Heading, VStack } from "@navikt/ds-react";
import type { AgentProfile, FleetProblem } from "@/lib/fleet-control";
import { refKey } from "@/lib/fleet-names";
import { FleetProblemAlert, linkClass } from "./fleet-ui";
import { principalInfo } from "./agent";
import { person } from "./app-tilgang-state";

const HEADING = "Agentprofiler som venter på team copilot";

/** Profiles waiting for team copilot (#3787). fleet-control answers 403 to everyone outside the operator group: no section then. */
export function ProfileQueue({ result }: { result: { data: { items: AgentProfile[] } } | { problem: FleetProblem } }) {
  if ("problem" in result) {
    if (result.problem === "forbidden") return null;
    return (
      <VStack gap="space-8">
        <Heading level="2" size="small">
          {HEADING}
        </Heading>
        <FleetProblemAlert problem={result.problem} />
      </VStack>
    );
  }
  const items = result.data.items.filter((p) => p.status.pending);
  return (
    <VStack gap="space-12">
      <Heading level="2" size="small">
        {HEADING}
      </Heading>
      {items.length === 0 ? (
        <BodyShort>Ingen agentprofiler venter på team copilot.</BodyShort>
      ) : (
        <VStack as="ul" gap="space-12" aria-label={HEADING}>
          {items.map((p) => {
            const pending = p.status.pending!;
            return (
              <Box
                as="li"
                key={refKey(p.metadata)}
                padding="space-16"
                borderWidth="1"
                borderColor="neutral-subtle"
                borderRadius="12"
              >
                <VStack gap="space-4">
                  <Heading level="3" size="xsmall">
                    <NextLink className={linkClass} href={`/fleet/agenter/${refKey(p.metadata)}`}>
                      {p.metadata.name}
                    </NextLink>
                  </Heading>
                  <BodyShort size="small">
                    Team: {p.metadata.namespace}. {principalInfo((pending.spec ?? p.spec).principal).label}. Versjon{" "}
                    {pending.generation}, sendt inn av {person(pending.submittedBy)}.
                  </BodyShort>
                </VStack>
              </Box>
            );
          })}
        </VStack>
      )}
    </VStack>
  );
}
