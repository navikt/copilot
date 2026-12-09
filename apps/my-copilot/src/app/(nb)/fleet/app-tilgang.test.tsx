import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { vi } from "vitest";
import type { WorkloadBinding } from "@/lib/fleet-control";

const router = { push: vi.fn(), refresh: vi.fn(), replace: vi.fn() };
vi.mock("next/navigation", () => ({ useRouter: () => router, usePathname: () => "/fleet" }));

import { BindingDetail, BindingForm } from "./app-tilgang";
import { bindingCrumb, bindingState } from "./app-tilgang-state";

// Fake values only: the repo is public.
const spec = { profileRef: { name: "agent" }, workloads: [{ cluster: "dev-gcp", namespace: "team-a", app: "web" }] };
const future = new Date(Date.now() + 86_400_000).toISOString();
const binding = (
  reason = "AwaitingOperatorApproval",
  over: Partial<WorkloadBinding["status"]> = {}
): WorkloadBinding => ({
  metadata: { namespace: "team-a", name: "web", resourceVersion: "7" },
  spec,
  status: {
    pending: {
      generation: 3,
      contentHash: "v1:sha256:shown",
      expiresAt: future,
      spec,
      submittedBy: { kind: "User", displayName: "Ola Nordmann", team: "team-a" },
    },
    pendingWorkloads: [{ ...spec.workloads[0], clientID: "00000000-0000-0000-0000-000000000001" }],
    conditions: [{ type: "PendingApproval", status: "True", reason }],
    ...over,
  },
});

let fetch: ReturnType<typeof vi.fn>;
beforeEach(() => {
  fetch = vi.fn(async () => Response.json({ href: "/fleet/app-tilgang/team-a/web" }));
  vi.stubGlobal("fetch", fetch);
  router.push.mockClear();
});

const teamButton = () => screen.queryByRole("button", { name: "Godkjenn for team-a" });
const opButton = () => screen.queryByRole("button", { name: "Godkjenn for team copilot" });
const view = (b: WorkloadBinding, me: string | undefined, member = true, operatorView = false) =>
  render(<BindingDetail b={b} events={[]} me={me} member={member} operatorView={operatorView} />);

describe("BindingDetail", () => {
  it("never offers the team's own approval: F180 removed the route", () => {
    view(binding("AwaitingTeamApproval"), "C333333");
    expect(teamButton()).toBeNull();
    expect(opButton()).toBeNull();
  });

  it("hides team copilot's approval from the submitter and when whoami failed", () => {
    const own = binding();
    own.status.pending!.submittedBy!.self = true;
    const { unmount } = view(own, "A111111", false, true);
    expect(opButton()).toBeNull();
    expect(screen.getByText(/En annen på team copilot må godkjenne den/)).toBeTruthy();
    unmount();
    view(binding(), undefined, false, true);
    expect(opButton()).toBeNull();
  });

  it("shows team copilot's approval only with its view", () => {
    const { unmount } = view(binding(), "C333333", true, false);
    expect(opButton()).toBeNull();
    unmount();
    view(binding(), "C333333", false, true);
    expect(opButton()).toBeTruthy();
  });

  it("hides approval of an expired version", () => {
    view(
      binding("AwaitingOperatorApproval", {
        pending: { ...binding().status.pending!, expiresAt: "2020-01-01T00:00:00Z" },
      }),
      "C333333",
      false,
      true
    );
    expect(opButton()).toBeNull();
  });

  it("never shows a NAV ident", () => {
    const { container } = view(binding(), "C333333", false, true);
    expect(container.textContent).not.toMatch(/A111111|B222222|C333333/);
    expect(screen.getByText(/Sendt inn av Ola Nordmann/)).toBeTruthy();
  });

  it("sends the generation and hash shown, once on a double click", async () => {
    view(binding(), "C333333", false, true);
    fireEvent.click(opButton()!);
    const confirm = within(screen.getByRole("dialog")).getByRole("button", { name: "Godkjenn for team copilot" });
    fireEvent.click(confirm);
    fireEvent.click(confirm);
    await waitFor(() => expect(fetch).toHaveBeenCalled());
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({
      action: "wbOperatorApprove",
      namespace: "team-a",
      name: "web",
      generation: "3",
      contentHash: "v1:sha256:shown",
    });
  });

  it("shows a stale 409 as the conflict text, not success", async () => {
    const error = "App-tilgangen er endret siden du åpnet siden. Last inn siden på nytt og se over endringene.";
    fetch.mockResolvedValueOnce(Response.json({ error }, { status: 409 }));
    view(binding(), "C333333", false, true);
    fireEvent.click(opButton()!);
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Godkjenn for team copilot" }));
    expect((await screen.findByRole("alert")).textContent).toContain(error);
    expect(router.push).not.toHaveBeenCalled();
  });

  it("offers «Fjern tilgang» only for a published binding", () => {
    const { unmount } = view(binding(), "C333333");
    expect(screen.queryByRole("button", { name: "Fjern tilgang…" })).toBeNull();
    unmount();
    view(
      binding("NothingPending", {
        pending: undefined,
        publishedGeneration: 2,
        workloads: [{ ...spec.workloads[0], clientID: "x" }],
      }),
      "C333333"
    );
    expect(screen.getByRole("button", { name: "Fjern tilgang…" })).toBeTruthy();
  });
});

