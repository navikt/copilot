import { spawn, type ChildProcess } from "node:child_process";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { expect, test } from "@playwright/test";

// «Lagre som PDF» on the survey results (#1826): the pages in print media, and a PDF of each.
// The PDFs land in PDF_OUT when set (for a person to look at), else in the test output.

const PORT = 3997;
const BASE = `http://127.0.0.1:${PORT}`;
const ADMINS = "e2e-admins";

const opts = (counts: Record<string, number>) =>
  Object.entries(counts).map(([value, count]) => ({ value, count, suppressed: false }));
const scale = (c: number[], version = 1) => {
  const n = c.reduce((a, b) => a + b, 0);
  return {
    version,
    n,
    options: opts(Object.fromEntries(c.map((x, i) => [String(i + 1), x]))),
    mean: c.reduce((a, x, i) => a + x * (i + 1), 0) / n,
    agree: (c[3] + c[4]) / n,
  };
};
const choice = (counts: Record<string, number>) => {
  const n = Object.values(counts).reduce((a, b) => a + b, 0);
  return { version: 1, n, options: opts(counts) };
};
const wave = (id: string, title: string, starts: string, ends: string, responses: number) => ({
  id,
  title,
  starts,
  ends,
  status: "stengt",
  responses,
  suppressed: false,
  series: "utviklerundersokelsen",
  channels: { web: responses },
});

const STATEMENTS = [
  ["tilfredshet", "Alt i alt er jeg fornøyd med KI-kodeverktøyene vi har tilgang til i Nav."],
  ["kognitiv-belastning", "KI-kodeverktøy reduserer mental innsats på repetitive oppgaver."],
  ["oppgavegjennomforing", "KI-kodeverktøy hjelper meg å komme videre når jeg står fast."],
];

// Question ids match apps/copilot-survey/surveys/q4-2026.json, so the page draws the Likert bars.
const RESULTS = {
  ...wave("q4-2026", "Utviklerundersøkelsen høsten 2026", "2026-10-13", "2026-10-27", 142),
  status: "åpen",
  questions: [
    {
      id: "erfaring",
      type: "choice",
      text: "Hvor mange års erfaring har du som teknolog?",
      versions: [choice({ "0–2": 12, "3–5": 30, "6–10": 45, "11+": 55 })],
    },
    {
      id: "pastander",
      type: "matrix",
      text: "Hvor enig er du i disse påstandene?",
      items: STATEMENTS.map(([id, text], i) => ({ id, text, versions: [scale([4 + i, 10, 20, 50 - i * 5, 30])] })),
    },
  ],
};

const COMPARE = {
  surveys: [
    wave("q2-2026", "Utviklerundersøkelsen våren 2026", "2026-03-24", "2026-04-30", 165),
    wave("q4-2026", "Utviklerundersøkelsen høsten 2026", "2026-10-13", "2026-10-27", 142),
  ],
  questions: [
    {
      id: "verktoy",
      type: "multi",
      text: "Hvilke KI-kodemiljøer bruker du i dag?",
      break: false,
      waves: [
        { excluded: 0, versions: [choice({ "VS Code": 99, IntelliJ: 50, "Copilot CLI": 16 })] },
        { excluded: 0, versions: [choice({ "VS Code": 80, IntelliJ: 40, "Copilot CLI": 22 })] },
      ],
    },
    {
      id: "pastander",
      type: "matrix",
      text: "Hvor enig er du i disse påstandene?",
      min: 1,
      max: 5,
      labels: ["Helt uenig", "Uenig", "Nøytral", "Enig", "Helt enig"],
      items: STATEMENTS.map(([id, text], i) => ({
        id,
        text,
        break: i === 2,
        waves: [
          { excluded: 14, versions: [scale([10, 20, 40, 60 - i * 10, 35])] },
          { excluded: 0, versions: [scale([4, 10, 20, 50, 30 + i * 5], i === 2 ? 2 : 1)] },
        ],
      })),
    },
  ],
};

const FOUR_ROUNDS = [
  wave("q2-2025", "Utviklerundersøkelsen våren 2025", "2025-03-24", "2025-04-30", 95),
  wave("q4-2025", "Utviklerundersøkelsen høsten 2025", "2025-10-13", "2025-10-27", 104),
  ...COMPARE.surveys,
];
const FOUR_ROUND_IDS = FOUR_ROUNDS.map((round) => round.id).join(",");

let mock: Server;
let app: ChildProcess | undefined;
let teamLoad: Promise<void> | undefined;

