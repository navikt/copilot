import type { Metadata } from "next";
import { notFound } from "next/navigation";
import { BodyLong } from "@navikt/ds-react";
import { fleetApi, fleetLoad, requireFleet } from "@/lib/fleet-control";
import { runtimeBindingPhase } from "@/lib/fleet/conditions";
import { FleetFrame, fleetRobots } from "../frame";
import { FleetProblemAlert, KortFortalt } from "../fleet-ui";
import { RuntimeBindings } from "./bindings";

const TITLE = "Runtime-tilgang";
const DESCRIPTION = "Hvilke runtime-apper som kan hente agentjobbene til hvilke team. Bare for team copilot.";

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
  const waiting = result.data.items.filter((b) => runtimeBindingPhase(b) === "proposed").length;
  return (
    <FleetFrame title={TITLE} description={DESCRIPTION}>
      <KortFortalt>
        <BodyLong>
          En runtime-app får bare agentjobber fra team som en godkjent Runtime-tilgang nevner. Fleet må også kjenne
          klient-ID-en fra før.
        </BodyLong>
        <BodyLong>
          {waiting === 0
            ? "Ingen forslag venter på deg. Et forslag du har laget selv, må en annen på team copilot godkjenne."
            : `${waiting === 1 ? "Ett forslag venter" : `${waiting} forslag venter`} på godkjenning fra en annen på team copilot.`}
        </BodyLong>
      </KortFortalt>
      <RuntimeBindings items={result.data.items} me={result.data.me} />
    </FleetFrame>
  );
}
