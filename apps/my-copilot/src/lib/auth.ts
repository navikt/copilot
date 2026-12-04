import { cache } from "react";
import { headers } from "next/headers";
import { notFound, redirect } from "next/navigation";
import { introspectToken, parseBearerToken } from "./introspect";

const loginEndpoint = "/oauth2/login";

export type User = {
  firstName: string;
  lastName: string;
  email: string;
  groups: string[];
};

export async function isAuthenticated(): Promise<boolean> {
  const user = await getUser(false);
  return user !== null;
}

const isMockUser = () => process.env.NODE_ENV === "development" && !process.env.NAIS_TOKEN_INTROSPECTION_ENDPOINT;

const getCachedClaims = cache(async () => {
  const token = parseBearerToken((await headers()).get("Authorization"));
  return token ? introspectToken(token) : null;
});

export const getUserOid = cache(async (): Promise<string | null> => {
  const oid = isMockUser() ? process.env.DEV_USER_OID : (await getCachedClaims())?.oid;
  return typeof oid === "string" && oid.trim() ? oid : null;
});

const getCachedUser = cache(async (): Promise<User | null> => {
  // In development without Texas configured, return mock user
  if (isMockUser()) {
    const email = process.env.DEV_USER_EMAIL ?? "dev@nav.no";
    const [firstName = "Dev", lastName = "User"] = email
      .split("@")[0]
      .split(".")
      .map((s) => s.charAt(0).toUpperCase() + s.slice(1));
    return {
      firstName,
      lastName,
      email,
      groups: (process.env.DEV_USER_GROUPS ?? "").split(",").filter(Boolean),
    };
  }

  const claims = await getCachedClaims();

  if (!claims) {
    return null;
  }

  // Names come as "Last, First" from Entra ID. For values without the expected
  // ", " separator (e.g. a mononym) fall back to using the whole name so the
  // firstName is never `undefined`.
  let firstName = "";
  let lastName = "";
  if (claims.name) {
    const parts = claims.name.split(", ");
    if (parts.length >= 2) {
      [lastName, firstName] = parts;
    } else {
      firstName = claims.name;
    }
  }
  const email = (claims.preferred_username ?? "").toLowerCase();
  const groups = claims.groups ?? [];

  return {
    firstName,
    lastName,
    email,
    groups,
  };
});

export async function getUser(shouldRedirect: boolean = true): Promise<User | null> {
  const user = await getCachedUser();

  if (!user && shouldRedirect) {
    redirect(loginEndpoint);
  }

  return user;
}

/**
 * Get the raw user token from the Authorization header.
 * This is needed for backend API calls that require token exchange.
 */
export async function getUserToken(): Promise<string | null> {
  // In development without Texas configured, return mock token
  if (isMockUser()) {
    return "mock-dev-token";
  }

  const authHeader = (await headers()).get("Authorization");
  return parseBearerToken(authHeader);
}

/**
 * True when the user is in the Nais team copilot's Entra ID group
 * (COPILOT_ADMIN_GROUP_ID). Fails closed when the variable is unset.
 */
export function isAdmin(user: User | null): boolean {
  const group = process.env.COPILOT_ADMIN_GROUP_ID;
  return !!user && !!group && user.groups.includes(group);
}

/**
 * Server-side guard for admin pages and route handlers: everyone but admins
 * gets 404, so the page does not reveal that it exists.
 */
export async function requireAdmin(): Promise<User> {
  const user = await getUser();
  if (!isAdmin(user)) notFound();
  return user!;
}

/**
 * The groups that make a user eligible for a Copilot seat: every listed claim
 * group except the admin group, which is in the claim only for requireAdmin.
 */
export function seatGroups(user: User): string[] {
  return user.groups.filter((g) => g !== process.env.COPILOT_ADMIN_GROUP_ID);
}

/** "First Last" from the login token, or undefined when the token has no name. */
export const fullName = (user: User | null): string | undefined =>
  [user?.firstName, user?.lastName].filter(Boolean).join(" ") || undefined;
