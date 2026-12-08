"use client";

import NextLink from "next/link";
import { useState } from "react";
import {
  Alert,
  BodyLong,
  BodyShort,
  Box,
  Button,
  Checkbox,
  CheckboxGroup,
  Heading,
  HStack,
  Select,
  Table,
  TextField,
  VStack,
} from "@navikt/ds-react";
import type { AuditEvent, BoundWorkload, TeamApp, WorkloadBinding, WorkloadRef } from "@/lib/fleet-control";
import {
  ActionError,
  ConfirmForm,
  FleetTable,
  Historikk,
  StatusTag,
  linkClass,
  useFleetPost,
  type FieldErrors,
} from "./fleet-ui";
import { date, ENV_LABEL, type TagVariant } from "./fleet-status";
import { LinkButton } from "./nav";

type Person = { name: string; displayName?: string } | undefined;

/** A person by name only: a NAV ident is never shown. */
export const person = (a: Person) => a?.displayName || "en person";

const cond = (b: WorkloadBinding, type: string) => b.status.conditions?.find((c) => c.type === type);

export const isExpired = (b: WorkloadBinding, now = Date.now()) =>
  !!b.status.pending?.expiresAt && Date.parse(b.status.pending.expiresAt) <= now;

/** The status tag and the next step for each state; an unknown state says to reload, never guesses. */
export function bindingState(
  b: WorkloadBinding,
  now = Date.now()
): { label: string; variant: TagVariant; next: string } {
  const team = b.metadata.namespace;
  const p = b.status.pending;
  const profile = (p?.spec ?? b.spec).profileRef.name;
  if (p && !isExpired(b, now)) {
    switch (cond(b, "PendingApproval")?.reason) {
      case "AwaitingTeamApproval":
        return {
          label: `Venter på ${team}`,
          variant: "warning",
          next: `En annen på ${team} enn den som sendte inn, godkjenner versjon ${p.generation}.`,
        };
      case "AwaitingOperatorApproval":
        return {
          label: "Venter på team copilot",
          variant: "warning",
          next: `${team} har godkjent. Team copilot godkjenner versjon ${p.generation}, fordi minst én app eller klient-ID er ny i Fleet.`,
        };
      case "AwaitingPublish":
        return { label: "Venter", variant: "info", next: `Versjon ${p.generation} tas i bruk straks.` };
    }
  }
  const published = !!b.status.publishedGeneration && cond(b, "Revoked")?.status !== "True";
  if (p && !published && isExpired(b, now))
    return {
      label: "Utløpt",
      variant: "neutral",
      next: `Versjon ${p.generation} er utløpt. Velg «Endre» og send inn App-tilgangen på nytt.`,
    };
  if (cond(b, "Revoked")?.status === "True")
    return {
      label: "Tilgang fjernet",
      variant: "neutral",
      next: `Velg «Endre» og send inn på nytt. En annen på ${team} og team copilot må godkjenne igjen.`,
    };
  if (published && cond(b, "Ready")?.status === "True")
    return {
      label: "I bruk",
      variant: "success",
      next: `Appene kan bestille agentjobber med agentprofilen ${profile}.`,
    };
  if (published && cond(b, "Ready")?.reason === "AgentProfileNotReady")
    return {
      label: "Agentprofilen er ikke klar",
      variant: "warning",
      next: `Få agentprofilen ${profile} godkjent før appene kan bestille agentjobber.`,
    };
  return { label: "Ukjent status", variant: "neutral", next: "Last inn siden på nytt." };
}

const workloadLabel = (w: WorkloadRef) => `${w.app} (${ENV_LABEL[w.cluster] ?? w.cluster})`;

