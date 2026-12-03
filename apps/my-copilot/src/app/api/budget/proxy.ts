import { getUser, getUserToken } from "@/lib/auth";
import { backendRequest, BackendApiError, BackendResponseUnavailableError } from "@/lib/backend-api";
import { getLoggerWithTraceContext } from "@/lib/logger";
import { context } from "@opentelemetry/api";
import { NextResponse } from "next/server";

// Leave headroom beyond copilot-api's 30-second HTTP write deadline.
const RAISE_REQUEST_TIMEOUT_MS = 35_000;

/**
 * Forwards one call to copilot-api's budget raise endpoints (copilot#2704) with
 * the user's OBO token. Errors come back as `{ error: <backend code> }` with the
 * backend status, so the page can say what went wrong (not_open, cap_reached,
 * own_budget, profile_required, budget_writes_unavailable, ...).
 */
export async function budgetProxy(path: string, init: RequestInit = {}) {
  const user = await getUser(false);
  const token = await getUserToken();
  if (!user || !token) {
    return NextResponse.json({ error: "unauthorized" }, { status: 401 });
  }
  const isRaise = path === "/raises" && init.method === "POST";
  try {
    const data = await backendRequest<unknown>(`/api/v1/copilot/budget${path}`, token, {
      cache: "no-store",
      ...init,
      ...(isRaise ? { minTimeoutMs: RAISE_REQUEST_TIMEOUT_MS, trackWriteOutcome: true } : {}),
    });
    return NextResponse.json(data, { status: init.method === "POST" ? 201 : 200 });
  } catch (error) {
    if (error instanceof BackendApiError && error.status >= 400 && error.status < 500) {
      return NextResponse.json({ error: error.code ?? "request_failed" }, { status: error.status });
    }
    // Route, status and error code only: no user data in the log.
    const method = init.method ?? "GET";
    const log = getLoggerWithTraceContext(context.active());
    if (error instanceof BackendApiError) {
      log.warn({ method, path, status: error.status, code: error.code }, "copilot-api budget call failed");
      if (error.status === 502 || error.status === 503 || (isRaise && error.status === 504)) {
        if (error.code) return NextResponse.json({ error: error.code }, { status: error.status });
        if (isRaise) return pendingRaise();
      }
    } else if (isRaise && error instanceof BackendResponseUnavailableError) {
      log.warn({ method, path }, "copilot-api budget raise response unavailable");
      return pendingRaise();
    } else {
      log.warn({ method, path, err: error }, "copilot-api budget call threw");
    }
    return NextResponse.json({ error: "failed" }, { status: 502 });
  }
}

function pendingRaise() {
  return NextResponse.json({ error: "github_error", raise: { status: "pending" } }, { status: 502 });
}
