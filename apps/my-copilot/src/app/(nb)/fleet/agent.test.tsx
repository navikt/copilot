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

  it("hides the button from the submitter", () => {
    render(<AgentDetailView profile={profile()} events={null} teams={["team-a"]} me="A111111" />);
    expect(screen.queryByRole("button", { name: "Godkjenn agentprofilen" })).toBeNull();
    expect(screen.getByText(/Du sendte inn denne versjonen/)).toBeTruthy();
  });

  it("hides the button when the profile does not await team approval", () => {
    render(<AgentDetailView profile={profile({ conditions: [] })} events={null} teams={["team-a"]} me="B222222" />);
    expect(screen.queryByRole("button", { name: "Godkjenn agentprofilen" })).toBeNull();
  });

  it("hides the button for a draft no person submitted, and outside the profile's team", () => {
    const { unmount } = render(
      <AgentDetailView profile={profile({ needsResubmit: true })} events={null} me="B222222" teams={["team-a"]} />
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

describe("app approval by the operator group", () => {
  let fetch: ReturnType<typeof vi.fn>;
  beforeEach(() => {
    fetch = vi.fn(async () => Response.json({ href: "/fleet/agenter/team-a/agent" }));
    vi.stubGlobal("fetch", fetch);
  });
  const app = (over: Partial<AgentProfile["status"]> = {}) =>
    profile({
      teamApprovedBy: { name: "B222222", displayName: "Kari Nordmann" },
      conditions: [{ type: "PendingApproval", status: "True", reason: "AwaitingAppApproval" }],
      pending: {
        generation: 3,
        spec,
        contentHash: "v1:sha256:shown",
        submittedBy: { kind: "User", name: "A111111", displayName: "Ola Nordmann" },
      },
      ...over,
    });
  const view = (me: string, a: AgentProfile | null = app()) =>
    render(<AgentDetailView profile={app()} app={a} events={null} teams={[]} me={me} />);
  const button = () => screen.queryByRole("button", { name: "Godkjenn appen som bestiller" });

  it("shows app, team, submitter and grants without NAVident", () => {
    const { container } = view("C333333");
    expect(screen.getAllByText("dev-gcp/team-a/app-a").length).toBeGreaterThan(0);
    expect(screen.getByText(/Sendt inn av Ola Nordmann/)).toBeTruthy();
    expect(screen.getAllByText(/team-b\/kodeverk: lookup/).length).toBeGreaterThan(0);
    expect(container.textContent).not.toMatch(/A111111|B222222|C333333/);
  });

  it("hides the button from the submitter, compared by NAVident", () => {
    view("A111111");
    expect(button()).toBeNull();
    expect(screen.getByText(/En annen på team copilot må godkjenne appen som bestiller/)).toBeTruthy();
  });

  it("hides the button outside the operator group, and when whoami failed", () => {
    const { unmount } = view("C333333", null);
    expect(button()).toBeNull();
    unmount();
    view("");
    expect(button()).toBeNull();
  });

  it("sends the generation and hash shown, once on a double click", async () => {
    view("C333333");
    fireEvent.click(button()!);
    const confirm = within(screen.getByRole("dialog")).getByRole("button", { name: "Godkjenn appen som bestiller" });
    fireEvent.click(confirm);
    fireEvent.click(confirm);
    await waitFor(() => expect(fetch).toHaveBeenCalled());
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({
      action: "appApprove",
      namespace: "team-a",
      name: "agent",
      generation: "3",
      contentHash: "v1:sha256:shown",
    });
  });

  it("shows a stale generation as the server's 409 text, not success", async () => {
    const error =
      "Versjonen er endret eller allerede avgjort, kanskje av en annen på team copilot. Last inn siden på nytt.";
    fetch.mockResolvedValueOnce(Response.json({ error }, { status: 409 }));
    view("C333333");
    fireEvent.click(button()!);
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Godkjenn appen som bestiller" }));
    expect((await screen.findByRole("alert")).textContent).toContain(error);
    expect(router.push).not.toHaveBeenCalledWith("/fleet/agenter/team-a/agent");
  });
});
