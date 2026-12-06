import { adminBudgetProxy } from "../proxy";

export async function GET(request: Request) {
  return adminBudgetProxy("users", "/users", request);
}
