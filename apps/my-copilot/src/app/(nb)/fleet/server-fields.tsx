"use client";

// The fields the registration wizard and the edit page share (#3118): one WizardState, one set of words.
import NextLink from "next/link";
import { useState } from "react";
import {
  Alert,
  BodyShort,
  Button,
  Checkbox,
  ErrorMessage,
  Heading,
  HStack,
  Radio,
  RadioGroup,
  Select,
  Table,
  Tag,
  Textarea,
  TextField,
  VStack,
} from "@navikt/ds-react";
import type { TeamApp } from "@/lib/fleet-control";
import {
  ACCESS_LABEL,
  AUTH_LABEL,
  AUTH_METHODS,
  CONSUMER_ACCESS,
  DATA_CATEGORIES,
  DATA_LABEL,
  OPEN_REFUSED,
  openAllowed,
  RISKS,
  RISK_LABEL,
  TOOL_NAME,
  effectiveRisk,
  gatewayRemote,
  mergeDiscovered,
  type Risk,
  type WizardState,
  type WizardTool,
} from "@/lib/fleet-wizard";
import { DEV_NOTE } from "@/lib/fleet-approval";
import { DATA_HREF, EFFECT, LEVELS_HREF } from "@/lib/mcp-labels";
import { linkClass } from "@/components/nav-pilot/doc-page";
import { ToolDiscovery, pathOf } from "./server-form";

const RISK_HELP: Record<Risk, string> = {
  read: EFFECT.read.text,
  propose: EFFECT.propose.text,
  write: EFFECT.acts.text,
};

export type FieldProps = {
  s: WizardState;
  set: (patch: Partial<WizardState>) => void;
  errors: Record<string, string>;
};

/** The Nais app: a list from Nais, or a text field when the list is unavailable (null) or empty. */
export function AppField({ s, set, errors, apps }: FieldProps & { apps: TeamApp[] | null }) {
  // Same name in several environments is one app: upstream names the app, the cluster is Fleet's.
  const grouped = new Map<string, string[]>();
  for (const { name, environment } of apps ?? []) {
    const envs = grouped.get(name);
    if (envs) envs.push(environment);
    else grouped.set(name, [environment]);
  }
  const options = apps ? Array.from(grouped) : null;
  const pick = (app: string) => set({ app, url: app ? `http://${app}.${s.team}/mcp` : "" });
  if (options?.length && (!s.app || options.some(([n]) => n === s.app)))
    return (
      <Select
        label="Appen bak MCP-serveren"
        description={`Appene til ${s.team}, hentet fra Nais.`}
        value={s.app}
        error={errors.app}
        onChange={(e) => pick(e.target.value)}
      >
        <option value="">Velg app</option>
        {options.map(([name, envs]) => (
          <option key={name} value={name}>
            {name} ({envs.join(", ")})
          </option>
        ))}
      </Select>
    );
  return (
    <VStack gap="space-16">
      {!s.app && (
        <Alert variant="info" size="small">
          {apps
            ? `Fant ingen apper for ${s.team} i Nais. Skriv navnet på appen selv.`
            : "Vi fikk ikke hentet appene fra Nais. Skriv navnet på appen selv."}
        </Alert>
      )}
      <TextField
        label="Appen bak MCP-serveren"
        description="Navnet på appen i Nais, for eksempel kodeverk-mcp."
        value={s.app}
        error={errors.app}
        onChange={(e) => pick(e.target.value.trim())}
        autoComplete="off"
      />
    </VStack>
  );
}

/** The internal address and «Hent verktøy», which asks the app and address in the fields now. */
export function AddressField({
  s,
  set,
  errors,
  discoveryEnabled,
  onManual,
}: FieldProps & { discoveryEnabled: boolean; onManual: () => void }) {
  return (
    <VStack gap="space-16">
      <TextField
        label="Intern URL"
        description="URL-en i clusteret der MCP-serveren svarer, for eksempel http://min-app.mitt-team/mcp."
        value={s.url}
        error={errors.url}
        onChange={(e) => set({ url: e.target.value })}
        autoComplete="off"
      />
      {discoveryEnabled && (
        <ToolDiscovery
          namespace={s.team}
          app={s.app}
          path={pathOf(s.url.trim())}
          onTools={(found) => set({ tools: mergeDiscovered(s.tools, found) })}
          onManual={onManual}
        />
      )}
    </VStack>
  );
}

