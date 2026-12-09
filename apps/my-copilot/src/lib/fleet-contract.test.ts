// my-copilot's side of the fleet-control contract (#3087). The golden files come
// from fleet-control's handlers; a renamed or retyped field fails here.
import agentList from "../../../fleet-control/testdata/contract/agentprofile-list.json";
import agentPending from "../../../fleet-control/testdata/contract/agentprofile-pending.json";
import agentReady from "../../../fleet-control/testdata/contract/agentprofile-ready.json";
import serverList from "../../../fleet-control/testdata/contract/mcpserver-list.json";
import serverPending from "../../../fleet-control/testdata/contract/mcpserver-pending.json";
import serverPublished from "../../../fleet-control/testdata/contract/mcpserver-published.json";
import reasons from "../../../fleet-control/internal/api/reasons.json";
import type { AgentProfile, List, MCPServer } from "./fleet-control";
import { golden } from "@/test/fake-fleet-control";
import { decodeAgentProfile, decodeList, decodeMCPServer } from "./fleet/decode";
import { REASONS, type Reason } from "./fleet/reasons";

// tsc checks required fields and types; the expects below check the optional ones the pages read.
const pending: MCPServer = serverPending;
const published: MCPServer = serverPublished;
const servers: List<MCPServer> = serverList;
const agentWaiting: AgentProfile = agentPending;
const agent: AgentProfile = agentReady;
const agents: List<AgentProfile> = agentList;

const cond = (c: { type: string; reason: string }[] | undefined, type: string) => c?.find((x) => x.type === type);

describe("fleet-control contract", () => {
  it("reads a pending and a published MCPServer", () => {
    expect(pending.metadata).toMatchObject({ name: "svc", namespace: "team-a", generation: 1 });
    expect(pending.metadata.resourceVersion).toEqual(expect.any(String));
    expect(pending.spec?.upstream?.app).toBe("svc");
    expect(pending.spec?.allowedTools).toEqual(["fetch", "search"]);
    expect(pending.status.pending).toMatchObject({
      generation: 1,
      submittedBy: { kind: "User", team: "team-a", self: true },
    });
    expect(pending.status.pending?.contentHash).toMatch(/^v1:sha256:/);
    expect(pending.status.pending?.expiresAt).toEqual(expect.any(String));
    expect(cond(pending.status.conditions, "PendingApproval")?.reason).toEqual(expect.any(String));
    expect(published.status.publishedGeneration).toBe(1);
    expect(published.status.route?.path).toBe("/mcp/team-a/svc");
    expect(cond(published.status.conditions, "Ready")).toMatchObject({ status: "True" });
    expect(servers.items.map((s) => s.metadata.name)).toEqual(["svc"]);
  });

  it("reads a pending and a ready AgentProfile", () => {
    expect(agentWaiting.status.pending?.generation).toBe(1);
    expect(agentWaiting.status.grants?.[0]).toMatchObject({ granted: false, serverRef: { name: "kodeverk" } });
    expect(agentWaiting.status.grants?.[0].contentHash).toMatch(/^v1:sha256:/);
    expect(agent.spec.grants?.[0]).toMatchObject({ allowedTools: ["lookup"], maxRisk: "Read" });
    expect(agent.spec.dpia).toMatchObject({ owner: "team-c" });
    expect(agent.status.grants?.[0]).toMatchObject({ granted: true, grantedBy: { kind: "User", team: "team-b" } });
    expect(agent.status.grants?.[0].grantedAt).toEqual(expect.any(String));
    expect(agent.status.expiresAt).toEqual(expect.any(String));
    expect(cond(agent.status.conditions, "Ready")).toMatchObject({ status: "True" });
    expect(agents.items.map((a) => a.metadata.name)).toEqual(["assistant"]);
  });

  it("reads reason from the error body, and the reason is pinned", () => {
    const st = golden("status-already-exists.json") as { kind: string; reason: string; message: string };
    expect(st).toMatchObject({ kind: "Status", code: 409 });
    expect(reasons).toContain(st.reason);
  });

  it("has one table entry per reason, and only those", () => {
    const pinned: Reason[] = reasons as Reason[];
    expect(Object.keys(REASONS).sort()).toEqual([...pinned].sort());
  });

  it("gives every reason a text, or a v1 code, or marks it out of scope", () => {
    const outOfScope = [
      "BindingNarrowed",
      "BindingRevoked",
      "ChangedOutsideGit",
      "Conflict",
      "EventsExpired",
      "ExistsOutsideGit",
      "KillSwitchOn",
      "LeaseEnded",
      "McpUnavailable",
      "NotTeamMember",
      "OperationConflict",
      "OverSnapshotBudget",
      "PersonDraftPending",
      "StaleRun",
      "TokenTooShort",
    ];
    for (const r of reasons) {
      const e = REASONS[r as Reason] as { text?: unknown; binding?: unknown; v1?: unknown } | undefined;
      expect({ r, ok: !!e && (!!e.text || !!e.binding || !!e.v1 || outOfScope.includes(r)) }).toEqual({ r, ok: true });
    }
  });

  it("decodes the golden resources", () => {
    for (const s of [serverPending, serverPublished]) expect(decodeMCPServer(s)).not.toBeNull();
    for (const a of [agentPending, agentReady]) expect(decodeAgentProfile(a)).not.toBeNull();
    expect(decodeList(decodeMCPServer)(serverList)?.items).toHaveLength(1);
    expect(decodeList(decodeAgentProfile)(agentList)?.items).toHaveLength(1);
  });

  it.each([
    ["no status", { ...serverPublished, status: undefined }],
    ["a bad name", { ...serverPublished, metadata: { ...serverPublished.metadata, name: "Not A Name" } }],
    ["tools as a string", { ...serverPublished, spec: { ...serverPublished.spec, allowedTools: "fetch" } }],
    ["a bad registry", { ...serverPublished, spec: { ...serverPublished.spec, registry: { remotes: [{}] } } }],
    [
      "a bad pending spec",
      { ...serverPending, status: { ...serverPending.status, pending: { generation: 1, spec: [] } } },
    ],
  ])("rejects an MCPServer with %s", (_, value) => {
    expect(decodeMCPServer(value)).toBeNull();
  });

  it("rejects an AgentProfile without spec and a list with a bad item", () => {
    expect(decodeAgentProfile({ ...agentReady, spec: undefined })).toBeNull();
    // The approval summary reads quota and every grant's allowedTools.
    const noQuota: Record<string, unknown> = { ...agentReady.spec };
    delete noQuota.quota;
    expect(decodeAgentProfile({ ...agentReady, spec: noQuota })).toBeNull();
    const grants = [{ serverRef: { namespace: "team-a", name: "docs" } }];
    expect(decodeAgentProfile({ ...agentReady, spec: { ...agentReady.spec, grants } })).toBeNull();
    expect(decodeList(decodeMCPServer)({ items: [serverPublished, {}] })).toBeNull();
  });
});