/** The team's bindings; on the profile page only those for that profile. */
export function BindingList({
  bindings,
  team,
  profile,
}: {
  bindings: WorkloadBinding[];
  team: string;
  profile?: string;
}) {
  const shown = profile
    ? bindings.filter((b) => (b.status.pending?.spec ?? b.spec).profileRef.name === profile)
    : bindings;
  return (
    <VStack gap="space-12" id="app-tilgang">
      <HStack justify="space-between" align="end" gap="space-8">
        <Heading level="2" size="medium">
          App-tilgang
        </Heading>
        <LinkButton href={`/fleet/app-tilgang/${team}/ny${profile ? `?profil=${profile}` : ""}`}>
          Ny App-tilgang
        </LinkButton>
      </HStack>
      {shown.length === 0 ? (
        <BodyShort>
          {profile
            ? "Ingen apper har App-tilgang med denne agentprofilen."
            : `Ingen apper i ${team} har App-tilgang ennå.`}
        </BodyShort>
      ) : (
        <VStack as="ul" gap="space-12">
          {shown.map((b) => {
            const s = bindingState(b);
            const spec = b.status.pending?.spec ?? b.spec;
            return (
              <Box
                as="li"
                key={b.metadata.name}
                padding="space-16"
                borderWidth="1"
                borderColor="neutral-subtle"
                borderRadius="12"
              >
                <VStack gap="space-4">
                  <HStack gap="space-8" align="center" wrap>
                    <NextLink className={linkClass} href={`/fleet/app-tilgang/${team}/${b.metadata.name}`}>
                      <strong>{b.metadata.name}</strong>
                    </NextLink>
                    <StatusTag s={s} />
                  </HStack>
                  <BodyShort size="small">Agentprofil: {spec.profileRef.name}</BodyShort>
                  <BodyShort size="small">Apper: {spec.workloads.map(workloadLabel).join(", ")}</BodyShort>
                </VStack>
              </Box>
            );
          })}
        </VStack>
      )}
    </VStack>
  );
}

function Workloads({ label, items }: { label: string; items: BoundWorkload[] }) {
  return (
    <FleetTable aria-label={label}>
      <Table.Header>
        <Table.Row>
          <Table.HeaderCell scope="col">App</Table.HeaderCell>
          <Table.HeaderCell scope="col">Miljø</Table.HeaderCell>
          <Table.HeaderCell scope="col">Klient-ID</Table.HeaderCell>
        </Table.Row>
      </Table.Header>
      <Table.Body>
        {items.map((w) => (
          <Table.Row key={`${w.cluster}/${w.app}`}>
            <Table.DataCell>{w.app}</Table.DataCell>
            <Table.DataCell>{ENV_LABEL[w.cluster] ?? w.cluster}</Table.DataCell>
            <Table.DataCell className="[overflow-wrap:anywhere]">
              <code>{w.clientID}</code>
            </Table.DataCell>
          </Table.Row>
        ))}
      </Table.Body>
    </FleetTable>
  );
}

function Approve({ b, operator }: { b: WorkloadBinding; operator?: boolean }) {
  const post = useFleetPost(operator ? "wbOperatorApprove" : "wbApprove");
  const p = b.status.pending!;
  const who = operator ? "team copilot" : b.metadata.namespace;
  return (
    <ConfirmForm
      onSubmit={post.onSubmit}
      heading={`Godkjenne versjon ${p.generation} av App-tilgangen ${b.metadata.name}?`}
      question={`Du godkjenner for ${who} at appene over kan bestille agentjobber med agentprofilen ${p.spec?.profileRef.name}.`}
      confirm={`Godkjenn for ${who}`}
      variant="secondary"
      busy={post.busy}
    >
      <input type="hidden" name="namespace" value={b.metadata.namespace} />
      <input type="hidden" name="name" value={b.metadata.name} />
      <input type="hidden" name="generation" value={p.generation} />
      <input type="hidden" name="contentHash" value={p.contentHash} />
      <ActionError error={post.error} />
    </ConfirmForm>
  );
}

function Revoke({ b }: { b: WorkloadBinding }) {
  const post = useFleetPost("wbRevoke");
  return (
    <ConfirmForm
      onSubmit={post.onSubmit}
      heading="Fjerne App-tilgangen?"
      question="Appene kan ikke bestille nye agentjobber, og jobber som kjører, stoppes. Vil du gi tilgang igjen, må både teamet og team copilot godkjenne på nytt."
      confirm="Fjern tilgang…"
      confirmModal="Fjern tilgang"
      busy={post.busy}
      validate={(d) =>
        String(d.get("reason") ?? "").trim() ? {} : { reason: "Skriv en begrunnelse på høyst 500 tegn." }
      }
      fields={(formId, errors) => (
        <TextField label="Begrunnelse" name="reason" form={formId} maxLength={500} error={errors.reason} />
      )}
    >
      <input type="hidden" name="namespace" value={b.metadata.namespace} />
      <input type="hidden" name="name" value={b.metadata.name} />
      <ActionError error={post.error} />
    </ConfirmForm>
  );
}

