import { adminBudgetProxy } from "../proxy";

export async function GET(request: Request) {
  return adminBudgetProxy("raises", "/raises", request);
}
