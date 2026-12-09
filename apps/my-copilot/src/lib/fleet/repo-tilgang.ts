import { BackendApiError, backendRequest } from "@/lib/backend-api";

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

function repoFrom(d: Record<string, unknown> | null, ownerId: unknown): GitHubRepo {
  const id = d?.id;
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

/**
 * One navikt repository, private ones too, through copilot-api's GitHub App
 * with the person's OBO token. Every failure throws; nothing is guessed.
 */
export async function lookupRepo(owner: string, name: string, userToken: string): Promise<GitHubRepo> {
  let d: Record<string, unknown> | null;
  try {
    d = await backendRequest<Record<string, unknown>>(
      `/api/v1/fleet/repos/${encodeURIComponent(owner)}/${encodeURIComponent(name)}`,
      userToken,
      { cache: "no-store", redirect: "error" }
    );
  } catch (err) {
    throw new RepoLookupError(err instanceof BackendApiError && err.status === 404 ? "notfound" : "unavailable");
  }
  return repoFrom(d, d?.owner_id);
}

/** The name for the list, through copilot-api; null on any failure, so the page shows the id. */
export async function repoById(id: number, userToken: string): Promise<string | null> {
  if (!Number.isSafeInteger(id) || id <= 0) return null;
  try {
    const d = await backendRequest<Record<string, unknown>>(`/api/v1/fleet/repos/by-id/${id}`, userToken, {
      cache: "no-store",
      redirect: "error",
    });
    return repoFrom(d, d?.owner_id).fullName;
  } catch {
    return null;
  }
}
