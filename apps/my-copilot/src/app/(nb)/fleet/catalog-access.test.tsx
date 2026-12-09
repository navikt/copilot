import { render, screen, within } from "@testing-library/react";
import { vi } from "vitest";
import type { CatalogEntry } from "@/lib/fleet-control";

vi.mock("next/navigation", () => ({ useRouter: () => ({ refresh: vi.fn() }), usePathname: () => "/fleet" }));

import { ServerReadOnly } from "./catalog";

// Fake values only: the repo is public.
const entry = (consumerAccess?: string, dataCategory?: string): CatalogEntry => ({
  metadata: { namespace: "team-x", name: "eksempel" },
  spec: { dataCategory, consumerAccess, allowedTools: ["sok"] },
  status: { publishedGeneration: 1, route: { path: "/mcp/team-x/eksempel" } },
});

const ASK = "team-x får forespørselen under «Til godkjenning» og godkjenner tilgangen, eller sier nei.";
const AUTO = "Agentprofilen får tilgang uten at team-x godkjenner.";
const READ = `Bruker agentprofilen bare verktøy med risikonivået «Leser», får den tilgang uten godkjenning. Ellers: ${ASK}`;

const step2 = (e: CatalogEntry) => {
  const { unmount } = render(<ServerReadOnly entry={e} myTeams={["team-y"]} />);
  const steps = within(screen.getByRole("heading", { name: "Be team-x om tilgang" }).parentElement!);
  const text = steps.getAllByRole("listitem")[1].textContent;
  unmount();
  return text;
};

describe("step 2 of «Be om tilgang» follows levelCovers", () => {
  it.each([
    ["Open", "Aapen", AUTO],
    ["Open", "Intern", AUTO],
    ["Open", "Fortrolig", ASK],
    ["ApproveWrites", "Intern", READ],
    ["ApproveWrites", "Fortrolig", ASK],
    ["ApproveWrites", undefined, ASK],
    ["ApproveWrites", "Ukjent", ASK],
    [undefined, "Intern", ASK],
  ])("%s with %s data", (access, category, want) => {
    expect(step2(entry(access, category))).toBe(want);
  });
});
