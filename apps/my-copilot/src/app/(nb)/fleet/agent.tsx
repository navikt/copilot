"use client";

import NextLink from "next/link";
import { ArrowRightIcon } from "@navikt/aksel-icons";
import { type ReactNode } from "react";
import {
  Alert,
  Box,
  BodyLong,
  BodyShort,
  Button,
  Detail,
  Heading,
  Hide,
  HStack,
  Show,
  Stack,
  Table,
  Tag,
  VStack,
} from "@navikt/ds-react";
import { actorName, refKey } from "@/lib/fleet-names";
import type { AgentProfile, AgentProfileSpec, AuditEvent, ServerRef } from "@/lib/fleet-control";
import {
  ActionError,
  CardList,
  ConfirmForm,
  KortFortalt,
  Detaljer,
  FleetTable,
  Historikk,
  StatusTag,
  type TeamData,
  linkClass,
  useFleetPost,
} from "./fleet-ui";
import { agentNextStep, agentStatus, date, n } from "./fleet-status";

/** App, profile and MCP server, with the owner team's approval on the last step. Stacks vertically on narrow screens. */
function AgentFlow() {
  const box = (label: string, strong?: boolean) => (
    <Box
      paddingBlock="space-12"
      paddingInline="space-16"
      borderRadius="8"
      borderWidth="1"
      borderColor={strong ? "accent" : "neutral-subtle"}
      background={strong ? "accent-moderate" : "neutral-soft"}
      className="text-center sm:w-36"
    >
      <BodyShort weight="semibold">{label}</BodyShort>
    </Box>
  );
  // Same block padding and line height as a box, so the arrow lines up with the box text in a row.
  const arrow = (
    <Box paddingBlock={{ xs: "space-0", sm: "space-12" }} className="self-center sm:self-start">
      <BodyShort as="span" className="flex">
        <ArrowRightIcon aria-hidden className="rotate-90 text-2xl sm:rotate-0" />
      </BodyShort>
    </Box>
  );
  return (
    <Stack
      direction={{ xs: "column", sm: "row" }}
      gap="space-8"
      align={{ xs: "stretch", sm: "start" }}
      role="img"
      aria-label="En app bruker en agentprofil for å kalle verktøy på en MCP-server. Teamet bak MCP-serveren godkjenner."
    >
      {box("App")}
      {arrow}
      {box("Agentprofil", true)}
      {arrow}
      <VStack gap="space-4">
        {box("MCP-server")}
        <Detail className="text-center">Teamet bak godkjenner</Detail>
      </VStack>
    </Stack>
  );
}

