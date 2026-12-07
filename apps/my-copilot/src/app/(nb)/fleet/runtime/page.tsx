import type { Metadata } from "next";
import { notFound } from "next/navigation";
import { BodyLong } from "@navikt/ds-react";
import { fleetApi, fleetLoad, requireFleet } from "@/lib/fleet-control";
import { FleetFrame, fleetRobots } from "../frame";
import { FleetProblemAlert, KortFortalt } from "../fleet-ui";
import { RuntimeBindings } from "./bindings";

const TITLE = "Runtime-tilgang";
const DESCRIPTION = "Hvilke runtime-arbeidere som kan hente agentjobbene til hvilke team. Bare for operatørgruppen.";

export const metadata: Metadata = { title: `${TITLE} – Fleet`, robots: fleetRobots };

/** RuntimeBinding (#3603). fleet-control decides access from the groups claim, like /fleet/nodstopp; others get 404. */
export default async function RuntimeBindingPage() {
  requireFleet();
  const result = await fleetLoad(async () => {
    const list = await fleetApi.runtimeBindings();
    // Only hides «Godkjenn» from the proposer; fleet-control checks by oid. Without whoami it stays hidden.
    const me = await fleetApi.whoami().then(
      (m) => m.name,
      () => undefined
    );
    return { items: list.items, me };
  });
  if ("problem" in result && result.problem === "forbidden") notFound();
  if ("problem" in result)
    return (
      <FleetFrame title={TITLE} description={DESCRIPTION}>
        <FleetProblemAlert problem={result.problem} />
      </FleetFrame>
    );
  const waiting = result.data.items.filter((b) => b.status.phase === "proposed").length;
  return (
    <FleetFrame title={TITLE} description={DESCRIPTION}>
      <KortFortalt>
        <BodyLong>
          En arbeider får bare agentjobber fra team som en godkjent tilgang nevner. Klient-ID-en må også stå i
          FLEET_RUNTIME_CLIENT_IDS.
        </BodyLong>
        <BodyLong>
          {waiting === 0
            ? "Ingen forslag venter på godkjenning."
            : `${waiting === 1 ? "Ett forslag venter" : `${waiting} forslag venter`} på godkjenning fra en annen i operatørgruppen.`}
        </BodyLong>
      </KortFortalt>
      <RuntimeBindings items={result.data.items} me={result.data.me} />
    </FleetFrame>
  );
}
