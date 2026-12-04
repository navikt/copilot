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
});
