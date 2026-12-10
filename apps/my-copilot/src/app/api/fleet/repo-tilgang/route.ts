import { NextResponse } from "next/server";
import { getUser, getUserToken } from "@/lib/auth";
import { FleetControlError, fleetApi, requireFleet } from "@/lib/fleet-control";
import { isName, isSameOrigin } from "@/lib/fleet-names";
import { RepoLookupError, bindingName, lookupRepo, parseRepo, reasonOk } from "@/lib/fleet/repo-tilgang";

/**
 * Repo-tilgang writes for /fleet/repo-tilgang: look up, create and revoke a
 * RepositoryBinding. The team must be one of the person's own teams from
 * fleet-control, and the repository id comes from GitHub, never the browser.
 * fleet-control checks membership again with the OBO token.
 */
const fail = (error: string, status: number, fields?: Record<string, string>) =>
  NextResponse.json({ error, fields }, { status });

const BAD_REPO = "Skriv repoet som eier/navn, for eksempel navikt/copilot. Ikke lim inn en URL.";
const NOT_NAVIKT = "Bare repoer i navikt kan få tilgang.";
const REPO_MESSAGES: Record<RepoLookupError["kind"], [string, number]> = {
  notfound: ["Fant ikke repoet på GitHub. Sjekk navnet.", 404],
  unavailable: ["Vi får ikke slått opp repoet på GitHub akkurat nå. Prøv igjen om litt.", 503],
};

/** Our own text by status and reason; fleet-control's message is never shown. */
function fleetFailure(err: unknown) {
  const e = err instanceof FleetControlError ? err : null;
  if (e?.status === 409 && e.reason === "RepositoryAlreadyBound")
    return fail("Teamet har allerede tilgang til dette repoet.", 409);
  if (e?.status === 409) return fail("Noen har endret dette samtidig. Last inn siden på nytt.", 409);
  if (e?.status === 422)
    return e.fields.includes("spec.repositoryOwnerID")
      ? fail("Bare repoer i navikt kan få tilgang.", 422)
      : e.fields.includes("spec.defaultBranch")
        ? fail("Ugyldig branch.", 422, { defaultBranch: "Skriv et branchnavn, for eksempel main." })
        : fail("Fleet godtok ikke endringen. Sjekk feltene og prøv igjen.", 422);
  if (e?.status === 400) return fail("Fleet godtok ikke endringen. Last inn siden på nytt og prøv igjen.", 400);
  if (e?.status === 401) return fail("Logg inn på nytt og prøv igjen.", 401);
  if (e?.status === 403 || e?.status === 404) return fail("Du har ikke tilgang til dette teamet i Fleet.", 403);
  return fail("Vi får ikke kontakt med Fleet akkurat nå. Prøv igjen om litt.", 503);
}

export async function POST(request: Request) {
  requireFleet();
  const token = await getUserToken();
  if (!(await getUser(false)) || !token) return fail("Logg inn på nytt og prøv igjen.", 401);
  if (!isSameOrigin(request.headers))
    return fail("Vi kunne ikke bekrefte at skjemaet kom fra denne siden. Last inn siden på nytt.", 403);
  const b = (await request.json().catch(() => null)) as Record<string, unknown> | null;
  const str = (k: string) => (typeof b?.[k] === "string" ? (b[k] as string) : "");
  const action = str("action");
  const team = str("team");
  if (!isName(team)) return fail("Velg et team.", 400);
  try {
    // The team is only ever one of the person's own: never trust the form's value alone.
    const me = await fleetApi.whoami();
    if (!me.teams.includes(team)) return fail("Du er ikke medlem av dette teamet.", 403);
    const href = `/fleet/repo-tilgang?team=${team}`;

    if (action === "lookup" || action === "create") {
      const repo = parseRepo(str("repository"));
      if (!repo) return fail(BAD_REPO, 400, { repository: BAD_REPO });
      if (repo.owner.toLowerCase() !== "navikt") return fail(NOT_NAVIKT, 400, { repository: NOT_NAVIKT });
      let gh;
      try {
        gh = await lookupRepo(repo.owner, repo.name, token);
      } catch (err) {
        const [msg, status] = REPO_MESSAGES[err instanceof RepoLookupError ? err.kind : "unavailable"];
        return fail(msg, status, { repository: msg });
      }
      if (action === "lookup") return NextResponse.json({ fullName: gh.fullName, defaultBranch: gh.defaultBranch });
      const defaultBranch = str("defaultBranch").trim() || gh.defaultBranch;
      await fleetApi.createRepoBinding(team, bindingName(repo.name), {
        repositoryID: gh.id,
        repositoryOwnerID: gh.ownerId,
        namespace: team,
        defaultBranch,
      });
      return NextResponse.json({ href });
    }

    if (action === "revoke") {
      const name = str("name");
      if (!isName(name)) return fail("Last inn siden på nytt.", 400);
      const reason = str("reason");
      if (!reasonOk(reason)) return fail("Skriv en begrunnelse på 1 til 500 tegn.", 400, { reason: "1 til 500 tegn." });
      await fleetApi.revokeRepoBinding(team, name, reason.trim());
      return NextResponse.json({ href });
    }
    return fail("Last inn siden på nytt.", 400);
  } catch (err) {
    return fleetFailure(err);
  }
}