/** One row per tool: allowed, name, description and level. Rows stack into cards below sm. */
export function ToolsFields({ s, set, errors, requireRos }: FieldProps & { requireRos: boolean }) {
  const [newTool, setNewTool] = useState("");
  const [addError, setAddError] = useState<string>();
  const setTool = (name: string, patch: Partial<WizardTool>) =>
    set({ tools: s.tools.map((t) => (t.name === name ? { ...t, ...patch } : t)) });
  const writes = s.tools.some((t) => t.allowed && effectiveRisk(t, s.defaultRisk) === "write");

  function addTool() {
    const name = newTool.trim();
    if (!TOOL_NAME.test(name))
      return setAddError("Verktøynavn kan bare ha bokstaver, tall, _, . og -, høyst 128 tegn.");
    if (s.tools.some((t) => t.name === name)) return setAddError(`${name} står allerede i lista.`);
    set({ tools: [...s.tools, { name, allowed: true, risk: "" }] });
    setNewTool("");
    setAddError(undefined);
  }

  return (
    <VStack gap="space-24">
      <VStack gap="space-8">
        {s.tools.length > 0 ? (
          <Table size="small" role="table" className="max-md:!block">
            <caption className="text-left max-md:block">
              <BodyShort weight="semibold" spacing>
                Verktøy konsumentene får bruke
              </BodyShort>
              <BodyShort size="small" spacing>
                Kryss av for verktøyene som skal være med. Nye verktøy som kan endre noe, er ikke krysset av.
              </BodyShort>
            </caption>
            <Table.Header role="rowgroup" className="max-md:sr-only">
              <Table.Row role="row">
                <Table.HeaderCell role="columnheader" scope="col">
                  Tillatt
                </Table.HeaderCell>
                <Table.HeaderCell role="columnheader" scope="col">
                  Verktøy
                </Table.HeaderCell>
                <Table.HeaderCell role="columnheader" scope="col">
                  Beskrivelse
                </Table.HeaderCell>
                <Table.HeaderCell role="columnheader" scope="col">
                  Hva gjør verktøyet?
                </Table.HeaderCell>
              </Table.Row>
            </Table.Header>
            <Table.Body role="rowgroup" className="max-md:!block">
              {s.tools.map((t) => (
                <Table.Row
                  key={t.name}
                  role="row"
                  className="max-md:!grid max-md:grid-cols-[auto_minmax(0,1fr)] max-md:items-center"
                >
                  <Table.DataCell role="cell" className="max-md:!block max-md:border-0">
                    <Checkbox
                      hideLabel
                      size="small"
                      checked={t.allowed}
                      onChange={(e) => setTool(t.name, { allowed: e.target.checked })}
                    >
                      Tillat {t.name}
                    </Checkbox>
                  </Table.DataCell>
                  <Table.DataCell role="cell" className="max-md:!block max-md:border-0">
                    <HStack gap="space-8" align="center">
                      <code>{t.name}</code>
                      {t.destructive && (
                        <Tag variant="warning" size="xsmall">
                          Kan slette data
                        </Tag>
                      )}
                    </HStack>
                  </Table.DataCell>
                  <Table.DataCell role="cell" className="max-md:!block max-md:col-span-2 max-md:border-0">
                    <BodyShort size="small">{t.description ?? "–"}</BodyShort>
                  </Table.DataCell>
                  <Table.DataCell role="cell" className="max-md:!block max-md:col-span-2">
                    <Select
                      label={`Hva gjør ${t.name}?`}
                      hideLabel
                      size="small"
                      value={effectiveRisk(t, s.defaultRisk)}
                      onChange={(e) => setTool(t.name, { risk: e.target.value as Risk })}
                    >
                      {RISKS.map((r) => (
                        <option key={r} value={r}>
                          {RISK_LABEL[r]}
                        </option>
                      ))}
                    </Select>
                  </Table.DataCell>
                </Table.Row>
              ))}
            </Table.Body>
          </Table>
        ) : (
          <Alert variant="info" size="small">
            Ingen verktøy ennå. Hent dem fra MCP-serveren, eller legg dem til under.
          </Alert>
        )}
        {errors.tools && <ErrorMessage>{errors.tools}</ErrorMessage>}
      </VStack>

      <HStack gap="space-8" align="end">
        <TextField
          label="Legg til verktøy"
          description="Navnet slik MCP-serveren oppgir det."
          value={newTool}
          error={addError}
          onChange={(e) => setNewTool(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter") {
              e.preventDefault();
              addTool();
            }
          }}
          autoComplete="off"
        />
        <Button variant="secondary" type="button" onClick={addTool}>
          Legg til
        </Button>
      </HStack>

      <RadioGroup
        legend="Standardnivå"
        description={
          <>
            Gjelder verktøy du legger til selv, til du velger noe annet i tabellen.{" "}
            <NextLink href={LEVELS_HREF} className={linkClass}>
              Om verktøynivåene
            </NextLink>
          </>
        }
        value={s.defaultRisk}
        onChange={(v: Risk) => set({ defaultRisk: v })}
        error={errors.defaultRisk}
      >
        {RISKS.map((r) => (
          <Radio key={r} value={r} description={RISK_HELP[r]}>
            {RISK_LABEL[r]}
          </Radio>
        ))}
      </RadioGroup>

      <TextField
        label={requireRos && writes ? "Lenke til ROS" : "Lenke til ROS (valgfritt)"}
        description={
          requireRos
            ? "Verktøy som utfører noe, krever en ROS i prod."
            : "Verktøy som utfører noe, krever en ROS i prod. I dev kan du la feltet stå tomt."
        }
        value={s.rosRef}
        error={errors.rosRef}
        onChange={(e) => set({ rosRef: e.target.value })}
        autoComplete="off"
      />
    </VStack>
  );
}

