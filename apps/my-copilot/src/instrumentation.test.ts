import { describe, expect, it } from "vitest";
import { requestErrorLevel } from "./instrumentation";

describe("requestErrorLevel", () => {
  it("logs a malformed Server Action ID at warn", () => {
    const err = new Error(
      'The Server Reference ID did not match the expected format. Received "x".\nRead more: https://nextjs.org/docs/messages/failed-to-find-server-action'
    );
    expect(requestErrorLevel(err)).toBe("warn");
  });

  it("logs any other error at error", () => {
    expect(requestErrorLevel(new Error("boom"))).toBe("error");
  });
});
