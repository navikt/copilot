"use client";

import NextLink from "next/link";
import { useRouter } from "next/navigation";
import { useRef, useState, type ReactNode } from "react";
import {
  Alert,
  BodyShort,
  Box,
  Button,
  FormProgress,
  Heading,
  HStack,
  Link,
  Radio,
  RadioGroup,
  Select,
  Table,
  TextField,
  VStack,
} from "@navikt/ds-react";
import type { TeamApp } from "@/lib/fleet-control";
import {
  AUTH_LABEL,
  DATA_LABEL,
  EXTERNAL_STEPS,
  RISK_LABEL,
  STEPS,
  effectiveRisk,
  emptyState,
  externalName,
  nameFromRegistry,
  toRegistryOnlySpec,
  toSpec,
  validateExternalStep,
  validateStep,
  type WizardState,
} from "@/lib/fleet-wizard";
import { FleetTable } from "../fleet-ui";
import { AddressField, AppField, AuthFields, DataFields, RegistryFields, ToolsFields } from "../server-fields";

/** Which step a field from /api/fleet belongs to, so a refused submit opens that step. */
const FIELD_STEP: Record<string, number> = {
  name: 1,
  app: 2,
  url: 3,
  tools: 4,
  defaultRisk: 4,
  rosRef: 4,
  dataCategory: 5,
  readme: 5,
  regName: 5,
  regTitle: 5,
  regDescription: 5,
  websiteUrl: 5,
  repoUrl: 5,
  tags: 5,
  extraRemotes: 5,
};
const EXTERNAL_FIELD_STEP: Record<string, number> = {
  team: 1,
  name: 2,
  regName: 2,
  regTitle: 2,
  regDescription: 2,
  websiteUrl: 2,
  repoUrl: 2,
  tags: 2,
  extraRemotes: 2,
  dataCategory: 3,
  readme: 3,
  authMethod: 3,
  authNote: 3,
  rosRef: 4,
};

type Props = {
  teams: string[];
  team: string;
  /** null: the list from Nais is unavailable, so the app is typed in. */
  apps: TeamApp[] | null;
  requireRos: boolean;
  discoveryEnabled: boolean;
};

