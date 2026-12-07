"use client";

import { Alert, BodyLong, BodyShort, Heading, TextField, Textarea, VStack } from "@navikt/ds-react";
import type { KillSwitch } from "@/lib/fleet-control";
import { ActionError, ConfirmForm, useFleetPost } from "../fleet-ui";
import { date } from "../fleet-status";

const reasonField = (formId: string) => (
  <Textarea
    label="Begrunnelse"
    description="Vises i historikken."
    name="reason"
    form={formId}
    maxLength={500}
    required
  />
);

const label = (scope: string) => (scope === "global" ? "alle team" : `team ${scope.slice("team:".length)}`);

function Release({ s }: { s: KillSwitch }) {
  const release = useFleetPost("release", true, true);
  const team = s.scope === "global" ? "" : s.scope.slice("team:".length);
  return (
    <Alert variant="warning">
      <VStack gap="space-12" align="start">
        <Heading level="2" size="small">
          Stoppet for {label(s.scope)}
        </Heading>
        <BodyShort>{s.reason}</BodyShort>
        <BodyShort size="small">
          Satt av {s.setBy} {date(s.setAt)}
        </BodyShort>
        <ConfirmForm
          onSubmit={release.onSubmit}
          heading={`Slå av stoppen for ${label(s.scope)}?`}
          question="Dette opphever bare denne stoppen. Andre stopp gjelder fortsatt. Jobber som ble stoppet, starter ikke av seg selv."
          confirm="Slå av stoppen…"
          confirmModal="Slå av stoppen"
          variant="secondary"
          busy={release.busy}
          fields={reasonField}
        >
          <input type="hidden" name="namespace" value={team} />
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
        {team ? "Stopp ett team" : "Stopp alle jobber"}
      </Heading>
      <BodyLong>
        {team
          ? "Stopper jobbene til ett team. De andre teamene merker ingenting."
          : "Stopper jobbene til alle team. Bruk dette når du er i tvil, og undersøk etterpå."}
      </BodyLong>
      <ConfirmForm
        onSubmit={engage.onSubmit}
        heading={team ? "Stoppe jobbene til teamet?" : "Stoppe alle jobber?"}
        question="Nye jobber får nei, køen tømmes, og jobber som kjører, stoppes innen ett minutt. Bare operatørgruppen kan slå stoppen av."
        confirm={team ? "Stopp teamet…" : "Stopp alle jobber…"}
        confirmModal="Stopp"
        busy={engage.busy}
        fields={(formId) => (
          <>
            {team && (
              <TextField
                label="Team"
                name="namespace"
                form={formId}
                required
                pattern="[a-z0-9]([a-z0-9\\-]{0,61}[a-z0-9])?"
              />
            )}
            {reasonField(formId)}
          </>
        )}
      >
        {!team && <input type="hidden" name="namespace" value="" />}
        <ActionError error={engage.error} />
      </ConfirmForm>
    </VStack>
  );
}

/** Active switches first, each with its own release; engage stays available, since engage is idempotent. */
export function KillSwitches({ items }: { items: KillSwitch[] }) {
  const global = items.some((s) => s.scope === "global");
  return (
    <VStack gap="space-32">
      {items.length > 0 && (
        <VStack gap="space-12">
          {items.map((s) => (
            <Release key={s.scope} s={s} />
          ))}
        </VStack>
      )}
      {!global && <Engage team={false} />}
      <Engage team />
    </VStack>
  );
}