test.beforeAll(async () => {
  mock = createServer(async (req, res) => {
    const json = (data: unknown) => {
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify(data));
    };
    if (req.url === "/introspect")
      return json({ active: true, name: "E2E, Test", preferred_username: "e2e@nav.no", groups: [ADMINS] });
    if (req.url === "/api/v1/surveys/active") return json({ surveys: [] });
    if (req.url === "/api/v1/admin/surveys/q4-2026/results") return json(RESULTS);
    const { pathname: path, searchParams } = new URL(req.url!, "http://localhost");
    if (path === "/api/v1/admin/surveys/compare") {
      return json(searchParams.get("ids") === FOUR_ROUND_IDS ? { surveys: FOUR_ROUNDS, questions: [] } : COMPARE);
    }
    // The compare page only accepts ids that the admin survey list knows (#3482).
    if (req.url === "/api/v1/admin/surveys") return json({ surveys: FOUR_ROUNDS });
    if (req.url === "/defs/q4-2026.json")
      return json(JSON.parse(readFileSync("../copilot-survey/surveys/q4-2026.json", "utf8")));
    const reportMonth = searchParams.get("month") ?? new Date().toISOString().slice(0, 7);
    if (path === "/api/v1/admin/feedback")
      return json({ month: reportMonth, rows: [{ page: "/eksempel", item: "page", useful: 12, notUseful: 5 }] });
    if (path === "/api/v1/admin/feedback/entries") return json([]);
    if (path === "/api/v1/admin/billing/budget-pressure")
      return json({ asOf: `${reportMonth}-01`, total: 42, near: 6, atOrOver: 3, estimated: false });
    if (path === "/api/v1/admin/budget/raises")
      return json({
        month: reportMonth,
        page: Number(searchParams.get("page") ?? 1),
        pageSize: 50,
        total: 1,
        raises: [
          {
            id: "1",
            createdAt: `${reportMonth}-01T00:00:00Z`,
            githubLogin: "testbruker",
            displayName: null,
            amountUsd: 50,
            budgetSetUsd: 100,
            category: "testing",
            teamId: "test",
            expectedValue: "",
            status: "applied",
            adminOverride: false,
            hasFreeText: false,
            flag: "",
          },
        ],
      });
    if (path === "/api/v1/admin/budget/users") return json({ month: reportMonth, users: [] });

    if (path === "/api/v1/copilot/usage/copilot-prs")
      return json([
        { month: new Date().toISOString().slice(0, 7), created_by_copilot: 20, reviewed_by_copilot: 40, days: 1 },
      ]);
    if (path === "/api/v1/copilot/usage/cohort-retention") return json([]);
    if (path === "/api/v1/copilot/usage/segments" || path === "/api/v1/copilot/usage/daily-summary") return json(null);
    if (/^\/api\/v1\/copilot\/usage\/(metrics|trends|clients|editors|credits-per-user)$/.test(path)) return json([]);
    if (path === "/api/v1/copilot/adoption/cohorts") return json([]);
    if (path === "/api/v1/copilot/adoption/summary" || path === "/api/v1/copilot/adoption/staleness") return json(null);
    if (path === "/api/v1/copilot/adoption/teams") {
      const teams = Array.from({ length: 10 }, (_, i) => ({
        team_slug: `team-${i}`,
        team_name: `Team ${i}`,
        active_repos: 10,
        recently_active_repos: 8,
        repos_with_customizations: 4,
        adoption_pct: 40,
        adoption_active_pct: 50,
      }));
      return json({ teams, total_teams: 10, teams_with_adoption: 10, adoption_pct: 100, small_teams: 0 });
    }
    if (path === "/api/v1/copilot/adoption/languages")
      return json(
        Array.from({ length: 10 }, (_, i) => ({
          language: `Språk ${i}`,
          total_repos: 10,
          recently_active_repos: 8,
          repos_with_customizations: 4,
          adoption_rate: 0.4,
          adoption_rate_active_only: 0.5,
        }))
      );
    if (path === "/api/v1/copilot/customizations/details")
      return json(
        Array.from({ length: 8 }, (_, i) => ({
          category: "skills",
          file_name: `skill-${i}`,
          repo_count: 10 - i,
          active_repo_count: 2,
        }))
      );
    if (path === "/api/v1/copilot/usage/team-gross") {
      const month = new URL(req.url!, "http://localhost").searchParams.get("month");
      if (month === "2026-05") await teamLoad;
      return json({
        month,
        last_usage_day: `${month}-01`,
        comparison: "incomplete",
        small_teams: 0,
        teams: ["alpha", "beta"].map((team_slug, i) => ({
          team_id: String(i + 1),
          team_slug,
          users: 5,
          amount_usd: 30,
          per_user_usd: 6,
          change_usd: null,
        })),
      });
    }
    if (path === "/api/v1/copilot/usage/team-net") return json(null);
    if (path === "/api/v1/copilot/usage/my-teams") return json(["alpha"]);
    if (path === "/api/v1/copilot/usage/repositories")
      return json([
        {
          repo_id: "1",
          repo_owner: "eksempel",
          repo_name: "test-repo",
          repo_visibility: "PUBLIC",
          pr_created_by_copilot: 20,
          pr_reviewed_by_copilot: 40,
          pr_total_merged: 80,
          pr_avg_median_minutes_to_merge: 150,
        },
      ]);
    if (path === "/api/v1/admin/billing/monthly") return json({ months: [], coverage: {} });
    if (path === "/api/v1/copilot/billing/model-daily")
      return json([{ day: `${new Date().toISOString().slice(0, 7)}-01`, net_amount: 100 }]);
    if (/\/(active-users|volume|model-breakdown|monthly-trend|high-consumers)$/.test(path)) return json([]);
    if (path === "/api/v1/admin/billing/budget-days")
      return json(
        ["2026-10-01", "2026-11-01"].map((day) => ({
          day,
          users: 10,
          snapshots: 10,
          bands: [{ first: 0, last: 6, label: "Alle", users: 10 }],
        }))
      );
    if (path === "/api/v1/admin/billing/cost-forecast")
      return json({
        month: "2026-11",
        days_elapsed: 20,
        days_in_month: 30,
        budget_status: "missing",
        models: [{ model: "trend", net_low_usd: 2400, net_mid_usd: 3000, net_high_usd: 3600, range_pct: 20 }],
        days: Array.from({ length: 30 }, (_, i) => ({
          day: `2026-11-${String(i + 1).padStart(2, "0")}`,
          net_usd: 100 * (i + 1),
          forecast: i >= 20,
        })),
        year_forecast: [
          { month: "2026-10", cumulative_net_usd: 8000, low: 8000, high: 8000, forecast: false },
          { month: "2026-11", cumulative_net_usd: 11000, low: 10000, high: 12000, forecast: true },
          { month: "2026-12", cumulative_net_usd: 14000, low: 12000, high: 16000, forecast: true },
        ],
        year_end: { mid: 14000, low: 12000, high: 16000 },
      });
    res.writeHead(404).end();
  });
  await new Promise<void>((r) => mock.listen(0, "127.0.0.1", r));
  const url = `http://127.0.0.1:${(mock.address() as AddressInfo).port}`;
  app = spawn("node", [".e2e/a/server.js"], {
    env: {
      ...process.env,
      NODE_ENV: "production",
      PORT: String(PORT),
      HOSTNAME: "127.0.0.1",
      COPILOT_SURVEY_URL: url,
      COPILOT_API_URL: url,
      SURVEY_DEFINITIONS_URL: `${url}/defs`,
      COPILOT_ADMIN_GROUP_ID: ADMINS,
      NAIS_TOKEN_INTROSPECTION_ENDPOINT: `${url}/introspect`,
    },
    stdio: "inherit",
  });
  for (let i = 0; i < 100; i++) {
    try {
      await fetch(`${BASE}/`);
      return;
    } catch {
      await new Promise((r) => setTimeout(r, 200));
    }
  }
  throw new Error("app did not start");
});