/**
 * One binding. `member`: the viewer is in the binding's team (team actions and history). `operatorView`: team copilot's
 * view loaded, which fleet-control gives only to the group while the binding waits for it. Approve is hidden from
 * anyone who already fills a role on the pending version, and without whoami; fleet-control checks both again.
 */
export function BindingDetail({
  b,
  events,
  me,
  member,
  operatorView,
}: {
  b: WorkloadBinding;
  events: AuditEvent[] | null;
  me?: string;
  member: boolean;
  operatorView: boolean;
}) {
  const team = b.metadata.namespace;
  const s = bindingState(b);
  const p = b.status.pending;
  const reason = cond(b, "PendingApproval")?.reason;
  const hasRole =
    !me || [p?.submittedBy, b.status.teamApprovedBy, b.status.operatorApprovedBy].some((a) => a?.name === me);
  const approvable = !!p?.contentHash && !!p.spec && !isExpired(b);
  const teamCan = member && approvable && reason === "AwaitingTeamApproval";
  const operatorCan = operatorView && approvable && reason === "AwaitingOperatorApproval";
  const published = !!b.status.publishedGeneration && cond(b, "Revoked")?.status !== "True";
  return (
    <VStack gap="space-24">
      <VStack gap="space-8">
        <BodyLong>
          App-tilgang sier hvilke Nais-apper i {team} som kan bestille agentjobber med en agentprofil. Agentprofilen
          sier hva agenten får gjøre.
        </BodyLong>
        <BodyLong>Neste steg: {s.next}</BodyLong>
      </VStack>
      {published && (
        <VStack gap="space-8">
          <Heading level="2" size="medium">
            I bruk nå: versjon {b.status.publishedGeneration}
          </Heading>
          <BodyShort>Agentprofil: {b.spec.profileRef.name}</BodyShort>
          <Workloads label="Apper i bruk" items={b.status.workloads ?? []} />
        </VStack>
      )}
      {p && (
        <VStack gap="space-8">
          <Heading level="2" size="medium">
            {isExpired(b) ? `Utløpt: versjon ${p.generation}` : `Venter: versjon ${p.generation}`}
          </Heading>
          <BodyShort>
            Sendt inn av {person(p.submittedBy)}
            {p.expiresAt && !isExpired(b) && `. Kan godkjennes til ${date(p.expiresAt)}`}
          </BodyShort>
          {b.status.teamApprovedBy && (
            <BodyShort>
              Godkjent for {team} av {person(b.status.teamApprovedBy)}
            </BodyShort>
          )}
          {b.status.operatorApprovedBy && (
            <BodyShort>Godkjent for team copilot av {person(b.status.operatorApprovedBy)}</BodyShort>
          )}
          {p.spec && <BodyShort>Agentprofil: {p.spec.profileRef.name}</BodyShort>}
          <Workloads label={`Apper i versjon ${p.generation}`} items={b.status.pendingWorkloads ?? []} />
          {(teamCan || operatorCan) &&
            (hasRole ? (
              <Alert variant="info" size="small">
                {me
                  ? `Du har sendt inn eller godkjent versjon ${p.generation}. En annen person må godkjenne.`
                  : "Vi kunne ikke sjekke hvem du er. Last inn siden på nytt for å godkjenne."}
              </Alert>
            ) : (
              <Approve b={b} operator={operatorCan} />
            ))}
        </VStack>
      )}
      {member && (
        <HStack gap="space-16" align="start" wrap>
          <LinkButton href={`/fleet/app-tilgang/${team}/${b.metadata.name}/endre`}>Endre</LinkButton>
          {published && <Revoke b={b} />}
        </HStack>
      )}
      {member && events && <Historikk events={events} name={person} />}
    </VStack>
  );
}