/** No agent profiles yet: what a team does today, and that the Git route is coming (#2686). */
export function AgentEmptyState({ team }: { team: string }) {
  return (
    <VStack gap="space-24" className="max-w-prose">
      <VStack gap="space-8" align="start">
        <Heading level="2" size="medium">
          {team} har ingen agentprofiler ennå
        </Heading>
        <KortFortalt>
          <BodyLong>
            En agentprofil sier hvilken app som får bruke hvilke verktøy på hvilke MCP-servere, på vegne av en innlogget
            bruker. Teamet lager profilene i Git, ikke her. Den delen kommer snart.
          </BodyLong>
        </KortFortalt>
      </VStack>
      <AgentFlow />
      <VStack gap="space-8">
        <Heading level="3" size="small">
          Gjør dette
        </Heading>
        <ol className="list-decimal" style={{ paddingInlineStart: "var(--ax-space-20)" }}>
          <li>
            <BodyLong>Registrer MCP-serverne teamet har.</BodyLong>
          </li>
          <li>
            <BodyLong>
              Legg agentprofilen i repoet som en fil under <code>.nais/fleet/*.yaml</code>.
            </BodyLong>
          </li>
          <li>
            <BodyLong>
              Send filen til Fleet med arbeidsflyten <code>navikt/copilot/.github/workflows/fleet-deploy.yaml@v1</code>.
              Den kommer snart.
            </BodyLong>
          </li>
          <li>
            <BodyLong>Teamet bak hver MCP-server godkjenner tilgangen før agenten kan kalle serveren.</BodyLong>
          </li>
        </ol>
        <HStack gap="space-8">
          <Button as={NextLink} href={`/fleet/registrer?team=${team}`} size="small" role="link">
            Registrer MCP-server
          </Button>
          <Button as={NextLink} href="/mcp" size="small" variant="secondary" role="link">
            Les om MCP i Nav
          </Button>
        </HStack>
      </VStack>
    </VStack>
  );
}

/** The team's agent profiles, on /fleet/agenter. */
export function AgentTable({ t }: { t: TeamData }) {
  return (
    <VStack gap="space-8">
      {t.agents.length === 0 ? (
        <AgentEmptyState team={t.team} />
      ) : (
        <>
          <Show below="md">
            <CardList
              label={`Agentprofilene til ${t.team}`}
              items={t.agents.map((a) => ({
                key: a.metadata.name,
                title: (
                  <NextLink className={linkClass} href={`/fleet/agenter/${refKey(a.metadata)}`}>
                    <strong>{a.metadata.name}</strong>
                  </NextLink>
                ),
                aside: <StatusTag s={agentStatus(a)} />,
                lines: [
                  <Detail key="g">
                    {(a.spec.grants ?? []).map((g) => refKey(g.serverRef)).join(", ") || "Ingen MCP-servere"}
                  </Detail>,
                ],
              }))}
            />
          </Show>
          <Hide below="md">
            <FleetTable aria-label={`Agentprofilene til ${t.team}`}>
              <Table.Header>
                <Table.Row>
                  <Table.HeaderCell scope="col">Navn</Table.HeaderCell>
                  <Table.HeaderCell scope="col">Status</Table.HeaderCell>
                  <Table.HeaderCell scope="col" className="whitespace-nowrap">
                    MCP-servere
                  </Table.HeaderCell>
                </Table.Row>
              </Table.Header>
              <Table.Body>
                {t.agents.map((a) => (
                  <Table.Row key={a.metadata.name}>
                    <Table.DataCell>
                      <NextLink className={linkClass} href={`/fleet/agenter/${refKey(a.metadata)}`}>
                        {a.metadata.name}
                      </NextLink>
                    </Table.DataCell>
                    <Table.DataCell>
                      <StatusTag s={agentStatus(a)} />
                    </Table.DataCell>
                    <Table.DataCell>{(a.spec.grants ?? []).map((g) => refKey(g.serverRef)).join(", ")}</Table.DataCell>
                  </Table.Row>
                ))}
              </Table.Body>
            </FleetTable>
          </Hide>
        </>
      )}
    </VStack>
  );
}

/** What the owner team has done with one grant. Another team's view of the profile leaves out who granted access. */
function grantGiven(grants: NonNullable<AgentProfile["status"]["grants"]>, ref: ServerRef): string {
  const st = grants.find((s) => refKey(s.serverRef) === refKey(ref));
  if (["AccessRevoked", "ServerRevoked"].includes(st?.reason ?? "")) return "tilgang fjernet";
  if (st?.granted)
    return ["tilgang godkjent", st.grantedBy && `av ${actorName(st.grantedBy)}`, st.grantedAt && date(st.grantedAt)]
      .filter(Boolean)
      .join(" ");
  return "tilgang ikke godkjent";
}

function GrantTag({ given, team }: { given: string; team: string }) {
  const ok = given.startsWith("tilgang godkjent");
  const wait = given === "tilgang ikke godkjent";
  return (
    <Tag size="small" className="whitespace-nowrap" variant={ok ? "success" : wait ? "warning" : "neutral"}>
      {ok ? "I bruk" : wait ? `Venter på ${team}` : "Avpublisert"}
    </Tag>
  );
}

/** The pending spec in a few lines, so the approver sees what they approve. */
function SpecSummary({ spec, namespace }: { spec: AgentProfileSpec; namespace: string }) {
  const rows: [string, string][] = [
    ["Appen som bestiller", `${spec.identity.cluster}/${namespace}/${spec.identity.app}`],
    [
      "MCP-servere",
      (spec.grants ?? []).map((g) => `${refKey(g.serverRef)}: ${g.allowedTools.join(", ")}`).join("; ") || "Ingen",
    ],
    ["Kvote", `${n(spec.quota.requestsPerMinute)} kall i minuttet, ${n(spec.quota.dailyCalls)} kall i døgnet`],
    ...(spec.dpia ? [["DPIA", spec.dpia.reference] as [string, string]] : []),
  ];
  return (
    <FleetTable aria-label="Dette godkjenner du">
      <Table.Body>
        {rows.map(([k, v]) => (
          <Table.Row key={k}>
            <Table.HeaderCell scope="row" className="whitespace-nowrap">
              {k}
            </Table.HeaderCell>
            <Table.DataCell className="[overflow-wrap:anywhere]">{v}</Table.DataCell>
          </Table.Row>
        ))}
      </Table.Body>
    </FleetTable>
  );
}

/** Another member of the profile's team approves the pending generation (#3583). The submitter never sees the button. */
function TeamApproval({ profile: p, me, teams }: { profile: AgentProfile; me?: string; teams: string[] }) {
  const approve = useFleetPost("teamApprove");
  const pending = p.status.pending;
  const waiting = p.status.conditions?.some((c) => c.reason === "AwaitingTeamApproval");
  // Only another member of the profile's team can approve, and never a draft no person submitted.
  if (!waiting || !pending?.spec || !pending.contentHash || p.status.needsResubmit) return null;
  if (!teams.includes(p.metadata.namespace)) return null;
  const own = !!me && pending.submittedBy?.name === me;
  return (
    <VStack gap="space-8">
      <Heading level="2" size="medium">
        Godkjenning fra teamet
      </Heading>
      <BodyLong>
        Alle team bak MCP-serverne har godkjent tilgangen. Se over versjon {pending.generation} før du godkjenner.
      </BodyLong>
      <SpecSummary spec={pending.spec} namespace={p.metadata.namespace} />
      {own ? (
        <Alert variant="info" size="small">
          Du sendte inn denne versjonen. En annen på {p.metadata.namespace} må godkjenne den.
        </Alert>
      ) : (
        <ConfirmForm
          onSubmit={approve.onSubmit}
          heading={`Godkjenne agentprofilen ${p.metadata.name} for ${p.metadata.namespace}?`}
          question={`Versjon ${pending.generation} tas i bruk med en gang. Agenten får tilgangene og kvoten som står over.`}
          confirm="Godkjenn agentprofilen"
          variant="secondary"
          busy={approve.busy}
        >
          <input type="hidden" name="namespace" value={p.metadata.namespace} />
          <input type="hidden" name="name" value={p.metadata.name} />
          <input type="hidden" name="generation" value={pending.generation} />
          <input type="hidden" name="contentHash" value={pending.contentHash} />
          <ActionError error={approve.error} />
        </ConfirmForm>
      )}
    </VStack>
  );
}

/**
 * The operator group approves a new app's first profile (#3674). `app` is fleet-control's appapproval view, which only the
 * operator group gets; the submitter never sees the button. fleet-control checks both again, by oid or NAVident.
 */
function AppApproval({ app, me }: { app: AgentProfile; me?: string }) {
  const approve = useFleetPost("appApprove");
  const pending = app.status.pending;
  const waiting = app.status.conditions?.some((c) => c.reason === "AwaitingAppApproval");
  if (!waiting || !pending?.spec || !pending.contentHash || !me) return null;
  const team = app.metadata.namespace;
  const own = pending.submittedBy?.name === me;
  return (
    <VStack gap="space-8">
      <Heading level="2" size="medium">
        Godkjenning av appen som bestiller
      </Heading>
      <BodyLong>
        {team} har godkjent profilen. Appen som bestiller, har ingen publisert profil fra før, så team copilot må
        godkjenne den. Se over versjon {pending.generation} før du godkjenner.
      </BodyLong>
      <BodyShort>
        Team: {team}
        {pending.submittedBy?.displayName && `. Sendt inn av ${pending.submittedBy.displayName}`}
      </BodyShort>
      <SpecSummary spec={pending.spec} namespace={team} />
      {own ? (
        <Alert variant="info" size="small">
          Du sendte inn denne versjonen. En annen på team copilot må godkjenne appen som bestiller.
        </Alert>
      ) : (
        <ConfirmForm
          onSubmit={approve.onSubmit}
          heading={`Godkjenne appen som bestiller, ${pending.spec.identity.app} fra ${team}?`}
          question={`Versjon ${pending.generation} tas i bruk med en gang. Agenten får tilgangene og kvoten som står over.`}
          confirm="Godkjenn appen som bestiller"
          variant="secondary"
          busy={approve.busy}
        >
          <input type="hidden" name="namespace" value={team} />
          <input type="hidden" name="name" value={app.metadata.name} />
          <input type="hidden" name="generation" value={pending.generation} />
          <input type="hidden" name="contentHash" value={pending.contentHash} />
          <ActionError error={approve.error} />
        </ConfirmForm>
      )}
    </VStack>
  );
}

export function AgentDetailView({
  profile: p,
  events,
  me,
  teams,
  app,
}: {
  profile: AgentProfile;
  events: AuditEvent[] | null;
  /** The signed-in NAVident, to hide team approval from the submitter. */
  me?: string;
  /** The viewer's teams; team approval shows only in the profile's own team. */
  teams: string[];
  /** The appapproval view, present only for the operator group while a new app waits. */
  app?: AgentProfile | null;
}) {
  const grants = p.status.grants ?? [];
  // Show what waits for approval, since status.grants describe that generation.
  const spec = p.status.pending?.spec ?? p.spec;
  return (
    <VStack gap="space-16">
      <VStack gap="space-8">
        <BodyLong>
          En agentprofil sier hvilke MCP-servere en KI-agent i teamet får bruke. Teamet bak hver MCP-server godkjenner
          tilgangen.
        </BodyLong>
        <BodyLong>Neste steg: {agentNextStep(p)}</BodyLong>
        {p.status.teamApprovedBy && (
          <BodyShort>
            Godkjent av teamet:{" "}
            {[actorName(p.status.teamApprovedBy), p.status.teamApprovedAt && date(p.status.teamApprovedAt)]
              .filter(Boolean)
              .join(", ")}
          </BodyShort>
        )}
      </VStack>
      {p.status.needsResubmit && (
        <Alert variant="warning" size="small">
          Utkastet ble ikke sendt inn av en person, så ingen kan godkjenne det. En person på teamet må sende det inn på
          nytt.
        </Alert>
      )}
      <TeamApproval profile={p} me={me} teams={teams} />
      {app && <AppApproval app={app} me={me} />}
      <VStack gap="space-8">
        <Heading level="2" size="medium">
          Tilganger per MCP-server
        </Heading>
        {(spec.grants ?? []).length === 0 ? (
          <BodyShort>Profilen ber ikke om tilgang til noen MCP-server.</BodyShort>
        ) : (
          <>
            <Show below="md">
              <CardList
                label="Tilganger per MCP-server"
                items={(spec.grants ?? []).map((g) => {
                  const given = grantGiven(grants, g.serverRef);
                  return {
                    key: refKey(g.serverRef),
                    title: (
                      <NextLink className={linkClass} href={`/fleet/mcp-servere/${refKey(g.serverRef)}`}>
                        <strong>{g.serverRef.name}</strong>
                      </NextLink>
                    ),
                    aside: <GrantTag given={given} team={g.serverRef.namespace} />,
                    lines: [
                      <Detail key="r" as="code">
                        /mcp/{g.serverRef.namespace}/{g.serverRef.name}
                      </Detail>,
                      <Detail key="t">{g.allowedTools.join(", ")}</Detail>,
                      <Detail key="g">
                        Team {g.serverRef.namespace}: {given}
                      </Detail>,
                    ],
                  };
                })}
              />
            </Show>
            <Hide below="md">
              <FleetTable aria-label="Tilganger per MCP-server">
                <Table.Header>
                  <Table.Row>
                    <Table.HeaderCell scope="col">MCP-server og verktøy</Table.HeaderCell>
                    <Table.HeaderCell scope="col">Team bak MCP-serveren</Table.HeaderCell>
                    <Table.HeaderCell scope="col">Status</Table.HeaderCell>
                  </Table.Row>
                </Table.Header>
                <Table.Body>
                  {(spec.grants ?? []).map((g) => {
                    const given = grantGiven(grants, g.serverRef);
                    return (
                      <Table.Row key={refKey(g.serverRef)}>
                        <Table.DataCell className="min-w-64">
                          <VStack gap="space-4">
                            <NextLink className={linkClass} href={`/fleet/mcp-servere/${refKey(g.serverRef)}`}>
                              <strong>{g.serverRef.name}</strong>
                            </NextLink>
                            <Detail as="code" className="[overflow-wrap:anywhere]">
                              /mcp/{g.serverRef.namespace}/{g.serverRef.name}
                            </Detail>
                            <Detail className="[overflow-wrap:anywhere]">{g.allowedTools.join(", ")}</Detail>
                          </VStack>
                        </Table.DataCell>
                        <Table.DataCell>{g.serverRef.namespace}</Table.DataCell>
                        <Table.DataCell>
                          <VStack gap="space-4" align="start">
                            <GrantTag given={given} team={g.serverRef.namespace} />
                            <Detail>{given}</Detail>
                          </VStack>
                        </Table.DataCell>
                      </Table.Row>
                    );
                  })}
                </Table.Body>
              </FleetTable>
            </Hide>
          </>
        )}
      </VStack>
      <Detaljer
        rows={[
          ["Team", p.metadata.namespace],
          ["Appen som bestiller", `${spec.identity.cluster}/${p.metadata.namespace}/${spec.identity.app}`],
          [
            "Kvote",
            `${n(spec.quota.requestsPerMinute)} kall i minuttet, ${n(spec.quota.dailyCalls)} kall i døgnet, ${n(spec.quota.dailyCallsPerUser)} per bruker i døgnet, ${n(spec.quota.maxInFlight)} samtidige kall. fleet-gateway avviser kall over kvoten.`,
          ],
          ...(spec.dpia
            ? [
                [
                  "DPIA",
                  `${spec.dpia.reference} (ansvarlig: ${spec.dpia.owner}). Vurderingen av personvernkonsekvenser for agenten.`,
                ] as [string, ReactNode],
              ]
            : []),
        ]}
      />
      {events && <Historikk events={events} />}
    </VStack>
  );
}