test.afterAll(async () => {
  mock.close();
  const p = app;
  if (p && p.exitCode === null) await new Promise((r) => (p.once("exit", r), p.kill()));
});

test.use({ extraHTTPHeaders: { Authorization: "Bearer e2e" } });

for (const width of [320, 375]) {
  test(`feedback counters share a row without overflow at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 812 });
    await page.goto(`${BASE}/admin/tilbakemeldinger`);

    const positions = await Promise.all(
      (
        [
          ["Nyttig", "12"],
          ["Ikke nyttig", "5"],
          ["Andel nyttige svar", /71\s%/],
        ] as const
      ).map(async ([name, value]) => {
        const card = page.getByRole("region", { name, exact: true });
        const number = card.getByText(value, { exact: true });
        await expect(number).toBeVisible();
        await expect(number).toHaveCSS("font-size", "18px");
        await expect(number).toHaveCSS("font-weight", "600");
        const label = card.getByRole("heading");
        await expect(label).toHaveCSS("font-size", "14px");
        await expect(label).toHaveCSS("height", "20px");
        return (await card.boundingBox())!.y;
      })
    );

    expect(new Set(positions).size).toBe(1);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width);
  });
}

test("four survey round counters share a row without overflow at 320px", async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 812 });
  await page.goto(`${BASE}/admin/undersokelser/sammenlign?ids=${FOUR_ROUND_IDS}`);

  const strip = page.getByRole("region", { name: "Kort fortalt" });
  const positions = await Promise.all(
    FOUR_ROUNDS.map(async ({ title, responses }) => {
      const card = strip.getByRole("region", { name: title, exact: true });
      await expect(card.getByText(String(responses), { exact: true })).toBeVisible();
      return (await card.boundingBox())!.y;
    })
  );

  expect(new Set(positions).size).toBe(1);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(320);
});

test("budget stats stack on mobile and keep links and details accessible", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 });
  await page.goto(`${BASE}/admin/budsjett`);

  const strip = page.getByRole("region", { name: "Kort fortalt" });
  for (const name of ["Se påfyll", "Se hvem som har fylt på", "Se aktive og utløpte påfyll"]) {
    await expect(strip.getByRole("link", { name, exact: true })).toBeVisible();
  }
  const cards = await Promise.all(
    ["Påfyll i måneden", "Personer med påfyll", "Ekstra budsjett", "Har brukt opp budsjettet"].map((name) =>
      strip.getByRole("region", { name, exact: true }).boundingBox()
    )
  );
  expect(new Set(cards.map((card) => card!.x)).size).toBe(1);
  expect(new Set(cards.map((card) => card!.y)).size).toBe(4);

  const pressure = strip.getByRole("region", { name: "Har brukt opp budsjettet" });
  const toggle = pressure.getByRole("button", { name: "Vis mer" });
  await expect(toggle).toHaveAttribute("aria-expanded", "false");
  await expect(pressure.getByText(/Nær grensen: 6 personer/)).toBeHidden();
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-expanded", "true");
  await expect(pressure.getByText(/Nær grensen: 6 personer/)).toBeVisible();
  await expect(pressure.getByText(/42 personer med budsjett\. Data til og med/)).toBeVisible();
});

test("trend filters keep focus and preserve repeated parameters on mobile", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 });
  const url = `${BASE}/innsikt/trender`;
  await page.goto(`${url}?periode=6&hendelser=alle&visning=a&visning=b`);
  const two = page.getByRole("button", { name: "Filter (2)" });
  await two.click();
  const dialog = page.getByRole("dialog", { name: "Filter" });
  await expect(dialog.getByRole("combobox", { name: "Periode" })).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(two).toBeFocused();
  await page.getByRole("button", { name: /Alle hendelser/ }).click();
  await expect(page).toHaveURL(`${url}?periode=6&visning=a&visning=b`);
  const one = page.getByRole("button", { name: "Filter (1)" });
  await expect(one).toBeFocused();
  await one.click();
  await page.setViewportSize({ width: 768, height: 812 });
  await expect(dialog).toBeHidden();
  await expect(page.getByRole("combobox", { name: "Periode" })).toBeFocused();
});

test("the mobile chart legend sits below the plot and toggles by keyboard", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 });
  await page.goto(`${BASE}/innsikt/trender`);
  const figure = page.getByRole("region", { name: "Copilot i pull requests" });
  const plot = figure.getByRole("img", { name: /Pull requests laget av Copilot/ });
  const series = figure.getByRole("button", { name: "Laget av Copilot", exact: true });
  await expect(series).toBeVisible();
  const bounds = (await series.boundingBox())!;
  const chart = (await plot.boundingBox())!;
  expect(bounds.height).toBeGreaterThanOrEqual(44);
  expect(bounds.width).toBeGreaterThanOrEqual(44);
  expect(bounds.y).toBeGreaterThanOrEqual(chart.y + chart.height - 1);
  await series.press("Space");
  await expect(series).toHaveAttribute("aria-pressed", "false");
  await page.setViewportSize({ width: 1280, height: 812 });
  await expect(series).toBeHidden();
  await expect(plot).toBeVisible();
});

test("adoption legends keep the row-based plot height and toggle by keyboard", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 });
  await page.goto(`${BASE}/innsikt/tilpasninger`);
  const charts = [
    ["Team med høyest andel aktive repoer med tilpasninger", "Aktive repoer", 400],
    ["Andel repoer med tilpasninger per programmeringsspråk", "Aktive repoer", 400],
    ["Skills", "Egne", 284],
  ] as const;
  for (const [title, label, height] of charts) {
    const figure = page.locator("figure").filter({ has: page.getByRole("heading", { name: title, exact: true }) });
    const button = figure.getByRole("button", { name: label, exact: true });
    await expect(button).toBeVisible({ timeout: 5000 });
    const plot = (await figure.locator("canvas").boundingBox())!;
    const target = (await button.boundingBox())!;
    expect(plot.height).toBe(height);
    expect(target.y).toBeGreaterThanOrEqual(plot.y + plot.height - 1);
    expect(target.width).toBeGreaterThanOrEqual(44);
    expect(target.height).toBeGreaterThanOrEqual(44);
    await button.press("Space");
    await expect(button).toHaveAttribute("aria-pressed", "false");
  }
  await page.setViewportSize({ width: 1280, height: 812 });
  for (const [title, label, height] of charts) {
    const figure = page.locator("figure").filter({ has: page.getByRole("heading", { name: title, exact: true }) });
    await expect(figure.getByRole("button", { name: label, exact: true })).toBeHidden();
    await expect.poll(async () => (await figure.locator("canvas").boundingBox())?.height).toBe(height);
  }
});

test("team filter keeps the open sheet and edits when data arrives", async ({ page }) => {
  const { promise, resolve } = Promise.withResolvers<void>();
  teamLoad = promise;
  try {
    await page.setViewportSize({ width: 375, height: 812 });
    await page.goto(`${BASE}/innsikt/team?month=2026-05`, { waitUntil: "commit" });
    await page.getByRole("button", { name: "Filter (1)" }).click();
    const dialog = page.getByRole("dialog", { name: "Filter" });
    await dialog.getByRole("checkbox", { name: "Språk" }).check();
    const search = dialog.getByRole("searchbox");
    await search.fill("alpha");
    const mine = dialog.getByRole("checkbox", { name: "Vis bare mine team" });
    await expect(mine).toBeHidden();
    resolve();
    await expect(mine).toBeEnabled({ timeout: 5000 });
    await expect(search).toBeFocused();
    await expect(search).toHaveValue("alpha");
    await expect(dialog.getByRole("checkbox", { name: "Språk" })).toBeChecked();
  } finally {
    resolve();
    teamLoad = undefined;
  }
});

test("team ownership follows Back and Forward", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 });
  const url = `${BASE}/innsikt/team`;
  await page.goto(`${url}?month=2026-09`);
  const filter = page.getByRole("button", { name: /^Filter \(/ });
  const dialog = page.getByRole("dialog", { name: "Filter" });
  const mine = dialog.getByRole("checkbox", { name: "Vis bare mine team" });
  const beta = page.getByRole("region", { name: "Forbruk per team" }).getByText("beta");
  const chip = page.getByRole("button", { name: /Vis bare mine team/ });
  await expect(beta).toBeVisible();
  await filter.click();
  await dialog.getByRole("combobox", { name: "Måned" }).selectOption("2026-10");
  await dialog.getByRole("button", { name: "Vis resultat" }).click();
  await expect(page).toHaveURL(`${url}?month=2026-10`);
  await filter.click();
  await mine.click();
  await dialog.getByRole("button", { name: "Vis resultat" }).click();
  await expect(page).toHaveURL(`${url}?month=2026-10&mine=1`);
  await expect(chip).toBeVisible();
  await expect(beta).toBeHidden();
  await page.goBack();
  await expect(page).toHaveURL(`${url}?month=2026-09`);
  await expect(chip).toBeHidden();
  await expect(beta).toBeVisible();
  await filter.click();
  await expect(mine).not.toBeChecked();
  await page.keyboard.press("Escape");
  await page.goForward();
  await expect(page).toHaveURL(`${url}?month=2026-10&mine=1`);
  await expect(chip).toBeVisible();
  await expect(beta).toBeHidden();
});

test("the local-model table keeps its first column sticky on tablets", async ({ page }) => {
  await page.setViewportSize({ width: 768, height: 812 });
  await page.goto(`${BASE}/innsikt/lokale-modeller`);
  const table = page
    .getByRole("region", { name: "Hva hver modell er godkjent for" })
    .getByRole("region", { name: "Tabell: antall per oppgavetype" });
  const first = table.getByRole("columnheader", { name: "Modell" });
  await expect(first).toBeVisible();
  await expect(first).toHaveCSS("position", "sticky");
  let movement: number | undefined;
  await expect
    .poll(async () => {
      // The streamed table can replace the fallback between browser calls.
      const result = await table.evaluate((el) => {
        const header = el.querySelector("thead th");
        if (!header || el.scrollWidth <= el.clientWidth) return null;
        const before = header.getBoundingClientRect().x;
        el.scrollLeft = el.scrollWidth;
        return { scrollLeft: el.scrollLeft, movement: header.getBoundingClientRect().x - before };
      });
      movement = result?.movement;
      return result?.scrollLeft ?? 0;
    })
    .toBeGreaterThan(0);
  expect(movement).toBeCloseTo(0, 0);
  await page.setViewportSize({ width: 767, height: 812 });
  await expect(table.locator("tbody tr").first()).toHaveCSS("display", "block");
  expect(await table.evaluate((el) => el.scrollWidth - el.clientWidth)).toBe(0);
});

test("the team filter combines month, search, own teams and columns in one sheet", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 });
  const url = `${BASE}/innsikt/team`;
  await page.goto(`${url}?month=2026-09&mine=1&visning=a&visning=b`);
  const filter = (count: number) => page.getByRole("button", { name: `Filter (${count})` });
  await filter(2).click();
  const dialog = page.getByRole("dialog", { name: "Filter" });
  await dialog.getByRole("searchbox").fill("  ukjent  ");
  await dialog.getByRole("checkbox", { name: "Språk" }).check();
  await dialog.getByRole("button", { name: "Vis resultat" }).click();
  await expect(filter(4)).toBeFocused();
  await expect(page.getByText("Ingen av dine team passer søket.")).toBeVisible();
  await page.getByRole("button", { name: /ukjent/ }).click();
  await expect(filter(3)).toBeFocused();
  await page.getByRole("button", { name: /september 2026/ }).click();
  await expect(page).toHaveURL(`${url}?mine=1&visning=a&visning=b`);
  await expect(filter(2)).toBeFocused();
  await page.getByRole("button", { name: /Vis bare mine team/ }).click();
  await expect(page).toHaveURL(`${url}?visning=a&visning=b`);
  await expect(filter(1)).toBeFocused();
  await expect(page.getByRole("region", { name: "Forbruk per team" }).getByText("beta")).toBeVisible();
});

test("the repo table scrolls inside the 375px page while wide data is visible", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 });
  await page.goto(`${BASE}/innsikt/bruk`);
  const region = page.getByRole("region", { name: "Tabell: bruk per repo" });
  await expect(region.getByRole("link", { name: /test-repo/ })).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(375);
  const first = region.getByRole("columnheader", { name: "Repo", exact: true });
  const before = (await first.boundingBox())!.x;
  await region.evaluate((element) => {
    element.scrollLeft = element.scrollWidth;
  });
  expect(await region.evaluate((element) => element.scrollLeft)).toBeGreaterThan(0);
  expect((await first.boundingBox())!.x).toBeCloseTo(before, 0);
  await page.getByRole("button", { name: "Filter (0)" }).click();
  const dialog = page.getByRole("dialog", { name: "Filter" });
  await dialog.getByRole("searchbox").fill("   ");
  await dialog.getByRole("button", { name: "Vis resultat" }).click();
  await expect(page.getByRole("button", { name: "Filter (0)" })).toBeFocused();
  await page.getByRole("button", { name: "Filter (0)" }).click();
  await dialog.getByRole("searchbox").fill("  ukjent  ");
  await dialog.getByRole("button", { name: "Vis resultat" }).click();
  await expect(region.getByText(/Ingen repoer/)).toBeVisible();
  await page.getByRole("button", { name: /ukjent/ }).click();
  await expect(region.getByRole("link", { name: /test-repo/ })).toBeVisible();
  await expect(page.getByRole("button", { name: "Filter (0)" })).toBeFocused();
});

test("mobile cost page exposes the download and filters budget data by month", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 });
  await page.goto(`${BASE}/admin/kostnad`);
  await expect(page.getByRole("button", { name: "Last ned rapport" })).toBeVisible();
  const budget = page.getByRole("region", { name: /Personlig budsjett gjennom måneden/ });
  const month = budget.getByRole("combobox", { name: "Måned" });
  await expect(month).toBeHidden();
  await budget.getByRole("button", { name: "Filter (0)" }).click();
  const dialog = page.getByRole("dialog", { name: "Filter" });
  await dialog.getByRole("combobox", { name: "Måned" }).selectOption("2026-10");
  await dialog.getByRole("button", { name: "Vis resultat" }).click();
  await expect(budget.getByRole("button", { name: "Filter (1)" })).toBeFocused();
  await budget.locator("summary", { hasText: "Vis tallene" }).click();
  const table = budget.getByRole("table");
  await expect(table.getByRole("rowheader")).toHaveText(/okt/);
  const october = budget.getByRole("button", { name: /okt\. 2026/i });
  await expect(october).toBeVisible();
  await october.click();
  await expect(budget.getByRole("button", { name: "Filter (0)" })).toBeFocused();
  await expect(table.getByRole("rowheader")).toHaveText(/nov/);

  await page.setViewportSize({ width: 1280, height: 812 });
  await expect(month).toBeVisible();
  await expect(month).toHaveValue("2026-11");
});

test("removing the report year preserves the unsaved note and focus", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 });
  const url = `${BASE}/admin/kostnad/rapport`;
  const year = new Date().getUTCFullYear();
  await page.goto(`${url}?year=${year}`);
  const note = page.getByRole("textbox", { name: "Merknad" });
  await note.fill("Utkast til utskrift");
  await page.getByRole("button", { name: new RegExp(String(year)) }).click();
  await expect(page).toHaveURL(url);
  await expect(note).toHaveValue("Utkast til utskrift");
  await expect(page.getByRole("button", { name: "Filter (0)" })).toBeFocused();
});

test("forecast day header stays above the sticky column when scrolled", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 });
  await page.goto(`${BASE}/admin/kostnad`);
  await page
    .getByRole("region", { name: /^Prognose$/ })
    .locator("summary", { hasText: "Vis tallene" })
    .click();
  const region = page.getByRole("region", { name: "Fakturert og prognose per dag" });
  const heading = region.getByRole("columnheader", { name: "Dag" });
  await region.scrollIntoViewIfNeeded();
  await region.evaluate((element) => {
    element.scrollTop = element.scrollHeight;
    element.scrollLeft = element.scrollWidth;
  });
  expect(await region.evaluate((element) => element.scrollTop)).toBeGreaterThan(0);
  expect(await region.evaluate((element) => element.scrollLeft)).toBeGreaterThan(0);
  expect(
    await heading.evaluate((cell) => {
      const { x, y, width, height } = cell.getBoundingClientRect();
      return cell.contains(document.elementFromPoint(x + width / 2, y + height / 2));
    })
  ).toBe(true);
});

test("event chart legend stays below the plot on mobile and desktop", async ({ page }) => {
  await page.goto(`${BASE}/admin/kostnad`);
  const chart = page.getByRole("region", { name: /Personlig budsjett gjennom måneden/ }).locator("[data-chart-frame]");
  const series = chart.getByRole("button").first();
  for (const width of [375, 1280]) {
    await page.setViewportSize({ width, height: 812 });
    await expect(series).toBeVisible();
    const plot = (await chart.locator("canvas").boundingBox())!;
    expect((await series.boundingBox())!.y).toBeGreaterThanOrEqual(plot.y + plot.height - 1);
  }
  await page.goto(`${BASE}/innsikt/bruk`);
  const sharedSeries = page.getByRole("button", { name: "Foreløpig forbruk, samlet" });
  await expect(sharedSeries).toBeVisible();
  const sharedPlot = (await page
    .locator("[data-chart-frame]")
    .filter({ has: sharedSeries })
    .locator("canvas")
    .boundingBox())!;
  expect((await sharedSeries.boundingBox())!.y).toBeGreaterThanOrEqual(sharedPlot.y + sharedPlot.height - 1);
});

test("event chart series have 44px controls that toggle by keyboard", async ({ page }) => {
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.setViewportSize({ width: 375, height: 812 });
  await page.goto(`${BASE}/admin/kostnad`);
  const series = page.getByRole("button", { name: "0–10 %", exact: true });
  await expect(series).toHaveAttribute("aria-pressed", "true");
  const { width, height } = (await series.boundingBox())!;
  expect(width).toBeGreaterThanOrEqual(44);
  expect(height).toBeGreaterThanOrEqual(44);
  const canvas = page.getByRole("region", { name: /Personlig budsjett gjennom måneden/ }).locator("canvas");
  const picture = () => canvas.evaluate((element: HTMLCanvasElement) => element.toDataURL());
  const before = await picture();
  await series.press("Space");
  await expect(series).toHaveAttribute("aria-pressed", "false");
  await expect.poll(picture).not.toBe(before);
  await series.press("Enter");
  await expect(series).toHaveAttribute("aria-pressed", "true");
});

test("both forecast legends have 44px controls that toggle by keyboard", async ({ page }) => {
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.setViewportSize({ width: 375, height: 812 });
  await page.goto(`${BASE}/admin/kostnad`);

  for (const name of ["Anslag (trend)", "Forventet faktura"]) {
    const series = page.getByRole("button", { name, exact: true });
    await expect(series).toHaveAttribute("aria-pressed", "true");
    const { width, height } = (await series.boundingBox())!;
    expect(width).toBeGreaterThanOrEqual(44);
    expect(height).toBeGreaterThanOrEqual(44);

    const canvas = page.locator("figure").filter({ has: series }).locator("canvas");
    const picture = () => canvas.evaluate((element: HTMLCanvasElement) => element.toDataURL());
    const before = await picture();
    await series.press("Space");
    await expect(series).toHaveAttribute("aria-pressed", "false");
    await expect.poll(picture).not.toBe(before);
    await series.press("Enter");
    await expect(series).toHaveAttribute("aria-pressed", "true");
  }
});

test("chart canvases expose their summary as an accessible name", async ({ page }) => {
  await page.goto(`${BASE}/admin/kostnad`);
  for (const name of [/^Fakturert .+ per /, /^Fakturert .+ fra januar/, /^Andel brukere per dag/]) {
    const canvas = page.getByRole("img", { name }).and(page.locator("canvas"));
    await expect(canvas).toBeVisible();
    await expect(canvas).toHaveAttribute("aria-label", name);
  }
});

test("populated survey comparison fits 375px and keeps the first column visible", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 });
  await page.goto(`${BASE}/admin/undersokelser/sammenlign?ids=q2-2026,q4-2026`);
  const table = page.getByRole("region", { name: "Tabell: rundene som sammenlignes" });
  await expect(table.getByRole("row")).toHaveCount(3);
  await expect(table).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(375);

  const firstCell = table.getByRole("row").nth(1).getByRole("cell").first();
  const before = (await firstCell.boundingBox())!.x;
  await table.evaluate((element) => (element.scrollLeft = element.scrollWidth));
  expect(await table.evaluate((element) => element.scrollLeft)).toBeGreaterThan(0);
  expect((await firstCell.boundingBox())!.x).toBeCloseTo(before, 0);
});

test("mobile survey filters keep focus and remove one period at a time", async ({ page }) => {
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.setViewportSize({ width: 375, height: 812 });
  const path = `${BASE}/admin/undersokelser/sammenlign`;
  await page.goto(`${path}?ids=q2-2026,q4-2026&view=a&view=b`);
  const trigger = page.getByRole("button", { name: "Filter (2)" });
  await expect(page.getByRole("combobox", { name: "Første runde" })).toBeHidden();
  await trigger.focus();
  await page.keyboard.press("Enter");
  const dialog = page.getByRole("dialog", { name: "Filter" });
  await expect(dialog).toBeVisible();
  const sheet = await dialog.boundingBox();
  expect(sheet!.y + sheet!.height).toBeCloseTo(812, 0);
  await expect(dialog.getByRole("combobox", { name: "Første runde" })).toHaveValue("q2-2026");
  await page.keyboard.press("Tab");
  await expect(dialog.locator(":focus")).toHaveCount(1);
  await page.keyboard.press("Escape");
  await expect(dialog).toBeHidden();
  await expect(trigger).toBeFocused();

  await page.getByRole("button", { name: /Utviklerundersøkelsen våren 2026/ }).click();
  await expect(page).toHaveURL(`${path}?view=a&view=b&ids=q4-2026%2C`);
  await expect(page.getByRole("button", { name: "Filter (1)" })).toBeVisible();
  await expect(page.getByText("Det trengs minst to runder for å sammenligne.")).toBeVisible();
  await page.getByRole("button", { name: /Utviklerundersøkelsen høsten 2026/ }).click();
  await expect(page).toHaveURL(`${path}?view=a&view=b&ids=%2C`);
  await expect(page.getByRole("button", { name: "Filter (0)" })).toBeVisible();

  await page.getByRole("button", { name: "Filter (0)" }).click();
  await dialog.getByRole("combobox", { name: "Første runde" }).selectOption("q2-2026");
  await dialog.getByRole("combobox", { name: "Andre runde" }).selectOption("q4-2026");
  await dialog.getByRole("button", { name: "Sammenlign" }).click();
  await expect(page).toHaveURL(`${path}?view=a&view=b&ids=q2-2026%2Cq4-2026`);
  await expect(trigger).toBeVisible();
  await trigger.click();
  await page.setViewportSize({ width: 1280, height: 812 });
  await expect(dialog).toHaveCount(0);
  await expect(page.locator("dialog[open]")).toHaveCount(0);
  await expect(trigger).toBeHidden();
  await expect(page.getByRole("combobox", { name: "Første runde" })).toBeVisible();
});

for (const [name, path, title] of [
  ["resultater", "/admin/undersokelser/q4-2026", "Utviklerundersøkelsen høsten 2026"],
  ["sammenligning", "/admin/undersokelser/sammenlign?ids=q2-2026,q4-2026", "Sammenligning: Våren 2026 og Høsten 2026"],
] as const) {
  test(`${name}: «Lagre som PDF» prints without site chrome, with the numbers open`, async ({ page }) => {
    await page.goto(BASE + path);
    // CSS locators: getByRole skips hidden elements, so a hidden check on it would always pass.
    const button = page.locator("button", { hasText: "Lagre som PDF" });
    await expect(button).toBeVisible();
    await expect(page.getByTestId("print-header")).toBeHidden();
    const tables = page.locator("details table");
    expect(await tables.count()).toBeGreaterThan(0);
    await expect(tables.first()).toBeHidden();

    await page.emulateMedia({ media: "print" });
    await expect(button).toBeHidden();
    await expect(page.locator("header").first()).toBeHidden();
    await expect(page.locator("footer").first()).toBeHidden();
    await expect(page.locator('main a[href="/admin/undersokelser"]')).toBeHidden();
    await expect(page.locator('a[href$="/fritekst"]')).toHaveCount(name === "resultater" ? 1 : 0);
    await expect(page.locator('a[href$="/fritekst"]')).toBeHidden();
    await expect(page.getByTestId("print-header")).toContainText(title);
    await expect(page.getByTestId("print-header")).toContainText("Eksportert");
    await expect(page.locator("details summary").first()).toBeHidden();
    for (const t of await tables.all()) await expect(t).toBeVisible();

    const pdf = await page.pdf({ format: "A4", preferCSSPageSize: true, printBackground: true });
    expect(pdf.subarray(0, 5).toString()).toBe("%PDF-");
    await test.info().attach(`${name}.pdf`, { body: pdf, contentType: "application/pdf" });
    if (process.env.PDF_OUT) {
      mkdirSync(process.env.PDF_OUT, { recursive: true });
      writeFileSync(`${process.env.PDF_OUT}/${name}.pdf`, pdf);
    }
  });
}
