import { getUser, getUserToken } from "@/lib/auth";
import { backendRequest, BackendApiError } from "@/lib/backend-api";
import { getLoggerWithTraceContext } from "@/lib/logger";
import { context } from "@opentelemetry/api";
import { NextResponse } from "next/server";

export async function POST(request: Request) {
  let body: unknown;
  try {
    body = await request.json();
  } catch {
    return NextResponse.json({ error: "invalid_request" }, { status: 400 });
  }

  if (typeof body !== "object" || body === null || Array.isArray(body)) {
    return NextResponse.json({ error: "invalid_request" }, { status: 400 });
  }
  const { page, item, useful } = body as Record<string, unknown>;
  if (typeof page !== "string" || typeof useful !== "boolean" || (item !== undefined && typeof item !== "string")) {
    return NextResponse.json({ error: "invalid_request" }, { status: 400 });
  }

  // Only forward an OBO token after Texas validates the session (see proxy.ts #1070).
  const user = await getUser(false);
  const token = user ? await getUserToken() : null;

  try {
    const data = await backendRequest<{ ok: boolean }>("/api/v1/feedback", token, {
      method: "POST",
      cache: "no-store",
      body: JSON.stringify({ page, item: item ?? "", useful }),
    });
    return NextResponse.json(data, { status: 200 });
  } catch (error) {
    if (error instanceof BackendApiError) {
      if (error.status >= 400 && error.status < 500) {
        return NextResponse.json({ error: error.code ?? "request_failed" }, { status: error.status });
      }
      if (error.status === 503) {
        return NextResponse.json({ error: error.code ?? "service_unavailable" }, { status: 503 });
      }
    }
    const log = getLoggerWithTraceContext(context.active());
    log.warn({ category: "feedback_upstream_failed" }, "copilot-api feedback call failed");
    return NextResponse.json({ error: "failed" }, { status: 502 });
  }
}
