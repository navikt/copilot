import { getUser, getUserToken, isAdmin } from "@/lib/auth";
import { backendRequest, BackendApiError } from "@/lib/backend-api";
import { getLoggerWithTraceContext } from "@/lib/logger";
import { context } from "@opentelemetry/api";
import { NextResponse } from "next/server";

// Filters copilot-api accepts; anything else is dropped. copilot-api validates the values.
const PARAMS = ["month", "login", "status", "category", "team", "page"];
const noStore = { "Cache-Control": "no-store" };

export function requestAdminBudget<T>(path: string, token: string) {
  return backendRequest<T>(`/api/v1/admin/budget${path}`, token, { cache: "no-store" });
}

export function budgetNotFound() {
  return NextResponse.json({ error: "not_found" }, { status: 404, headers: noStore });
}

/**
 * Forwards one GET to copilot-api's admin budget routes (PRD #3254) with the
 * user's OBO token. Everyone but admins gets 404 here too; copilot-api checks
 * the admin group again. Responses carry GitHub logins, so nothing is cached.
 * `route` is the fixed route name for the log, never the query (it can hold a login).
 */
export async function adminBudgetProxy(route: string, path: string, request: Request) {
  if (!isAdmin(await getUser(false))) return budgetNotFound();
  const token = await getUserToken();
  if (!token) return NextResponse.json({ error: "unauthorized" }, { status: 401, headers: noStore });
  const query = new URLSearchParams();
  for (const [k, v] of new URL(request.url).searchParams) if (PARAMS.includes(k) && v) query.set(k, v);
  const qs = query.size ? `?${query}` : "";
  try {
    const data = await requestAdminBudget(`${path}${qs}`, token);
    return NextResponse.json(data, { headers: noStore });
  } catch (error) {
    const status = error instanceof BackendApiError ? error.status : 0;
    const code = error instanceof BackendApiError ? error.code : undefined;
    if (status >= 400 && status < 500) {
      return NextResponse.json({ error: code ?? "request_failed" }, { status, headers: noStore });
    }
    getLoggerWithTraceContext(context.active()).warn({ route, status, code }, "copilot-api admin budget call failed");
    return NextResponse.json({ error: code ?? "failed" }, { status: status === 503 ? 503 : 502, headers: noStore });
  }
}
