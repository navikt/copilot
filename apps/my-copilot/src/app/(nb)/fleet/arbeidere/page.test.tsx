import { describe, expect, it, vi } from "vitest";

vi.mock("next/navigation", () => ({
  notFound: vi.fn(() => {
    throw new Error("NEXT_NOT_FOUND");
  }),
}));
vi.mock("@/lib/fleet-control", () => ({
  requireFleet: vi.fn(),
  fleetApi: { runtimeBindings: vi.fn(), whoami: vi.fn() },
  fleetLoad: vi.fn(async () => ({ problem: "forbidden" })),
}));
vi.mock("../frame", () => ({ FleetFrame: () => null, fleetRobots: {} }));

import Page from "./page";

describe("/fleet/arbeidere", () => {
  it("is 404 for anyone outside the operator group", async () => {
    await expect(Page()).rejects.toThrow("NEXT_NOT_FOUND");
  });
});
