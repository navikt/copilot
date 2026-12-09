import type { Instrumentation } from "next";

export async function register() {
  if (process.env.NEXT_RUNTIME !== "nodejs") return;
  const { startHttpMetrics } = await import("@/lib/http-metrics");
  startHttpMetrics();
}

// Next.js calls this for every route handler, server action and server render
// that throws. "Failed to find Server Action" never gets here; the
// MyCopilotErrorLogs rule in .nais/app.yaml covers it.
// A stale client or probe posting a malformed Server Action ID is not our bug.
const BAD_SERVER_REFERENCE_ID = "The Server Reference ID did not match the expected format.";

export function requestErrorLevel(err: unknown): "warn" | "error" {
  return err instanceof Error && err.message.startsWith(BAD_SERVER_REFERENCE_ID) ? "warn" : "error";
}

export const onRequestError: Instrumentation.onRequestError = async (err, request, ctx) => {
  if (process.env.NEXT_RUNTIME !== "nodejs") return;
  const { recordRequestError } = await import("@/lib/metrics");
  const { getLoggerWithTraceContext } = await import("@/lib/logger");
  const { context } = await import("@opentelemetry/api");
  recordRequestError(ctx.routePath, ctx.routeType);
  getLoggerWithTraceContext(context.active())[requestErrorLevel(err)](
    { err, route: ctx.routePath, route_type: ctx.routeType, method: request.method },
    "Unhandled request error"
  );
};
