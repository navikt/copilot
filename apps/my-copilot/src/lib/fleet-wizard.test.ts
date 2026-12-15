import {
  emptyState,
  firstInvalidStep,
  formEntry,
  fromSpec,
  mergeHeld,
  isRegistryOnly,
  mergeDiscovered,
  newLoopback,
  registryRunLabel,
  changeTag,
  consumerHint,
  specChanges,
  toRegistry,
  toRegistryOnlySpec,
  validateRegistry,
  validateRegistryOnly,
  validateData,
  toSpec,
  validateStep,
  validateExternalStep,
  nameFromRegistry,
  type WizardState,
} from "./fleet-wizard";

describe("newLoopback", () => {
  it.each([
    ["localhost.", true],
    ["LOCALHOST.", true],
    ["127.0.0.1.", true],
    ["[::1]", true],
    ["localhost..", false],
  ])("classifies %s as a new loopback: %s", (hostname, expected) => {
    expect(newLoopback({ remotes: [{ url: `http://${hostname}/mcp` }] }, undefined)).toBe(expected);
  });
});

describe("registry-only servers", () => {
  const address = { type: "sse", url: "https://mcp.figma.com/mcp" };
  const extra = { type: "streamable-http", url: "https://other.example.com/mcp" };
  const registry = { name: "com.figma/figma-mcp", description: "Designkontekst.", remotes: [address, extra] };
  const spec = { dataCategory: "Intern", registry, rosRef: "held-ros" };

  it("labels the first remote by host or type and entries without remotes as local", () => {
    expect(registryRunLabel({ remotes: [{ url: "https://demo.example.org:8443/mcp" }, address] })).toBe(
      "Ekstern: demo.example.org:8443"
    );
    expect(registryRunLabel({ remotes: [{ type: "sse" }] })).toBe("Ekstern: sse");
    expect(registryRunLabel({ remotes: [{ type: "sse", url: "invalid" }] })).toBe("Ekstern: sse");
    expect(registryRunLabel({ remotes: [{}] })).toBe("Ekstern");
    expect(registryRunLabel({ remotes: [] })).toBe("Lokal");
    expect(registryRunLabel({ remotes: [{ url: "https://127.example.org/mcp" }] })).toBe("Ekstern: 127.example.org");
    expect(registryRunLabel({ remotes: [{ url: "http://localhost./mcp" }] })).toBe("Lokal");
    expect(registryRunLabel({ remotes: [{ type: "sse", url: "http://127.0.0.1:64342/sse" }] })).toBe("Lokal");
    expect(
      registryRunLabel({ remotes: [{ url: "http://localhost:3000/mcp" }, { url: "https://demo.example.org/mcp" }] })
    ).toBe("Ekstern: demo.example.org");
    expect(registryRunLabel()).toBe("Lokal");
  });

  it("loads all held addresses and sends only the editable fields without adding a gateway address", () => {
    expect(isRegistryOnly(spec)).toBe(true);
    expect(isRegistryOnly(toSpec(filled()))).toBe(false);
    const legacy = { url: "https://fleet-gateway.{{domain_internal}}/mcp/copilot/figma-mcp" };
    const state = fromSpec("copilot", "figma-mcp", {
      ...spec,
      registry: { ...registry, remotes: [address, extra, legacy] },
    });
    expect(state.extraRemotes).toBe(`${address.url}\n${extra.url}\n${legacy.url}`);
    const next = toRegistryOnlySpec({ ...state, readme: "Veiledning.", extraRemotes: `${address.url}\n${extra.url}` });
    expect(next).toEqual({
      dataCategory: "Intern",
      readme: "Veiledning.",
      ...(state.rosRef && { rosRef: state.rosRef }),
      registry: { ...registry, remotes: [{ ...address, type: "streamable-http" }, extra] },
    });
  });

  it.each([
    ["dataCategory", ""],
    ["readme", "å".repeat(32769)],
    ["regName", ""],
    ["regDescription", ""],
    ["extraRemotes", ""],
    ["rosRef", "x".repeat(513)],
  ])("validates %s without requiring app or tool fields", (field, value) => {
    const state = fromSpec("copilot", "figma-mcp", spec);
    expect(validateRegistryOnly(state, true)).toEqual({});
    expect(validateRegistryOnly({ ...state, [field]: value }, true)).toEqual({ [field]: expect.any(String) });
  });

  it("measures the registry-only ROS link in bytes", () => {
    const state = fromSpec("copilot", "figma-mcp", spec);
    expect(validateRegistryOnly({ ...state, rosRef: "å".repeat(256) }, true)).toEqual({});
    expect(validateRegistryOnly({ ...state, rosRef: "å".repeat(257) }, true)).toEqual({
      rosRef: "Lenken til ROS-en kan være høyst 512 byte.",
    });
  });

  it("trims the ROS link of a registry-only spec", () => {
    const state = fromSpec("copilot", "figma-mcp", spec);
    expect(toRegistryOnlySpec({ ...state, rosRef: " https://ros.example/1 " }).rosRef).toBe("https://ros.example/1");
    expect(toRegistryOnlySpec({ ...state, rosRef: "  " })).not.toHaveProperty("rosRef");
  });

  it.each([
    { title: "Figma" },
    { description: "Ny tekst." },
    { websiteUrl: "https://figma.com" },
    { repository: { url: "https://github.com/example/repo" } },
    { version: "2.0.0" },
  ])("publishes a metadata-only change %j immediately", (patch) => {
    expect(specChanges(spec, { ...spec, registry: { ...registry, ...patch } })).toEqual([
      { text: "Oppføringen i MCP-registeret", approval: false },
    ]);
  });

  it.each([
    { name: "com.figma/another-mcp" },
    { tags: ["design"] },
    { remotes: [extra] },
    { remotes: [extra, address] },
    { remotes: [{ ...address, type: "streamable-http" }, extra] },
    { status: "deprecated" },
  ])("requires approval for registry change %j", (patch) => {
    expect(specChanges(spec, { ...spec, registry: { ...registry, ...patch } })).toEqual([
      { text: "Oppføringen i MCP-registeret", approval: true },
    ]);
  });

  it("requires approval for an entry added or removed", () => {
    const without = { ...spec, registry: undefined };
    expect(specChanges(without, spec)).toEqual([{ text: "Oppføring i MCP-registeret", approval: true }]);
    expect(specChanges(spec, without)).toEqual([{ text: "Oppføringen i MCP-registeret er fjernet", approval: true }]);
  });
});

