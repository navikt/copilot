import { render, screen } from "@testing-library/react";
import { vi } from "vitest";
import type { AgentProfile } from "@/lib/fleet-control";

vi.mock("next/navigation", () => ({ useRouter: () => ({ refresh: vi.fn() }), usePathname: () => "/fleet" }));

import { ProfileQueue } from "./profile-queue";

// Fake values only: the repo is public.
const profile = (principal: string): AgentProfile => ({
  metadata: { namespace: "team-a", name: "agent" },
  spec: { principal } as AgentProfile["spec"],
  status: {
    pending: { generation: 4, submittedBy: { kind: "User", name: "A111111", displayName: "Ola Nordmann" } },
  },
});

describe("ProfileQueue", () => {
  it("shows nothing to someone outside team copilot", () => {
    const { container } = render(<ProfileQueue result={{ problem: "forbidden" }} />);
    expect(container).toBeEmptyDOMElement();
  });

  it("says so when no profile waits", () => {
    render(<ProfileQueue result={{ data: { items: [] } }} />);
    expect(screen.getByText("Ingen agentprofiler venter på team copilot.")).toBeInTheDocument();
  });

  it("lists profile, team, type, submitter by name and version, never the NAV ident", () => {
    render(<ProfileQueue result={{ data: { items: [profile("Autonomous")] } }} />);
    expect(screen.getByRole("link", { name: "agent" })).toHaveAttribute("href", "/fleet/agenter/team-a/agent");
    const row = screen.getByText(/Team: team-a/);
    expect(row).toHaveTextContent("På vegne av team. Versjon 4, sendt inn av Ola Nordmann.");
    expect(document.body).not.toHaveTextContent("A111111");
  });

  it("falls back to «en person» without a display name, never the ident", () => {
    const p = profile("Delegated");
    p.status.pending!.submittedBy = { kind: "User", name: "A111111" };
    render(<ProfileQueue result={{ data: { items: [p] } }} />);
    expect(screen.getByText(/Team: team-a/)).toHaveTextContent(
      "På vegne av person. Versjon 4, sendt inn av en person."
    );
    expect(document.body).not.toHaveTextContent("A111111");
  });

  it("shows other errors under the heading", () => {
    render(<ProfileQueue result={{ problem: "unavailable" }} />);
    expect(screen.getByRole("heading", { name: "Agentprofiler som venter på team copilot" })).toBeInTheDocument();
    expect(screen.getByText("Vi får ikke kontakt med Fleet akkurat nå")).toBeInTheDocument();
  });
});
