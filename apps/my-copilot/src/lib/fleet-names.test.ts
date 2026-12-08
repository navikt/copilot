import { describe, expect, it } from "vitest";
import { actorName, isSameOrigin, jobStop } from "./fleet-names";

const h = (headers: Record<string, string>) => new Headers(headers);

describe("isSameOrigin", () => {
  it("accepts the same scheme, host and port", () => {
    expect(isSameOrigin(h({ origin: "https://app.test", host: "app.test" }))).toBe(true);
    expect(isSameOrigin(h({ origin: "https://app.test:8443", host: "app.test:8443" }))).toBe(true);
    expect(isSameOrigin(h({ origin: "https://app.test", "x-forwarded-host": "app.test", host: "pod:3000" }))).toBe(
      true
    );
  });

  it("rejects the same host with another scheme", () => {
    expect(isSameOrigin(h({ origin: "http://app.test", host: "app.test" }))).toBe(false);
    expect(isSameOrigin(h({ origin: "https://app.test", host: "app.test", "x-forwarded-proto": "http" }))).toBe(false);
  });

  it("rejects another port or host, a missing or unparsable origin", () => {
    expect(isSameOrigin(h({ origin: "https://app.test:8443", host: "app.test" }))).toBe(false);
    expect(isSameOrigin(h({ origin: "https://other.test", host: "app.test" }))).toBe(false);
    expect(isSameOrigin(h({ host: "app.test" }))).toBe(false);
    expect(isSameOrigin(h({ origin: "not a url", host: "app.test" }))).toBe(false);
  });

  it("follows x-forwarded-proto, and allows http only on localhost without it", () => {
    expect(isSameOrigin(h({ origin: "http://app.test", host: "app.test", "x-forwarded-proto": "http" }))).toBe(true);
    expect(isSameOrigin(h({ origin: "http://localhost:3000", host: "localhost:3000" }))).toBe(true);
    expect(isSameOrigin(h({ origin: "https://localhost:3000", host: "localhost:3000" }))).toBe(false);
  });
});

describe("isSameOrigin, fully qualified host", () => {
  it("matches a trailing dot on either side", () => {
    expect(isSameOrigin(h({ origin: "https://app.test.", host: "app.test." }))).toBe(true);
    expect(isSameOrigin(h({ origin: "https://app.test.", host: "app.test" }))).toBe(true);
    expect(isSameOrigin(h({ origin: "https://app.test", host: "app.test." }))).toBe(true);
    expect(isSameOrigin(h({ origin: "https://app.test.:8443", host: "app.test:8443" }))).toBe(true);
    expect(isSameOrigin(h({ origin: "http://localhost.:3000", host: "localhost.:3000" }))).toBe(true);
    expect(isSameOrigin(h({ origin: "https://app.test.", host: "other.test." }))).toBe(false);
    expect(isSameOrigin(h({ origin: "https://app.test..", host: "app.test" }))).toBe(false);
    expect(isSameOrigin(h({ origin: "http://app.test.", host: "app.test." }))).toBe(false);
  });
});

describe("isSameOrigin, malformed input", () => {
  it("rejects conflicting or non-http forwarded protocols and non-serialized origins", () => {
    const base = { origin: "https://app.test", host: "app.test" };
    expect(isSameOrigin(h({ ...base, "x-forwarded-proto": "https,http" }))).toBe(false);
    expect(isSameOrigin(h({ ...base, "x-forwarded-proto": "ftp" }))).toBe(false);
    expect(isSameOrigin(h({ ...base, origin: "https://app.test/path" }))).toBe(false);
    expect(isSameOrigin(h({ ...base, origin: "https://user@app.test" }))).toBe(false);
    expect(isSameOrigin(h({ ...base, origin: "null" }))).toBe(false);
    expect(isSameOrigin(h({ origin: "https://app.test", host: "user@app.test" }))).toBe(false);
    for (const host of ["app.test/segment/..", "app.test?", "app.test#x", "app test"]) {
      expect(isSameOrigin(h({ origin: "https://app.test", "x-forwarded-host": host }))).toBe(false);
    }
    expect(isSameOrigin(h({ origin: "data:text/plain,x", host: "app.test", "x-forwarded-proto": "data" }))).toBe(false);
  });
});

describe("jobStop", () => {
  const job = (
    type: string,
    reason: string,
    stoppedBy?: { kind: string; name: string; displayName?: string; team?: string },
    message?: string
  ) => ({
    status: { conditions: [{ type, status: "True", reason, message }], stoppedBy },
  });

  it("shows a person by name, and by team when the name is missing", () => {
    expect(
      jobStop(
        job(
          "Failed",
          "Cancelled",
          { kind: "User", name: "", displayName: "Kari Nordmann", team: "team-x" },
          "gått hjem"
        )
      )
    ).toEqual({
      label: "Avbrutt",
      who: "Kari Nordmann",
      why: undefined,
      message: "gått hjem",
    });
    expect(jobStop(job("Killed", "Killed", { kind: "User", name: "", team: "team-x" }))?.who).toBe(
      "en person på team-x"
    );
    expect(jobStop(job("Killed", "Killed", { kind: "Application", name: "id", team: "team-x" }))?.who).toBe(
      "en app på team-x"
    );
  });

  it("names Fleet and the cause when fleet-control stopped the job", () => {
    expect(jobStop(job("Killed", "KillSwitch", { kind: "System", name: "fleet-control" }, "hendelse"))).toEqual({
      label: "Avbrutt",
      who: "Fleet",
      why: "Fleet er satt på pause.",
      message: "hendelse",
    });
    expect(jobStop(job("Failed", "DeadlineExceeded", { kind: "System", name: "fleet-control" }))?.label).toBe("Feilet");
  });

  it("never shows a NAVident and never invents who stopped an old job", () => {
    expect(jobStop(job("Killed", "Killed", { kind: "User", name: "A123456" }))?.who).toBeUndefined();
    expect(jobStop(job("Failed", "Cancelled"))).toEqual({
      label: "Avbrutt",
      who: undefined,
      why: undefined,
      message: undefined,
    });
    expect(jobStop(job("Failed", "Failed"))?.label).toBe("Feilet");
    expect(jobStop(job("Succeeded", "Succeeded"))).toBeUndefined();
  });
});

describe("actorName", () => {
  it("names a person, else the team, never an ident", () => {
    expect(actorName({ kind: "User", displayName: "Kari", team: "team-a" })).toBe("Kari");
    expect(actorName({ kind: "User", team: "team-a" })).toBe("en person på team-a");
    expect(actorName({ kind: "User", name: "A123456" })).toBe("en person");
    expect(actorName({ kind: "Application", name: "app", team: "team-a" })).toBe("en app på team-a");
    expect(actorName({ kind: "System", name: "seed" })).toBe("Fleet");
  });
});