const dev = { requireRos: false };
const prod = { requireRos: true };

const filled = (over: Partial<WizardState> = {}): WizardState => ({
  ...emptyState("team-a"),
  name: "kodeverk",
  app: "kodeverk-mcp",
  url: "http://kodeverk-mcp.team-a/mcp",
  tools: [
    { name: "hent_kode", description: "Henter én kode.", allowed: true, risk: "" },
    { name: "slett_kode", allowed: false, risk: "" },
  ],
  defaultRisk: "read",
  dataCategory: "Intern",
  ...over,
});

describe("validateStep", () => {
  it("step 1: team and a DNS-label name", () => {
    expect(validateStep(1, emptyState("team-a"), dev)).toEqual({ name: "Skriv et navn." });
    expect(validateStep(1, { ...emptyState(""), name: "Kodeverk" }, dev)).toMatchObject({
      team: expect.any(String),
      name: expect.stringMatching(/små bokstaver/),
    });
    expect(validateStep(1, filled(), dev)).toEqual({});
  });

  it("step 2: an app", () => {
    expect(validateStep(2, filled({ app: "" }), dev).app).toMatch(/Velg appen/);
    expect(validateStep(2, filled({ app: "A/b" }), dev).app).toMatch(/små bokstaver/);
  });

  it.each(["", "https://x.team-a/mcp", "http://x/mcp?a=1", "http://x/mcp#y", "ikke en url"])(
    "step 3: refuses the address %j",
    (url) => {
      expect(validateStep(3, filled({ url }), dev).url).toBeTruthy();
    }
  );

  it("step 4: at least one allowed tool, gateway charset, no duplicates, a default level", () => {
    expect(validateStep(4, filled({ tools: [{ name: "a", allowed: false, risk: "" }] }), dev).tools).toMatch(
      /minst ett/
    );
    expect(validateStep(4, filled({ tools: [{ name: "a/b", allowed: true, risk: "" }] }), dev).tools).toMatch(
      /bokstaver/
    );
    expect(
      validateStep(
        4,
        filled({
          tools: [
            { name: "a", allowed: true, risk: "" },
            { name: "a", allowed: true, risk: "" },
          ],
        }),
        dev
      ).tools
    ).toMatch(/én gang/);
    expect(validateStep(4, filled({ defaultRisk: "" }), dev).defaultRisk).toBeTruthy();
    expect(validateStep(4, filled(), dev)).toEqual({});
  });

  it("step 4: a write tool needs a ROS in prod only, and a missing level counts as write", () => {
    const writes = filled({ defaultRisk: "write" });
    expect(validateStep(4, writes, dev)).toEqual({});
    expect(validateStep(4, writes, prod).rosRef).toMatch(/ROS/);
    expect(validateStep(4, { ...writes, rosRef: "https://ros/1" }, prod)).toEqual({});
    // An exception to write under a read default still needs a ROS.
    const exception = filled({ tools: [{ name: "a", allowed: true, risk: "write" }] });
    expect(validateStep(4, exception, prod).rosRef).toBeTruthy();
    // Only allowed tools count, and propose needs no ROS.
    expect(validateStep(4, filled({ defaultRisk: "propose" }), prod)).toEqual({});
    expect(validateStep(4, filled({ rosRef: " x" }), dev).rosRef).toBeTruthy();
  });

  it("step 5: a data class, none preselected", () => {
    expect(emptyState("team-a").dataCategory).toBe("");
    expect(validateStep(5, filled({ dataCategory: "" }), dev).dataCategory).toBeTruthy();
    expect(validateStep(5, filled({ dataCategory: "StrengtFortrolig" }), dev).dataCategory).toBeTruthy();
    expect(validateStep(5, filled({ readme: "æ".repeat(32 * 1024 + 1) }), dev).readme).toBeTruthy();
    expect(validateStep(5, filled(), dev)).toEqual({});
  });

  it("firstInvalidStep finds the earliest step left", () => {
    expect(firstInvalidStep(filled(), dev)).toBe(0);
    expect(firstInvalidStep(filled({ app: "", dataCategory: "" }), dev)).toBe(2);
  });
});

