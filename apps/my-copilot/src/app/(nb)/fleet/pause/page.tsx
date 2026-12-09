import type { Metadata } from "next";
import { notFound } from "next/navigation";
import { BodyLong } from "@navikt/ds-react";
import { fleetApi, fleetLoad, requireFleet } from "@/lib/fleet-control";
import { FleetFrame, fleetRobots } from "../frame";
import { FleetProblemAlert, KortFortalt } from "../fleet-ui";
import { KillSwitches } from "./kill-switch";

const TITLE = "Pause";
const DESCRIPTION =
  "Pause agentøkter i Fleet for alle team eller ett team, eller deploy fra Git. Bare for team copilot.";

const BREAK_GLASS = "Bruk break-glass i databasen. Fremgangsmåten står i README for fleet-control.";

export const metadata: Metadata = { title: `${TITLE} – Fleet`, robots: fleetRobots };

/**
 * The kill switch button (00-helhet part 9 B1). Reads only the switches, never whoami or the team list, so it
 * works while Nais Console is down. fleet-control decides access from the groups claim; others get 404.
 */
export default async function KillSwitchPage() {
  requireFleet();
  const result = await fleetLoad(() => fleetApi.killSwitches());
  if ("problem" in result && result.problem === "forbidden") notFound();
  if ("problem" in result)
    return (
      <FleetFrame title={TITLE} description={DESCRIPTION}>
        {/* Unreadable is never shown as «off». */}
        <FleetProblemAlert problem={result.problem}>Pause virker ikke nå. {BREAK_GLASS}</FleetProblemAlert>
      </FleetFrame>
    );
  const items = result.data.items;
  return (
    <FleetFrame title={TITLE} description={DESCRIPTION}>
      <KortFortalt>
        <BodyLong>
          {items.length === 0
            ? "Ingen pause er på. Agentøktene går som vanlig."
            : `${items.length === 1 ? "Én pause er på" : `${items.length} pauser er på`}. Nye agentøkter som rammes, får nei, og kjøringer som pågår, stoppes innen ett minutt. Pause av deploy fra Git stopper ingen agentøkter.`}
        </BodyLong>
        <BodyLong>Virker ikke denne siden? {BREAK_GLASS}</BodyLong>
      </KortFortalt>
      <KillSwitches items={items} />
    </FleetFrame>
  );
}
