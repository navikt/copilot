import { render, screen } from "@testing-library/react";
import { vi } from "vitest";
import type { AgentProfile, MCPServer } from "@/lib/fleet-control";

vi.mock("next/navigation", () => ({ useRouter: () => ({ refresh: vi.fn() }), usePathname: () => "/fleet" }));

import { ConsumerAccess } from "./server-detail";
import { grantBasis, grantGiven } from "./agent";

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
    expect(screen.queryByRole("link", { name: "Endre tilgangsnivå" })).toBeNull();
    expect(screen.queryByRole("radio")).toBeNull();
    expect(screen.queryByRole("table", { name: "Agentprofiler med tilgang" })).toBeNull();
  });

  it("gives the owner team the link to change the level and, under «Åpen», the consumers", () => {
    render(<ConsumerAccess server={server("Open")} live owner consumers={consumers} />);
    expect(screen.getByRole("link", { name: "Endre tilgangsnivå" })).toHaveAttribute(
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
    expect(screen.getByText(/gjelder «Godkjenn alle»\.$/)).toBeInTheDocument();
  });

  it("says an expired widening must be sent again, not that it waits", () => {
    render(<ConsumerAccess server={server(undefined, "Open")} live owner expired />);
    expect(screen.queryByText("Venter på team copilot")).toBeNull();
    expect(screen.getByText(/Fristen for å godkjenne «Åpen» er ute/)).toBeInTheDocument();
  });

  it("shows the requested level of a server that is not published yet as waiting", () => {
    render(<ConsumerAccess server={server(undefined, "Open")} live={false} owner />);
    expect(screen.getByText("Åpen")).toBeInTheDocument();
    expect(screen.getByText("Venter på team copilot")).toBeInTheDocument();
    expect(screen.getByText(/Ingen versjon er publisert ennå/)).toBeInTheDocument();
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
    [{ granted: true, basis: "Consent" }, "Samtykke fra team-a"],
    [{ granted: true }, undefined],
    // A Level grant a narrowing took back from a pending generation: waiting, so no basis.
    [{ granted: false, basis: "Level" }, undefined],
  ])("%j is %s", (g, want) => expect(grantBasis(grants(g), ref)).toBe(want));

  it.each([
    // Taken back by a narrowing from a pending generation: no grantedAt, no reason, so waiting.
    [{ granted: false, basis: "Level" }, "tilgang ikke godkjent"],
    // A server revoke still wins over the Level basis.
    [{ granted: false, basis: "Level", grantedAt: "2026-12-01T00:00:00Z", reason: "ServerRevoked" }, "tilgang fjernet"],
    [{ granted: false, basis: "Level", reason: "ServerRevoked" }, "tilgang fjernet"],
  ])("grantGiven %j is %s", (g, want) => expect(grantGiven(grants(g), ref)).toBe(want));

  it("leaves out who granted a Level grant: no person did", () => {
    const g = grants({ granted: true, basis: "Level", grantedBy: { kind: "System", name: "fleet-control" } });
    expect(grantGiven(g, ref)).toBe("tilgang godkjent");
  });
});
