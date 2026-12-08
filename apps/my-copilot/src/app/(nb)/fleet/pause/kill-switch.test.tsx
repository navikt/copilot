import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

vi.mock("next/navigation", () => ({ useRouter: () => ({ refresh: vi.fn() }) }));

import { KillSwitches } from "./kill-switch";
import { ActionError } from "../fleet-ui";

afterEach(cleanup);

/** The second «Pause teamet…» form is the team one; the first button belongs to «Pause alle jobber». */
async function openTeamDialog() {
  fireEvent.click(screen.getByRole("button", { name: "Pause teamet…" }));
  return screen.findByRole("textbox", { name: /Team/, hidden: true });
}

describe("pause", () => {
  it("announces a failed action to screen readers", () => {
    render(<ActionError error={{ message: "Pausen feilet." }} />);
    expect(screen.getByRole("alert")).toHaveTextContent("Pausen feilet.");
  });

  it("focuses the first field when the dialog opens", async () => {
    render(
      <KillSwitches
        items={[
          {
            metadata: { name: "team", namespace: "aura" },
            status: {
              engaged: true,
              reason: "r",
              setBy: { kind: "User", team: "aura" },
              setAt: "2026-12-01T10:00:00Z",
              setByOperator: true,
            },
          },
        ]}
      />
    );
    fireEvent.click(screen.getByRole("button", { name: "Fortsett…" }));
    const reason = (await screen.findAllByLabelText(/Begrunnelse/))[0];
    await waitFor(() => expect(reason).toHaveFocus());
  });

  it("explains an empty reason in Norwegian", async () => {
    render(<KillSwitches items={[]} />);
    fireEvent.click(screen.getByRole("button", { name: "Pause alle jobber…" }));
    fireEvent.click(screen.getAllByRole("button", { name: "Pause", hidden: true })[0]);
    expect(await screen.findByText("Skriv en begrunnelse.")).toBeInTheDocument();
  });

  it("explains an invalid team name in Norwegian", async () => {
    render(<KillSwitches items={[]} />);
    const team = await openTeamDialog();
    fireEvent.change(team, { target: { value: "Ugyldig Navn" } });
    fireEvent.click(screen.getAllByRole("button", { name: "Pause", hidden: true }).at(-1)!);
    expect(await screen.findByText(/Teamnavnet kan bare ha små bokstaver/)).toBeInTheDocument();
  });
});
