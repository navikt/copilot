/**
 * Backend API client with Azure AD OBO token exchange
 */
import { readCapped } from "./read-capped";

const COPILOT_API_URL = process.env.COPILOT_API_URL || "http://copilot-api";
const TOKEN_EXCHANGE_TIMEOUT_MS = 5000;
// In dev, allow more time for cold BigQuery queries to complete so the first
// render produces stable output (avoids Turbopack hash-mismatch reload loop
// while the backend cache is warming).
const BACKEND_REQUEST_TIMEOUT_MS = process.env.NODE_ENV === "development" ? 60000 : 15000;

function isLocalDev(): boolean {
  return !process.env.NAIS_CLUSTER_NAME && !process.env.NAIS_TOKEN_EXCHANGE_ENDPOINT;
}

/**
 * Error thrown when the backend API responds with a non-2xx status.
 * Carries the HTTP status so callers can handle specific cases gracefully
 * (e.g. a 404 from the seat endpoint means "user has no Copilot seat").
 */
export class BackendApiError extends Error {
  /** `code` is the last segment of the problem type, such as "cap_reached", when the backend sent one. */
  constructor(
    public readonly status: number,
    public readonly code?: string
  ) {
    super(`Backend API error (${status})`);
    this.name = "BackendApiError";
  }
}

export class BackendResponseUnavailableError extends Error {
  constructor(cause: unknown) {
    super("Backend response unavailable", { cause });
    this.name = "BackendResponseUnavailableError";
  }
}

function getCopilotApiAudience(): string {
  // Azure AD OBO audience format: api://<cluster>.<namespace>.<app-name>/.default
  // The /.default scope is required by Entra ID for OBO token exchange
  const cluster = process.env.NAIS_CLUSTER_NAME;
  if (!cluster) {
    throw new Error("NAIS_CLUSTER_NAME not configured — cannot determine backend API audience");
  }
  return `api://${cluster}.copilot.copilot-api/.default`;
}

interface TokenExchangeResponse {
  access_token: string;
  issued_token_type: string;
  token_type: string;
  expires_in: number;
}

async function fetchWithTimeout(
  input: RequestInfo | URL,
  init: RequestInit,
  timeoutMs: number,
  timeoutMessage: string
): Promise<Response> {
  const controller = new AbortController();
  const timeoutId = setTimeout(() => controller.abort(), timeoutMs);

  try {
    return await fetch(input, { ...init, signal: controller.signal });
  } catch (err) {
    if (err instanceof Error && err.name === "AbortError") {
      throw new Error(timeoutMessage);
    }
    throw err;
  } finally {
    clearTimeout(timeoutId);
  }
}

/**
 * Exchange user token for backend API OBO token via Texas sidecar.
 *
 * Uses in-flight promise deduplication (NOT React.cache) because this module
 * is imported by both RSC and Route Handlers. React.cache only works inside
 * the RSC render tree — using it here causes a Turbopack parse error:
 * "Expected ',', got 'async'" in Route Handler bundles.
 *
 * The pattern: collapse concurrent exchanges for the same user token into a
 * single request, then clear the promise so the next request cycle gets fresh tokens.
 */
let pendingExchange: { token: string; promise: Promise<string> } | null = null;

async function exchangeToken(userToken: string): Promise<string> {
  // Reuse in-flight exchange for the same token (covers parallel backendRequest calls)
  if (pendingExchange && pendingExchange.token === userToken) {
    return pendingExchange.promise;
  }

  const promise = doExchangeToken(userToken, getCopilotApiAudience());
  pendingExchange = { token: userToken, promise };

  try {
    return await promise;
  } finally {
    // Clear once resolved so next request cycle gets a fresh exchange
    if (pendingExchange?.promise === promise) {
      pendingExchange = null;
    }
  }
}

async function doExchangeToken(userToken: string, target: string, signal?: AbortSignal): Promise<string> {
  const endpoint = process.env.NAIS_TOKEN_EXCHANGE_ENDPOINT;
  if (!endpoint) {
    throw new Error("NAIS_TOKEN_EXCHANGE_ENDPOINT not configured");
  }

  const options = {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    redirect: "error" as const,
    body: JSON.stringify({
      identity_provider: "entra_id",
      target,
      user_token: userToken,
    }),
  };
  const response = signal
    ? await fetch(endpoint, { ...options, signal })
    : await fetchWithTimeout(endpoint, options, TOKEN_EXCHANGE_TIMEOUT_MS, "Token exchange timed out");

  if (!response.ok) {
    console.error(`Token exchange failed (${response.status})`);
    throw new Error(`Token exchange failed (${response.status})`);
  }

  const result: TokenExchangeResponse = signal ? JSON.parse(await readCapped(response)) : await response.json();
  return result.access_token;
}

/**
 * Call backend API with OBO token (or directly in local dev).
 * Passing null sends an unauthenticated request (for public-or-logged-in endpoints).
 */
async function backendRequest<T>(
  path: string,
  userToken: string | null,
  {
    minTimeoutMs = 0,
    trackWriteOutcome = false,
    ...options
  }: RequestInit & {
    minTimeoutMs?: number;
    trackWriteOutcome?: boolean;
  } = {}
): Promise<T> {
  const headers: Record<string, string> = {
    ...((options.headers as Record<string, string>) || {}),
    "Content-Type": "application/json",
  };

  if (userToken !== null) {
    if (!isLocalDev()) {
      const oboToken = await exchangeToken(userToken);
      headers.Authorization = `Bearer ${oboToken}`;
    } else {
      headers.Authorization = `Bearer ${userToken}`;
    }
  }

  try {
    const response = await fetchWithTimeout(
      `${COPILOT_API_URL}${path}`,
      { ...options, headers },
      Math.max(BACKEND_REQUEST_TIMEOUT_MS, minTimeoutMs),
      "Backend request timed out"
    );

    if (!response.ok) {
      const isClientError = response.status >= 400 && response.status < 500;
      const problem = (await response.json().catch((error: unknown) => {
        if (trackWriteOutcome && !isClientError && !(error instanceof SyntaxError)) throw error;
        return null;
      })) as { type?: unknown } | null;
      const type = typeof problem?.type === "string" ? problem.type : undefined;
      let code = type?.split("/errors/")[1];
      if (trackWriteOutcome && response.status >= 502 && response.status <= 504) {
        const prefix = "https://copilot-api.nav.no/errors/";
        code = type?.startsWith(prefix) ? type.slice(prefix.length) : undefined;
      }
      throw new BackendApiError(response.status, code);
    }

    return (await response.json()) as T;
  } catch (error) {
    if (!trackWriteOutcome || error instanceof BackendApiError) throw error;
    throw new BackendResponseUnavailableError(error);
  }
}

/**
 * Exchange the user token for an OBO token to another app in the copilot
 * namespace (e.g. copilot-survey). No in-flight deduplication: callers make one
 * call per request.
 */
function exchangeTokenFor(userToken: string, app: string): Promise<string> {
  const cluster = process.env.NAIS_CLUSTER_NAME;
  if (!cluster) {
    throw new Error("NAIS_CLUSTER_NAME not configured — cannot determine the audience");
  }
  return exchangeTokenForAudience(userToken, `api://${cluster}.copilot.${app}/.default`);
}

export const exchangeTokenForAudience = doExchangeToken;

// Export main functions
export { exchangeToken, exchangeTokenFor, backendRequest, fetchWithTimeout, isLocalDev };
