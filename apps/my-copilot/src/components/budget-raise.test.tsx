import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { BudgetRaisePage, BudgetSkeleton } from "./budget-raise";

const options = {
  roles: ["utvikler", "annet"],
  categories: ["koding", "annet"],
  expectedValues: ["spare_tid", "annet"],
  teams: [{ id: "annet", name: "Annet/ukjent" }],
  stepUsd: 150,
  allowedAmountsUsd: [150, 300],
  capUsd: 750,
  defaultUsd: 150,
  freeTextMax: 500,
};

function mockApi(
  budget: object,
  raise?: { status: number; body: object },
  profile: object = { teamId: "annet", role: "utvikler", exists: true },
  history = { status: 200, body: { raises: [] } as object },
  raiseOptions = options
) {
  const fetchMock = vi.fn(async (url: string, init: RequestInit) => {
    const json = (status: number, body: object) => new Response(JSON.stringify(body), { status });
    if (url === "/api/budget") return json(200, budget);
    if (url === "/api/budget/options") return json(200, raiseOptions);
    if (url === "/api/budget/profile") return json(200, profile);
    if (url === "/api/budget/raises") {
      const result = init.method === "POST" ? raise : history;
      if (result) return json(result.status, result.body);
    }
    return json(404, {});
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

const defaultBudget = {
  budgetAmount: 150,
  consumedAmount: 120,
  isOverride: false,
  defaultBudget: 150,
  raises: [],
  raisesLeft: 4,
  raiseEligibility: { budgetUsd: 150, remainingCents: 3000 },
};

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("BudgetSkeleton", () => {
  it("announces loading and marks the page busy", () => {
    const { container } = render(<BudgetSkeleton />);
    expect(screen.getByRole("status")).toHaveTextContent("Laster budsjett");
    expect(container.querySelector('[aria-busy="true"]')).toBeInTheDocument();
    expect(screen.getByRole("status").closest('[aria-busy="true"]')).toBeNull();
  });

  it("shows while the data loads", () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(() => new Promise(() => {}))
    );
    render(<BudgetRaisePage />);
    expect(screen.getByRole("status")).toHaveTextContent("Laster budsjett");
  });
});

describe("BudgetRaisePage", () => {
  it("renders and submits only amounts from the budget API", async () => {
    const fetchMock = mockApi(defaultBudget, { status: 201, body: { budgetUsd: 375 } }, undefined, undefined, {
      ...options,
      stepUsd: 75,
      capUsd: 500,
      allowedAmountsUsd: [75, 225],
    });
    render(<BudgetRaisePage />);
    const picker = await screen.findByRole("combobox", { name: "Beløp" });
    expect(
      within(picker)
        .getAllByRole("option")
        .map((option) => option.textContent)
    ).toEqual(["75 USD", "225 USD"]);
    expect(
      screen.getByText("Du kan fylle på 225 USD når du har mindre enn 225 USD igjen denne måneden.")
    ).toBeVisible();
    fireEvent.change(picker, { target: { value: "225" } });
    fireEvent.change(screen.getByLabelText("Hva skal du bruke påfyllet til?"), { target: { value: "koding" } });
    fireEvent.change(screen.getByLabelText("Hva forventer du å få ut av det?"), { target: { value: "spare_tid" } });
    fireEvent.click(screen.getByRole("button", { name: "Fyll på 225 USD" }));
    await waitFor(() => expect(raiseCalls(fetchMock)).toHaveLength(1));
    expect(JSON.parse(raiseCalls(fetchMock)[0][1].body as string)).toMatchObject({ amountUsd: 225 });
  });

  it("loads coaching from the signed-in user's routes and shows the same tip in both places", async () => {
    const fetchMock = mockApi(defaultBudget);
    const fallback = fetchMock.getMockImplementation()!;
    fetchMock.mockImplementation((url, init) =>
      url === "/api/usage"
        ? Promise.resolve(Response.json({ top_models: [{ model: "claude-opus-4.8", interactions: 30 }] }))
        : fallback(url, init)
    );
    render(<BudgetRaisePage />);

    const [topTip, formTip] = await screen.findAllByText("Opus er modellen du brukte mest.");
    const summary = screen.getByRole("heading", { name: "Kort fortalt" });
    const formField = screen.getByLabelText("Hva skal du bruke påfyllet til?");
    expect(topTip.compareDocumentPosition(summary)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
    expect(formTip.compareDocumentPosition(formField)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
    expect(fetchMock.mock.calls.map(([url]) => url).sort()).toEqual(
      [
        "/api/budget",
        "/api/budget/options",
        "/api/budget/profile",
        "/api/budget/raises",
        "/api/credits",
        "/api/usage",
      ].sort()
    );
    fireEvent.click(screen.getByRole("button", { name: "Fortsett til påfyll" }));
    expect(formField.closest("form")).toHaveFocus();
    expect(screen.getByRole("button", { name: "Fyll på 150 USD" })).toBeEnabled();
  });

  it("allows submitting the form when coaching data is unavailable", async () => {
    const fetchMock = mockApi(defaultBudget, {
      status: 201,
      body: { budgetUsd: 300, expiresAt: "2026-12-01", raisesLeft: 3 },
    });
    render(<BudgetRaisePage />);

    expect(await screen.findByRole("button", { name: "Fortsett til påfyll" })).toBeVisible();
    expect(screen.queryByRole("heading", { name: "Råd om Copilot-bruken din" })).not.toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Hva skal du bruke påfyllet til?"), { target: { value: "koding" } });
    fireEvent.change(screen.getByLabelText("Hva forventer du å få ut av det?"), { target: { value: "spare_tid" } });
    fireEvent.click(screen.getByRole("button", { name: "Fyll på 150 USD" }));
    await waitFor(() => expect(raiseCalls(fetchMock)).toHaveLength(1));
  });

  it("shows the form and the continue button while coaching is still loading", async () => {
    const fetchMock = mockApi(defaultBudget);
    const fallback = fetchMock.getMockImplementation()!;
    fetchMock.mockImplementation((url, init) =>
      url === "/api/usage" || url === "/api/credits" ? new Promise(() => {}) : fallback(url, init)
    );
    render(<BudgetRaisePage />);

    expect(await screen.findByRole("button", { name: "Fortsett til påfyll" })).toBeVisible();
    expect(screen.getByRole("button", { name: "Fyll på 150 USD" })).toBeEnabled();
  });

  it("shows the summary, consumption and how many raises are left", async () => {
    mockApi(defaultBudget);
    render(<BudgetRaisePage />);
    expect(await screen.findByRole("heading", { name: "Kort fortalt" })).toBeInTheDocument();
    expect(screen.getByText("80 % av KI-budsjettet er brukt.")).toBeInTheDocument();
    expect(screen.getByText("4 × 150 USD")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Fyll på 150 USD" })).toBeInTheDocument();
    expect(screen.getByLabelText("Fortell mer (valgfritt)")).toHaveAccessibleDescription(
      /Ikke skriv personopplysninger eller saksopplysninger, for teksten lagres med påfyllet\./
    );
  });

  it("shows stat boxes and says when the saved team has been left", async () => {
    mockApi(defaultBudget, undefined, { teamId: "annet", role: "utvikler", exists: true, leftTeamId: "team-gammel" });
    render(<BudgetRaisePage />);
    expect(await screen.findByText("Igjen")).toBeInTheDocument();
    expect(screen.getByText("30 USD")).toBeInTheDocument();
    expect(screen.getByText(/Du er ikke lenger i teamet «team-gammel»/)).toBeInTheDocument();
  });

  it("hides the ceiling and raise count for an own budget", async () => {
    mockApi({ budgetAmount: 1000, consumedAmount: 120, isOverride: true, defaultBudget: 150, raises: [] });
    render(<BudgetRaisePage />);
    expect(await screen.findByText("Igjen")).toBeInTheDocument();
    expect(screen.queryByText(/^Tak /)).not.toBeInTheDocument();
    expect(screen.queryByText("Plass under månedstaket")).not.toBeInTheDocument();
  });

  it("keeps the saved team selectable when the team list is down", async () => {
    mockApi(defaultBudget, undefined, { teamId: "team-b", role: "utvikler", exists: true });
    render(<BudgetRaisePage />);
    expect(await screen.findByRole("option", { name: "team-b (lagret)" })).toBeInTheDocument();
    expect(screen.getByLabelText(/^Team/, { selector: "#profil-team" })).toHaveValue("team-b");
  });

  it("lists the errors and sends nothing when required fields are empty", async () => {
    const fetchMock = mockApi(defaultBudget);
    render(<BudgetRaisePage />);
    fireEvent.click(await screen.findByRole("button", { name: "Fyll på 150 USD" }));
    expect(await screen.findByRole("link", { name: "Velg hva du skal bruke påfyllet til." })).toHaveAttribute(
      "href",
      "#pafyll-kategori"
    );
    expect(raiseCalls(fetchMock)).toHaveLength(0);
  });

  it("explains the ceiling when the raise is refused", async () => {
    mockApi(defaultBudget, { status: 409, body: { error: "cap_reached" } });
    render(<BudgetRaisePage />);
    fireEvent.change(await screen.findByLabelText("Hva skal du bruke påfyllet til?"), { target: { value: "koding" } });
    fireEvent.change(screen.getByLabelText("Hva forventer du å få ut av det?"), { target: { value: "spare_tid" } });
    fireEvent.click(screen.getByRole("button", { name: "Fyll på 150 USD" }));
    expect(await screen.findByText(/Hele påfyllet får ikke plass under månedstaket/)).toBeInTheDocument();
  });

  it("confirms a raise with the new budget", async () => {
    mockApi(defaultBudget, {
      status: 201,
      body: { budgetUsd: 300, expiresAt: "2026-12-01", raisesLeft: 3, dryRun: false },
    });
    render(<BudgetRaisePage />);
    fireEvent.change(await screen.findByLabelText("Hva skal du bruke påfyllet til?"), { target: { value: "koding" } });
    fireEvent.change(screen.getByLabelText("Hva forventer du å få ut av det?"), { target: { value: "spare_tid" } });
    fireEvent.click(screen.getByRole("button", { name: "Fyll på 150 USD" }));
    await waitFor(() => expect(screen.getByText(/Budsjettet ditt er nå 300 USD ut måneden/)).toBeInTheDocument());
  });

  it("tells users with their own fixed budget that raises do not apply", async () => {
    mockApi({
      ...defaultBudget,
      budgetAmount: 1000,
      isOverride: true,
      raiseEligibility: { reason: "own_budget" },
    });
    render(<BudgetRaisePage />);
    expect(await screen.findByText("Påfyll gjelder ikke for deg")).toBeInTheDocument();
    expect(screen.getAllByText(/Du har et eget fast budsjett, så påfyll gjelder ikke deg/)).toHaveLength(1);
    expect(screen.queryByRole("heading", { name: "Kort fortalt" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Fyll på 150 USD" })).not.toBeInTheDocument();
  });
});

const applied = (id: string) => ({
  id,
  createdAt: "2026-12-01T00:00:00Z",
  amountUsd: 150,
  category: "koding",
  teamId: "annet",
  expectedValue: "laere",
  freeText: null,
  status: "applied",
});

describe("BudgetRaisePage history", () => {
  const row = (id: string, month: string, day: string, status = "applied") => ({
    ...applied(id),
    month: `${month}-01`,
    createdAt: `${month}-${day}T08:30:00Z`,
    status,
  });

  it("groups this year's raises by month and shows the newest rows first with their status", async () => {
    vi.setSystemTime(new Date("2026-12-10T10:00:00Z"));
    const raises = [
      row("pending", "2026-12", "01", "pending"),
      row("expired", "2026-11", "02", "expired"),
      { ...row("active", "2026-12", "03"), budgetSetUsd: 300 },
      row("failed", "2026-11", "01", "failed"),
      row("dry", "2026-06", "01", "dry_run"),
      { ...row("old", "2025-12", "31"), freeText: "Fritekst fra i fjor" },
    ];
    mockApi(defaultBudget, undefined, undefined, { status: 200, body: { raises } });
    render(<BudgetRaisePage />);

    const tables = await screen.findAllByRole("table");
    expect(tables).toHaveLength(3);
    expect(tables[0]).toHaveAccessibleName("desember");
    expect(tables[1]).toHaveAccessibleName("november");
    expect(tables[2]).toHaveAccessibleName("juni");
    const [header, newest, pending] = within(tables[0]).getAllByRole("row");
    expect(
      within(header)
        .getAllByRole("columnheader")
        .map((cell) => cell.textContent)
    ).toEqual(["Tidspunkt", "Påfyll", "Formål", "Status"]);
    expect(newest).toHaveTextContent("Aktiv");
    expect(newest).toHaveTextContent("+150 → 300 USD");
    expect(newest).toHaveTextContent("Koding");
    expect(newest).toHaveTextContent("Lære");
    expect(pending).toHaveTextContent("Venter");
    expect(pending).toHaveTextContent("Vent litt og sjekk statusen her før du ber om nytt påfyll.");
    expect(tables[1]).toHaveTextContent("Utløpt");
    expect(tables[1]).toHaveTextContent("Feilet");
    expect(tables[1]).toHaveTextContent("Påfyllet er registrert i historikken.");
    expect(tables[2]).toHaveTextContent("Prøvekjøring");
  });

  it.each([
    ["applied", { budgetSetUsd: 300 }, "+150 → 300 USD"],
    ["expired", { budgetSetUsd: 300 }, "+150 → 300 USD"],
    ["pending", { budgetSetUsd: 300 }, "+150 USD, mål 300 USD"],
    ["failed", { budgetSetUsd: 300 }, "+150 USD, mål 300 USD"],
    ["dry_run", { budgetSetUsd: 300 }, "+150 USD, mål 300 USD"],
    ["applied", { budgetSetUsd: null }, "+150 USD"],
    ["applied", {}, "+150 USD"],
  ])("shows the amount for %s with %j", async (status, target, amount) => {
    vi.setSystemTime(new Date("2026-12-10T10:00:00Z"));
    const raises = [{ ...row("1", "2026-12", "03", status), ...target }];
    mockApi(defaultBudget, undefined, undefined, { status: 200, body: { raises } });
    render(<BudgetRaisePage />);

    expect(await screen.findByRole("cell", { name: amount })).toBeVisible();
  });

  it("keeps refreshed history when the initial response arrives after a raise", async () => {
    vi.setSystemTime(new Date("2026-12-10T10:00:00Z"));
    const initialHistory = Promise.withResolvers<Response>();
    const updatedRaise = { ...row("new", "2026-12", "10"), budgetSetUsd: 300 };
    const fetchMock = mockApi(defaultBudget, { status: 201, body: { raise: updatedRaise } }, undefined, {
      status: 200,
      body: { raises: [updatedRaise] },
    });
    const respond = fetchMock.getMockImplementation()!;
    fetchMock.mockImplementation((url, init) => {
      if (url === "/api/budget/raises" && !init.method) {
        fetchMock.mockImplementation(respond);
        return initialHistory.promise;
      }
      return respond(url, init);
    });
    render(<BudgetRaisePage />);
    const profileHeading = await screen.findByRole("heading", { name: "Profil" });
    expect(profileHeading.compareDocumentPosition(screen.getByText("Laster påfyllene dine."))).toBe(
      Node.DOCUMENT_POSITION_FOLLOWING
    );
    await fillAndSubmit();
    expect(await screen.findByRole("cell", { name: "+150 → 300 USD" })).toBeVisible();

    await act(async () => initialHistory.resolve(Response.json({ raises: [] })));
    expect(screen.getByRole("cell", { name: "+150 → 300 USD" })).toBeVisible();
  });

  it.each([
    [200, "2026-01", true],
    [200, "2025-12", false],
    [199, "2026-01", false],
  ])(
    "reports the history limit for %i rows ending in %s only when all 200 are shown",
    async (count, oldest, limited) => {
      vi.setSystemTime(new Date("2026-12-10T10:00:00Z"));
      const raises = Array.from({ length: count }, (_, i) =>
        row(String(i), i === count - 1 ? oldest : "2026-12", "01")
      );
      mockApi(defaultBudget, undefined, undefined, { status: 200, body: { raises } });
      render(<BudgetRaisePage />);
      fireEvent.click(await screen.findByRole("button", { name: "Påfyllene dine i 2026" }));

      const notice = screen.queryByText("Viser de 200 nyeste påfyllene.");
      if (limited) expect(notice).toBeVisible();
      else expect(notice).not.toBeInTheDocument();
    }
  );

  it("opens a long history and shows one free text at a time; missing text is a dash", async () => {
    vi.setSystemTime(new Date("2026-12-10T10:00:00Z"));
    const raises = [
      { ...row("first", "2026-12", "03"), freeText: "Første fritekst" },
      { ...row("second", "2026-12", "02"), freeText: "Andre fritekst" },
      ...["01", "02", "03", "04"].map((day) => row(day, "2026-11", day)),
    ];
    const fetchMock = mockApi(defaultBudget, undefined, undefined, { status: 200, body: { raises } });
    render(<BudgetRaisePage />);

    const toggle = await screen.findByRole("button", { name: "Påfyllene dine i 2026" });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    expect(within(screen.getByRole("table", { name: "november" })).getAllByText("–")).toHaveLength(4);
    const [first, second] = screen.getAllByRole("button", { name: /^Vis fritekst/ });
    const requests = fetchMock.mock.calls.length;
    expect(screen.queryByText("Første fritekst")).not.toBeInTheDocument();
    fireEvent.click(first);
    expect(screen.getByText("Første fritekst")).toBeVisible();
    fireEvent.click(second);
    expect(screen.queryByText("Første fritekst")).not.toBeInTheDocument();
    expect(screen.getByText("Andre fritekst")).toBeVisible();
    fireEvent.click(second);
    expect(screen.queryByText("Andre fritekst")).not.toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledTimes(requests);
  });

  it("shows the empty state at New Year in Oslo, even with older raises", async () => {
    vi.setSystemTime(new Date("2026-12-31T23:30:00Z"));
    mockApi(defaultBudget, undefined, undefined, { status: 200, body: { raises: [row("old", "2026-12", "31")] } });
    render(<BudgetRaisePage />);
    expect(await screen.findByText("Du har ikke fylt på i år.")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Påfyllene dine i 2027" })).toBeInTheDocument();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
  });
});

describe("BudgetRaisePage remaining raises", () => {
  it.each([
    [0, "4 × 150 USD"],
    [3, "1 × 150 USD"],
    [1, "3 × 150 USD"],
  ])("shows the tile with %i raises used", async (used, text) => {
    const raises = Array.from({ length: used }, (_, i) => applied(String(i)));
    mockApi({ ...defaultBudget, budgetAmount: 150 + 150 * used, raisesLeft: 4 - used, raises });
    render(<BudgetRaisePage />);
    expect(await screen.findByText("Plass under månedstaket")).toBeInTheDocument();
    expect(screen.getByText(text)).toBeInTheDocument();
  });

  it("shows the ceiling and remaining budget at the ceiling and hides the form", async () => {
    mockApi(
      {
        ...defaultBudget,
        budgetAmount: 825,
        raisesLeft: 0,
        raiseEligibility: { budgetUsd: 825, remainingCents: 4275 },
        raises: ["1", "2", "3", "4"].map(applied),
      },
      undefined,
      undefined,
      undefined,
      { ...options, capUsd: 825 }
    );
    render(<BudgetRaisePage />);
    expect(await screen.findByText("0 × 150 USD")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: /Du har nådd månedstaket/ })).toBeVisible();
    expect(
      screen.getByText(
        "Månedstaket er 825 USD. Du har 42,75 USD igjen av budsjettet. Du kan ikke fylle på mer denne måneden."
      )
    ).toBeVisible();
    expect(screen.queryByRole("button", { name: "Fyll på 150 USD" })).not.toBeInTheDocument();
  });

  it("shows the remaining budget when it is close to the ceiling", async () => {
    mockApi({ ...defaultBudget, budgetAmount: 600, raiseEligibility: { budgetUsd: 600, remainingCents: 12345 } });
    render(<BudgetRaisePage />);
    expect(await screen.findByRole("heading", { name: /Du nærmer deg månedstaket/ })).toBeVisible();
    expect(screen.getByText(/Månedstaket er 750 USD\. Du har 123,45 USD igjen av budsjettet\./)).toBeVisible();
  });

  it("shows unknown room under the ceiling when budget options cannot be fetched", async () => {
    const fetchMock = mockApi(defaultBudget);
    const fallback = fetchMock.getMockImplementation()!;
    fetchMock.mockImplementation((url, init) =>
      url === "/api/budget/options"
        ? Promise.resolve(Response.json({ error: "budget_writes_unavailable" }, { status: 503 }))
        : fallback(url, init)
    );
    render(<BudgetRaisePage />);
    const label = await screen.findByText("Plass under månedstaket");
    expect(within(label.parentElement!).getByText("Ukjent")).toBeVisible();
  });
});

describe("BudgetRaisePage profile gate", () => {
  it("disables the raise form until a profile is saved", async () => {
    mockApi(defaultBudget, undefined, { teamId: "", role: "", exists: false });
    render(<BudgetRaisePage />);
    expect(await screen.findByText("Lagre profilen først")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Gå til profilen" })).toHaveAttribute("href", "#profil");
    expect(screen.getByRole("button", { name: "Fyll på 150 USD" })).toBeDisabled();
    expect(screen.getByLabelText("Hva skal du bruke påfyllet til?")).toBeDisabled();
    for (const id of ["#pafyll-team", "#pafyll-verdi", "#pafyll-fritekst"])
      expect(document.querySelector(id)).toHaveAttribute("disabled");
  });

  it("enables the raise form once the profile is saved", async () => {
    const fetchMock = mockApi(defaultBudget, undefined, { teamId: "", role: "", exists: false });
    render(<BudgetRaisePage />);
    expect(await screen.findByRole("button", { name: "Fyll på 150 USD" })).toBeDisabled();
    fetchMock.mockImplementation(
      async () => new Response(JSON.stringify({ teamId: "annet", role: "utvikler", exists: true }), { status: 200 })
    );
    fireEvent.change(screen.getByLabelText(/^Team/, { selector: "#profil-team" }), { target: { value: "annet" } });
    fireEvent.change(screen.getByLabelText(/^Rolle/), { target: { value: "utvikler" } });
    fireEvent.click(screen.getByRole("button", { name: /Lagre/ }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Fyll på 150 USD" })).toBeEnabled());
    expect(screen.queryByText("Lagre profilen først")).not.toBeInTheDocument();
  });

  it("still explains a 409 profile_required from the server", async () => {
    mockApi(defaultBudget, { status: 409, body: { error: "profile_required" } });
    render(<BudgetRaisePage />);
    await fillAndSubmit();
    expect(await screen.findByText(/Lagre team og rolle under «Profil»/)).toBeInTheDocument();
  });
});

describe("BudgetRaisePage «Kort fortalt»", () => {
  it("says the ceiling is reached instead of offering a raise", async () => {
    const r = {
      createdAt: "2026-12-01T00:00:00Z",
      amountUsd: 150,
      category: "koding",
      teamId: "annet",
      expectedValue: "laere",
      freeText: null,
      status: "applied",
    };
    mockApi({
      ...defaultBudget,
      budgetAmount: 750,
      raisesLeft: 0,
      raiseEligibility: { budgetUsd: 750, remainingCents: 0 },
      isOverride: true,
      raises: ["1", "2", "3", "4"].map((id) => ({ ...r, id })),
    });
    render(<BudgetRaisePage />);
    await screen.findByRole("heading", { name: "Kort fortalt" });
    expect(screen.queryByText(/Trenger du mer, fyller/)).not.toBeInTheDocument();
    expect(screen.getAllByText(/Det er ikke plass til flere påfyll/).length).toBeGreaterThan(0);
  });
});

async function fillAndSubmit() {
  fireEvent.change(await screen.findByLabelText("Hva skal du bruke påfyllet til?"), { target: { value: "koding" } });
  fireEvent.change(screen.getByLabelText("Hva forventer du å få ut av det?"), { target: { value: "spare_tid" } });
  fireEvent.click(screen.getByRole("button", { name: "Fyll på 150 USD" }));
}
const raiseCalls = (m: ReturnType<typeof mockApi>) =>
  m.mock.calls.filter(([u, init]) => u === "/api/budget/raises" && init.method === "POST");

describe("BudgetRaisePage review fixes", () => {
  it("clears the key and keeps the form open when a new raise gets 429", async () => {
    let n = 0;
    const m = vi.fn(async (url: string, init: RequestInit) => {
      const json = (st: number, body: object) => new Response(JSON.stringify(body), { status: st });
      if (url === "/api/budget") return json(200, defaultBudget);
      if (url === "/api/budget/options") return json(200, options);
      if (url === "/api/budget/profile") return json(200, { teamId: "annet", role: "utvikler", exists: true });
      if (init.method !== "POST") return json(200, { raises: [] });
      n++;
      if (n === 1) return json(429, { error: "rate_limited" });
      return json(201, { raise: { status: "applied" }, budgetUsd: 300, raisesLeft: 3 });
    });
    vi.stubGlobal("fetch", m);
    render(<BudgetRaisePage />);
    await fillAndSubmit();
    expect(await screen.findByText(/Vent ett minutt og prøv igjen/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Prøv igjen" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Fyll på 150 USD" }));
    const raises = () => raiseCalls(m);
    await waitFor(() => expect(raises()).toHaveLength(2));
    const key = (c: [string, RequestInit]) => (c[1].headers as Record<string, string>)["Idempotency-Key"];
    expect(key(raises()[1])).not.toBe(key(raises()[0]));
  });

  it("keeps the key and «Prøv igjen» when a new raise gets 503", async () => {
    const m = mockApi(defaultBudget, { status: 503, body: { error: "budget_writes_unavailable" } });
    render(<BudgetRaisePage />);
    await fillAndSubmit();
    const retry = await screen.findByRole("button", { name: "Prøv igjen" });
    expect(screen.queryByRole("button", { name: "Fyll på 150 USD" })).not.toBeInTheDocument();
    fireEvent.click(retry);
    await waitFor(() => expect(raiseCalls(m)).toHaveLength(2));
    const key = (c: [string, RequestInit]) => (c[1].headers as Record<string, string>)["Idempotency-Key"];
    expect(key(raiseCalls(m)[1])).toBe(key(raiseCalls(m)[0]));
  });

  it.each([429, 502])("keeps the key and «Prøv igjen» when a retry gets %i", async (status) => {
    let n = 0;
    const m = vi.fn(async (url: string, init: RequestInit) => {
      const json = (st: number, body: object) => new Response(JSON.stringify(body), { status: st });
      if (url === "/api/budget") return json(200, defaultBudget);
      if (url === "/api/budget/options") return json(200, options);
      if (url === "/api/budget/profile") return json(200, { teamId: "annet", role: "utvikler", exists: true });
      if (init.method !== "POST") return json(200, { raises: [] });
      n++;
      if (n === 2) return json(status, { error: status === 429 ? "rate_limited" : "github_error" });
      return json(200, { raise: { status: "pending" } });
    });
    vi.stubGlobal("fetch", m);
    render(<BudgetRaisePage />);
    await fillAndSubmit();
    fireEvent.click(await screen.findByRole("button", { name: "Prøv igjen" }));
    const raises = () => raiseCalls(m);
    await waitFor(() => expect(raises()).toHaveLength(2));
    fireEvent.click(await screen.findByRole("button", { name: "Prøv igjen" }));
    await waitFor(() => expect(raises()).toHaveLength(3));
    const key = (c: [string, RequestInit]) => (c[1].headers as Record<string, string>)["Idempotency-Key"];
    expect(key(raises()[2])).toBe(key(raises()[0]));
    expect(screen.queryByRole("button", { name: "Fyll på 150 USD" })).not.toBeInTheDocument();
  });

  it("shows the form again with a fresh key once the pending raise resolves", async () => {
    let n = 0;
    const m = vi.fn(async (url: string, init: RequestInit) => {
      const json = (status: number, body: object) => new Response(JSON.stringify(body), { status });
      if (url === "/api/budget") return json(200, defaultBudget);
      if (url === "/api/budget/options") return json(200, options);
      if (url === "/api/budget/profile") return json(200, { teamId: "annet", role: "utvikler", exists: true });
      if (init.method !== "POST") return json(200, { raises: [] });
      n++;
      return json(200, {
        raise: { status: n === 1 ? "pending" : "applied" },
        replayed: n === 2,
        budgetUsd: 300,
        raisesLeft: 3,
      });
    });
    vi.stubGlobal("fetch", m);
    render(<BudgetRaisePage />);
    await fillAndSubmit();
    fireEvent.click(await screen.findByRole("button", { name: "Prøv igjen" }));
    expect(await screen.findByRole("button", { name: "Fyll på 150 USD" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Prøv igjen" })).not.toBeInTheDocument();
    await fillAndSubmit();
    const raises = () => raiseCalls(m);
    await waitFor(() => expect(raises()).toHaveLength(3));
    const key = (c: [string, RequestInit]) => (c[1].headers as Record<string, string>)["Idempotency-Key"];
    expect(key(raises()[1])).toBe(key(raises()[0]));
    expect(key(raises()[2])).not.toBe(key(raises()[0]));
  });

  it("offers a same-key retry after github_error on the last raise, even when the reload hides the form", async () => {
    const row = (id: string, status: string) => ({
      id,
      createdAt: "2026-12-01T00:00:00Z",
      amountUsd: 150,
      category: "koding",
      expectedValue: "spare_tid",
      status,
    });
    const before = { ...defaultBudget, isOverride: true, raises: ["1", "2", "3"].map((id) => row(id, "applied")) };
    const after = {
      ...before,
      raisesLeft: 0,
      raiseEligibility: { budgetUsd: 750, remainingCents: 0 },
      raises: [...before.raises, row("4", "pending")],
    };
    let posted = false;
    const m = vi.fn(async (url: string, init: RequestInit) => {
      const json = (status: number, body: object) => new Response(JSON.stringify(body), { status });
      if (url === "/api/budget") return json(200, posted ? after : before);
      if (url === "/api/budget/options") return json(200, options);
      if (url === "/api/budget/profile") return json(200, { teamId: "annet", role: "utvikler", exists: true });
      if (init.method !== "POST") return json(200, { raises: [] });
      posted = true;
      return json(502, { error: "github_error" });
    });
    vi.stubGlobal("fetch", m);
    render(<BudgetRaisePage />);
    await fillAndSubmit();
    const retry = await screen.findByRole("button", { name: "Prøv igjen" });
    await waitFor(() => expect(screen.queryByRole("button", { name: "Fyll på 150 USD" })).not.toBeInTheDocument());
    fireEvent.click(retry);
    const raises = () => raiseCalls(m);
    await waitFor(() => expect(raises()).toHaveLength(2));
    const key = (c: [string, RequestInit]) => (c[1].headers as Record<string, string>)["Idempotency-Key"];
    // The key survives the github_error reload.
    expect(key(raises()[1])).toBe(key(raises()[0]));
    expect(raises()[1][1].body).toBe(raises()[0][1].body);
  });

  it("survives raises: null from copilot-api", async () => {
    mockApi({ ...defaultBudget, raises: null });
    render(<BudgetRaisePage />);
    expect(await screen.findByText("Du har ikke fylt på i år.")).toBeInTheDocument();
    expect(screen.getByText("Plass under månedstaket")).toBeInTheDocument();
  });

  it("shows a separate error when the history is unavailable", async () => {
    mockApi(defaultBudget, undefined, undefined, { status: 503, body: {} });
    render(<BudgetRaisePage />);
    expect(await screen.findByText("Vi får ikke vist påfyllene dine nå.")).toBeInTheDocument();
  });

  it("sends no team unless the user picked one, so the profile team stays the default", async () => {
    const m = mockApi(defaultBudget, {
      status: 201,
      body: { raise: { status: "applied" }, budgetUsd: 300, raisesLeft: 3 },
    });
    render(<BudgetRaisePage />);
    await fillAndSubmit();
    await waitFor(() => expect(raiseCalls(m)).toHaveLength(1));
    expect(JSON.parse(raiseCalls(m)[0][1].body as string)).not.toHaveProperty("teamId");
  });

  it("counts raises from the default budget, not GitHub's current budget", async () => {
    mockApi({ ...defaultBudget, budgetAmount: 800, raises: [] });
    render(<BudgetRaisePage />);
    expect(await screen.findByText("4 × 150 USD")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Fyll på 150 USD" })).toBeInTheDocument();
  });

  it("shows a pending replay as pending and keeps the key for the retry", async () => {
    const m = mockApi(defaultBudget, { status: 200, body: { raise: { status: "pending" }, replayed: true } });
    render(<BudgetRaisePage />);
    await fillAndSubmit();
    expect(await screen.findByText("Påfyllet venter på GitHub")).toBeInTheDocument();
    expect(
      screen.getByText(/vet ikke ennå om endringen gikk gjennom[^]*uten å laste inn siden på nytt/)
    ).toBeInTheDocument();
    expect(screen.queryByText(/allerede registrert|Du har fått påfyll/)).not.toBeInTheDocument();
    // Raises are left, but the form is hidden until this raise resolves.
    expect(screen.queryByRole("button", { name: "Fyll på 150 USD" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Prøv igjen" }));
    await waitFor(() => expect(raiseCalls(m)).toHaveLength(2));
    const key = (c: [string, RequestInit]) => (c[1].headers as Record<string, string>)["Idempotency-Key"];
    expect(key(raiseCalls(m)[1])).toBe(key(raiseCalls(m)[0]));
  });

  it("does not claim a refusal when GitHub answered badly", async () => {
    const m = mockApi(defaultBudget, { status: 502, body: { error: "github_error" } });
    render(<BudgetRaisePage />);
    await fillAndSubmit();
    expect(await screen.findByText("Vi vet ikke om påfyllet gikk gjennom")).toBeInTheDocument();
    expect(screen.queryByText("Du fikk ikke påfyll")).not.toBeInTheDocument();
    expect(screen.getByText(/uten å laste inn siden på nytt/)).toBeInTheDocument();
    await waitFor(() => {
      expect(m.mock.calls.filter(([u]) => u === "/api/budget")).toHaveLength(2);
      expect(m.mock.calls.filter(([u, init]) => u === "/api/budget/raises" && !init.method)).toHaveLength(2);
    });
  });

  it("shows a failed replay as failed", async () => {
    mockApi(defaultBudget, { status: 200, body: { raise: { status: "failed" }, replayed: true } });
    render(<BudgetRaisePage />);
    await fillAndSubmit();
    expect(await screen.findByText("Påfyllet feilet")).toBeInTheDocument();
  });

  it("says a dry run changed nothing in GitHub", async () => {
    mockApi(defaultBudget, {
      status: 201,
      body: { raise: { status: "dry_run" }, budgetUsd: 300, raisesLeft: 3, dryRun: true },
    });
    render(<BudgetRaisePage />);
    await fillAndSubmit();
    expect(await screen.findByText("Testkjøring: ingenting er endret i GitHub")).toBeInTheDocument();
    expect(screen.queryByText(/Budsjettet ditt er nå/)).not.toBeInTheDocument();
  });
});
