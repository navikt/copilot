import type { Metadata } from "next";
import { notFound } from "next/navigation";
import { BodyLong } from "@navikt/ds-react";
import { fleetApi, fleetLoad, requireFleet } from "@/lib/fleet-control";
import { FleetFrame, fleetRobots } from "../frame";
import { FleetProblemAlert, KortFortalt } from "../fleet-ui";
import { KillSwitches } from "./kill-switch";

const TITLE = "Nødstopp";
const DESCRIPTION = "Stopp Fleet-jobber for alle team eller ett team. Bare for operatørgruppen.";

const BREAK_GLASS =
  "Virker ikke denne siden, bruk break-glass i databasen. Fremgangsmåten står i README for fleet-control.";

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
        <FleetProblemAlert problem={result.problem} />
        <BodyLong>{BREAK_GLASS}</BodyLong>
      </FleetFrame>
    );
  const items = result.data.items;
  return (
    <FleetFrame title={TITLE} description={DESCRIPTION}>
      <KortFortalt>
        <BodyLong>
          {items.length === 0
            ? "Ingen stopp er på. Jobbene går som vanlig."
            : `${items.length === 1 ? "Én stopp er på" : `${items.length} stopp er på`}. Nye jobber som rammes, får nei, og jobber som kjører, stoppes innen ett minutt.`}
        </BodyLong>
        <BodyLong>{BREAK_GLASS}</BodyLong>
      </KortFortalt>
      <KillSwitches items={items} />
    </FleetFrame>
  );
}
