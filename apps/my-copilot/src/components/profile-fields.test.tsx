import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ProfileFields } from "./profile-fields";

const options = {
  roles: ["utvikler", "designer", "annet"],
  teams: [
    { id: "team-a", name: "Team A" },
    { id: "annet", name: "Annet/ukjent" },
  ],
};

afterEach(() => vi.unstubAllGlobals());

describe("ProfileFields", () => {
  it("renders team and role options with initial values from profile", () => {
    render(
      <ProfileFields
        options={options}
        profile={{ teamId: "", role: "designer", exists: false, suggestedTeamId: "team-a" }}
      />
    );
    expect(screen.getByLabelText("Team")).toHaveValue("team-a");
    expect(screen.getByLabelText("Rolle")).toHaveValue("designer");
    expect(screen.getByRole("option", { name: "Utvikler" })).toBeInTheDocument();
  });

  it("keeps the saved team selectable when missing from options", () => {
    render(<ProfileFields options={options} profile={{ teamId: "team-b", role: "utvikler", exists: true }} />);
    expect(screen.getByRole("option", { name: "team-b (lagret)" })).toBeInTheDocument();
    expect(screen.getByLabelText("Team")).toHaveValue("team-b");
  });

  it("validates required fields and does not send when empty", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    render(<ProfileFields options={options} />);
    fireEvent.click(screen.getByRole("button", { name: "Lagre profil" }));
    expect(await screen.findByRole("link", { name: "Velg team." })).toHaveAttribute("href", "#profil-team");
    expect(screen.getByRole("link", { name: "Velg rolle." })).toHaveAttribute("href", "#profil-rolle");
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("submits selected team and role and notifies onSaved", async () => {
    const saved = { teamId: "team-a", role: "utvikler", exists: true };
    const fetchMock = vi.fn(async () => new Response(JSON.stringify(saved), { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);
    const onSaved = vi.fn();
    render(<ProfileFields options={options} onSaved={onSaved} />);

    fireEvent.change(screen.getByLabelText("Team"), { target: { value: "team-a" } });
    fireEvent.change(screen.getByLabelText("Rolle"), { target: { value: "utvikler" } });
    fireEvent.click(screen.getByRole("button", { name: "Lagre profil" }));

    expect(await screen.findByText("Profilen er lagret")).toBeInTheDocument();
    await waitFor(() => expect(onSaved).toHaveBeenCalledWith(saved));
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/budget/profile",
      expect.objectContaining({
        method: "PUT",
        body: JSON.stringify({ teamId: "team-a", role: "utvikler" }),
      })
    );
  });

  it("shows an error when saving fails", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => new Response(JSON.stringify({ error: "rate_limited" }), { status: 429 }))
    );
    render(<ProfileFields options={options} profile={{ teamId: "team-a", role: "utvikler", exists: true }} />);
    fireEvent.click(screen.getByRole("button", { name: "Lagre profil" }));
    expect(await screen.findByText("Profilen ble ikke lagret")).toBeInTheDocument();
    expect(screen.getByText(/Vent ett minutt og prøv igjen/)).toBeInTheDocument();
  });
});