/** Data category and the description. */
export function DataFields({ s, set, errors }: FieldProps) {
  return (
    <VStack gap="space-24">
      <RadioGroup
        legend="Hva slags data gir verktøyene ut?"
        description={
          <NextLink href={DATA_HREF} className={linkClass}>
            Om datakategoriene
          </NextLink>
        }
        value={s.dataCategory}
        onChange={(v: string) => set({ dataCategory: v })}
        error={errors.dataCategory}
      >
        {DATA_CATEGORIES.map((c) => (
          <Radio key={c} value={c} description={DATA_LABEL[c][1]}>
            {DATA_LABEL[c][0]}
          </Radio>
        ))}
      </RadioGroup>
      <Textarea
        label="Beskrivelse (valgfritt)"
        description="Fortell hva MCP-serveren gjør og hvordan den brukes. Du kan bruke Markdown. Høyst 64 KiB."
        value={s.readme}
        error={errors.readme}
        onChange={(e) => set({ readme: e.target.value })}
      />
    </VStack>
  );
}

/** spec.consumerAccess (F183): how other teams' agent profiles get access. Only the owner team reaches this form. */
export function AccessFields({ s, set, errors }: FieldProps) {
  const open = openAllowed(s.dataCategory);
  return (
    <RadioGroup
      legend="Hvordan får andre team tilgang?"
      description="Gjelder agentprofiler fra andre team. Agentprofiler fra deres eget team får alltid tilgang."
      value={s.consumerAccess || "ApproveAll"}
      onChange={(v: string) => set({ consumerAccess: v })}
      error={errors.consumerAccess}
    >
      {CONSUMER_ACCESS.map((a) => (
        <Radio
          key={a}
          value={a}
          disabled={a === "Open" && !open && s.consumerAccess !== "Open"}
          description={a === "Open" && !open ? `${ACCESS_LABEL[a][1]} ${OPEN_REFUSED}` : ACCESS_LABEL[a][1]}
        >
          {ACCESS_LABEL[a][0]}
        </Radio>
      ))}
    </RadioGroup>
  );
}

/**
 * The registry entry (#3330): how the server shows in the MCP registry GitHub Copilot reads. Empty name means no
 * entry. A new entry, a new name, tags or addresses need approval from team copilot; text and links publish at once.
 */
