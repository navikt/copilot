"use client";

import NextLink from "next/link";
import { useRouter } from "next/navigation";
import { useRef, useState, type ReactNode } from "react";
import { Alert, BodyShort, Box, Button, Heading, HStack, Link, List, Tag, TextField, VStack } from "@navikt/ds-react";
import { ListItem } from "@navikt/ds-react/List";
import type { MCPServer, MCPServerSpec, TeamApp } from "@/lib/fleet-control";
import {
  changeTag,
  externalName,
  fromSpec,
  isRegistryOnly,
  formEntry,
  mergeHeld,
  specChanges,
  toRegistryOnlySpec,
  toSpec,
  validateRegistryOnly,
  validateStep,
  type WizardState,
} from "@/lib/fleet-wizard";
import { APPROVER } from "@/lib/fleet-approval";
import {
  AccessFields,
  AddressField,
  AppField,
  AuthFields,
  DataFields,
  RegistryFields,
  ToolsFields,
} from "./server-fields";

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
}: {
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
  const [submit, setSubmit] = useState<{ busy?: boolean; error?: string; detail?: string; existing?: string }>({});
  const set = (patch: Partial<WizardState>) => {
    setS((p) => ({ ...p, ...patch }));
    setErrors((e) => Object.fromEntries(Object.entries(e).filter(([k]) => !(k in patch))));
  };
  const fields = { s, set, errors };
  const spec = registryOnly ? toRegistryOnlySpec(s) : toSpec(s);
  const merged = spec.registry && mergeHeld(held?.registry, formEntry(spec.registry, held?.registry), true);
  const changes = specChanges(published, registryOnly ? { ...spec, registry: merged } : spec);
  // fleet-control escalates every change to an external name, except for team copilot's own servers. This page
  // does not know which team that is, so it says both.
  const external = registryOnly && externalName(spec.registry?.name ?? "", namespace);
  const approval = changes.some((c) => c.approval) || (external && changes.length > 0);

  const inFlight = useRef(false);
  async function send() {
    // A ref, not busy: a second click before the re-render must not send a second request.
    if (inFlight.current) return;
    const e = registryOnly
      ? validateRegistryOnly(s, requireRemotes)
      : Object.assign({}, ...[2, 3, 4, 5].map((n) => validateStep(n, s, { requireRos })));
    setErrors(e);
    if (Object.keys(e).length) return setSubmit({ error: "Rett feltene som er merket, og prøv igjen." });
    inFlight.current = true;
    setSubmit({ busy: true });
    try {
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
        existing?: string;
      };
      if (res.ok && out.href) {
        router.push(out.href);
        router.refresh();
        return;
      }
      setErrors(out.fields ?? {});
      // Only a path on this site: the link comes from fleet-control's text.
      const existing = out.existing?.startsWith("/fleet/mcp-servere/") ? out.existing : undefined;
      setSubmit({ error: out.error ?? "Noe gikk galt. Prøv igjen om litt.", detail: out.detail, existing });
    } catch {
      setSubmit({ error: "Vi får ikke kontakt med Fleet akkurat nå. Prøv igjen om litt." });
    } finally {
      inFlight.current = false;
    }
  }

  return (
    <VStack gap="space-24" className="max-w-3xl">
      <Section title="Team og navn">
        {registryOnly ? (
          <BodyShort>
            Denne MCP-serveren har ingen URL i fleet-gateway. Her kan du endre datakategori, innlogging, beskrivelse og
            oppføringen i MCP-registeret.
          </BodyShort>
        ) : (
          <BodyShort>
            Team og navn kan ikke endres, fordi de er en del av URL-en{" "}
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
          <Section title="App og URL">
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
        {registryOnly && <AuthFields {...fields} required={false} />}
      </Section>
      {!registryOnly && (
        <Section title="Tilgang for andre team">
          <AccessFields {...fields} />
        </Section>
      )}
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
            description="Nytt navn eller nye URL-er i registeret krever en ROS."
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
                      {changeTag(c, approval)}
                    </Tag>
                  </HStack>
                </ListItem>
              ))}
            </List>
            <Alert variant="info" size="small">
              {external
                ? `Navnet er utenfor prefikset til ${namespace}, så ${APPROVER} må godkjenne alle endringer. Er ${namespace} ${APPROVER}, publiseres endringer som ikke gir mer tilgang, med en gang.`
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
              {submit.existing && (
                <Link as={NextLink} href={submit.existing}>
                  Se MCP-serveren som har URL-en
                </Link>
              )}
              {submit.detail && (
                <BodyShort size="small" lang="en">
                  {submit.detail}
                </BodyShort>
              )}
            </VStack>
          </Alert>
        )}
        <HStack gap="space-16" justify="space-between">
          <Button type="button" onClick={send} loading={submit.busy} disabled={changes.length === 0}>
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
