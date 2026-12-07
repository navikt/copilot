"use client";

import { BodyShort, Box, Heading, HStack, TextField, VStack } from "@navikt/ds-react";
import type { RuntimeBinding } from "@/lib/fleet-control";
import { actorName, isName } from "@/lib/fleet-names";
import { ActionError, ConfirmForm, StatusTag, useFleetPost, type FieldErrors } from "../fleet-ui";
import { date, type TagVariant } from "../fleet-status";

const PHASE: Record<string, { label: string; variant: TagVariant }> = {
  proposed: { label: "Venter på godkjenning", variant: "warning" },
  approved: { label: "Aktiv", variant: "success" },
  revoked: { label: "Tilgang fjernet", variant: "neutral" },
};

const phase = (p: string) => PHASE[p] ?? { label: p, variant: "neutral" as TagVariant };

const TEAMS_HELP = "Skriv 1 til 50 teamnavn med små bokstaver, tall og bindestrek.";

export const validatePropose = (data: FormData): FieldErrors => {
  const id = String(data.get("clientID") ?? "").trim();
  const teams = String(data.get("teams") ?? "")
    .split(/[\s,]+/)
    .filter(Boolean);
  return {
    ...(!isName(id) && { clientID: "Skriv klient-ID-en med små bokstaver, tall og bindestrek, for eksempel en UUID." }),
    ...((teams.length === 0 || teams.length > 50 || !teams.every(isName)) && { teams: TEAMS_HELP }),
  };
};

function Approve({ b }: { b: RuntimeBinding }) {
  const post = useFleetPost("bindingApprove", true, true);
  return (
    <ConfirmForm
      onSubmit={post.onSubmit}
      heading="Godkjenne tilgangen?"
      question={`Runtime-appen ${b.spec.clientID} kan da hente agentjobbene til ${b.spec.teams.join(", ")}.`}
      confirm="Godkjenn"
      variant="secondary"
      busy={post.busy}
    >
      <input type="hidden" name="clientID" value={b.metadata.name} />
      <input type="hidden" name="generation" value={b.metadata.generation} />
      <ActionError error={post.error} />
    </ConfirmForm>
  );
}

function Revoke({ b }: { b: RuntimeBinding }) {
  const post = useFleetPost("bindingRevoke", true, true);
  return (
    <ConfirmForm
      onSubmit={post.onSubmit}
      heading="Fjerne tilgangen?"
      question="Runtime-appen får ikke nye agentjobber fra disse teamene. Vil du gi tilgang igjen, må du foreslå den på nytt."
      confirm="Fjern tilgang…"
      confirmModal="Fjern tilgang"
      busy={post.busy}
    >
      <input type="hidden" name="clientID" value={b.metadata.name} />
      <ActionError error={post.error} />
    </ConfirmForm>
  );
}

function Binding({ b, me }: { b: RuntimeBinding; me?: string }) {
  const s = b.status;
  // Fail closed: without whoami we cannot tell the proposer apart, so no button.
  const own = me === undefined || s.proposedBy.name === me;
  return (
    <Box as="li" padding="space-16" borderWidth="1" borderColor="neutral-subtle" borderRadius="12">
      <VStack gap="space-8">
        <HStack gap="space-8" align="center" wrap>
          <Heading level="3" size="xsmall" className="[overflow-wrap:anywhere]">
            {b.spec.clientID}
          </Heading>
          <StatusTag s={phase(s.phase)} />
        </HStack>
        <BodyShort>Team: {b.spec.teams.join(", ")}</BodyShort>
        <BodyShort size="small">
          Foreslått av {actorName(s.proposedBy)}
          {b.metadata.creationTimestamp && ` ${date(b.metadata.creationTimestamp)}`}
        </BodyShort>
        {s.decidedBy && (
          <BodyShort size="small">
            {s.phase === "revoked" ? "Tilgang fjernet" : "Godkjent"} av {actorName(s.decidedBy)}
            {s.decidedAt && ` ${date(s.decidedAt)}`}
          </BodyShort>
        )}
        {s.phase === "proposed" &&
          (own ? (
            <BodyShort size="small">
              {me === undefined
                ? "Vi kunne ikke sjekke hvem du er. Last inn siden på nytt for å godkjenne."
                : "Du foreslo denne. En annen i operatørgruppen må godkjenne den."}
            </BodyShort>
          ) : (
            <Approve b={b} />
          ))}
        {s.phase !== "revoked" && <Revoke b={b} />}
      </VStack>
    </Box>
  );
}

function Propose() {
  const post = useFleetPost("bindingPropose", true);
  return (
    <VStack gap="space-8">
      <Heading level="2" size="medium">
        Foreslå tilgang
      </Heading>
      <BodyShort>En annen i operatørgruppen må godkjenne forslaget før det gjelder.</BodyShort>
      <ConfirmForm
        onSubmit={post.onSubmit}
        heading="Foreslå tilgang"
        question="Forslaget gjelder ikke før en annen i operatørgruppen har godkjent det."
        confirm="Foreslå tilgang…"
        confirmModal="Foreslå"
        variant="secondary"
        busy={post.busy}
        validate={validatePropose}
        fields={(formId, errors) => (
          <>
            <TextField
              label="Klient-ID"
              description="Entra-klient-ID-en til runtime-appen. Den må stå i FLEET_RUNTIME_CLIENT_IDS."
              name="clientID"
              form={formId}
              autoComplete="off"
              error={errors.clientID ?? post.error?.fields?.clientID}
            />
            <TextField
              label="Team"
              description="Nais-teamene runtime-appen kan hente agentjobber fra, skilt med komma."
              name="teams"
              form={formId}
              autoComplete="off"
              error={errors.teams ?? post.error?.fields?.teams}
            />
          </>
        )}
      >
        <ActionError error={post.error} />
      </ConfirmForm>
    </VStack>
  );
}

export function RuntimeBindings({ items, me }: { items: RuntimeBinding[]; me?: string }) {
  return (
    <VStack gap="space-32">
      <VStack gap="space-12">
        <Heading level="2" size="medium">
          Tilganger
        </Heading>
        {items.length === 0 ? (
          <BodyShort>Ingen runtime-apper har tilgang ennå.</BodyShort>
        ) : (
          <VStack as="ul" gap="space-12">
            {items.map((b) => (
              <Binding key={b.metadata.name} b={b} me={me} />
            ))}
          </VStack>
        )}
      </VStack>
      <Propose />
    </VStack>
  );
}
