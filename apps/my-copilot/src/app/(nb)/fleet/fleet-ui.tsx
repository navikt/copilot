"use client";

// Client component because Aksel's compound components (Table.Row, ExpansionCard.Header)
// are undefined when read off a client reference in a server component.
import NextLink from "next/link";
import { useRouter } from "next/navigation";
import { useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from "react";
import {
  Alert,
  BodyLong,
  BodyShort,
  Box,
  Button,
  Detail,
  ExpansionCard,
  HGrid,
  Hide,
  HStack,
  Modal,
  Link,
  ReadMore,
  Heading,
  Show,
  Table,
  Tag,
  VStack,
} from "@navikt/ds-react";
import { actorName, hasCondition, refKey } from "@/lib/fleet-names";
import styles from "@/components/admin/admin-responsive.module.css";
import type { AgentProfile, AuditEvent, FleetProblem, MCPServer } from "@/lib/fleet-control";
import { isRegistryOnly, registryRunLabel } from "@/lib/fleet-wizard";
import {
  ENV_LABEL,
  type TagVariant,
  agentStatus,
  categoryLabel,
  date,
  serverShortNext,
  serverStatus,
} from "./fleet-status";

export const linkClass = `${styles.touchLink} text-blue-600 hover:underline`;

export const ACTIONS: Record<string, string> = {
  draft_submitted: "Utkast sendt inn",
  approved_published: "Godkjent og publisert",
  revoked: "Avpublisert",
  rolled_back: "Rullet tilbake",
  auto_published: "Publisert uten godkjenning",
  agent_profile_submitted: "Utkast sendt inn",
  agent_profile_access_granted: "Tilgang godkjent",
  agent_profile_published: "Profilen godkjent",
  agent_profile_revoked: "Avpublisert",
  agent_profile_access_revoked: "Tilgang fjernet",
  grant_lapsed: "Tilgang falt bort",
  metadata_updated: "Etiketter endret",
  workload_binding_submitted: "Sendt inn",
  workload_binding_withdrawn: "Erstattet av en ny innsending",
  workload_binding_team_approved: "Godkjent av teamet",
  workload_binding_operator_approved: "Godkjent av team copilot",
  agent_profile_operator_approved: "Godkjent av team copilot",
  workload_binding_published: "Tatt i bruk",
  workload_binding_revoked: "Tilgang fjernet",
  approval_expired: "Versjonen utløp",
  repository_binding_created: "Repo-tilgang gitt",
  repository_binding_revoked: "Repo-tilgang fjernet",
  binding_declaration_verified: "Repoet bekreftet tilgangen",
};

export const StatusTag = ({ s }: { s: { label: string; variant: TagVariant } }) => (
  <Tag size="small" variant={s.variant} className="whitespace-nowrap">
    {s.label}
  </Tag>
);

/** 403, 409 and 503 (and timeouts). 401 and 404 never get here: the page logs in again or shows «Fant ikke siden». */
export function FleetProblemAlert({ problem, children }: { problem: FleetProblem; children?: ReactNode }) {
  const router = useRouter();
  if (problem === "forbidden") {
    return (
      <Alert variant="warning">
        Du har ikke tilgang. Bare teamet som har MCP-serveren eller agentprofilen, kan se den. Er du på teamet, be en
        administrator på teamet legge deg til i <Link href="https://console.nav.cloud.nais.io/">Nais Console</Link> og
        last inn siden på nytt.
      </Alert>
    );
  }
  if (problem === "conflict") {
    return <Alert variant="warning">Noen andre har endret dette. Last inn siden på nytt. {children}</Alert>;
  }
  return (
    <Alert variant="error">
      <VStack gap="space-8" align="start">
        <Heading level="2" size="small">
          Vi får ikke kontakt med Fleet akkurat nå
        </Heading>
        <BodyShort>
          {children ?? "MCP-serverne virker som før. Bare denne siden er nede. Prøv igjen om litt."}
        </BodyShort>
        <Button variant="secondary" onClick={() => router.refresh()}>
          Prøv igjen
        </Button>
      </VStack>
    </Alert>
  );
}

/** Every /fleet table: scrolls inside its own box so a narrow screen never scrolls the page sideways. */
export function FleetTable({ "aria-label": label, children }: { "aria-label": string; children: ReactNode }) {
  return (
    <Box
      className="overflow-x-auto [&_thead]:bg-[var(--ax-bg-neutral-soft)]"
      background="default"
      borderWidth="1"
      borderColor="neutral-subtle"
      borderRadius="12"
      role="region"
      tabIndex={0}
      aria-label={label}
      data-fleet-table=""
    >
      <Table size="small" aria-label={label}>
        {children}
      </Table>
    </Box>
  );
}

export function KortFortalt({ children, collapsed = false }: { children: ReactNode; collapsed?: boolean }) {
  if (collapsed)
    return (
      <ExpansionCard aria-label="Kort fortalt: hva er Fleet?" size="small">
        <ExpansionCard.Header>
          <ExpansionCard.Title as="h2" size="small">
            Kort fortalt: hva er Fleet?
          </ExpansionCard.Title>
        </ExpansionCard.Header>
        <ExpansionCard.Content>
          <VStack gap="space-8">{children}</VStack>
        </ExpansionCard.Content>
      </ExpansionCard>
    );
  return (
    <Box background="info-soft" padding="space-20" borderRadius="12">
      <VStack gap="space-8">
        <Heading level="2" size="small">
          Kort fortalt
        </Heading>
        {children}
      </VStack>
    </Box>
  );
}

/** Client side, since a server component cannot pass NextLink to Button. */
export const RegisterButton = ({ team }: { team: string }) => (
  <Button as={NextLink} href={`/fleet/registrer?team=${team}`} className="w-full sm:w-auto">
    Registrer MCP-server
  </Button>
);

/** A team without MCP servers: what to do first. */
export function EmptyTeam({ team }: { team: string }) {
  return (
    <Box background="default" borderWidth="1" borderColor="neutral-subtle" borderRadius="12" padding="space-24">
      <VStack gap="space-12" align="start">
        <Heading level="3" size="medium">
          {team} har ingen MCP-servere ennå
        </Heading>
        <BodyLong>
          Registrer en MCP-server som teamet allerede kjører i Nais. Team copilot godkjenner før den blir publisert.
        </BodyLong>
        <HStack gap="space-16" align="center">
          <Button as={NextLink} href={`/fleet/registrer?team=${team}`}>
            Registrer MCP-server
          </Button>
          <Link as={NextLink} href="/fleet/katalog">
            Se katalogen
          </Link>
        </HStack>
      </VStack>
    </Box>
  );
}

/** After register or edit: the version waits for team copilot unless it gives no more access. */
export function SubmittedAlert({ server, environment }: { server: MCPServer; environment?: string }) {
  const registryOnly = isRegistryOnly(server.status.pending?.spec ?? server.spec);
  const where = registryOnly ? (
    "i registeret"
  ) : (
    <>
      på <code>{server.status.route?.path ?? `/mcp/${server.metadata.namespace}/${server.metadata.name}`}</code>
    </>
  );
  if (!server.status.pending)
    return (
      <Alert variant="success">
        <Heading level="2" size="small">
          Endringen er publisert
        </Heading>
        <BodyLong>
          Versjon {server.status.publishedGeneration} gjelder nå {where}.{" "}
          {environment !== "dev-gcp" && "Endringen ga ikke mer tilgang, så team copilot trengte ikke å godkjenne den."}
        </BodyLong>
      </Alert>
    );
  return (
    <Alert variant="success">
      <Heading level="2" size="small">
        {server.metadata.name} er sendt til godkjenning
      </Heading>
      <BodyLong>
        Versjon {server.status.pending.generation} blir publisert {where} når team copilot har godkjent den.
      </BodyLong>
    </Alert>
  );
}

/** A number with a label, as in the stat strip on top of the overview. */
export function Stat({
  label,
  short,
  value,
  help,
}: {
  label: string;
  short?: string;
  value: ReactNode;
  help?: string;
}) {
  return (
    <Box
      background="default"
      borderWidth="1"
      borderColor="neutral-subtle"
      borderRadius="12"
      padding="space-16"
      height="100%"
    >
      <VStack gap="space-4" height="100%">
        {/* Two lines of room, so the numbers sit at the same height whether the label wraps or not. */}
        <BodyShort size="small" className="min-h-[2lh]">
          {short ? (
            <>
              <Hide below="xl" asChild>
                <span>{label}</span>
              </Hide>
              <Show below="xl" asChild>
                <span>{short}</span>
              </Show>
            </>
          ) : (
            label
          )}
        </BodyShort>
        <Heading level="3" size="large" as="p">
          {value}
        </Heading>
        {help && <BodyShort size="small">{help}</BodyShort>}
      </VStack>
    </Box>
  );
}

/** The team's overview numbers. Calls and users per team are not in Fleet's API; Grafana has them per MCP server. */
export function TeamStats({ servers }: { servers: MCPServer[] }) {
  const published = servers.filter((s) => hasCondition(s, "Published") && !hasCondition(s, "Revoked"));
  const pending = servers.filter((s) => s.status.pending);
  const forMe = pending.filter((s) => s.status.pending?.contentHash && !s.status.pending.submittedBy?.self).length;
  return (
    <HGrid columns={{ xs: 2, md: 3, xl: 5 }} gap="space-16">
      {Object.values(SERVER_GROUPS).map(({ registryOnly, label }) => (
        <Stat
          key={label}
          label={label}
          help="publiserte"
          value={published.filter((s) => isRegistryOnly(s.spec) === registryOnly).length}
        />
      ))}
      <Stat label="Venter på godkjenning" short="Venter" value={pending.length} help={`${forMe} venter på deg`} />
      {/* shortcut: Fleet has no calls or users per team yet (#2753); the cards stay so the layout matches. */}
      <Stat label="Kall siste 7 dager" short="Kall, 7 dager" value="–" help="Kommer" />
      <Stat label="Unike brukere, 7 dager" short="Brukere" value="–" help="Kommer" />
    </HGrid>
  );
}

export type TeamData = { team: string; servers: MCPServer[]; agents: AgentProfile[] };

export const SERVER_GROUPS = {
  fleet: {
    registryOnly: false,
    label: "Kjører gjennom Fleet",
    description: "Publiserte MCP-servere har URL, verktøyliste og datakategori, og team copilot godkjenner dem.",
  },
  registry: {
    registryOnly: true,
    label: "Bare i registeret",
    description:
      "Publiserte oppføringer du finner i registeret. De kjører eksternt eller lokalt, og Fleet verken videresender eller kontrollerer dem.",
  },
} as const;

/**
 * devServers is set only when the caller sees the dev plane: the lists then name each server's
 * environment and include servers that exist only in dev. null means dev did not answer.
 */
export function TeamSections({
  teams,
  approver,
  devServers,
}: {
  teams: TeamData[];
  approver?: boolean;
  devServers?: MCPServer[] | null;
}) {
  const withEnvs = devServers !== undefined;
  return (
    <VStack gap="space-32">
      {teams.map((t) => (
        <section key={t.team} aria-label={t.team}>
          <VStack gap="space-24">
            <VStack gap="space-16">
              <Heading id="mcp-servere" level="2" size="medium">
                MCP-servere
              </Heading>
              {devServers === null && (
                <Alert variant="warning" size="small">
                  Vi får ikke kontakt med Dev akkurat nå. Listene viser bare Prod. Last siden på nytt om litt.
                </Alert>
              )}
              {t.servers.length === 0 && devServers !== null && !devServers?.length && <EmptyTeam team={t.team} />}
              {Object.values(SERVER_GROUPS).map(({ registryOnly, label, description }) => {
                const tableLabel = `${label}: ${t.team}`;
                // A server shares a row only when both environments classify it the same way.
                const same = (a: MCPServer, b: MCPServer) =>
                  a.metadata.name === b.metadata.name && isRegistryOnly(a.spec) === isRegistryOnly(b.spec);
                const listed = [
                  ...t.servers.map((s) => ({
                    s,
                    envs: (devServers ?? []).some((d) => same(d, s)) ? ["prod-gcp", "dev-gcp"] : ["prod-gcp"],
                  })),
                  ...(devServers ?? [])
                    .filter((d) => !t.servers.some((s) => same(d, s)))
                    .map((s) => ({ s, envs: ["dev-gcp"] })),
                ];
                const items = listed
                  .filter(({ s }) => isRegistryOnly(s.spec) === registryOnly)
                  .map(({ s, envs }) => {
                    const next = serverShortNext(s, approver);
                    return {
                      key: s.metadata.name,
                      title: (
                        <NextLink className={linkClass} href={`/fleet/mcp-servere/${refKey(s.metadata)}`}>
                          <strong>{s.metadata.name}</strong>
                        </NextLink>
                      ),
                      status: <StatusTag s={serverStatus(s)} />,
                      lines: [
                        ...(withEnvs
                          ? [
                              <HStack key="envs" gap="space-4" aria-label="Miljø">
                                {envs.map((e) => (
                                  <Tag key={e} size="xsmall" variant={e === "dev-gcp" ? "info" : "neutral"}>
                                    {ENV_LABEL[e]}
                                  </Tag>
                                ))}
                              </HStack>,
                            ]
                          : []),
                        ...(s.status.route
                          ? [
                              <Detail key="route" as="code">
                                {s.status.route.path}
                              </Detail>,
                            ]
                          : []),
                        <Detail key="facts">
                          {registryOnly
                            ? registryRunLabel(s.spec?.registry)
                            : `${s.spec?.allowedTools?.length ?? 0} verktøy`}
                          {s.spec?.dataCategory && ` · ${categoryLabel(s.spec.dataCategory)}`}
                        </Detail>,
                      ],
                      next: next && <Detail>{next}</Detail>,
                    };
                  });
                return (
                  <VStack key={label} gap="space-8">
                    <Heading level="3" size="small">
                      {label}
                    </Heading>
                    <BodyShort>{description}</BodyShort>
                    {items.length > 0 && (
                      <>
                        <Show below="md">
                          <CardList
                            label={tableLabel}
                            items={items.map((item) => ({
                              ...item,
                              lines: [item.status, ...item.lines, ...(item.next ? [item.next] : [])],
                            }))}
                          />
                        </Show>
                        <Hide below="md">
                          <FleetTable aria-label={tableLabel}>
                            <Table.Header>
                              <Table.Row>
                                <Table.HeaderCell scope="col">MCP-server</Table.HeaderCell>
                                <Table.HeaderCell scope="col">Status</Table.HeaderCell>
                              </Table.Row>
                            </Table.Header>
                            <Table.Body>
                              {items.map((item) => (
                                <Table.Row key={item.key}>
                                  <Table.DataCell>
                                    <VStack gap="space-4">
                                      {item.title}
                                      {item.lines}
                                    </VStack>
                                  </Table.DataCell>
                                  <Table.DataCell>
                                    <VStack gap="space-4" align="start">
                                      {item.status}
                                      {item.next}
                                    </VStack>
                                  </Table.DataCell>
                                </Table.Row>
                              ))}
                            </Table.Body>
                          </FleetTable>
                        </Hide>
                      </>
                    )}
                  </VStack>
                );
              })}
            </VStack>
          </VStack>
        </section>
      ))}
    </VStack>
  );
}

/** Rows as cards on a phone, where a table would push columns off-screen. */
export function CardList({
  label,
  items,
}: {
  label: string;
  items: { key: string; title: ReactNode; aside?: ReactNode; lines: ReactNode[] }[];
}) {
  return (
    <Box background="default" borderWidth="1" borderColor="neutral-subtle" borderRadius="12">
      <VStack as="ul" aria-label={label}>
        {items.map((it, i) => (
          <Box as="li" key={it.key} padding="space-16" borderWidth={i ? "1 0 0 0" : "0"} borderColor="neutral-subtle">
            <VStack gap="space-8">
              <HStack justify="space-between" align="start" gap="space-8" wrap={false}>
                <div className="min-w-0 [overflow-wrap:anywhere]">{it.title}</div>
                {it.aside}
              </HStack>
              {it.lines.map((l, j) => (
                <div key={j} className="min-w-0 [overflow-wrap:anywhere]">
                  {l}
                </div>
              ))}
            </VStack>
          </Box>
        ))}
      </VStack>
    </Box>
  );
}

export function Historikk({
  events,
  name = actorName,
}: {
  events: AuditEvent[];
  /** How a person is named; App-tilgang never shows a NAV ident. */
  name?: (a: NonNullable<AuditEvent["actor"]>) => string;
}) {
  return (
    <ExpansionCard aria-label="Historikk">
      <ExpansionCard.Header>
        <ExpansionCard.Title as="h2" size="small">
          Historikk
        </ExpansionCard.Title>
      </ExpansionCard.Header>
      <ExpansionCard.Content>
        {events.length === 0 ? (
          <BodyShort>Ingen hendelser ennå.</BodyShort>
        ) : (
          <FleetTable aria-label="Historikk">
            <Table.Header>
              <Table.Row>
                <Table.HeaderCell scope="col">Tidspunkt</Table.HeaderCell>
                <Table.HeaderCell scope="col">Hendelse</Table.HeaderCell>
                <Table.HeaderCell scope="col">Utført av</Table.HeaderCell>
                <Table.HeaderCell scope="col">Versjon</Table.HeaderCell>
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {events.map((e, i) => (
                <Table.Row key={i}>
                  <Table.DataCell>{date(e.at)}</Table.DataCell>
                  <Table.DataCell>{ACTIONS[e.action] ?? e.action}</Table.DataCell>
                  <Table.DataCell>{e.actor ? name(e.actor) : "–"}</Table.DataCell>
                  <Table.DataCell>{e.generation ?? "–"}</Table.DataCell>
                </Table.Row>
              ))}
            </Table.Body>
          </FleetTable>
        )}
      </ExpansionCard.Content>
    </ExpansionCard>
  );
}

export function Detaljer({ rows }: { rows: [string, ReactNode][] }) {
  return (
    <ExpansionCard aria-label="Detaljer">
      <ExpansionCard.Header>
        <ExpansionCard.Title as="h2" size="small">
          Detaljer
        </ExpansionCard.Title>
      </ExpansionCard.Header>
      <ExpansionCard.Content>
        <FleetTable aria-label="Detaljer">
          <Table.Body>
            {rows.map(([k, v]) => (
              <Table.Row key={k}>
                <Table.HeaderCell scope="row" className="whitespace-nowrap">
                  {k}
                </Table.HeaderCell>
                <Table.DataCell>{v}</Table.DataCell>
              </Table.Row>
            ))}
          </Table.Body>
        </FleetTable>
      </ExpansionCard.Content>
    </ExpansionCard>
  );
}

/** Name line under the hero: status, route and the facts a reader looks for first. */
export const ServerStatusTag = ({ server }: { server: MCPServer }) => <StatusTag s={serverStatus(server)} />;

export const AgentStatusTag = ({ profile }: { profile: AgentProfile }) => <StatusTag s={agentStatus(profile)} />;

type FleetError = { message: string; detail?: string; fields?: Record<string, string> };

/** Posts a form to /api/fleet and opens the page it answers with (stay: reloads this one); the error stays on the form. */
export function useFleetPost(action: string, stay = false, refreshOnError = false, endpoint = "/api/fleet") {
  const router = useRouter();
  const [error, setError] = useState<FleetError>();
  const [busy, setBusy] = useState(false);
  // A ref, not busy: a second click before the re-render must not send a second request.
  const inFlight = useRef(false);
  async function onSubmit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (inFlight.current) return;
    inFlight.current = true;
    setBusy(true);
    setError(undefined);
    const body: Record<string, unknown> = { action };
    const data = new FormData(e.currentTarget);
    // A repeated name (a checkbox group) is sent as a list.
    data.forEach((v, k) => (body[k] = data.getAll(k).length > 1 ? data.getAll(k) : v));
    if ("block" in body) body.block = true;
    try {
      const res = await fetch(endpoint, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      const out = (await res.json().catch(() => ({}))) as {
        href?: string;
        error?: string;
        detail?: string;
        fields?: Record<string, string>;
      };
      if (res.ok && stay) {
        router.refresh();
        return;
      }
      if (res.ok && out.href) {
        router.push(out.href);
        router.refresh();
        return;
      }
      setError({ message: out.error ?? "Noe gikk galt. Prøv igjen om litt.", detail: out.detail, fields: out.fields });
      if (refreshOnError) router.refresh();
    } catch {
      setError({ message: "Vi får ikke kontakt med Fleet akkurat nå. Prøv igjen om litt." });
      if (refreshOnError) router.refresh();
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  }
  return { onSubmit, error, busy };
}

// shortcut: the detail is fleet-control's English message; #2864 tracks translating it.
export const ActionError = ({ error }: { error?: FleetError }) =>
  error ? (
    <Alert variant="error" size="small" role="alert">
      <VStack gap="space-8">
        <BodyShort>{error.message}</BodyShort>
        {error.detail && (
          <ReadMore header="Detaljer" size="small">
            <span lang="en">{error.detail}</span>
          </ReadMore>
        )}
      </VStack>
    </Alert>
  ) : null;

export type FieldErrors = Record<string, string | undefined>;

/**
 * A form whose submit button asks first in a Modal. The Modal's button submits the form,
 * so the request and its error handling stay those of useFleetPost.
 */
export function ConfirmForm({
  onSubmit,
  heading,
  question,
  confirm,
  confirmModal = confirm,
  variant = "danger",
  busy,
  children,
  fields,
  validate,
}: {
  /** The button in the Modal, when the opening one ends in «…». */
  confirmModal?: string;
  variant?: "danger" | "secondary";
  /** Inputs asked for in the Modal, such as the reason. They belong to the form through form={id}. */
  fields?: (formId: string, errors: FieldErrors) => ReactNode;
  /** Our own Norwegian messages by field name, shown through the field's `error`, in place of the browser's. */
  validate?: (data: FormData) => FieldErrors;
  onSubmit: (e: FormEvent<HTMLFormElement>) => void;
  heading: string;
  question: ReactNode;
  confirm: string;
  busy: boolean;
  children: ReactNode;
}) {
  const form = useRef<HTMLFormElement>(null);
  const [open, setOpen] = useState(false);
  const [errors, setErrors] = useState<FieldErrors>({});
  const modal = useRef<HTMLDialogElement>(null);
  const id = useId();
  useEffect(() => {
    if (open) modal.current?.querySelector<HTMLElement>("input:not([type=hidden]), textarea")?.focus();
  }, [open]);
  return (
    <form ref={form} id={id} onSubmit={onSubmit}>
      <VStack gap="space-8" align="start">
        {children}
        <Button
          type="button"
          variant={variant}
          loading={busy}
          className="w-full md:w-auto"
          onClick={() => setOpen(true)}
        >
          {confirm}
        </Button>
      </VStack>
      <Modal
        ref={modal}
        open={open}
        onClose={() => {
          setOpen(false);
          setErrors({});
        }}
        header={{ heading }}
        width={typeof question === "string" ? "small" : "medium"}
      >
        <Modal.Body>
          <VStack gap="space-16">
            {typeof question === "string" ? <BodyLong>{question}</BodyLong> : question}
            {fields?.(id, errors)}
          </VStack>
        </Modal.Body>
        <Modal.Footer>
          <Button
            type="button"
            variant={variant === "danger" ? "danger" : "primary"}
            onClick={() => {
              const found = validate?.(new FormData(form.current!)) ?? {};
              setErrors(found);
              if (Object.keys(found).length || !form.current?.reportValidity()) return;
              form.current.requestSubmit();
              setOpen(false);
            }}
          >
            {confirmModal}
          </Button>
          <Button type="button" variant="secondary" onClick={() => setOpen(false)}>
            Avbryt
          </Button>
        </Modal.Footer>
      </Modal>
    </form>
  );
}
