/**
 * Repo-tilgang (fleet-control RepositoryBinding, #3596): input checks and the
 * GitHub lookup the BFF uses. The repository id is always looked up here, never
 * taken from the browser.
 */

// GitHub's own rules: owner 1–39 of letters, digits and single inner hyphens; repo 1–100 of letters, digits, ., _ and -.
const OWNER = /^[A-Za-z0-9](?:[A-Za-z0-9]|-(?=[A-Za-z0-9])){0,38}$/;
const REPO = /^[A-Za-z0-9._-]{1,100}$/;

/** «owner/name» exactly: no URL, no whitespace, no «..», nothing else. */
export function parseRepo(input: string): { owner: string; name: string } | null {
  const parts = input.split("/");
  if (parts.length !== 2) return null;
  const [owner, name] = parts;
  if (!OWNER.test(owner) || !REPO.test(name) || name === "." || name.includes("..")) return null;
  return { owner, name };
}

// fleet-control's reasonText (servers_http.go), used by RepositoryBinding revocation: trimmed, 1 to 500 runes.
// shortcut: switch to lib/fleet/reason.ts once lane D (#3894) has merged
export const REASON_MAX = 500;
export const reasonOk = (raw: string) => {
  const t = raw.trim();
  return t.length > 0 && [...t].length <= REASON_MAX;
};

/** metadata.name: the repo as a DNS label plus a time suffix, since a revoked binding keeps its name. */
export function bindingName(repo: string, now = Date.now()): string {
  const suffix = now.toString(36);
  const base = repo
    .toLowerCase()
    .replace(/[^a-z0-9-]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 62 - suffix.length)
    .replace(/-+$/, "");
  return base ? `${base}-${suffix}` : `repo-${suffix}`;
}

export type GitHubRepo = { id: number; ownerId: number; fullName: string; defaultBranch: string };

export class RepoLookupError extends Error {
  constructor(public readonly kind: "notfound" | "unavailable") {
    super(`github lookup ${kind}`);
  }
}

const GITHUB = "https://api.github.com";

/**
 * One repository from GitHub's REST API, without a token: the same route as the
 * star count on /nav-pilot. Every failure throws; nothing is guessed.
 * shortcut: public repositories only and 60 calls an hour per IP, move to copilot-api's GitHub App for internal repos
 */
async function githubRepo(path: string, revalidate?: number): Promise<GitHubRepo> {
  let res: Response;
  try {
    res = await fetch(`${GITHUB}${path}`, {
      headers: { Accept: "application/vnd.github+json" },
      redirect: "error",
      signal: AbortSignal.timeout(5000),
      ...(revalidate ? { next: { revalidate } } : { cache: "no-store" }),
    });
  } catch {
    throw new RepoLookupError("unavailable");
  }
  if (res.status === 404) throw new RepoLookupError("notfound");
  if (!res.ok) throw new RepoLookupError("unavailable");
  const d = (await res.json().catch(() => null)) as {
    id?: unknown;
    full_name?: unknown;
    default_branch?: unknown;
    owner?: { id?: unknown } | null;
  } | null;
  const id = d?.id;
  const ownerId = d?.owner?.id;
  if (
    !Number.isSafeInteger(id) ||
    (id as number) <= 0 ||
    !Number.isSafeInteger(ownerId) ||
    (ownerId as number) <= 0 ||
    typeof d?.full_name !== "string" ||
    typeof d.default_branch !== "string"
  )
    throw new RepoLookupError("unavailable");
  return { id: id as number, ownerId: ownerId as number, fullName: d.full_name, defaultBranch: d.default_branch };
}

export const lookupRepo = (owner: string, name: string) =>
  githubRepo(`/repos/${encodeURIComponent(owner)}/${encodeURIComponent(name)}`);

/** The name for the list; null when GitHub does not answer, so the page shows the id. */
export const repoById = (id: number) =>
  githubRepo(`/repositories/${id}`, 3600).then(
    (r) => r.fullName,
    () => null
  );
