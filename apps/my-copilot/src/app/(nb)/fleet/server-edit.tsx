"use client";

import NextLink from "next/link";
import { useRouter } from "next/navigation";
import { useState, type ReactNode } from "react";
import { Alert, BodyShort, Box, Button, Heading, HStack, List, Tag, TextField, VStack } from "@navikt/ds-react";
import { ListItem } from "@navikt/ds-react/List";
import type { MCPServer, MCPServerSpec, TeamApp } from "@/lib/fleet-control";
import {
  fromSpec,
  isRegistryOnly,
  formEntry,
  mergeHeld,
  specChanges,
  toRegistryOnlySpec,
  toSpec,
  validateRegistryOnly,
  validateStep,
  CLEARABLE_REGISTRY_FIELDS,
  type WizardState,
} from "@/lib/fleet-wizard";
import { hasCondition } from "@/lib/fleet-names";
import { APPROVER, approvalRule } from "@/lib/fleet-approval";
import { ENV_LABEL } from "./fleet-status";
import { AddressField, AppField, DataFields, RegistryFields, ToolsFields } from "./server-fields";

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <Box background="default" borderColor="neutral-subtle" borderWidth="1" borderRadius="12" padding="space-24">
      <VStack gap="space-16">
        <Heading level="2" size="medium">
          {title}
        </Heading>
        {children}
      </VStack>
    </Box>
  );
}

const V1_ERRORS: Record<string, string> = {
  stale_precondition: "Noen andre har endret serveren. Last inn siden på nytt og gjør endringen igjen.",
  approval_expired: "Versjonen som ventet, har utløpt. Last inn siden på nytt og send inn på nytt.",
  already_exists: "Serveren finnes allerede.",
  registry_name_taken: "Navnet i registeret er tatt. Velg et annet navn.",
  blocked: "Endringen er stoppet av en regel i Fleet. Be team copilot om hjelp.",
  forbidden: "Du har ikke lov til å endre denne serveren. Bare eierteamet kan det.",
  invalid_credentials: "Innloggingen er utløpt. Last inn siden på nytt og logg inn.",
  invalid_spec: "Fleet avviste innholdet. Sjekk feltene og prøv igjen.",
  request_too_large: "Endringen er for stor. Korte ned teksten og prøv igjen.",
  rate_limited: "Det er for mange endringer akkurat nå. Prøv igjen om litt.",
  not_found: "Serveren finnes ikke i dette miljøet, eller du har ikke tilgang.",
  write_outcome_unknown:
    "Vi vet ikke om endringen ble lagret. Last inn siden på nytt og sjekk serveren før du prøver igjen.",
};
// The codes Fleet answers with when the write did not happen; any other 5xx may come from a proxy.
const KNOWN = new Set([...Object.keys(V1_ERRORS), "dependency_unavailable"]);
const V1_FALLBACK = "Vi får ikke kontakt med Fleet akkurat nå. Prøv igjen om litt.";

/** The entry for the shared service, which keeps an omitted field: a field emptied in the form is sent as null. */
const withClears = (held: MCPServerSpec["registry"], next: MCPServerSpec["registry"]) =>
  next && {
    ...next,
    // An empty list where none is held would read as new remotes, and so need a ROS, in fleet-control.
    remotes: next.remotes?.length || held?.remotes ? next.remotes : undefined,
    ...Object.fromEntries(
      CLEARABLE_REGISTRY_FIELDS.filter((k) => {
        const had = held?.[k];
        return (Array.isArray(had) ? had.length > 0 : !!had) && !next[k];
      }).map((k) => [k, null])
    ),
  };

/**
 * The edit page (#3118): the wizard's fields on one page, then what changes against the published version and
 * whether team copilot must approve it. published undefined: nothing is published, so everything waits.
 */