describe("toSpec", () => {
  it("sends allowed tools only, and toolRisk only for exceptions", () => {
    const s = filled({
      tools: [
        { name: "hent", description: "Henter", allowed: true, risk: "" },
        { name: "lagre", allowed: true, risk: "write" },
        { name: "les", allowed: true, risk: "read" },
        { name: "slett", allowed: false, risk: "write" },
      ],
      readme: "# Hei",
    });
    expect(toSpec(s)).toEqual({
      dataCategory: "Intern",
      upstream: { app: "kodeverk-mcp", url: "http://kodeverk-mcp.team-a/mcp" },
      allowedTools: ["hent", "lagre", "les"],
      tools: [{ name: "hent", description: "Henter" }],
      defaultRisk: "read",
      toolRisk: { lagre: "write" },
      consumerAccess: "ApproveAll",
      readme: "# Hei",
    });
  });
});

describe("specChanges mirrors fleet-control's Classify (escalation.go)", () => {
  const pub = {
    dataCategory: "Intern",
    upstream: { app: "docs", url: "http://docs.team-a/mcp" },
    allowedTools: ["search", "save"],
    defaultRisk: "read",
    toolRisk: { save: "write" },
    rosRef: "https://ros.example/1",
    readme: "old",
  };
  const approvals = (next: object) => specChanges(pub, { ...pub, ...next }).map((c) => c.approval);

  it.each([
    ["nothing", {}, []],
    ["readme only", { readme: "new" }, [false]],
    ["tool removed", { allowedTools: ["search"], toolRisk: {} }, [false]],
    ["tool added", { allowedTools: ["search", "save", "new"] }, [true]],
    ["risk lowered (agents are capped at read, so lowering widens access)", { toolRisk: {} }, [true]],
    ["defaultRisk changed but every tool resolves the same", { defaultRisk: "read", toolRisk: { save: "write" } }, []],
    ["data category lowered", { dataCategory: "Aapen" }, [true]],
    ["address changed", { upstream: { app: "docs", url: "http://docs.team-a/v2" } }, [true]],
    ["rosRef changed", { rosRef: "https://ros.example/2" }, [true]],
    ["tool descriptions", { tools: [{ name: "search", description: "Søk" }] }, [false]],
  ])("%s", (_, next, want) => expect(approvals(next)).toEqual(want));

  it("adding a ROS where there was none gives no access", () => {
    expect(specChanges({ ...pub, rosRef: undefined }, pub)).toEqual([{ text: "Ny lenke til ROS", approval: false }]);
  });

  it("a tool without any level is write, as in toolRisks", () => {
    const p = { ...pub, defaultRisk: undefined, toolRisk: undefined };
    expect(specChanges(p, { ...p, defaultRisk: "write" })).toEqual([]);
    expect(specChanges(p, { ...p, defaultRisk: "read" }).every((c) => c.approval)).toBe(true);
  });

  it("nothing published: everything waits", () => {
    expect(specChanges(undefined, pub)).toEqual([{ text: "Ingen versjon er publisert ennå", approval: true }]);
  });
});

