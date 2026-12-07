import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { MCPServer } from "@/lib/fleet-control";

vi.mock("next/navigation", () => ({ useRouter: () => ({ refresh: vi.fn(), push: vi.fn() }) }));

import { TeamSections, TeamStats } from "./fleet-ui";

const server = (name: string, registry = false): MCPServer =>
  ({
    metadata: { namespace: "team-a", name },
    spec: registry
      ? { registry: { name: `no.nav.team-a/${name}`, remotes: [{ url: "https://x.example" }] } }
      : { upstream: { app: name, url: `http://${name}` } },
    status: { publishedGeneration: 1, conditions: [{ type: "Published", status: "True" }] },
  }) as unknown as MCPServer;

const team = { team: "team-a", servers: [server("both"), server("prod-only")], agents: [] };
const dev = [server("both"), server("dev-only")];

afterEach(cleanup);

describe("team overview environments", () => {
  it("shows exactly the old lists without the dev plane", () => {
    const { container } = render(<TeamSections teams={[team]} />);
    expect(screen.queryByLabelText("Miljø")).toBeNull();
    expect(screen.queryByText("Dev")).toBeNull();
    expect(screen.queryByText("Prod")).toBeNull();
    expect(screen.queryByText("dev-only")).toBeNull();
    expect(container.textContent).not.toContain("Dev akkurat nå");
  });

  it("labels each server with its environments and lists dev-only servers", () => {
    render(<TeamSections teams={[team]} devServers={dev} />);
    const row = (name: string) => screen.getAllByRole("link", { name })[0].closest<HTMLElement>("tr,li")!;
    expect(within(row("both")).getByLabelText("Miljø").textContent).toBe("ProdDev");
    expect(within(row("prod-only")).getByLabelText("Miljø").textContent).toBe("Prod");
    expect(within(row("dev-only")).getByLabelText("Miljø").textContent).toBe("Dev");
    expect(screen.getByText("Kjører gjennom Fleet", { selector: "h3" })).toBeInTheDocument();
    expect(screen.getByText("Bare i registeret", { selector: "h3" })).toBeInTheDocument();
  });

  it("groups a registry-only dev server under Bare i registeret", () => {
    render(<TeamSections teams={[team]} devServers={[server("reg", true)]} />);
    expect(
      within(screen.getByRole("table", { name: "Bare i registeret: team-a" })).getByText("reg")
    ).toBeInTheDocument();
  });

  it("keeps a server with different classification per environment on separate rows", () => {
    render(<TeamSections teams={[team]} devServers={[server("both", true)]} />);
    const table = screen.getByRole("table", { name: "Bare i registeret: team-a" });
    expect(
      within(table)
        .getAllByLabelText("Miljø")
        .map((e) => e.textContent)
    ).toContain("Dev");
    const fleet = screen.getByRole("table", { name: "Kjører gjennom Fleet: team-a" });
    expect(
      within(fleet)
        .getAllByLabelText("Miljø")
        .map((e) => e.textContent)
    ).toContain("Prod");
  });

  it("does not call an unreachable dev plane an empty team", () => {
    render(<TeamSections teams={[{ ...team, servers: [] }]} devServers={null} />);
    expect(screen.getByText(/kontakt med Dev/)).toBeInTheDocument();
    expect(screen.queryByText(/har ingen MCP-servere ennå/)).toBeNull();
  });

  it("warns when dev does not answer and still lists prod", () => {
    render(<TeamSections teams={[team]} devServers={null} />);
    expect(screen.getByText(/kontakt med Dev/)).toBeInTheDocument();
    expect(screen.getAllByText("prod-only").length).toBeGreaterThan(0);
  });
});

describe("stat panels", () => {
  it("reserve the same two label lines in all five panels", () => {
    const { container } = render(<TeamStats servers={[]} />);
    const labels = container.querySelectorAll(String.raw`.min-h-\[2lh\]`);
    expect(labels).toHaveLength(5);
  });
});
