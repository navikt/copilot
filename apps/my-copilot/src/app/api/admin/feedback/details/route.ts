import { NextResponse } from "next/server";
import { getUser, getUserToken, isAdmin } from "@/lib/auth";
import { backendRequest, BackendApiError } from "@/lib/backend-api";
import type { FeedbackDetails } from "@/lib/feedback-details";

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const headers = { "Cache-Control": "no-store" };

export async function GET(request: Request) {
  const id = new URL(request.url).searchParams.get("id") ?? "";
  if (!UUID.test(id) || !isAdmin(await getUser(false))) {
    return NextResponse.json({ error: "not_found" }, { status: 404, headers });
  }

  const token = await getUserToken();
  if (!token) return NextResponse.json({ error: "unauthorized" }, { status: 401, headers });

  try {
    const details = await backendRequest<FeedbackDetails>(`/api/v1/admin/feedback/details?id=${id}`, token, {
      cache: "no-store",
    });
    return NextResponse.json(details, { headers });
  } catch (error) {
    const status = error instanceof BackendApiError ? error.status : 502;
    return NextResponse.json({ error: "feedback_unavailable" }, { status, headers });
  }
}
