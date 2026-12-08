import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { vi } from "vitest";
import type { AgentProfile } from "@/lib/fleet-control";

const router = { push: vi.fn(), refresh: vi.fn(), replace: vi.fn() };
vi.mock("next/navigation", () => ({ useRouter: () => router }));

import { AgentDetailView } from "./agent";

// Fake values only: the repo is public.
const spec = {
  principal: "Delegated",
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
      pending: { generation: 3, spec, contentHash: "v1:sha256:shown", submittedBy: { kind: "User", team: "team-a" } },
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

  it("hides the button from the submitter", () => {
    const own = profile();
    own.status.pending!.submittedBy = { kind: "User", team: "team-a", self: true };
    render(<AgentDetailView profile={own} events={null} teams={["team-a"]} me="A111111" />);
    expect(screen.queryByRole("button", { name: "Godkjenn agentprofilen" })).toBeNull();
    expect(screen.getByText(/Du sendte inn denne versjonen/)).toBeTruthy();
  });

  it("hides the button when the profile does not await team approval", () => {
    render(<AgentDetailView profile={profile({ conditions: [] })} events={null} teams={["team-a"]} me="B222222" />);
    expect(screen.queryByRole("button", { name: "Godkjenn agentprofilen" })).toBeNull();
  });

  it("hides the button for a draft no person submitted, and outside the profile's team", () => {
    const { unmount } = render(
      <AgentDetailView
        profile={profile({
          conditions: [
            { type: "PendingApproval", status: "True", reason: "AwaitingTeamApproval" },
            { type: "ResubmitRequired", status: "True", reason: "SubmitterNotPerson" },
          ],
        })}
        events={null}
        me="B222222"
        teams={["team-a"]}
      />
    );
    expect(screen.queryByRole("button", { name: "Godkjenn agentprofilen" })).toBeNull();
    unmount();
    render(<AgentDetailView profile={profile()} events={null} me="B222222" teams={["team-b"]} />);
    expect(screen.queryByRole("button", { name: "Godkjenn agentprofilen" })).toBeNull();
  });

  it("sends the generation and hash shown on the page", async () => {
    render(<AgentDetailView profile={profile()} events={null} teams={["team-a"]} me="B222222" />);
    fireEvent.click(screen.getByRole("button", { name: "Godkjenn agentprofilen" }));
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Godkjenn agentprofilen" }));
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
    fireEvent.click(screen.getByRole("button", { name: "Godkjenn agentprofilen" }));
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Godkjenn agentprofilen" }));
    expect((await screen.findByRole("alert")).textContent).toContain(error);
  });

  it("shows who approved and when", () => {
    render(
      <AgentDetailView
        profile={profile({
          conditions: [],
          teamApprovedBy: { kind: "User", displayName: "Kari Nordmann" },
          teamApprovedAt: "2026-12-01T10:00:00Z",
        })}
        events={null}
        teams={["team-a"]}
      />
    );
    expect(screen.getByText(/Godkjent av teamet: Kari Nordmann, 1\. des\. 2026/)).toBeTruthy();
  });
});

describe("team copilot approval on the agent profile", () => {
  const auto = { ...spec, principal: "Autonomous", grants: [] };
  const waiting = (over: Partial<AgentProfile["status"]> = {}) =>
    ({
      ...profile({
        pending: {
          generation: 4,
          spec: auto,
          contentHash: "v1:sha256:op",
          submittedBy: { kind: "User", team: "team-a" },
        },
        teamApprovedBy: { kind: "User", displayName: "Kari Nordmann" },
        awaitingOperatorApproval: true,
        conditions: [{ type: "PendingApproval", status: "True", reason: "AwaitingOperatorApproval" }],
        ...over,
      }),
    }) as AgentProfile;
  const BTN = "Godkjenn for team copilot";
  let fetch: ReturnType<typeof vi.fn>;
  beforeEach(() => {
    fetch = vi.fn(async () => Response.json({ href: "/fleet/app-tilgang" }));
    vi.stubGlobal("fetch", fetch);
  });

  it("is hidden without team copilot's view", () => {
    render(<AgentDetailView profile={waiting()} events={null} teams={[]} me="C333333" />);
    expect(screen.queryByRole("button", { name: BTN })).toBeNull();
  });

  it("is hidden for the submitter and the team approver, with the reason", () => {
    const submitter = waiting();
    submitter.status.pending!.submittedBy = { kind: "User", team: "team-a", self: true };
    const approver = waiting({ teamApprovedBy: { kind: "User", displayName: "Kari Nordmann", self: true } });
    for (const [p, me] of [
      [submitter, "A111111"],
      [approver, "B222222"],
      [waiting(), undefined],
    ] as const) {
      const { unmount } = render(<AgentDetailView profile={p} events={null} teams={[]} me={me} operatorView />);
      expect(screen.queryByRole("button", { name: BTN })).toBeNull();
      unmount();
    }
    render(<AgentDetailView profile={submitter} events={null} teams={[]} me="A111111" operatorView />);
    expect(screen.getByText(/En annen på team copilot må godkjenne den/)).toBeTruthy();
  });

  it("is hidden before the team has approved", () => {
    const before = waiting({
      awaitingOperatorApproval: false,
      conditions: [{ type: "PendingApproval", status: "True", reason: "AwaitingTeamApproval" }],
    });
    render(<AgentDetailView profile={before} events={null} teams={[]} me="C333333" operatorView />);
    expect(screen.queryByRole("button", { name: BTN })).toBeNull();
  });

  it("sends the version and hash shown, once on a double click, and shows a 409", async () => {
    let release: (r: Response) => void = () => {};
    fetch.mockImplementationOnce(() => new Promise<Response>((r) => (release = r)));
    render(<AgentDetailView profile={waiting()} events={null} teams={[]} me="C333333" operatorView />);
    expect(screen.getByText(/har godkjent versjon 4/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: BTN }));
    const confirm = within(screen.getByRole("dialog")).getByRole("button", { name: BTN });
    fireEvent.click(confirm);
    fireEvent.click(confirm);
    await waitFor(() => expect(fetch).toHaveBeenCalledTimes(1));
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({
      action: "profileOperatorApprove",
      namespace: "team-a",
      name: "agent",
      generation: "4",
      contentHash: "v1:sha256:op",
    });
    const error = "Versjon 4 er endret, allerede godkjent, eller ikke godkjent av team-a ennå. Last inn siden på nytt.";
    release(Response.json({ error }, { status: 409 }));
    expect((await screen.findByRole("alert")).textContent).toContain(error);
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["Delegated", "Type: På vegne av person"],
    ["Autonomous", "Type: På vegne av team"],
    ["Robot", "Type: Ukjent type"],
  ])("labels principal %s", (principal, label) => {
    const p = { ...profile({ pending: undefined, conditions: [] }), spec: { ...spec, principal } } as AgentProfile;
    render(<AgentDetailView profile={p} events={null} teams={["team-a"]} />);
    expect(screen.getByRole("heading", { name: label })).toBeTruthy();
  });
});

describe("next step for a published profile", () => {
  it("names team copilot when the next version waits for it", async () => {
    const { agentNextStep } = await import("./fleet-status");
    const p = profile({
      conditions: [
        { type: "Published", status: "True", reason: "Published" },
        { type: "PendingApproval", status: "True", reason: "AwaitingOperatorApproval" },
      ],
    } as Partial<AgentProfile["status"]>);
    expect(agentNextStep(p)).toContain("Team copilot godkjenner versjon 3");
  });
});
