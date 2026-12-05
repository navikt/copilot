import { getUser, getUserToken } from "@/lib/auth";
import { backendRequest, BackendApiError } from "@/lib/backend-api";
import { NextResponse } from "next/server";

export interface GlobalBudgetResponse {
  totalConsumed: number;
  perUserBudget: number;
  activeUsers: number;
}

export async function GET() {
  const user = await getUser(false);
  const token = await getUserToken();

  if (!user || !token) {
    return NextResponse.json({ error: "Unauthorized" }, { status: 401 });
  }

  try {
    const budget = await backendRequest<GlobalBudgetResponse>("/api/v1/copilot/budget/global", token);
    return NextResponse.json(budget, {
      headers: { "Cache-Control": "private, max-age=1800" },
    });
  } catch (error) {
    if (error instanceof BackendApiError && error.status === 404) {
      return NextResponse.json({ error: "no_budget" }, { status: 404 });
    }
    if (error instanceof BackendApiError && error.status === 403) {
      // Only my-copilot's delegated token is allowed, so a 403 here means copilot-api's MY_COPILOT_CLIENT_ID is wrong or unset.
      console.error("[budget/global] copilot-api returned 403: check MY_COPILOT_CLIENT_ID in copilot-api's config");
      return NextResponse.json({ error: "forbidden" }, { status: 403 });
    }
    if (error instanceof BackendApiError && error.status === 503) {
      return NextResponse.json({ error: "unavailable" }, { status: 503 });
    }
    console.error("[budget/global] Failed to fetch global budget:", error);
    return NextResponse.json({ error: "failed_to_fetch_budget" }, { status: 500 });
  }
}