describe("bindingState", () => {
  it("gives an unknown state a safe default", () => {
    const s = bindingState(binding("SomethingNew", { pending: undefined }));
    expect(s).toMatchObject({ label: "Ukjent status", next: "Last inn siden på nytt." });
  });
  it("says who approves next", () => {
    expect(bindingState(binding()).label).toBe("Venter på team copilot");
    // The team role is gone (F180): an old reason falls to the safe default, never «Venter på team-a».
    expect(bindingState(binding("AwaitingTeamApproval")).label).toBe("Ukjent status");
  });
  it("says the profile changed type when Ready says ProfilePrincipalChanged", () => {
    const b = binding("NothingPending", {
      pending: undefined,
      publishedGeneration: 2,
      conditions: [{ type: "Ready", status: "False", reason: "ProfilePrincipalChanged" }],
    });
    expect(bindingState(b)).toMatchObject({ label: "Agentprofilen har byttet type", variant: "warning" });
  });
});

describe("BindingForm", () => {
  it("sends the checked apps as a list, and the loaded resourceVersion on edit", async () => {
    render(
      <BindingForm
        team="team-a"
        profiles={["agent"]}
        apps={[{ name: "api", environment: "prod-gcp" }]}
        binding={binding()}
      />
    );
    fireEvent.click(screen.getByRole("checkbox", { name: /api/ }));
    fireEvent.click(screen.getByRole("button", { name: "Send inn" }));
    await waitFor(() => expect(fetch).toHaveBeenCalledTimes(1));
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toMatchObject({
      action: "wbSubmit",
      profile: "agent",
      edit: "true",
      resourceVersion: "7",
      workloads: ["dev-gcp/web", "prod-gcp/api"],
    });
  });

  it("asks for an app before sending", () => {
    render(<BindingForm team="team-a" profiles={["agent"]} apps={[]} profile="agent" />);
    fireEvent.change(screen.getByLabelText("Navn"), { target: { value: "web" } });
    fireEvent.click(screen.getByRole("button", { name: "Send inn" }));
    expect(screen.getByText("Velg 1 til 20 apper.")).toBeTruthy();
    expect(fetch).not.toHaveBeenCalled();
  });
});

describe("bindingCrumb", () => {
  it("sends team copilot back to its queue, not to a team page it cannot open", () => {
    expect(bindingCrumb("team-a", true)).toEqual({ label: "App-tilgang til godkjenning", href: "/fleet/app-tilgang" });
  });
  it("sends team members to the team page", () => {
    expect(bindingCrumb("team-a", false).href).toBe("/fleet?team=team-a#app-tilgang");
  });
});
