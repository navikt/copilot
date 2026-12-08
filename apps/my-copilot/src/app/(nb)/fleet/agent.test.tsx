import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { vi } from "vitest";
import type { AgentProfile } from "@/lib/fleet-control";

const router = { push: vi.fn(), refresh: vi.fn(), replace: vi.fn() };
vi.mock("next/navigation", () => ({ useRouter: () => router }));

import { AgentDetailView } from "./agent";

// Fake values only: the repo is public.
const spec = {
  identity: { app: "app-a", cluster: "dev-gcp" },
  mode: "Delegated",
  grants: [
    {
      serverRef: { group: "fleet.nav.no", kind: "MCPServer", namespace: "team-b", name: "kodeverk" },
      allowedTools: ["lookup"],
      maxRisk: "Read",
    },
  ],
  quota: { maxInFlight: 4, requestsPerMinute: 30, dailyCallsPerUser: 200, dailyCalls: 2000 },
};
const profile = (over: Partial<AgentProfile["status"]> = {}) =>
  ({
    metadata: { namespace: "team-a", name: "agent" },
    spec,
    status: {
      pending: { generation: 3, spec, contentHash: "v1:sha256:shown", submittedBy: { kind: "User", name: "A111111" } },
      grants: [{ serverRef: spec.grants[0].serverRef, granted: true }],
      conditions: [
        { type: "Ready", status: "False", reason: "PendingApproval" },
        { type: "PendingApproval", status: "True", reason: "AwaitingTeamApproval" },
      ],
      ...over,
    },
  }) as unknown as AgentProfile;

describe("team approval on the agent profile", () => {
  let fetch: ReturnType<typeof vi.fn>;
  beforeEach(() => {
    fetch = vi.fn(async () => Response.json({ href: "/fleet/agenter/team-a/agent" }));
    vi.stubGlobal("fetch", fetch);
  });

  it("shows whether the approver lets the app order jobs by itself", () => {
    const own = { ...spec, mode: "DelegatedAndApplication" };
    const p = profile();
    p.status.pending = { ...p.status.pending!, spec: own };
    const { unmount } = render(<AgentDetailView profile={p} events={null} teams={["team-a"]} me="B222222" />);
    expect(screen.getByText(/Appen kan også bestille agentjobber selv/)).toBeInTheDocument();
    unmount();
    render(<AgentDetailView profile={profile()} events={null} teams={["team-a"]} me="B222222" />);
    expect(screen.getByText("Bare på vegne av en innlogget person")).toBeInTheDocument();
  });

  it("hides the button from the submitter", () => {
    render(<AgentDetailView profile={profile()} events={null} teams={["team-a"]} me="A111111" />);
    expect(screen.queryByRole("button", { name: "Godkjenn" })).toBeNull();
    expect(screen.getByText(/Du sendte inn denne versjonen/)).toBeTruthy();
  });

  it("hides the button when the profile does not await team approval", () => {
    render(<AgentDetailView profile={profile({ conditions: [] })} events={null} teams={["team-a"]} me="B222222" />);
    expect(screen.queryByRole("button", { name: "Godkjenn" })).toBeNull();
  });

  it("hides the button for a draft no person submitted, and outside the profile's team", () => {
    const { unmount } = render(
      <AgentDetailView profile={profile({ needsResubmit: true })} events={null} me="B222222" teams={["team-a"]} />
    );
    expect(screen.queryByRole("button", { name: "Godkjenn" })).toBeNull();
    unmount();
    render(<AgentDetailView profile={profile()} events={null} me="B222222" teams={["team-b"]} />);
    expect(screen.queryByRole("button", { name: "Godkjenn" })).toBeNull();
  });

  it("sends the generation and hash shown on the page", async () => {
    render(<AgentDetailView profile={profile()} events={null} teams={["team-a"]} me="B222222" />);
    fireEvent.click(screen.getByRole("button", { name: "Godkjenn" }));
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Godkjenn" }));
    await waitFor(() => expect(fetch).toHaveBeenCalledTimes(1));
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({
      action: "teamApprove",
      namespace: "team-a",
      name: "agent",
      generation: "3",
      contentHash: "v1:sha256:shown",
    });
  });

  it("shows the server's refusal in an alert", async () => {
    const error = "Profilen er endret. Last inn siden på nytt og se over endringene.";
    fetch.mockResolvedValueOnce(Response.json({ error }, { status: 409 }));
    render(<AgentDetailView profile={profile()} events={null} teams={["team-a"]} me="B222222" />);
    fireEvent.click(screen.getByRole("button", { name: "Godkjenn" }));
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Godkjenn" }));
    expect((await screen.findByRole("alert")).textContent).toContain(error);
  });

  it("shows who approved and when", () => {
    render(
      <AgentDetailView
        profile={profile({
          conditions: [],
          teamApprovedBy: { name: "B222222", displayName: "Kari Nordmann" },
          teamApprovedAt: "2026-12-01T10:00:00Z",
        })}
        events={null}
        teams={["team-a"]}
      />
    );
    expect(screen.getByText(/Godkjent av teamet: Kari Nordmann, 1\. des\. 2026/)).toBeTruthy();
  });
});