export function EditServer({
  server,
  published,
  apps,
  requireRos,
  discoveryEnabled,
  environment,
  precondition,
}: {
  /** With environment and precondition (strings only, never a function: the page is a server component) the edit goes through /api/fleet/v1. */
  environment?: string;
  precondition?: string;
  server: MCPServer;
  published?: MCPServerSpec;
  apps: TeamApp[] | null;
  requireRos: boolean;
  discoveryEnabled: boolean;
}) {
  const router = useRouter();
  const { namespace, name } = server.metadata;
  const href = `/fleet/mcp-servere/${namespace}/${name}`;
  const held = server.status.pending?.spec ?? server.spec;
  const registryOnly = isRegistryOnly(held);
  const requireRemotes = registryOnly && !!held?.registry?.remotes?.length;
  const [s, setS] = useState<WizardState>(() => fromSpec(namespace, name, held));
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [submit, setSubmit] = useState<{ busy?: boolean; error?: string; detail?: string; unknown?: boolean }>({});
  const set = (patch: Partial<WizardState>) => {
    setS((p) => ({ ...p, ...patch }));
    setErrors((e) => Object.fromEntries(Object.entries(e).filter(([k]) => !(k in patch))));
  };
  const fields = { s, set, errors };
  const spec = registryOnly ? toRegistryOnlySpec(s) : toSpec(s);
  const merged = spec.registry && mergeHeld(held?.registry, formEntry(spec.registry, held?.registry), true);
  const changes = specChanges(published, registryOnly ? { ...spec, registry: merged } : spec);
  // Without upstream, a new server or a new name, new remotes or a removed ROS waits for team copilot in dev too
  // (as in fleet-control). Otherwise dev publishes at once, except for a revoked server; prod asks team copilot.
  const identity =
    registryOnly &&
    (!published ||
      published.registry?.name !== merged?.name ||
      JSON.stringify(published.registry?.remotes ?? []) !== JSON.stringify(merged?.remotes ?? []) ||
      (!!published.rosRef && published.rosRef !== spec.rosRef));
  const immediate = environment === "dev-gcp" && !hasCondition(server, "Revoked") && !identity;
  const approval = !immediate && changes.some((c) => c.approval);

  async function send() {
    const e = registryOnly
      ? validateRegistryOnly(s, requireRemotes)
      : Object.assign({}, ...[2, 3, 4, 5].map((n) => validateStep(n, s, { requireRos })));
    setErrors(e);
    if (Object.keys(e).length) return setSubmit({ error: "Rett feltene som er merket, og prøv igjen." });
    setSubmit({ busy: true });
    try {
      if (environment !== undefined) return await sendV1();
      const res = await fetch("/api/fleet", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          action: "edit",
          namespace,
          name,
          resourceVersion: server.metadata.resourceVersion ?? "",
          // null removes the entry; leaving registry out would keep the one fleet-control holds.
          spec: { ...spec, registry: spec.registry ?? null },
        }),
      });
      const out = (await res.json().catch(() => ({}))) as {
        href?: string;
        error?: string;
        detail?: string;
        fields?: Record<string, string>;
      };
      if (res.ok && out.href) {
        router.push(out.href);
        router.refresh();
        return;
      }
      setErrors(out.fields ?? {});
      setSubmit({ error: out.error ?? "Noe gikk galt. Prøv igjen om litt.", detail: out.detail });
    } catch {
      setSubmit({ error: "Vi får ikke kontakt med Fleet akkurat nå. Prøv igjen om litt." });
    }
  }

  async function sendV1() {
    // A success is a Fleet answer for this very server in this environment, nothing less.
    const wrote = (out: { items?: unknown[] } | null) => {
      const item = out?.items?.[0] as
        { environment?: string; data?: { environment?: string; team?: string; name?: string } } | undefined;
      return (
        out?.items?.length === 1 &&
        item?.environment === environment &&
        item?.data?.environment === environment &&
        item?.data?.team === namespace &&
        item?.data?.name === name
      );
    };
    const lost = () => setSubmit({ error: V1_ERRORS.write_outcome_unknown, unknown: true });
    let res: Response;
    try {
      res = await fetch(`/api/fleet/v1/mcpservers/${namespace}/${name}`, {
        method: "PUT",
        headers: { "Content-Type": "application/json", "Idempotency-Key": crypto.randomUUID() },
        // null removes the entry; left out, the service would keep the one the controller holds.
        body: JSON.stringify({
          environment,
          precondition,
          spec: {
            ...spec,
            registry: withClears(held?.registry, spec.registry) ?? null,
          },
        }),
      });
    } catch {
      return lost();
    }
    const out = (await res.json().catch(() => null)) as { items?: unknown[]; error?: { code?: string } } | null;
    // Only a Fleet answer that says what was written is a success; anything else may have been written.
    if (res.ok && wrote(out)) {
      router.push(`/fleet/mcp-servere/${namespace}/${name}?sendt=1&miljo=${environment}`);
      router.refresh();
      return;
    }
    const code = out?.error?.code ?? "";
    // No Fleet error code on a 5xx (a proxy timeout, say) leaves the outcome open.
    if (res.ok || code === "write_outcome_unknown" || (!KNOWN.has(code) && res.status >= 500)) return lost();
    setSubmit({ error: V1_ERRORS[code] ?? V1_FALLBACK });
  }

  return (
    <VStack gap="space-24" className="max-w-3xl">
      <Section title="Team og navn">
        {environment !== undefined && (
          <BodyShort>
            Du endrer serveren i <strong>{ENV_LABEL[environment] ?? environment}</strong>. Endringen gjelder bare det
            miljøet.
          </BodyShort>
        )}
        {registryOnly ? (
          <BodyShort>
            Denne MCP-serveren har ingen rute i fleet-gateway. Her kan du endre datakategori, beskrivelse og oppføringen
            i MCP-registeret.
          </BodyShort>
        ) : (
          <BodyShort>
            Team og navn kan ikke endres, fordi de er en del av adressen{" "}
            <code>
              /mcp/{namespace}/{name}
            </code>
            .
          </BodyShort>
        )}
        <HStack gap="space-16">
          <TextField label="Team" value={namespace} readOnly />
          <TextField label="Navn" value={name} readOnly />
        </HStack>
      </Section>
      {!registryOnly && (
        <>
          <Section title="App og adresse">
            <AppField {...fields} apps={apps} />
            <AddressField
              {...fields}
              discoveryEnabled={discoveryEnabled}
              onManual={() => document.getElementById("verktoy")?.scrollIntoView()}
            />
          </Section>
          <div id="verktoy">
            <Section title="Verktøy og risiko">
              <ToolsFields {...fields} requireRos={requireRos} />
            </Section>
          </div>
        </>
      )}
      <Section title="Data og beskrivelse">
        <DataFields {...fields} />
      </Section>
      <Section title="Registeret">
        <RegistryFields
          {...fields}
          requireRos={requireRos}
          registryOnly={registryOnly}
          requireRemotes={requireRemotes}
        />
        {registryOnly && (
          <TextField
            label="Lenke til ROS"
            description="Nytt navn eller nye adresser i registeret krever en ROS."
            value={s.rosRef}
            error={errors.rosRef}
            onChange={(e) => set({ rosRef: e.target.value })}
            autoComplete="off"
          />
        )}
      </Section>
      <Section title="Hva endres">
        {changes.length === 0 ? (
          <BodyShort>Ingen endringer mot den publiserte versjonen ennå.</BodyShort>
        ) : (
          <>
            <List size="small" aria-label="Endringer mot den publiserte versjonen">
              {changes.map((c) => (
                <ListItem key={c.text}>
                  <HStack gap="space-8" align="center">
                    <span>{c.text}</span>
                    <Tag size="xsmall" variant={c.approval ? "warning" : "neutral"}>
                      {c.approval && !immediate ? `Må godkjennes av ${APPROVER}` : "Publiseres med en gang"}
                    </Tag>
                  </HStack>
                </ListItem>
              ))}
            </List>
            <Alert variant="info" size="small">
              {immediate
                ? approvalRule("dev-gcp")
                : approval
                  ? `Endringen må godkjennes av ${APPROVER}. Til da gjelder versjonen som er publisert nå.`
                  : "Endringen gir ikke mer tilgang og publiseres med en gang."}
            </Alert>
          </>
        )}
        {submit.error && (
          <Alert variant="error" size="small">
            <VStack gap="space-8">
              <BodyShort>{submit.error}</BodyShort>
              {submit.detail && (
                <BodyShort size="small" lang="en">
                  {submit.detail}
                </BodyShort>
              )}
            </VStack>
          </Alert>
        )}
        {submit.unknown && (
          <Button type="button" variant="secondary" onClick={() => window.location.reload()}>
            Last inn siden og sjekk serveren
          </Button>
        )}
        <HStack gap="space-16" justify="space-between">
          <Button type="button" onClick={send} loading={submit.busy} disabled={changes.length === 0 || submit.unknown}>
            {approval ? "Send til godkjenning" : "Publiser endringen"}
          </Button>
          <Button as={NextLink} href={href} variant="tertiary">
            Avbryt
          </Button>
        </HStack>
      </Section>
    </VStack>
  );
}
