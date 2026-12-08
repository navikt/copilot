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
import { resubmitRequired } from "@/lib/fleet/conditions";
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
import { person } from "./app-tilgang-state";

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
      <KortFortalt>
        <BodyLong>
          En agentprofil sier hvilken app som får bruke hvilke verktøy på hvilke MCP-servere, på vegne av en innlogget
          bruker. Teamet lager profilene i Git, ikke her. Den delen kommer snart.
        </BodyLong>
      </KortFortalt>
      <Heading level="2" size="medium">
        {team} har ingen agentprofiler ennå
      </Heading>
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
function SpecSummary({ spec }: { spec: AgentProfileSpec }) {
  const rows: [string, string][] = [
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
  if (!waiting || !pending?.spec || !pending.contentHash || resubmitRequired(p)) return null;
  if (!teams.includes(p.metadata.namespace)) return null;
  const own = !!me && !!pending.submittedBy?.self;
  return (
    <VStack gap="space-8">
      <Heading level="2" size="medium">
        Godkjenning fra teamet
      </Heading>
      <BodyLong>
        Alle team bak MCP-serverne har godkjent tilgangen. Se over versjon {pending.generation} før du godkjenner.
      </BodyLong>
      <SpecSummary spec={pending.spec} />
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

/** spec.principal as a person reads it, with what the platform allows each type. An unknown value is never guessed. */
export function principalInfo(principal: string | undefined): { label: string; text: string } {
  switch (principal) {
    case "Delegated":
      return {
        label: "På vegne av person",
        text: "Agenten handler for personen som bestiller jobben. Den kan foreslå endringer i en PR og bruke MCP-verktøy med risikonivå Leser.",
      };
    case "Autonomous":
      return {
        label: "På vegne av team",
        text: "Agenten handler for teamet, uten en innlogget person. Den kan bare lese (risikonivå Leser), og kan ikke lage PR eller bruke MCP-verktøy.",
      };
    default:
      return { label: "Ukjent type", text: "Fleet sendte en type siden ikke kjenner. Last inn siden på nytt." };
  }
}

function PrincipalSection({ profile: p }: { profile: AgentProfile }) {
  const now = principalInfo(p.status.pending?.spec?.principal ?? p.spec.principal);
  const changing = !!p.status.pending?.spec && p.status.pending.spec.principal !== p.spec.principal;
  return (
    <VStack gap="space-4">
      <Heading level="2" size="small">
        Type: {now.label}
      </Heading>
      <BodyShort>{now.text}</BodyShort>
      {changing && (
        <BodyShort>
          Versjon {p.status.pending!.generation} endrer typen fra «{principalInfo(p.spec.principal).label}».
        </BodyShort>
      )}
    </VStack>
  );
}

/**
 * Team copilot approves a profile that becomes «På vegne av team» for the first time (F154), after the team. Shown only
 * with team copilot's view (fleet-control gives it to the group alone), and never to the submitter or team approver.
 */
export function OperatorApproval({ profile: p, me }: { profile: AgentProfile; me?: string }) {
  const approve = useFleetPost("profileOperatorApprove");
  const pending = p.status.pending;
  const waiting =
    p.status.awaitingOperatorApproval && p.status.conditions?.some((c) => c.reason === "AwaitingOperatorApproval");
  if (!waiting || !pending?.spec || !pending.contentHash) return null;
  const own = !me || [pending.submittedBy, p.status.teamApprovedBy].some((a) => a?.self);
  return (
    <VStack gap="space-8">
      <Heading level="2" size="medium">
        Godkjenning fra team copilot
      </Heading>
      <BodyLong>
        {p.metadata.namespace} har godkjent versjon {pending.generation}. Agentprofilen blir «På vegne av team» for
        første gang, så team copilot må også godkjenne.
      </BodyLong>
      <SpecSummary spec={pending.spec} />
      {own ? (
        <Alert variant="info" size="small">
          Du sendte inn eller godkjente versjon {pending.generation}. En annen på team copilot må godkjenne den.
        </Alert>
      ) : (
        <ConfirmForm
          onSubmit={approve.onSubmit}
          heading={`Godkjenne versjon ${pending.generation} av agentprofilen ${p.metadata.name}?`}
          question={`Du godkjenner for team copilot at agentprofilen handler «På vegne av team» for ${p.metadata.namespace}. Versjonen tas i bruk med en gang.`}
          confirm="Godkjenn for team copilot"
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

export function AgentDetailView({
  profile: p,
  events,
  me,
  teams,
  operatorView = false,
}: {
  profile: AgentProfile;
  events: AuditEvent[] | null;
  /** Team copilot's view loaded: fleet-control gives it only to the group, while the profile waits for it. */
  operatorView?: boolean;
  /** The signed-in NAVident, to hide team approval from the submitter. */
  me?: string;
  /** The viewer's teams; team approval shows only in the profile's own team. */
  teams: string[];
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
            {[person(p.status.teamApprovedBy), p.status.teamApprovedAt && date(p.status.teamApprovedAt)]
              .filter(Boolean)
              .join(", ")}
          </BodyShort>
        )}
        {p.status.operatorApprovedBy && (
          <BodyShort>Godkjent for team copilot av {person(p.status.operatorApprovedBy)}</BodyShort>
        )}
      </VStack>
      <PrincipalSection profile={p} />
      {resubmitRequired(p) && (
        <Alert variant="warning" size="small">
          Utkastet ble ikke sendt inn av en person, så ingen kan godkjenne det. En person på teamet må sende det inn på
          nytt.
        </Alert>
      )}
      <TeamApproval profile={p} me={me} teams={teams} />
      {operatorView && <OperatorApproval profile={p} me={me} />}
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
      {events && <Historikk events={events} name={person} />}
    </VStack>
  );
}
