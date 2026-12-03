import { NextResponse } from "next/server";
import { adminBudgetProxy } from "../../../proxy";

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

// copilot-api writes an audit row before it sends the text and answers 503 without text if it cannot.
// A malformed id gets the same 404 a non-admin gets, so nothing else reaches the backend path.
export async function GET(request: Request, { params }: { params: Promise<{ id: string }> }) {
  const { id } = await params;
  if (!UUID.test(id)) return NextResponse.json({ error: "not_found" }, { status: 404 });
  return adminBudgetProxy("free-text", `/raises/${id}/free-text`, request);
}