describe("fromSpec and mergeDiscovered", () => {
  it("round-trips a stored spec, reading no defaultRisk as write", () => {
    const spec = {
      dataCategory: "Intern",
      upstream: { app: "docs", url: "http://docs.team-a/mcp" },
      allowedTools: ["search", "save"],
      tools: [{ name: "search", description: "Søk" }],
      toolRisk: { search: "read" },
    };
    const s = fromSpec("team-a", "docs", spec);
    expect(s.defaultRisk).toBe("write");
    expect(s.tools[0]).toMatchObject({ name: "search", description: "Søk", allowed: true, risk: "read" });
    expect(specChanges(spec, toSpec(s))).toEqual([]);
  });

  it("keeps allowed tools the server no longer lists, and unticks only new tools that can change something", () => {
    const tools = [
      { name: "save", allowed: true, risk: "write" as const },
      { name: "gone", allowed: true, risk: "" as const },
    ];
    const out = mergeDiscovered(tools, [
      { name: "save", suggestedRisk: "write", destructive: true },
      { name: "find", suggestedRisk: "read", destructive: false },
      { name: "send", suggestedRisk: "write", destructive: false },
    ]);
    expect(out.map((t) => [t.name, t.allowed, t.risk])).toEqual([
      ["save", true, "write"],
      ["find", true, "read"],
      ["send", false, "write"],
      ["gone", true, ""],
    ]);
  });
});

