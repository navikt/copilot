import { describe, expect, it } from "vitest";
import { MODEL_PRICING } from "./model-pricing";
import {
  isExpensiveModel,
  isNavAllowedModel,
  NAV_PILOT_MODEL_CHOICES,
  navPilotPurposesFor,
  normalizeModelName,
} from "./model-policy";

describe("Navs modellpolicy", () => {
  it("matcher prisradene uten prisnivå-suffiks", () => {
    expect(normalizeModelName("GPT-5.4 (Default, ≤ 272K)")).toBe("GPT-5.4");
    expect(normalizeModelName("GPT-5.4 (Long context, 272K)")).toBe("GPT-5.4");
    expect(normalizeModelName("Claude Opus 4.8 (fast mode) (preview)")).toBe("Claude Opus 4.8 (fast mode)");
  });

  it("skiller modeller som er aktivert av Nav fra resten av GitHubs prisliste", () => {
    expect(isNavAllowedModel("GPT-5.4 (Default, ≤ 272K)")).toBe(false);
    expect(isNavAllowedModel("Claude Fable 5.1")).toBe(false);
    expect(isNavAllowedModel("Claude Opus 5")).toBe(false);
    expect(isNavAllowedModel("Claude Opus 4.8 (fast mode) (preview)")).toBe(false);
    expect(isNavAllowedModel("GPT-6 Sol (Default, ≤ 272K)")).toBe(true);
    expect(isNavAllowedModel("GPT-6.1 Sol (Long context, 272K)")).toBe(true);
    expect(isNavAllowedModel("Claude Opus 4.8")).toBe(false);
    expect(isNavAllowedModel("Claude Sonnet 5")).toBe(false);
    expect(isNavAllowedModel("GPT-5.6 Luna (Default, ≤ 200K)")).toBe(false);
    expect(isNavAllowedModel("GPT-6.2 Sol (Default, ≤ 272K)")).toBe(true);
    expect(isNavAllowedModel("MAI Code 2 Flash")).toBe(true);
    expect(isNavAllowedModel("Claude Opus 5.5")).toBe(true);
  });

  it("regner en ny modell som aktivert til Nav slår den av", () => {
    expect(isNavAllowedModel("GPT-7 Test")).toBe(true);
    expect(isNavAllowedModel("GPT-7 Test (Default, ≤ 272K)")).toBe(true);
  });

  it("viser modellene Nav slo på i desember 2026", () => {
    for (const model of ["Claude Opus 5.6", "Claude Sonnet 5.6", "GPT-6.3 Astra", "Gemini Helium", "Kimi K3.1 Pro"]) {
      expect(isNavAllowedModel(model), model).toBe(true);
    }
  });

  it("regner utgåtte modeller etter den siste prisen de hadde", () => {
    expect(isExpensiveModel("gemini-4-argon")).toBe(true);
    expect(isExpensiveModel("Claude Fable 5")).toBe(true);
    expect(isExpensiveModel("Gemini 3.8 Flash")).toBe(false);
  });

  it("anbefaler bare modeller som fortsatt står i GitHubs prisliste", () => {
    const priced = new Set(MODEL_PRICING.map(({ model }) => normalizeModelName(model)));
    for (const choice of NAV_PILOT_MODEL_CHOICES) {
      for (const model of [choice.primary, ...choice.fallbacks]) {
        expect(priced.has(model), `${choice.purpose}: ${model}`).toBe(true);
      }
    }
  });

  it("bruker fallbacks som Nav har aktivert", () => {
    for (const choice of NAV_PILOT_MODEL_CHOICES) {
      for (const model of [choice.primary, ...choice.fallbacks]) {
        expect(isNavAllowedModel(model), model).toBe(true);
      }
    }
  });
});

describe("nav-pilots modellvalg", () => {
  it("har ett tydelig bruksområde per primærvalg", () => {
    expect(NAV_PILOT_MODEL_CHOICES.map((choice) => choice.purpose)).toEqual([
      "Planlegging og koding med @nav-pilot",
      "Rust-agent",
      "Research og faste maler",
      "Høyrisikoplanlegging og kodegjennomgang",
      "Aksel, tilgjengelighet og norsk tekst",
      "Rask oppretting av Aksel-komponenter",
    ]);
    expect(NAV_PILOT_MODEL_CHOICES.find((choice) => choice.purpose === "Rust-agent")).toMatchObject({
      primary: "Claude Haiku 5.5",
      fallbacks: ["GPT-6 Luna", "GPT-5.3-Codex"],
    });
    expect(
      NAV_PILOT_MODEL_CHOICES.find((choice) => choice.purpose === "Aksel, tilgjengelighet og norsk tekst")
    ).toMatchObject({
      primary: "Claude Sonnet 5.5",
      fallbacks: [],
    });
    const scaffolding = NAV_PILOT_MODEL_CHOICES.find(
      (choice) => choice.purpose === "Rask oppretting av Aksel-komponenter"
    );
    expect(scaffolding?.primary).toBe("Gemini 4 Neon");
    expect(scaffolding?.summary).toContain("Ikke målt på Aksel-komponenter");
    expect(scaffolding?.reason).toContain("Vi har ikke målt Gemini 4 Neon på å lage Aksel-komponenter");
  });

  it("viser både primær- og fallback-bruk på prisraden", () => {
    expect(navPilotPurposesFor("GPT-6 Sol (Default, ≤ 272K)")).toEqual([
      "Planlegging og koding med @nav-pilot",
      "Høyrisikoplanlegging og kodegjennomgang",
    ]);
    expect(navPilotPurposesFor("GPT-5.3-Codex (Default)")).toEqual([
      "Planlegging og koding med @nav-pilot",
      "Rust-agent",
      "Research og faste maler",
      "Høyrisikoplanlegging og kodegjennomgang",
    ]);
    expect(navPilotPurposesFor("Claude Opus 5.5")).toEqual(["Høyrisikoplanlegging og kodegjennomgang"]);
  });

  it("har et kort sammendrag under 100 tegn for hvert modellvalg", () => {
    for (const choice of NAV_PILOT_MODEL_CHOICES) {
      expect(choice.summary.trim().length, choice.purpose).toBeGreaterThan(0);
      expect(choice.summary.length, choice.purpose).toBeLessThan(100);
    }
  });
});
