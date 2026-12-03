import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import SubscriptionDetails from "./subscription";
import type { User } from "@/lib/auth";

vi.mock("next/dynamic", () => ({ default: () => () => null }));

const user = { firstName: "Ola", lastName: "Nordmann", email: "ola@nav.no", groups: [] } as unknown as User;
const options = { roles: ["utvikler"], teams: [{ id: "annet", name: "Annet/ukjent" }] };
const seat = {
  plan_type: "business",
  pending_cancellation_date: null,
  updated_at: "2026-11-01T00:00:00Z",
  last_activity_at: null,
  last_activity_editor: "",
};

function mockApi({
  subscription,
  profile = { status: 200, body: { teamId: "", role: "", exists: false } },
  save = { status: 200, body: { teamId: "annet", role: "utvikler", exists: true } },
}: {
  subscription: object | null;
  profile?: { status: number; body: object };
  save?: { status: number; body: object };
}) {
  let current = subscription;
  const fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
    const json = (status: number, body: object) => new Response(JSON.stringify(body), { status });
    if (url === "/api/copilot" && init?.method === "POST") {
      current = seat;
      return json(200, {});
    }
    if (url === "/api/copilot")
      return json(200, { icanhazcopilot: true, subscription: current, githubUsername: "ola" });
    if (url === "/api/budget/options") return json(200, options);
    if (url === "/api/budget/profile" && init?.method === "PUT") return json(save.status, save.body);
    if (url === "/api/budget/profile") return json(profile.status, profile.body);
    return json(404, {});
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

afterEach(() => vi.unstubAllGlobals());

describe("SubscriptionDetails profile", () => {
  it("offers the profile as an optional step to users without a seat", async () => {
    mockApi({ subscription: null });
    render(<SubscriptionDetails user={user} />);
    expect(await screen.findByRole("heading", { name: "Valgfritt: fortell oss rolle og team" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Aktiver Copilot" })).toBeEnabled();
  });

  it("activates the seat when the profile store is down, and shows no profile", async () => {
    const fetchMock = mockApi({ subscription: null, profile: { status: 503, body: { error: "unavailable" } } });
    render(<SubscriptionDetails user={user} />);
    fireEvent.click(await screen.findByRole("button", { name: "Aktiver Copilot" }));
    expect(await screen.findByRole("button", { name: "Deaktiver Copilot" })).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledWith("/api/copilot", expect.objectContaining({ method: "POST" }));
    expect(screen.queryByText(/rolle og team/)).not.toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("nudges a seat holder without a saved profile", async () => {
    mockApi({ subscription: seat });
    render(<SubscriptionDetails user={user} />);
    expect(await screen.findByText("Fortell oss rolle og team")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Lagre profil" })).toBeInTheDocument();
  });

  it("shows no nudge to a seat holder who has a profile", async () => {
    const fetchMock = mockApi({
      subscription: seat,
      profile: { status: 200, body: { teamId: "annet", role: "utvikler", exists: true } },
    });
    render(<SubscriptionDetails user={user} />);
    await screen.findByRole("button", { name: "Deaktiver Copilot" });
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith("/api/budget/profile", expect.anything()));
    expect(screen.queryByText(/rolle og team/)).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Lagre profil" })).not.toBeInTheDocument();
  });

  async function fillAndSave() {
    render(<SubscriptionDetails user={user} />);
    const button = await screen.findByRole("button", { name: "Lagre profil" });
    fireEvent.change(screen.getByLabelText("Team"), { target: { value: "annet" } });
    fireEvent.change(screen.getByLabelText("Rolle"), { target: { value: "utvikler" } });
    fireEvent.click(button);
  }

  it("replaces the form with a receipt after a successful save", async () => {
    mockApi({ subscription: seat });
    await fillAndSave();
    expect(await screen.findByText("Takk!")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "budsjettsiden" })).toHaveAttribute("href", "/min-side/budsjett");
    expect(screen.queryByRole("button", { name: "Lagre profil" })).not.toBeInTheDocument();
  });

  it("keeps the form with the error when the save fails", async () => {
    mockApi({ subscription: seat, save: { status: 500, body: { error: "failed" } } });
    await fillAndSave();
    expect(await screen.findByText("Profilen ble ikke lagret")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Lagre profil" })).toBeInTheDocument();
    expect(screen.queryByText("Takk!")).not.toBeInTheDocument();
  });
});
