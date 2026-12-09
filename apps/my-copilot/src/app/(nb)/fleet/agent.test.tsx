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

describe("no team approval on the agent profile (F180)", () => {
  it("never offers the team's own approval, also for an old AwaitingTeamApproval", () => {
    render(<AgentDetailView profile={profile()} events={null} me="B222222" />);
    expect(screen.queryByRole("button", { name: "Godkjenn agentprofilen" })).toBeNull();
    expect(screen.queryByText(/Godkjenning fra teamet/)).toBeNull();
    expect(screen.getByText(/gjelder med en gang og vises i historikken/)).toBeTruthy();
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
    render(<AgentDetailView profile={waiting()} events={null} me="C333333" />);
    expect(screen.queryByRole("button", { name: BTN })).toBeNull();
  });

  it("is hidden for the submitter, with the reason, and without whoami", () => {
    const submitter = waiting();
    submitter.status.pending!.submittedBy = { kind: "User", team: "team-a", self: true };
    for (const [p, me] of [
      [submitter, "A111111"],
      [waiting(), undefined],
    ] as const) {
      const { unmount } = render(<AgentDetailView profile={p} events={null} me={me} operatorView />);
      expect(screen.queryByRole("button", { name: BTN })).toBeNull();
      unmount();
    }
    render(<AgentDetailView profile={submitter} events={null} me="A111111" operatorView />);
    expect(screen.getByText(/En annen på team copilot må godkjenne den/)).toBeTruthy();
  });

  it("is hidden when the profile does not wait for team copilot", () => {
    const before = waiting({
      awaitingOperatorApproval: false,
      conditions: [{ type: "PendingApproval", status: "True", reason: "AwaitingTeamApproval" }],
    });
    render(<AgentDetailView profile={before} events={null} me="C333333" operatorView />);
    expect(screen.queryByRole("button", { name: BTN })).toBeNull();
  });

  it("sends the version and hash shown, once on a double click, and shows a 409", async () => {
    let release: (r: Response) => void = () => {};
    fetch.mockImplementationOnce(() => new Promise<Response>((r) => (release = r)));
    render(<AgentDetailView profile={waiting()} events={null} me="C333333" operatorView />);
    expect(screen.getByText(/har sendt inn versjon 4/)).toBeTruthy();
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
    render(<AgentDetailView profile={p} events={null} />);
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