export function RegisterWizard({ teams, team, apps, requireRos, discoveryEnabled }: Props) {
  const router = useRouter();
  const [s, setS] = useState<WizardState>(() => emptyState(team));
  const [step, setStep] = useState(1);
  const [reached, setReached] = useState(1);
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [submit, setSubmit] = useState<{ busy?: boolean; error?: string; detail?: string; existing?: string }>({});
  // «Ekstern MCP-server»: registry only, no upstream; the Fleet name comes from the registry name.
  const [external, setExternal] = useState(false);
  const steps = external ? EXTERNAL_STEPS : STEPS;
  const last = steps.length;
  const opts = { requireRos };
  const validate = (n: number) => (external ? validateExternalStep(n, s) : validateStep(n, s, opts));
  // A changed field drops its own error; the others stay until the next «Neste».
  const set = (patch: Partial<WizardState>) => {
    if (external && patch.regName !== undefined) patch = { ...patch, name: nameFromRegistry(patch.regName) };
    setS((p) => ({ ...p, ...patch }));
    setErrors((e) => Object.fromEntries(Object.entries(e).filter(([k]) => !(k in patch))));
  };

  const go = (n: number) => {
    setErrors({});
    setStep(n);
    setReached((r) => Math.max(r, n));
  };
  const next = () => {
    const e = validate(step);
    setErrors(e);
    if (Object.keys(e).length === 0) go(step + 1);
  };

  const inFlight = useRef(false);
  async function send() {
    // A ref, not busy: a second click before the re-render must not send a second request.
    if (inFlight.current) return;
    inFlight.current = true;
    setSubmit({ busy: true });
    try {
      const res = await fetch("/api/fleet", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          action: "register",
          namespace: s.team,
          name: s.name,
          spec: external ? toRegistryOnlySpec(s) : toSpec(s),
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
      const fields = out.fields ?? {};
      const map = external ? EXTERNAL_FIELD_STEP : FIELD_STEP;
      const back = Math.min(...Object.keys(fields).map((f) => map[f] ?? last), last);
      // Only a path on this site: the link comes from fleet-control's text.
      const existing = out.existing?.startsWith("/fleet/mcp-servere/") ? out.existing : undefined;
      setSubmit({ error: out.error ?? "Noe gikk galt. Prøv igjen om litt.", detail: out.detail, existing });
      if (back < last) {
        setStep(back);
        setErrors(fields);
      }
    } catch {
      setSubmit({ error: "Vi får ikke kontakt med Fleet akkurat nå. Prøv igjen om litt." });
    } finally {
      inFlight.current = false;
    }
  }

  const allowed = s.tools.filter((t) => t.allowed);
  const fields = { s, set, errors };
  const route = `/mcp/${s.team}/${s.name || "navn"}`;

  return (
    <VStack gap="space-24" className="max-w-3xl">
      <FormProgress
        totalSteps={last}
        activeStep={step}
        interactiveSteps
        onStepChange={(n) => n <= reached && n !== step && go(n)}
      >
        {steps.map((label, i) => (
          <FormProgress.Step key={label} interactive={i + 1 <= reached}>
            {label}
          </FormProgress.Step>
        ))}
      </FormProgress>

      <Box background="default" borderColor="neutral-subtle" borderWidth="1" borderRadius="12" padding="space-24">
        <VStack gap="space-24">
          {step === 1 && (
            <>
              <Heading level="2" size="medium">
                {external ? "Type og team" : "Navn"}
              </Heading>
              <RadioGroup
                legend="Hvor kjører MCP-serveren?"
                value={external ? "external" : "fleet"}
                onChange={(v: string) => {
                  setExternal(v === "external");
                  setReached(1);
                  setErrors({});
                  setSubmit({});
                  set({ name: v === "external" ? nameFromRegistry(s.regName) : "" });
                }}
              >
                <Radio
                  value="fleet"
                  description="En app teamet ditt kjører på Nais. Trafikken går gjennom fleet-gateway, og dere velger hvilke verktøy som er tillatt."
                >
                  Kjører gjennom Fleet
                </Radio>
                <Radio
                  value="external"
                  description="En server som allerede er på nett, for eksempel hos en leverandør. Den kommer i MCP-registeret, så GitHub Copilot kan bruke den. Trafikken går ikke gjennom Fleet."
                >
                  Ekstern MCP-server
                </Radio>
              </RadioGroup>
              <Select
                label="Team"
                description="Teamet som har MCP-serveren."
                value={s.team}
                error={errors.team}
                onChange={(e) => {
                  set({ team: e.target.value, app: "", url: "" });
                  // The app list belongs to the team, so the page loads it again.
                  router.replace(`/fleet/registrer?team=${encodeURIComponent(e.target.value)}`, { scroll: false });
                }}
              >
                {teams.map((t) => (
                  <option key={t} value={t}>
                    {t}
                  </option>
                ))}
              </Select>
              {!external && (
                <>
                  <TextField
                    label="Navn på MCP-serveren"
                    description="Små bokstaver, tall og bindestrek. Blir en del av URL-en."
                    value={s.name}
                    error={errors.name}
                    onChange={(e) => set({ name: e.target.value.trim() })}
                    autoComplete="off"
                  />
                  <BodyShort>
                    URL-en blir <code>{route}</code>
                  </BodyShort>
                </>
              )}
            </>
          )}

          {external && step === 2 && (
            <>
              <Heading level="2" size="medium">
                Registeret
              </Heading>
              <RegistryFields {...fields} requireRos={requireRos} registryOnly requireRemotes />
              {externalName(s.regName, s.team) && (
                <Alert variant="info" size="small">
                  Navnet er utenfor prefikset til {s.team}. Team copilot må godkjenne det, og alle senere endringer.
                </Alert>
              )}
            </>
          )}

          {external && step === 3 && (
            <>
              <Heading level="2" size="medium">
                Data og innlogging
              </Heading>
              <DataFields {...fields} />
              <AuthFields {...fields} required />
            </>
          )}

          {external && step === 4 && (
            <>
              <Heading level="2" size="medium">
                ROS
              </Heading>
              <TextField
                label="Lenke til ROS"
                description="Risikovurderingen for å bruke MCP-serveren i Nav. Den dekker også avtalen med leverandøren."
                value={s.rosRef}
                error={errors.rosRef}
                onChange={(e) => set({ rosRef: e.target.value })}
                autoComplete="off"
                required
              />
            </>
          )}

          {external && step === 5 && (
            <>
              <Heading level="2" size="medium">
                Se over
              </Heading>
              <FleetTable aria-label="Det du sender inn">
                <Table.Body>
                  {(
                    [
                      ["Navn i registeret", s.regName.trim()],
                      ["Navn i Fleet", s.name],
                      ["Tittel", s.regTitle.trim() || "Ingen"],
                      ["Kort beskrivelse", s.regDescription.trim()],
                      ["Nettside", s.websiteUrl.trim() || "Ingen"],
                      ["Repo", s.repoUrl.trim() || "Ingen"],
                      ["Tagger", s.tags.trim() || "Ingen"],
                      [
                        "URL-er",
                        s.extraRemotes
                          .trim()
                          .split(/\s*\n\s*/)
                          .join(", "),
                      ],
                      ["Datakategori", DATA_LABEL[s.dataCategory]?.[0] ?? ""],
                      ["Beskrivelse", s.readme.trim() ? "Ja" : "Ingen"],
                      ["Innlogging", AUTH_LABEL[s.authMethod]?.[0] ?? ""],
                      ["Merknad om innlogging", s.authNote.trim() || "Ingen"],
                      ["ROS", s.rosRef],
                    ] as [string, ReactNode][]
                  ).map(([k, v]) => (
                    <Table.Row key={k}>
                      <Table.HeaderCell scope="row">{k}</Table.HeaderCell>
                      <Table.DataCell>{v}</Table.DataCell>
                    </Table.Row>
                  ))}
                </Table.Body>
              </FleetTable>
            </>
          )}

          {!external && step === 2 && (
            <>
              <Heading level="2" size="medium">
                Appen bak MCP-serveren
              </Heading>
              <AppField {...fields} apps={apps} />
              <Alert variant="info" size="small">
                Appen må slippe inn fleet-gateway i <code>accessPolicy.inbound</code>. Det sjekker vi i neste steg, når
                vi henter verktøyene.
              </Alert>
            </>
          )}

          {!external && step === 3 && (
            <>
              <Heading level="2" size="medium">
                Intern URL
              </Heading>
              <AddressField {...fields} discoveryEnabled={discoveryEnabled} onManual={next} />
            </>
          )}

          {!external && step === 4 && (
            <>
              <Heading level="2" size="medium">
                Verktøy og risiko
              </Heading>
              <ToolsFields {...fields} requireRos={requireRos} />
            </>
          )}

          {!external && step === 5 && (
            <>
              <Heading level="2" size="medium">
                Data og beskrivelse
              </Heading>
              <DataFields {...fields} />
              <RegistryFields {...fields} requireRos={requireRos} />
            </>
          )}

          {!external && step === 6 && (
            <>
              <Heading level="2" size="medium">
                Se over
              </Heading>
              <FleetTable aria-label="Det du sender inn">
                <Table.Body>
                  {(
                    [
                      ["URL", <code key="r">{route}</code>],
                      ["Appen bak MCP-serveren", s.app],
                      ["Intern URL", <code key="u">{s.url}</code>],
                      [
                        "Verktøy",
                        allowed.map((t) => `${t.name} (${RISK_LABEL[effectiveRisk(t, s.defaultRisk)]})`).join(", "),
                      ],
                      ["ROS", s.rosRef || "Ingen"],
                      ["Datakategori", DATA_LABEL[s.dataCategory]?.[0] ?? ""],
                      ["Beskrivelse", s.readme.trim() ? "Ja" : "Ingen"],
                      ["Navn i registeret", s.regName.trim() || "Ikke i registeret"],
                    ] as [string, ReactNode][]
                  ).map(([k, v]) => (
                    <Table.Row key={k}>
                      <Table.HeaderCell scope="row">{k}</Table.HeaderCell>
                      <Table.DataCell>{v}</Table.DataCell>
                    </Table.Row>
                  ))}
                </Table.Body>
              </FleetTable>
            </>
          )}

          {step === last && (
            <>
              <Alert variant="info" size="small">
                Når du sender inn, må team copilot godkjenne før MCP-serveren blir publisert.
              </Alert>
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
            </>
          )}

          <HStack
            gap="space-16"
            justify="space-between"
            className="border-t border-gray-200"
            paddingBlock="space-24 space-0"
          >
            <HStack gap="space-16">
              {step > 1 && (
                <Button variant="secondary" type="button" onClick={() => go(step - 1)}>
                  Forrige
                </Button>
              )}
              {step < last ? (
                <Button type="button" onClick={next}>
                  Neste
                </Button>
              ) : (
                <Button type="button" onClick={send} loading={submit.busy}>
                  Send til godkjenning
                </Button>
              )}
            </HStack>
            <Button as={NextLink} href="/fleet" variant="tertiary">
              Avbryt
            </Button>
          </HStack>
        </VStack>
      </Box>
    </VStack>
  );
}