/** The workload as the form sends it: "cluster/app"; the namespace is always the team's. */
const key = (w: { cluster: string; app: string }) => `${w.cluster}/${w.app}`;

export const validateBinding = (d: FormData, edit: boolean): FieldErrors => {
  const n = d.getAll("workloads").length;
  return {
    ...(!edit &&
      !/^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(String(d.get("name") ?? "")) && {
        name: "Navnet kan bare ha små bokstaver, tall og bindestrek, høyst 63 tegn.",
      }),
    // shortcut: /fleet/app-tilgang/{team}/ny is the create page, so "ny" cannot be a name; move the page if a team needs it.
    ...(!edit && d.get("name") === "ny" && { name: "Velg et annet navn enn «ny»." }),
    ...(!d.get("profile") && { profile: "Velg en agentprofil." }),
    ...((n === 0 || n > 20) && { workloads: "Velg 1 til 20 apper." }),
  };
};

/** Create or edit. Apps come from Nais Console; current workloads stay listed if Console no longer has them. */
export function BindingForm({
  team,
  profiles,
  apps,
  binding,
  profile,
}: {
  team: string;
  profiles: string[];
  /** null: Console did not answer. */
  apps: TeamApp[] | null;
  binding?: WorkloadBinding;
  profile?: string;
}) {
  const post = useFleetPost("wbSubmit");
  const spec = binding ? (binding.status.pending?.spec ?? binding.spec) : undefined;
  const current = spec?.workloads ?? [];
  const options = [
    ...new Set([...(apps ?? []).map((a) => key({ cluster: a.environment, app: a.name })), ...current.map(key)]),
  ].sort();
  const [errors, setErrors] = useState<FieldErrors>({});
  if (profiles.length === 0)
    return (
      <Alert variant="info">
        {team} har ingen agentprofil ennå. <NextLink href={`/fleet/agenter?team=${team}`}>Lag en agentprofil</NextLink>{" "}
        først.
      </Alert>
    );
  const err = (k: string) => errors[k] ?? post.error?.fields?.[k];
  return (
    <form
      onSubmit={(e) => {
        const found = validateBinding(new FormData(e.currentTarget), !!binding);
        setErrors(found);
        if (Object.values(found).some(Boolean)) {
          e.preventDefault();
          return;
        }
        post.onSubmit(e);
      }}
    >
      <VStack gap="space-16" align="start">
        <input type="hidden" name="namespace" value={team} />
        {binding ? (
          <>
            <input type="hidden" name="name" value={binding.metadata.name} />
            <input type="hidden" name="edit" value="true" />
            <input type="hidden" name="resourceVersion" value={binding.metadata.resourceVersion ?? ""} />
          </>
        ) : (
          <TextField label="Navn" name="name" autoComplete="off" error={err("name")} />
        )}
        <Select
          label="Agentprofil"
          description="Hva agenten får gjøre når appene bestiller."
          name="profile"
          defaultValue={spec?.profileRef.name ?? profile ?? ""}
          error={err("profile")}
        >
          <option value="">Velg agentprofil</option>
          {profiles.map((p) => (
            <option key={p} value={p}>
              {p}
            </option>
          ))}
        </Select>
        {apps === null && (
          <Alert variant="warning" size="small">
            Vi fikk ikke hentet appene til {team} fra Nais Console. Prøv igjen om litt.
          </Alert>
        )}
        <CheckboxGroup
          legend="Apper"
          description="Appene som kan bestille agentjobber med agentprofilen. Fleet slår opp klient-ID-en selv."
          defaultValue={current.map(key)}
          error={err("workloads")}
        >
          {options.map((o) => {
            const [cluster, app] = o.split("/");
            return (
              <Checkbox key={o} name="workloads" value={o}>
                {workloadLabel({ cluster, app, namespace: team })}
              </Checkbox>
            );
          })}
        </CheckboxGroup>
        <BodyShort size="small">
          En annen på {team} må godkjenne. Er en app ny i Fleet, må team copilot også godkjenne. Fjerner du bare apper,
          gjelder endringen med en gang.
        </BodyShort>
        <ActionError error={post.error} />
        <Button type="submit" loading={post.busy}>
          Send inn
        </Button>
      </VStack>
    </form>
  );
}
