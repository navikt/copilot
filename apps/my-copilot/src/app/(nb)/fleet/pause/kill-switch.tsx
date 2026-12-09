"use client";

import { Alert, BodyLong, BodyShort, Heading, TextField, Textarea, VStack } from "@navikt/ds-react";
import type { KillSwitch } from "@/lib/fleet-control";
import { actorName } from "@/lib/fleet-names";
import { ActionError, ConfirmForm, useFleetPost, type FieldErrors } from "../fleet-ui";
import { date } from "../fleet-status";

const reasonField = (formId: string, errors: FieldErrors = {}) => (
  <Textarea
    label="Begrunnelse"
    description="Vises i historikken."
    name="reason"
    form={formId}
    maxLength={500}
    error={errors.reason}
  />
);

const TEAM = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;

const validateReason = (data: FormData): FieldErrors =>
  String(data.get("reason") ?? "").trim() ? {} : { reason: "Skriv en begrunnelse." };

const validateTeam = (data: FormData): FieldErrors => {
  const team = String(data.get("namespace") ?? "");
  const problem = !team.trim()
    ? "Skriv navnet på Nais-teamet, for eksempel aura."
    : TEAM.test(team)
      ? undefined
      : "Teamnavnet kan bare ha små bokstaver, tall og bindestrek, og må starte og slutte med en bokstav eller et tall.";
  return { ...validateReason(data), namespace: problem };
};

const label = (team: string) => (team ? `team ${team}` : "alle team");

function Release({ s }: { s: KillSwitch }) {
  const release = useFleetPost("release", true, true);
  const team = s.metadata.namespace ?? "";
  const ci = s.metadata.name === "ci";
  return (
    <Alert variant="warning">
      <VStack gap="space-12" align="start">
        <Heading level="2" size="small">
          {ci ? "Deploy fra Git er pauset" : `Pauset for ${label(team)}`}
        </Heading>
        <BodyShort>{s.status.reason}</BodyShort>
        <BodyShort size="small">
          Satt {s.status.setBy && `av ${actorName(s.status.setBy)} `}
          {s.status.setAt && date(s.status.setAt)}
        </BodyShort>
        <ConfirmForm
          onSubmit={release.onSubmit}
          heading={ci ? "Fortsette deploy fra Git?" : `Fortsette agentøktene for ${label(team)}?`}
          question={
            ci
              ? "Dette avslutter bare denne pausen. Andre pauser gjelder fortsatt. Endringer som ble avvist, kommer ikke av seg selv: teamet må kjøre deployen på nytt."
              : "Dette avslutter bare denne pausen. Andre pauser gjelder fortsatt. Agentøkter som ble stoppet, starter ikke av seg selv."
          }
          confirm="Fortsett…"
          confirmModal="Fortsett"
          variant="secondary"
          busy={release.busy}
          fields={reasonField}
          validate={validateReason}
        >
          <input type="hidden" name="namespace" value={team} />
          {ci && <input type="hidden" name="scope" value="ci" />}
          <ActionError error={release.error} />
        </ConfirmForm>
      </VStack>
    </Alert>
  );
}

function Engage({ team }: { team: boolean }) {
  const engage = useFleetPost("engage", true, true);
  return (
    <VStack gap="space-8">
      <Heading level="2" size="medium">
        {team ? "Pause ett team" : "Pause alle agentøkter"}
      </Heading>
      <BodyLong>
        {team
          ? "Pauser agentøktene til ett team. De andre teamene merker ingenting."
          : "Pauser agentøktene til alle team. Bruk dette når du er i tvil, og undersøk etterpå."}
      </BodyLong>
      <ConfirmForm
        onSubmit={engage.onSubmit}
        heading={team ? "Pause for agentøktene til teamet?" : "Pause alle agentøkter?"}
        question="Nye agentøkter får nei, og køen tømmes. Kjøringer som pågår, stoppes og startes ikke på nytt. Bare team copilot kan fortsette etter en pause."
        confirm={team ? "Pause teamet…" : "Pause alle agentøkter…"}
        confirmModal="Pause"
        busy={engage.busy}
        validate={team ? validateTeam : validateReason}
        fields={(formId, errors) => (
          <>
            {team && (
              <TextField
                label="Team"
                description="Navnet på Nais-teamet, for eksempel aura."
                name="namespace"
                form={formId}
                error={errors.namespace}
              />
            )}
            {reasonField(formId, errors)}
          </>
        )}
      >
        {!team && <input type="hidden" name="namespace" value="" />}
        <ActionError error={engage.error} />
      </ConfirmForm>
    </VStack>
  );
}

/** Stops Git deploys through fleet-ci; jobs keep running. */
function EngageCI() {
  const engage = useFleetPost("engage", true, true);
  return (
    <VStack gap="space-8">
      <Heading level="2" size="medium">
        Pause deploy fra Git
      </Heading>
      <BodyLong>Stopper alle endringer som kommer fra Git gjennom fleet-ci. Agentøktene går som vanlig.</BodyLong>
      <ConfirmForm
        onSubmit={engage.onSubmit}
        heading="Pause deploy fra Git?"
        question="Alle deployer fra Git får nei, også forhåndsvisningen i pull requests. Ingenting som allerede er deployet, endres. Bare team copilot kan oppheve pausen."
        confirm="Pause deploy fra Git…"
        confirmModal="Pause"
        busy={engage.busy}
        validate={validateReason}
        fields={reasonField}
      >
        <input type="hidden" name="namespace" value="" />
        <input type="hidden" name="scope" value="ci" />
        <ActionError error={engage.error} />
      </ConfirmForm>
    </VStack>
  );
}

/** Active switches first, each with its own release; engage stays available, since engage is idempotent. */
export function KillSwitches({ items }: { items: KillSwitch[] }) {
  const global = items.some((s) => s.metadata.name === "global");
  const ci = items.some((s) => s.metadata.name === "ci");
  return (
    <VStack gap="space-32">
      {items.length > 0 && (
        <VStack gap="space-12">
          {items.map((s) => (
            <Release key={`${s.metadata.name}/${s.metadata.namespace ?? ""}`} s={s} />
          ))}
        </VStack>
      )}
      {!global && <Engage team={false} />}
      <Engage team />
      {!ci && <EngageCI />}
    </VStack>
  );
}
