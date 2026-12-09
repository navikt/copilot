import { NextResponse } from "next/server";
import type { NextRequest } from "next/server";
import { mightBeServerReferenceId } from "next/dist/shared/lib/server-reference-info";
import { introspectToken, parseBearerToken } from "@/lib/introspect";
import {
  PRIVATE_API_PATHS,
  PRIVATE_PAGE_PATHS,
  PUBLIC_API_PATHS,
  isPrivateApiPath,
  isPrivatePath,
} from "@/lib/private-paths";

export { PRIVATE_PAGE_PATHS, PRIVATE_API_PATHS, PUBLIC_API_PATHS, isPrivatePath };

// Next logs a malformed Server Action ID at error itself, which set off
// MyCopilotErrorLogs when probes sent "x". Use Next's own check so upgrades follow.

export async function proxy(request: NextRequest) {
  const actionId = request.headers.get("next-action");
  if (request.method === "POST" && actionId !== null && !mightBeServerReferenceId(actionId)) {
    return new NextResponse(null, { status: 400 });
  }

  // Next routes /%61pi/usage to the /api/usage handler, but nextUrl.pathname
  // keeps the escape. Match on the decoded path, as the router does.
  let pathname = request.nextUrl.pathname;
  try {
    pathname = decodeURIComponent(pathname);
  } catch {
    // Malformed escape: Next has no route for it either; the raw path decides.
  }

  const fleetV1 = pathname === "/api/fleet/v1/mcpservers" || pathname.startsWith("/api/fleet/v1/mcpservers/");
  if (fleetV1 && !process.env.FLEET_CONTROL_URL) {
    return NextResponse.json(
      { error: { code: "not_found" } },
      { status: 404, headers: { "Cache-Control": "no-store" } }
    );
  }

  if (process.env.NODE_ENV === "development" && !process.env.NAIS_TOKEN_INTROSPECTION_ENDPOINT) {
    return NextResponse.next();
  }

  if (!isPrivatePath(pathname)) {
    return NextResponse.next();
  }

  // Wonderwall sets the Authorization header, but does not strip one the client
  // sent itself, so the token is validated with Texas rather than trusted (#1070).
  // Pages still call getUser(), which introspects again: two Texas calls per
  // private request, accepted since Texas is a local sidecar.
  const token = parseBearerToken(request.headers.get("Authorization"));
  if (token && (await introspectToken(token))) {
    return NextResponse.next();
  }

  // Private API routes without a valid token: 401
  if (isPrivateApiPath(pathname)) {
    return fleetV1
      ? NextResponse.json(
          { error: { code: "invalid_credentials" } },
          { status: 401, headers: { "Cache-Control": "no-store" } }
        )
      : NextResponse.json({ error: "Unauthorized" }, { status: 401 });
  }

  // Private page routes without a valid token: redirect to Wonderwall login
  const loginUrl = new URL("/oauth2/login", request.url);
  loginUrl.searchParams.set("redirect", pathname + request.nextUrl.search);
  return NextResponse.redirect(loginUrl);
}

export const config = {
  matcher: [
    "/statistikk/:path*",
    "/innsikt/team/:path*",
    "/innsikt/forbruk/:path*",
    "/innsikt/bruk/:path*",
    "/innsikt/tilpasninger/:path*",
    "/innsikt/nav-pilot/:path*",
    "/innsikt/trender/:path*",
    "/innsikt/undersokelser/:path*",
    "/admin/:path*",
    "/fleet/:path*",
    "/adopsjon/:path*",
    "/kostnad/:path*",
    "/abonnement/:path*",
    "/min-side/:path*",
    "/nav-pilot/undersokelse/:path*",
    // /api/feedback handles its own optional auth and 1 KiB body cap; excluding
    // it here avoids Next cloning and buffering the POST body (up to 10 MiB).
    "/api/:path((?!feedback/?$).*)?",
    // An empty Next-Action header never matches: `has` needs a non-empty value.
    { source: "/:path((?!api/feedback/?$).*)?", has: [{ type: "header", key: "next-action" }] },
  ],
};