describe("registry fields (#3330)", () => {
  const reg = (over: Partial<WizardState> = {}) =>
    filled({ regName: "no.nav.team-a/kodeverk", regDescription: "Kodeverk for Nav.", ...over });

  it("is optional: an empty name means no entry and the other fields are not read", () => {
    expect(validateRegistry(filled())).toEqual({});
    expect(validateRegistry(filled({ tags: "Bad Tag" }))).toEqual({});
    expect(toSpec(filled({ tags: "a" })).registry).toBeUndefined();
    expect(validateRegistry(reg())).toEqual({});
  });

  it.each([
    ["regDescription", { regDescription: "" }],
    ["regDescription", { regDescription: "x".repeat(101) }],
    ["websiteUrl", { websiteUrl: "http://x.example.com" }],
    ["repoUrl", { repoUrl: "ikke en url" }],
    ["tags", { tags: "Bad Tag" }],
    ["tags", { tags: "a, a" }],
    ["tags", { tags: "a--b" }],
    ["regTitle", { regTitle: "ø".repeat(60) }],
    ["extraRemotes", { extraRemotes: "http://x.example.com" }],
    ["regName", { regName: "uten-skråstrek" }],
  ])("refuses a bad %s", (field, over) => {
    expect(validateRegistry(reg(over))).toHaveProperty(field);
  });

  it("builds the entry with the gateway address first, and puts it in the spec", () => {
    const r = toRegistry(
      reg({ tags: "a, b", extraRemotes: "https://x.example.com/mcp", repoUrl: "https://github.com/a/b" })
    );
    expect(r).toMatchObject({
      name: "no.nav.team-a/kodeverk",
      tags: ["a", "b"],
      repository: { url: "https://github.com/a/b" },
    });
    expect(r?.remotes?.map((x) => x.url)).toEqual([
      "https://fleet-gateway.{{domain_internal}}/mcp/team-a/kodeverk",
      "https://x.example.com/mcp",
    ]);
    expect(toSpec(reg()).registry).toBeDefined();
    expect(toSpec(filled()).registry).toBeUndefined();
  });

  it("round-trips through fromSpec without the gateway address in the extra list", () => {
    const back = fromSpec("team-a", "kodeverk", toSpec(reg({ extraRemotes: "https://x.example.com/mcp", tags: "a" })));
    expect(back).toMatchObject({
      regName: "no.nav.team-a/kodeverk",
      tags: "a",
      extraRemotes: "https://x.example.com/mcp",
    });
  });

  it.each([
    ["http://[::1]:3000/mcp", true],
    ["http://127.0.0.2:3000", true],
    ["https://localhost/mcp", false],
    ["https://x.example.com:8443/mcp", false],
  ])("extra address %s valid=%s", (extraRemotes, ok) => {
    expect("extraRemotes" in validateRegistry(reg({ extraRemotes }))).toBe(!ok);
  });

  it("previews approval: name, tags and remotes need team copilot; title and description do not, and key order does not matter", () => {
    const pub = toSpec(reg({ tags: "a" }));
    const next = (over: Partial<WizardState>) => toSpec(reg({ tags: "a", ...over }));
    expect(specChanges(pub, next({ regDescription: "Ny tekst." })).map((c) => c.approval)).toEqual([false]);
    for (const over of [{ tags: "a, b" }, { extraRemotes: "https://x.example.com" }])
      expect(specChanges(pub, next(over)).map((c) => c.approval)).toEqual([true]);
    expect(specChanges(toSpec(filled()), toSpec(reg())).map((c) => c.approval)).toEqual([true]);
    const held = {
      ...pub,
      registry: { ...pub.registry!, remotes: pub.registry!.remotes!.map((r) => ({ url: r.url, type: r.type })) },
    };
    expect(specChanges(held, next({}))).toEqual([]);
  });
});

describe("mergeHeld", () => {
  const held = {
    name: "a/b",
    description: "d",
    version: "1.0.0",
    status: "active",
    remotes: [{ type: "streamable-http", url: "https://x" }],
  };

  it("lets a submitted version win and keeps the held one when none is submitted", () => {
    expect(mergeHeld(held, { ...held, version: "2.0.0" }).version).toBe("2.0.0");
    expect(mergeHeld(held, { name: "a/b", description: "d", remotes: held.remotes }).version).toBe("1.0.0");
  });

  it("keeps an explicit empty remotes list for a registry-only entry with no held remotes", () => {
    const bare = { name: "a/b", description: "d", version: "1.0.0" };
    expect(mergeHeld(bare, { ...bare, remotes: [] }, true).remotes).toEqual([]);
    expect(mergeHeld(bare, bare, true).remotes).toBeUndefined();
  });

  it("formEntry keeps the legacy form behaviour: held version and held remotes", () => {
    const bare = { name: "a/b", description: "d", version: "1.0.0" };
    const form = { name: "a/b", description: "d", version: "1.0.0", remotes: [] };
    expect(mergeHeld({ ...bare, version: "3.0.0" }, formEntry(form, { ...bare, version: "3.0.0" }), true).version).toBe(
      "3.0.0"
    );
    expect(mergeHeld(bare, formEntry(form, bare), true).remotes).toBeUndefined();
  });
});

