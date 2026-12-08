import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("next/navigation", () => ({ useRouter: () => ({ refresh: vi.fn(), push: vi.fn() }) }));

import { RuntimeBindings } from "./bindings";
import type { RuntimeBinding } from "@/lib/fleet-control";

afterEach(cleanup);

const proposed = (over: Partial<RuntimeBinding["metadata"]> = {}, self = false): RuntimeBinding => ({
  metadata: { name: "abc-1", generation: 4, creationTimestamp: "2026-12-07T10:00:00Z", ...over },
  spec: { clientID: "abc-1", teams: ["team-a"] },
  status: {
    proposedBy: { kind: "User", team: "copilot", self },
    conditions: [{ type: "Approved", status: "False", reason: "AwaitingApproval" }],
  },
});

describe("runtime bindings", () => {
  let fetch: ReturnType<typeof vi.fn>;
  beforeEach(() => {
    fetch = vi.fn(async () => new Response("{}"));
    vi.stubGlobal("fetch", fetch);
  });

  it("hides «Godkjenn» from the proposer", () => {
    render(<RuntimeBindings items={[proposed({}, true)]} me="A111111" />);
    expect(screen.queryByRole("button", { name: "Godkjenn Runtime-tilgang" })).toBeNull();
    expect(screen.getByText(/Du foreslo denne/)).toBeInTheDocument();
  });

  it("hides «Godkjenn» when it cannot tell who you are", () => {
    render(<RuntimeBindings items={[proposed()]} />);
    expect(screen.queryByRole("button", { name: "Godkjenn Runtime-tilgang" })).toBeNull();
  });

  it("revokes only after the confirmation", async () => {
    render(<RuntimeBindings items={[proposed()]} me="B222222" />);
    fireEvent.click(screen.getByRole("button", { name: "Fjern tilgang…" }));
    expect(fetch).not.toHaveBeenCalled();
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Fjern tilgang" }));
    await waitFor(() => expect(fetch).toHaveBeenCalled());
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({ action: "bindingRevoke", clientID: "abc-1" });
  });

  it("sends the generation the page showed", async () => {
    render(<RuntimeBindings items={[proposed({ generation: 7 })]} me="B222222" />);
    fireEvent.click(screen.getByRole("button", { name: "Godkjenn Runtime-tilgang" }));
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Godkjenn Runtime-tilgang" }));
    await waitFor(() => expect(fetch).toHaveBeenCalled());
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({
      action: "bindingApprove",
      clientID: "abc-1",
      generation: "7",
    });
  });

  it("shows the server's refusal in role=alert", async () => {
    fetch.mockResolvedValueOnce(new Response(JSON.stringify({ error: "En annen må godkjenne." }), { status: 403 }));
    render(<RuntimeBindings items={[proposed()]} me="B222222" />);
    fireEvent.click(screen.getByRole("button", { name: "Godkjenn Runtime-tilgang" }));
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Godkjenn Runtime-tilgang" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("En annen må godkjenne.");
  });

  it("shows no decision and no approve button for a binding without conditions", () => {
    const legacy = {
      ...proposed(),
      status: { proposedBy: proposed().status.proposedBy, decidedBy: { kind: "User", team: "copilot" } },
    };
    render(<RuntimeBindings items={[legacy as RuntimeBinding]} me="B222222" />);
    expect(screen.getByText("Ukjent status")).toBeInTheDocument();
    expect(screen.queryByText(/Godkjent av|Tilgang fjernet av/)).toBeNull();
    expect(screen.queryByRole("button", { name: "Godkjenn Runtime-tilgang" })).toBeNull();
  });

  it("asks before revoking, and has no revoke for a revoked binding", () => {
    const revoked = {
      ...proposed(),
      status: { ...proposed().status, conditions: [{ type: "Revoked", status: "True", reason: "Revoked" }] },
    };
    render(<RuntimeBindings items={[revoked]} me="B222222" />);
    expect(screen.queryByRole("button", { name: "Fjern tilgang…" })).toBeNull();
  });

  it("explains a bad client id and team in Norwegian", async () => {
    render(<RuntimeBindings items={[]} />);
    fireEvent.click(screen.getByRole("button", { name: "Foreslå Runtime-tilgang…" }));
    fireEvent.change(await screen.findByRole("textbox", { name: /Team/, hidden: true }), {
      target: { value: "Team A" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Foreslå", hidden: true }));
    expect(await screen.findByText(/Skriv klient-ID-en/)).toBeInTheDocument();
    expect(screen.getByText(/Skriv 1 til 50 teamnavn/)).toBeInTheDocument();
    expect(fetch).not.toHaveBeenCalled();
  });
});
