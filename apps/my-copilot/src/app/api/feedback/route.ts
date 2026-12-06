import { getUser, getUserToken } from "@/lib/auth";
import { backendRequest, BackendApiError, exchangeToken, isLocalDev } from "@/lib/backend-api";
import { getLoggerWithTraceContext } from "@/lib/logger";
import type { ReactionTotals } from "@/lib/news-reactions";
import { MAX_FEEDBACK_TEXT, type ToolTotals } from "@/lib/feedback-details";
import { context } from "@opentelemetry/api";
import { NextResponse } from "next/server";

const MAX_BODY_BYTES = 16 * 1024;

export async function GET(request: Request) {
  const page = new URL(request.url).searchParams.get("page");
  if (!page || page.length > 1024) {
    return NextResponse.json({ error: "invalid_request" }, { status: 400 });
  }
  try {
    const data = await backendRequest<ReactionTotals | ToolTotals>(
      `/api/v1/feedback?${new URLSearchParams({ page })}`,
      null,
      {
        cache: "no-store",
      }
    );
    return NextResponse.json(data, { headers: { "Cache-Control": "no-store" } });
  } catch (error) {
    return feedbackError(error);
  }
}

async function readBodyLimited(request: Request): Promise<string | null> {
  const contentLength = request.headers.get("content-length");
  if (contentLength !== null) {
    const declared = Number(contentLength);
    if (Number.isFinite(declared) && declared > MAX_BODY_BYTES) return null;
  }
  if (!request.body) return "";

  const reader = request.body.getReader();
  const chunks: Uint8Array[] = [];
  let total = 0;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      total += value.byteLength;
      if (total > MAX_BODY_BYTES) {
        await reader.cancel().catch(() => {});
        return null;
      }
      chunks.push(value);
    }
  } finally {
    reader.releaseLock();
  }

  const buf = new Uint8Array(total);
  let offset = 0;
  for (const chunk of chunks) {
    buf.set(chunk, offset);
    offset += chunk.byteLength;
  }
  return new TextDecoder().decode(buf);
}

export async function POST(request: Request) {
  let body: unknown;
  try {
    const raw = await readBodyLimited(request);
    if (raw === null) {
      return NextResponse.json({ error: "payload_too_large" }, { status: 413 });
    }
    body = JSON.parse(raw);
  } catch {
    return NextResponse.json({ error: "invalid_request" }, { status: 400 });
  }

  if (typeof body !== "object" || body === null || Array.isArray(body)) {
    return NextResponse.json({ error: "invalid_request" }, { status: 400 });
  }
  const { page, item, useful, freeText, shareUsage, usageSummary } = body as Record<string, unknown>;
  if (typeof page !== "string" || typeof useful !== "boolean" || (item !== undefined && typeof item !== "string")) {
    return NextResponse.json({ error: "invalid_request" }, { status: 400 });
  }
  if (freeText !== undefined && (typeof freeText !== "string" || Array.from(freeText).length > MAX_FEEDBACK_TEXT)) {
    return NextResponse.json({ error: "invalid_request" }, { status: 400 });
  }

  const hasAuthHeader = request.headers.has("authorization");
  let user = null;
  try {
    // Reactions from the article never use a session; explicit auth still fails closed.
    if (hasAuthHeader || !item?.startsWith("reaction:")) user = await getUser(false);
  } catch {
    return NextResponse.json({ error: "unauthorized" }, { status: 401 });
  }

  let authHeader: string | undefined;
  if (hasAuthHeader || user) {
    if (!user) {
      return NextResponse.json({ error: "unauthorized" }, { status: 401 });
    }
    try {
      const token = await getUserToken();
      if (!token) {
        return NextResponse.json({ error: "unauthorized" }, { status: 401 });
      }
      const bearer = isLocalDev() ? token : await exchangeToken(token);
      authHeader = `Bearer ${bearer}`;
    } catch {
      return NextResponse.json({ error: "unauthorized" }, { status: 401 });
    }
  }

  try {
    const data = await backendRequest<{ ok: boolean }>("/api/v1/feedback", null, {
      method: "POST",
      cache: "no-store",
      headers: authHeader ? { Authorization: authHeader } : undefined,
      body: JSON.stringify({
        page,
        item: item ?? "",
        useful,
        freeText,
        ...(shareUsage === true ? { shareUsage, usageSummary } : {}),
      }),
    });
    return NextResponse.json(data, { status: 200 });
  } catch (error) {
    return feedbackError(error);
  }
}

function feedbackError(error: unknown) {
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
