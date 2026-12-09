import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { vi } from "vitest";

const router = { push: vi.fn(), refresh: vi.fn(), replace: vi.fn() };
vi.mock("next/navigation", () => ({ useRouter: () => router, usePathname: () => "/fleet/repo-tilgang" }));

import { CreateRepoBinding } from "./repo-tilgang";

let fetch: ReturnType<typeof vi.fn>;
beforeEach(() => {
  fetch = vi.fn();
  vi.stubGlobal("fetch", fetch);
});

describe("CreateRepoBinding", () => {
  it("sends one request for a double submit", async () => {
    let answer!: (r: Response) => void;
    fetch.mockReturnValue(new Promise<Response>((r) => (answer = r)));
    render(<CreateRepoBinding team="team-a" />);
    fireEvent.change(screen.getByLabelText("Repo"), { target: { value: "navikt/demo" } });
    const form = screen.getByRole("form", { name: "Gi repo-tilgang" });
    fireEvent.submit(form);
    fireEvent.submit(form);
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(fetch.mock.calls[0][0]).toBe("/api/fleet/repo-tilgang");
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toMatchObject({ action: "create", team: "team-a" });
    answer(Response.json({ href: "/fleet/repo-tilgang?team=team-a" }));
    await waitFor(() => expect(router.push).toHaveBeenCalled());
  });

  it("shows our message and never a detail the server sends", async () => {
    fetch.mockResolvedValue(
      Response.json({ error: "Teamet har allerede tilgang.", detail: "SERVER-SECRET" }, { status: 409 })
    );
    render(<CreateRepoBinding team="team-a" />);
    fireEvent.submit(screen.getByRole("form", { name: "Gi repo-tilgang" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Teamet har allerede tilgang.");
    expect(document.body.textContent).not.toContain("SERVER-SECRET");
  });
});
