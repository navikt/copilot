import { render, screen } from "@testing-library/react";
import { vi } from "vitest";
import type { AgentProfile, MCPServer } from "@/lib/fleet-control";

vi.mock("next/navigation", () => ({ useRouter: () => ({ refresh: vi.fn() }), usePathname: () => "/fleet" }));

import { ConsumerAccess } from "./server-detail";
import { grantBasis } from "./agent";

// Fake values only: the repo is public.
const server = (consumerAccess?: string, pendingAccess?: string): MCPServer =>
  ({
    metadata: { namespace: "team-a", name: "docs" },
    spec: { dataCategory: "Intern", consumerAccess },
    status: {
      publishedGeneration: 2,
      ...(pendingAccess !== undefined && {
        pending: { generation: 3, spec: { dataCategory: "Intern", consumerAccess: pendingAccess } },
      }),
    },
  }) as unknown as MCPServer;
const consumers = [{ namespace: "team-b", name: "studio" }];

describe("ConsumerAccess (F183)", () => {
  it("shows the level to someone outside the owner team, with no way to change it", () => {
    render(<ConsumerAccess server={server("Open")} live owner={false} consumers={consumers} />);
    expect(screen.getByText("Åpen")).toBeInTheDocument();
    // Guard: a non-owner never gets the choice or the consumer list.
    expect(screen.queryByRole("link", { name: "Endre nivå" })).toBeNull();
    expect(screen.queryByRole("radio")).toBeNull();
    expect(screen.queryByRole("table", { name: "Agentprofiler med tilgang" })).toBeNull();
  });

  it("gives the owner team the link to change the level and, under «Åpen», the consumers", () => {
    render(<ConsumerAccess server={server("Open")} live owner consumers={consumers} />);
    expect(screen.getByRole("link", { name: "Endre nivå" })).toHaveAttribute(
      "href",
      "/fleet/mcp-servere/team-a/docs/endre"
    );
    expect(screen.getByRole("table", { name: "Agentprofiler med tilgang" })).toHaveTextContent("team-bstudio");
  });

  it("lists no consumers under a stricter level", () => {
    render(<ConsumerAccess server={server("ApproveWrites")} live owner consumers={consumers} />);
    expect(screen.queryByRole("table", { name: "Agentprofiler med tilgang" })).toBeNull();
  });

  it("says when the consumer list could not be fetched", () => {
    render(<ConsumerAccess server={server("Open")} live owner consumers={null} />);
    expect(screen.getByText(/Vi fikk ikke hentet listen/)).toBeInTheDocument();
  });

  it("defaults to «Godkjenn alle» and shows a looser pending level as waiting for team copilot", () => {
    render(<ConsumerAccess server={server(undefined, "Open")} live owner={false} />);
    expect(screen.getByText("Godkjenn alle")).toBeInTheDocument();
    expect(screen.getByText("Venter på team copilot")).toBeInTheDocument();
    expect(screen.getByText(/Til da gjelder «Godkjenn alle»/)).toBeInTheDocument();
  });

  it("does not show a stricter pending level as waiting", () => {
    render(<ConsumerAccess server={server("Open", "ApproveAll")} live owner />);
    expect(screen.queryByText("Venter på team copilot")).toBeNull();
  });
});

describe("grantBasis (F183)", () => {
  const ref = { group: "fleet.nav.no", kind: "MCPServer", namespace: "team-a", name: "docs" };
  const grants = (g: object) => [{ serverRef: ref, ...g }] as NonNullable<AgentProfile["status"]["grants"]>;
  it.each([
    [{ granted: true, basis: "Level" }, "Gitt av nivået"],
    [{ granted: true, basis: "Consent" }, "Samtykke fra eierteamet"],
    [{ granted: true }, undefined],
    // A Level grant a narrowing took back from a pending generation: waiting, so no basis.
    [{ granted: false, basis: "Level" }, undefined],
  ])("%j is %s", (g, want) => expect(grantBasis(grants(g), ref)).toBe(want));
});