export function RegistryFields({
  s,
  set,
  errors,
  requireRos,
  registryOnly = false,
  requireRemotes = false,
}: FieldProps & { requireRos: boolean; registryOnly?: boolean; requireRemotes?: boolean }) {
  return (
    <VStack gap="space-16">
      <Heading level="3" size="small">
        Oppføring i MCP-registeret
      </Heading>
      <BodyShort>
        Registeret er der GitHub Copilot finner MCP-serveren. Endringer i navn, tagger og URL-er må godkjennes av team
        copilot. Tittel, beskrivelse, nettside og repo publiseres med en gang, om du ikke endrer noe som krever
        godkjenning i samme innsending. Oppføringen blir offentlig i registeret.{" "}
        {registryOnly
          ? "Bruk «Avpubliser» på serversiden hvis du vil fjerne oppføringen."
          : "La navnet stå tomt hvis serveren ikke skal ha en oppføring."}
      </BodyShort>
      {!requireRos && (
        <Alert variant="info" size="small">
          {DEV_NOTE}
        </Alert>
      )}
      <TextField
        label="Navn i registeret"
        description={
          registryOnly
            ? `For eksempel no.nav.${s.team || "team"}/navn, eller leverandørens navn, som com.atlassian/mcp. Delen etter skråstreken blir navnet i Fleet. Et navn utenfor no.nav.${s.team || "team"}/ og io.github.navikt/${s.team || "team"} må godkjennes av team copilot.`
            : `For eksempel no.nav.${s.team || "team"}/${s.name || "navn"}. Prefikset må være no.nav.${s.team || "team"}/ eller io.github.navikt/${s.team || "team"}.`
        }
        required={registryOnly}
        value={s.regName}
        error={errors.regName}
        onChange={(e) => set({ regName: e.target.value })}
        autoComplete="off"
      />
      <TextField
        label="Tittel (valgfritt)"
        value={s.regTitle}
        error={errors.regTitle}
        onChange={(e) => set({ regTitle: e.target.value })}
        autoComplete="off"
      />
      <TextField
        label="Kort beskrivelse"
        description="Høyst 100 tegn. Vises i registeret."
        value={s.regDescription}
        error={errors.regDescription}
        maxLength={100}
        onChange={(e) => set({ regDescription: e.target.value })}
        autoComplete="off"
      />
      <TextField
        label="Nettside (valgfritt)"
        description="URL-en må begynne med https://."
        value={s.websiteUrl}
        error={errors.websiteUrl}
        onChange={(e) => set({ websiteUrl: e.target.value })}
        autoComplete="off"
      />
      <TextField
        label="Repo (valgfritt)"
        description="URL-en må begynne med https://."
        value={s.repoUrl}
        error={errors.repoUrl}
        onChange={(e) => set({ repoUrl: e.target.value })}
        autoComplete="off"
      />
      <TextField
        label="Tagger (valgfritt)"
        description="Små bokstaver og bindestrek, skilt med komma. For eksempel developer-tools, nav-internal."
        value={s.tags}
        error={errors.tags}
        onChange={(e) => set({ tags: e.target.value })}
        autoComplete="off"
      />
      <Textarea
        label={registryOnly ? "URL-er" : "Flere URL-er (valgfritt)"}
        description={
          registryOnly
            ? "Én https-URL per linje."
            : `Én https-URL per linje. URL-en via fleet-gateway, ${gatewayRemote(s.team, s.name || "navn")}, legges til for deg.`
        }
        required={requireRemotes}
        value={s.extraRemotes}
        error={errors.extraRemotes}
        onChange={(e) => set({ extraRemotes: e.target.value })}
      />
    </VStack>
  );
}

/** spec.auth: how users sign in to a server without upstream. For the approver; never published. */
export function AuthFields({ s, set, errors, required }: FieldProps & { required: boolean }) {
  return (
    <VStack gap="space-16">
      <RadioGroup
        legend="Hvordan logger brukerne inn?"
        description="Team copilot ser dette når de godkjenner. Det blir ikke publisert."
        value={s.authMethod}
        onChange={(v: string) => set({ authMethod: v })}
        error={errors.authMethod}
        required={required}
      >
        {AUTH_METHODS.map((m) => (
          <Radio key={m} value={m} description={AUTH_LABEL[m][1]}>
            {AUTH_LABEL[m][0]}
          </Radio>
        ))}
      </RadioGroup>
      <Textarea
        label="Merknad om innlogging (valgfritt)"
        description="For eksempel hvilke tilganger tokenet trenger. Høyst 512 tegn. Ikke lim inn tokens eller passord."
        value={s.authNote}
        error={errors.authNote}
        maxLength={512}
        onChange={(e) => set({ authNote: e.target.value })}
      />
    </VStack>
  );
}
