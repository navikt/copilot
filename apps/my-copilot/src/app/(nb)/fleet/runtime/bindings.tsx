"use client";

import { BodyShort, Box, Heading, HStack, TextField, VStack } from "@navikt/ds-react";
import type { RuntimeBinding } from "@/lib/fleet-control";
import { runtimeBindingPhase } from "@/lib/fleet/conditions";
import { actorName, isName } from "@/lib/fleet-names";
import { ActionError, ConfirmForm, StatusTag, useFleetPost, type FieldErrors } from "../fleet-ui";
import { date, type TagVariant } from "../fleet-status";

const PHASE: Record<string, { label: string; variant: TagVariant }> = {
  proposed: { label: "Venter på team copilot", variant: "warning" },
  approved: { label: "Aktiv", variant: "success" },
  revoked: { label: "Tilgang fjernet", variant: "neutral" },
};

const phase = (p: string) => PHASE[p] ?? { label: "Ukjent status", variant: "neutral" as TagVariant };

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
      heading="Godkjenne Runtime-tilgangen?"
      question={`Runtime-appen ${b.spec.clientID} kan da hente agentjobbene til ${b.spec.teams.join(", ")}.`}
      confirm="Godkjenn Runtime-tilgang"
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
      heading="Fjerne Runtime-tilgangen?"
      question="Runtime-appen får ikke nye agentjobber fra disse teamene. Vil du gi Runtime-tilgang igjen, må du foreslå den på nytt."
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
  const state = runtimeBindingPhase(b);
  // Fail closed: without whoami we cannot tell the proposer apart, so no button.
  const own = me === undefined || !!s.proposedBy.self;
  return (
    <Box as="li" padding="space-16" borderWidth="1" borderColor="neutral-subtle" borderRadius="12">
      <VStack gap="space-8">
        <HStack gap="space-8" align="center" wrap>
          <Heading level="3" size="xsmall" className="[overflow-wrap:anywhere]">
            {b.spec.clientID}
          </Heading>
          <StatusTag s={phase(state)} />
        </HStack>
        <BodyShort>Team: {b.spec.teams.join(", ")}</BodyShort>
        <BodyShort size="small">
          Foreslått av {actorName(s.proposedBy)}
          {b.metadata.creationTimestamp && ` ${date(b.metadata.creationTimestamp)}`}
        </BodyShort>
        {s.decidedBy && (state === "approved" || state === "revoked") && (
          <BodyShort size="small">
            {state === "revoked" ? "Tilgang fjernet" : "Godkjent"} av {actorName(s.decidedBy)}
            {s.decidedAt && ` ${date(s.decidedAt)}`}
          </BodyShort>
        )}
        {state === "proposed" &&
          (own ? (
            <BodyShort size="small">
              {me === undefined
                ? "Vi kunne ikke sjekke hvem du er. Last inn siden på nytt for å godkjenne."
                : "Du foreslo denne. En annen på team copilot må godkjenne den."}
            </BodyShort>
          ) : (
            <Approve b={b} />
          ))}
        {state !== "revoked" && <Revoke b={b} />}
      </VStack>
    </Box>
  );
}

function Propose() {
  const post = useFleetPost("bindingPropose", true);
  return (
    <VStack gap="space-8">
      <Heading level="2" size="medium">
        Foreslå Runtime-tilgang
      </Heading>
      <BodyShort>En annen på team copilot må godkjenne forslaget før det gjelder.</BodyShort>
      <ConfirmForm
        onSubmit={post.onSubmit}
        heading="Foreslå Runtime-tilgang"
        question="Forslaget gjelder ikke før en annen på team copilot har godkjent det."
        confirm="Foreslå Runtime-tilgang…"
        confirmModal="Foreslå"
        variant="secondary"
        busy={post.busy}
        validate={validatePropose}
        fields={(formId, errors) => (
          <>
            <TextField
              label="Klient-ID"
              description="Entra-klient-ID-en til runtime-appen. Fleet må kjenne den fra før."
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
          Runtime-tilganger
        </Heading>
        {items.length === 0 ? (
          <BodyShort>Ingen runtime-apper har Runtime-tilgang ennå.</BodyShort>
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
