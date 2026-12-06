import { vi } from "vitest";
import { render, screen } from "@testing-library/react";

vi.mock("next/headers", () => ({ headers: vi.fn() }));
vi.mock("next/navigation", () => ({
  notFound: vi.fn(() => {
    throw new Error("NEXT_NOT_FOUND");
  }),
  redirect: vi.fn(),
}));

import AdminLayout from "./layout";
import AdminPage from "./page";
import CostPage from "./kostnad/page";
import MonthlyOwnerDraftPage from "./kostnad/manedsutkast/page";
import BudgetPage from "./budsjett/page";
import InactiveSeatsPage from "./ubrukte-lisenser/page";
import FeedbackPage from "./tilbakemeldinger/page";

describe("/admin", () => {
  const group = "11111111-2222-3333-4444-555555555555";
  beforeEach(() => {
    vi.unstubAllEnvs();
    vi.stubEnv("NODE_ENV", "development");
    vi.stubEnv("NAIS_TOKEN_INTROSPECTION_ENDPOINT", "");
    vi.stubEnv("COPILOT_ADMIN_GROUP_ID", group);
    vi.stubEnv("DEV_USER_GROUPS", "other");
  });

  it("gives a non-admin 404 in the layout and admin pages", async () => {
    await expect(AdminLayout({ children: null })).rejects.toThrow("NEXT_NOT_FOUND");
    await expect(AdminPage()).rejects.toThrow("NEXT_NOT_FOUND");
    await expect(CostPage()).rejects.toThrow("NEXT_NOT_FOUND");
    await expect(MonthlyOwnerDraftPage()).rejects.toThrow("NEXT_NOT_FOUND");
    await expect(BudgetPage({ searchParams: Promise.resolve({}) })).rejects.toThrow("NEXT_NOT_FOUND");
    await expect(InactiveSeatsPage()).rejects.toThrow("NEXT_NOT_FOUND");
    await expect(FeedbackPage({ searchParams: Promise.resolve({}) })).rejects.toThrow("NEXT_NOT_FOUND");
  });

  it("lets an admin through the layout", async () => {
    vi.stubEnv("DEV_USER_GROUPS", `other,${group}`);
    render(await AdminLayout({ children: "Admininnhold" }));
    expect(screen.getByText("Admininnhold")).toBeVisible();
  });
});
