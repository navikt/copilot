import { Suspense, type ReactNode } from "react";
import { Alert, BodyShort, Box, Detail, Heading, HGrid, Skeleton, VStack } from "@navikt/ds-react";
import { visibleEnvironments, type Environment } from "@/lib/fleet-v1/env";
import { loadEnvironmentServer } from "@/lib/fleet-v1/page";
import { LinkButton } from "./nav";
import { ServerStatusTag, SubmittedAlert } from "./fleet-ui";
import { ENV_LABEL } from "./fleet-status";

function Shell({ env, id, tag, children }: { env: Environment; id: string; tag?: ReactNode; children: ReactNode }) {
  return (
    <Box
      as="section"
      aria-labelledby={id}
      background="default"
      borderColor="neutral-subtle"
      borderWidth="1"
      borderRadius="12"
      padding="space-24"
    >
      <VStack gap="space-16">
        <HGrid columns="1fr auto" gap="space-16" align="center">
          <Heading level="2" size="medium" id={id}>
            {ENV_LABEL[env]}
          </Heading>
          {tag}
        </HGrid>
        {children}
      </VStack>
    </Box>
  );
}

const Fact = ({ label, children }: { label: string; children: ReactNode }) => (
  <VStack gap="space-4">
    <Detail>{label}</Detail>
    <BodyShort>{children}</BodyShort>
  </VStack>
);

export async function EnvironmentSection({
  env,
  team,
  name,
  submitted,
}: {
  env: Environment;
  team: string;
  name: string;
  /** Show the receipt for the write that just went to this environment. */
  submitted?: boolean;
}) {
  const id = `miljo-${env}`;
  const label = ENV_LABEL[env];
  const result = await loadEnvironmentServer(env, team, name);
  if (result.state === "unavailable") {
    return (
      <Shell env={env} id={id}>
        <Alert variant="warning" size="small">
          Vi får ikke kontakt med {label} akkurat nå. Handlingene i {label} er slått av til det virker igjen. Last siden
          på nytt om litt.
        </Alert>
      </Shell>
    );
  }
  if (result.state === "notFound") {
    return (
      <Shell env={env} id={id}>
        <BodyShort>
          Serveren finnes ikke i {label}, eller du har ikke tilgang til den. Bare eierteamet og team copilot ser den.
        </BodyShort>
      </Shell>
    );
  }
  const { server, precondition } = result;
  const { publishedGeneration, pending, route } = server.status;
  return (
    <Shell env={env} id={id} tag={<ServerStatusTag server={server} />}>
      {submitted && <SubmittedAlert server={server} environment={env} />}
      <HGrid columns={{ xs: 1, sm: 3 }} gap="space-16">
        <Fact label="Publisert versjon">{publishedGeneration ? `Versjon ${publishedGeneration}` : "Ingen ennå"}</Fact>
        <Fact label="Utkast">{pending ? `Versjon ${pending.generation} venter` : "Ingen utkast"}</Fact>
        <Fact label="Rute">{route?.path ?? "Ingen rute"}</Fact>
      </HGrid>
      {env === "dev-gcp" && <BodyShort size="small">Dev er ikke i Copilot-registeret.</BodyShort>}
      {precondition && (
        <div>
          <LinkButton href={`/fleet/mcp-servere/${team}/${name}/endre?miljo=${env}`}>Endre i {label}</LinkButton>
        </div>
      )}
    </Shell>
  );
}

/**
 * Dev and Prod stacked, each loaded for itself: a slow or failed environment never holds up the other.
 * The switch off (see visibleEnvironments) leaves only the current environment, and nothing calls dev.
 */
export function ServerEnvironments({ team, name, submitted }: { team: string; name: string; submitted?: string }) {
  return (
    <VStack gap="space-16">
      {visibleEnvironments().map((env) => (
        <Suspense
          key={env}
          fallback={
            <Shell env={env} id={`miljo-${env}`}>
              <BodyShort role="status">Henter {ENV_LABEL[env]} …</BodyShort>
              <Skeleton variant="rounded" height={64} />
            </Shell>
          }
        >
          <EnvironmentSection env={env} team={team} name={name} submitted={env === submitted} />
        </Suspense>
      ))}
    </VStack>
  );
}
