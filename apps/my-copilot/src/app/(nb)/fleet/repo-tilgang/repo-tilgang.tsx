"use client";

import { useRef, useState } from "react";
import { BodyShort, Button, Heading, HStack, Table, Textarea, TextField, VStack } from "@navikt/ds-react";
import type { AuditEvent, RepositoryBinding } from "@/lib/fleet-control";
import { REASON_MAX, reasonOk } from "@/lib/fleet/repo-tilgang";
import { ActionError, ConfirmForm, FleetTable, Historikk, StatusTag, useFleetPost } from "../fleet-ui";
import { date } from "../fleet-status";

const ENDPOINT = "/api/fleet/repo-tilgang";

export type RepoRow = { binding: RepositoryBinding; repo: string | null; createdBy: string; history: AuditEvent[] };

const isTrue = (b: RepositoryBinding, type: string) =>
  b.status.conditions?.some((c) => c.type === type && c.status === "True") ?? false;

function status(b: RepositoryBinding) {
  if (isTrue(b, "Revoked") || b.status.revokedAt) return { label: "Fjernet", variant: "neutral" as const };
  if (isTrue(b, "Ready")) return { label: "Aktiv", variant: "success" as const };
  return { label: "Ikke klar", variant: "warning" as const };
}

export function CreateRepoBinding({ team }: { team: string }) {
  const post = useFleetPost("create", false, false, ENDPOINT);
  const repoInput = useRef<HTMLInputElement>(null);
  const [branch, setBranch] = useState("");
  const [lookupError, setLookupError] = useState<string>();
  const [looking, setLooking] = useState(false);
  async function lookup() {
    setLooking(true);
    setLookupError(undefined);
    try {
      const res = await fetch(ENDPOINT, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ action: "lookup", team, repository: repoInput.current?.value ?? "" }),
      });
      const out = (await res.json().catch(() => ({}))) as { defaultBranch?: string; error?: string };
      if (res.ok && out.defaultBranch) setBranch(out.defaultBranch);
      else setLookupError(out.error ?? "Noe gikk galt. Prøv igjen om litt.");
    } catch {
      setLookupError("Vi får ikke kontakt akkurat nå. Prøv igjen om litt.");
    } finally {
      setLooking(false);
    }
  }
  return (
    <form onSubmit={post.onSubmit} aria-label="Gi repo-tilgang">
      <VStack gap="space-16" align="start">
        <Heading level="2" size="medium">
          Gi et repo tilgang
        </Heading>
        <input type="hidden" name="team" value={team} />
        <HStack gap="space-8" align="end">
          <TextField
            ref={repoInput}
            label="Repo"
            description="Skriv eier/navn, for eksempel navikt/copilot."
            name="repository"
            autoComplete="off"
            onChange={() => setLookupError(undefined)}
            error={lookupError ?? post.error?.fields?.repository}
          />
          <Button type="button" variant="secondary" loading={looking} onClick={lookup}>
            Hent standard-branch
          </Button>
        </HStack>
        <TextField
          label="Standard-branch"
          description="Den eneste branchen Fleet tar imot endringer fra. Tom: repoets standard-branch på GitHub."
          name="defaultBranch"
          value={branch}
          onChange={(e) => setBranch(e.target.value)}
          error={post.error?.fields?.defaultBranch}
        />
        <Button type="submit" loading={post.busy}>
          Gi tilgang for {team}
        </Button>
        <ActionError error={post.error && { message: post.error.message }} />
      </VStack>
    </form>
  );
}

export function RevokeRepoBinding({ team, name, repo }: { team: string; name: string; repo: string }) {
  const post = useFleetPost("revoke", false, false, ENDPOINT);
  return (
    <ConfirmForm
      onSubmit={post.onSubmit}
      heading={`Fjerne tilgangen for ${repo}?`}
      question={`Fleet tar ikke lenger imot endringer fra ${repo} for ${team}. Det kan ikke angres. Vil dere ha tilgang igjen, legger dere repoet til på nytt.`}
      confirm="Fjern tilgang…"
      confirmModal="Fjern tilgang"
      busy={post.busy}
      validate={(d) => (reasonOk(String(d.get("reason") ?? "")) ? {} : { reason: `Skriv 1 til ${REASON_MAX} tegn.` })}
      fields={(id, errors) => (
        <Textarea form={id} name="reason" label="Begrunnelse" maxLength={REASON_MAX} error={errors.reason} />
      )}
    >
      <input type="hidden" name="team" value={team} />
      <input type="hidden" name="name" value={name} />
      <ActionError error={post.error && { message: post.error.message }} />
    </ConfirmForm>
  );
}

export function RepoBindingTable({ team, rows }: { team: string; rows: RepoRow[] }) {
  if (rows.length === 0) return <BodyShort>{team} har ingen repo-tilgang ennå.</BodyShort>;
  return (
    <FleetTable aria-label={`Repo-tilgang for ${team}`}>
      <Table.Header>
        <Table.Row>
          <Table.HeaderCell />
          <Table.HeaderCell scope="col">Repo</Table.HeaderCell>
          <Table.HeaderCell scope="col">Namespace</Table.HeaderCell>
          <Table.HeaderCell scope="col">Standard-branch</Table.HeaderCell>
          <Table.HeaderCell scope="col">Status</Table.HeaderCell>
          <Table.HeaderCell scope="col">Opprettet av</Table.HeaderCell>
          <Table.HeaderCell scope="col">Opprettet</Table.HeaderCell>
        </Table.Row>
      </Table.Header>
      <Table.Body>
        {rows.map(({ binding: b, repo, createdBy, history }) => {
          const s = status(b);
          const label = repo ?? `repo-ID ${b.spec.repositoryID}`;
          return (
            <Table.ExpandableRow
              key={b.metadata.name}
              togglePlacement="left"
              content={
                <VStack gap="space-16">
                  <Historikk events={history} />
                  {s.label !== "Fjernet" && <RevokeRepoBinding team={team} name={b.metadata.name} repo={label} />}
                </VStack>
              }
            >
              <Table.DataCell className="[overflow-wrap:anywhere]">{label}</Table.DataCell>
              <Table.DataCell>{b.spec.namespace}</Table.DataCell>
              <Table.DataCell>{b.spec.defaultBranch}</Table.DataCell>
              <Table.DataCell>
                <StatusTag s={s} />
              </Table.DataCell>
              <Table.DataCell>{createdBy}</Table.DataCell>
              <Table.DataCell>{b.metadata.creationTimestamp ? date(b.metadata.creationTimestamp) : "–"}</Table.DataCell>
            </Table.ExpandableRow>
          );
        })}
      </Table.Body>
    </FleetTable>
  );
}