describe("consumer access (F183)", () => {
  const base = { dataCategory: "Intern", upstream: { app: "a", url: "http://a.team-a/mcp" }, allowedTools: ["x"] };
  it("always sends the level, so the BFF can tell «Godkjenn alle» from an older form", () => {
    const s = fromSpec("team-a", "docs", base);
    expect(toSpec(s).consumerAccess).toBe("ApproveAll");
    expect(toSpec({ ...s, consumerAccess: "Open" }).consumerAccess).toBe("Open");
    expect(fromSpec("team-a", "docs", { ...base, consumerAccess: "ApproveWrites" }).consumerAccess).toBe(
      "ApproveWrites"
    );
  });
  it("needs team copilot only for a looser level", () => {
    expect(specChanges(base, { ...base, consumerAccess: "ApproveWrites" })).toEqual([
      { text: "Tilgang for andre team: Godkjenn alle til Godkjenn skriving", approval: true, narrows: false },
    ]);
    expect(specChanges({ ...base, consumerAccess: "Open" }, base)).toEqual([
      { text: "Tilgang for andre team: Åpen til Godkjenn alle", approval: false, narrows: true },
    ]);
    expect(specChanges(base, { ...base, consumerAccess: "ApproveAll" })).toEqual([]);
  });
  it("tells the person picking a server what each level means for an agent profile", () => {
    expect(consumerHint("ApproveWrites", "Intern")).toMatch(/^Profiler som bare leser/);
    expect(consumerHint("Open", "Aapen")).toMatch(/uten godkjenning/);
    // Above Intern and with no level, every profile needs consent (levelCovers in fleet-control).
    for (const [a, c] of [
      ["ApproveWrites", "Fortrolig"],
      ["Open", undefined],
      [undefined, "Intern"],
      ["Ukjent", "Intern"],
    ])
      expect(consumerHint(a, c)).toMatch(/^Hver agentprofil må godkjennes/);
  });
  it("does not promise «med en gang» when another change makes the generation wait", () => {
    const changes = specChanges(
      { ...base, consumerAccess: "Open", readme: "a" },
      { ...base, allowedTools: ["x", "y"], readme: "b" }
    );
    const tags = changes.map((c) =>
      changeTag(
        c,
        changes.some((x) => x.approval)
      )
    );
    expect(tags).toEqual(["Må godkjennes av team copilot", "Strammer inn", "Venter på team copilot"]);
    const alone = specChanges({ ...base, consumerAccess: "Open" }, base);
    expect(changeTag(alone[0], false)).toBe("Publiseres med en gang");
  });
  it.each([
    ["Aapen", false],
    ["Intern", false],
    ["Fortrolig", true],
    ["", true],
  ])("Open with %j refused: %s", (dataCategory, refused) => {
    expect("consumerAccess" in validateData({ dataCategory, readme: "", consumerAccess: "Open" })).toBe(refused);
  });
});

