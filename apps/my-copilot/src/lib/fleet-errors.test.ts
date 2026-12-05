import { FleetControlError } from "@/lib/fleet-control";
import { failure } from "./fleet-errors";

const body = (err: FleetControlError) => failure(err, "team-a", "srv", 1).json();

describe("failure", () => {
  // A reason or message from the controller is data, never a property name on our tables.
  it.each(["constructor", "toString", "__proto__", "hasOwnProperty"])(
    "409 reason %j is not an own REASON_TEXT entry",
    async (reason) => {
      const out = await body(new FleetControlError(409, reason));
      expect(typeof out.error).toBe("string");
      expect(out.error).toContain(`(${reason})`);
    }
  );

  it("still maps a known 409 reason", async () => {
    const out = await body(new FleetControlError(409, "RegistryNameTaken"));
    expect(out.error).not.toContain("Fleet avviste");
  });

  it("shows a whole-form error for confidential servers with write tools", async () => {
    const detail =
      "servers with spec.dataCategory Fortrolig cannot have write tools: remove write tools from spec.allowedTools. Change spec.defaultRisk or spec.toolRisk to read or propose only for tools that do not write";
    const out = await body(new FleetControlError(422, "Invalid", detail, ["spec.toolRisk"]));
    expect(out).toEqual({
      error:
        "Servere med fortrolige data kan ikke ha verktøy som gjør endringer. Fjern slike verktøy fra listen. Velg bare «Leser» eller «Foreslår» for verktøy som ikke gjør endringer.",
      fields: {},
    });
  });

  it.each(["spec.toolRisk", "spec.defaultRisk"])("keeps the field message for a plain %s error", async (field) => {
    const out = await body(new FleetControlError(422, "Invalid", "unknown risk level", [field]));
    expect(out.fields).toEqual({ defaultRisk: "Velg Leser, Foreslår eller Utfører for verktøyene." });
  });

  it("keeps the field message when a tool name merely contains Fortrolig", async () => {
    const out = await body(
      new FleetControlError(
        422,
        "Invalid",
        '"FortroligSearch": tool must be in allowedTools and risk read, propose or write',
        ["spec.toolRisk"]
      )
    );
    expect(out.fields).toEqual({ defaultRisk: "Velg Leser, Foreslår eller Utfører for verktøyene." });
  });

  it("keeps the field message when the refusal text comes with spec.defaultRisk", async () => {
    const out = await body(
      new FleetControlError(
        422,
        "Invalid",
        "servers with spec.dataCategory Fortrolig cannot have write tools: remove them",
        ["spec.defaultRisk"]
      )
    );
    expect(out.fields).toEqual({ defaultRisk: "Velg Leser, Foreslår eller Utfører for verktøyene." });
  });
});
