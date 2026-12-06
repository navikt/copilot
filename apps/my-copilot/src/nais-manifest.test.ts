import { readFileSync } from "node:fs";
import path from "node:path";

const read = (file: string) => readFileSync(path.resolve(__dirname, "../.nais", file), "utf8");

describe("nais manifest", () => {
  it("mounts the fleet-v1-keys secret as env, shared by dev-gcp and prod-gcp", () => {
    expect(read("app.yaml")).toMatch(/\n {2}envFrom:\n {4}- secret: fleet-v1-keys\n/);
  });

  it("maps the switch to FLEET_DEV_API_ENABLED and keeps dev's list empty", () => {
    expect(read("app.yaml")).toContain('name: FLEET_DEV_API_ENABLED\n      value: "{{fleet_dev_api}}"');
    expect(read("dev-gcp.yaml")).toMatch(/^extra_external_hosts: \[\]$/m);
  });

  it("turns fleet_dev_api on in prod for exactly one hashed account, never all", () => {
    const prod = read("prod-gcp.yaml");
    expect(prod).toMatch(/^fleet_dev_api: "true"$/m);
    expect(prod).toMatch(/^fleet_dev_api_subs: "[a-f0-9]{64}"$/m);
    expect(prod).not.toMatch(/fleet_dev_api_subs: .*all/);
  });

  it("maps the dev allowlist and defaults to no callers in dev", () => {
    expect(read("app.yaml")).toContain('name: FLEET_DEV_API_SUBS\n      value: "{{fleet_dev_api_subs}}"');
    expect(read("dev-gcp.yaml")).toMatch(/^fleet_dev_api_subs: ""$/m);
  });
});