describe("external servers (design v2, E)", () => {
  const ext = (patch: Partial<WizardState> = {}): WizardState => {
    const regName = patch.regName ?? "com.atlassian/mcp";
    return {
      ...emptyState("team-a"),
      regName,
      name: nameFromRegistry(regName),
      regDescription: "Jira og Confluence.",
      extraRemotes: "https://mcp.atlassian.com/v1/sse",
      dataCategory: "Intern",
      authMethod: "oauth",
      rosRef: "https://ros.example/1",
      ...patch,
    };
  };

  it("takes a vendor name and the team's own prefix; the Fleet name is the part after the slash", () => {
    expect(validateExternalStep(2, ext())).toEqual({});
    expect(validateExternalStep(2, ext({ regName: "no.nav.team-a/Jira" }))).toEqual({});
    expect(nameFromRegistry("com.Atlassian/MCP")).toBe("mcp");
  });

  it.each(["no.nav.team-b/jira", "io.github.navikt/team-b", "NO.NAV.team-b/jira", "no.nav/jira"])(
    "refuses another team's Nav name %s",
    (regName) => expect(validateExternalStep(2, ext({ regName })).regName).toMatch(/tilhører teamet/)
  );

  it("refuses a name after the slash Fleet cannot use", () => {
    expect(validateExternalStep(2, ext({ regName: "com.vendor/mcp_server" })).regName).toMatch(/navnet i Fleet/);
  });

  it.each([
    ["no URL", "", /minst én URL/],
    ["http to localhost", "http://localhost:3000/mcp", /https/],
    ["a gateway URL", "https://fleet-gateway.intern.nav.no/mcp/a/b", /fleet-gateway/],
  ])("refuses %s", (_, extraRemotes, error) =>
    expect(validateExternalStep(2, ext({ extraRemotes })).extraRemotes).toMatch(error)
  );

  it("requires a data category, a sign-in method and a ROS", () => {
    expect(validateExternalStep(3, ext({ dataCategory: "" }))).toHaveProperty("dataCategory");
    expect(validateExternalStep(3, ext({ authMethod: "" }))).toHaveProperty("authMethod");
    expect(validateExternalStep(3, ext({ authMethod: "basic" }))).toHaveProperty("authMethod");
    expect(validateExternalStep(3, ext({ authNote: "a\u0007b" }))).toHaveProperty("authNote");
    expect(validateExternalStep(3, ext({ authNote: "linje 1\nlinje 2" }))).toEqual({});
    expect(validateExternalStep(4, ext({ rosRef: "" }))).toHaveProperty("rosRef");
    expect(validateExternalStep(4, ext())).toEqual({});
  });

  it("the edit form keeps auth optional, so an entry from before spec.auth still saves", () => {
    expect(validateRegistryOnly(ext({ authMethod: "" }), true)).toEqual({});
  });

  it("sends auth only when a method is chosen, and reads it back for the edit form", () => {
    expect(toRegistryOnlySpec(ext({ authMethod: "" }))).not.toHaveProperty("auth");
    const spec = toRegistryOnlySpec(ext({ authMethod: "pat", authNote: " Les-token. " }));
    expect(spec.auth).toEqual({ method: "pat", note: "Les-token." });
    expect(spec).not.toHaveProperty("upstream");
    expect(fromSpec("team-a", "mcp", spec)).toMatchObject({ authMethod: "pat", authNote: "Les-token." });
  });
});

describe("specChanges for servers without upstream", () => {
  const base = { dataCategory: "Intern", registry: { name: "no.nav.team-a/x", description: "d" } };
  const approval = (next: object, prev: object = base, team?: string) =>
    specChanges(prev, { ...base, ...next }, team).map((c) => c.approval);

  it("a raised data category waits, a lowered one does not; setting one where none was waits unless Aapen", () => {
    expect(approval({ dataCategory: "Fortrolig" })).toEqual([true]);
    expect(approval({ dataCategory: "Aapen" })).toEqual([false]);
    const legacy = { registry: base.registry };
    expect(approval({ dataCategory: "Intern" }, legacy)).toEqual([true]);
    expect(approval({ dataCategory: "Aapen" }, legacy)).toEqual([false]);
  });

  it("adding auth publishes at once; changing or removing it waits", () => {
    expect(approval({ auth: { method: "oauth" } })).toEqual([false]);
    const withAuth = { ...base, auth: { method: "oauth" } };
    expect(approval({ auth: { method: "pat" } }, withAuth)).toEqual([true]);
    expect(approval({}, withAuth)).toEqual([true]);
  });

  it("every change to a server with an external name waits", () => {
    const vendor = { ...base, registry: { name: "com.atlassian/x", description: "d" } };
    expect(approval({ ...vendor, readme: "Ny." }, vendor, "team-a")).toEqual([true]);
    expect(approval({ readme: "Ny." }, base, "team-a")).toEqual([false]);
  });
});
