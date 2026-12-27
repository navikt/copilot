import { describe, it, expect } from "vitest";
import { NAV_PILOT_INSTALL_SCRIPT } from "@/lib/install-commands";
import { generateSetupScript, type OS } from "./interactive-setup-wizard";

describe("generateSetupScript", () => {
  it("returns editor instructions when workflow is editor", () => {
    const result = generateSetupScript("mac", "editor");
    expect(result.title).toBe("Klar for koding i editoren!");
    expect(result.code).toBeNull();
    expect(result.steps.length).toBeGreaterThan(0);
    expect(result.steps[0]).toContain("VS Code eller IntelliJ");
  });

  describe("macOS", () => {
    const os: OS = "mac";

    it("generates correct CLI script", () => {
      const result = generateSetupScript(os, "cli");
      expect(result.code).toContain("brew install navikt/tap/nav-pilot navikt/tap/cplt");
      expect(result.code).toContain("curl -fsSL https://gh.io/copilot-install | bash");
      expect(result.code).not.toContain("npm install");
      expect(result.code).toContain("nav-pilot install nav-pilot");
      // Homebrew puts nav-pilot and cplt on PATH; only copilot lands in ~/.local/bin (#1041).
      expect(result.code).toContain('export PATH="$HOME/.local/bin:$PATH"   # Copilot CLI-skriptet legger copilot hit');
      expect(result.code).not.toContain("which -a");
      expect(result.code).not.toContain("opencode");
    });

    it("generates correct OpenCode script", () => {
      const result = generateSetupScript(os, "opencode");
      expect(result.code).toContain("brew install navikt/tap/nav-pilot navikt/tap/cplt");
      expect(result.code).toContain("brew install anomalyco/tap/opencode-v2");
      expect(result.code).not.toContain("opencode.ai/install");
      // A new install already starts opencode (#1187).
      expect(result.code).toContain("# nav-pilot config set client opencode");
      expect(result.code).not.toContain("--client opencode");
      expect(result.code).toContain("nav-pilot install nav-pilot");
      expect(result.code).not.toContain("export PATH");
      expect(result.code).not.toContain("@github/copilot");
      expect(result.code).not.toContain("npm install");
    });
  });

  describe("Linux", () => {
    const os: OS = "linux";

    it("generates correct CLI script with curl", () => {
      const result = generateSetupScript(os, "cli");
      expect(result.code).toContain("curl -fsSL https://gh.io/copilot-install | bash");
      expect(result.code).not.toContain("npm install");
      expect(result.code).toContain(NAV_PILOT_INSTALL_SCRIPT);
      expect(result.code).not.toContain("apt");
      expect(result.code).toContain("nav-pilot install nav-pilot");
      expect(result.code).toContain('export PATH="$HOME/.local/bin:$PATH"');
      expect(result.code).not.toContain("which -a");
    });

    it("generates correct OpenCode script with mise", () => {
      const result = generateSetupScript(os, "opencode");
      expect(result.code).toContain("mise x node@24 -- mise use -g opencode@2.1.4");
      expect(result.code).toContain("https://mise.jdx.dev");
      expect(result.code).not.toContain("npm i -g");
      expect(result.code).not.toContain("opencode.ai/install");
      expect(result.code).not.toContain("npm install -g opencode");
      expect(result.code).toContain(NAV_PILOT_INSTALL_SCRIPT);
      expect(result.code).not.toContain("apt");
      expect(result.code).toContain("# nav-pilot config set client opencode");
      expect(result.code).toContain("nav-pilot install nav-pilot");
      expect(result.code).toContain('export PATH="$HOME/.local/bin:$PATH"');
    });
  });

  describe("Windows", () => {
    const os: OS = "windows";

    it("generates WSL instructions for CLI", () => {
      const result = generateSetupScript(os, "cli");
      expect(result.code).toContain("WSL2-terminalen");
      expect(result.code).toContain("curl -fsSL https://gh.io/copilot-install | bash");
      expect(result.code).not.toContain("npm install");
      expect(result.code).toContain("which -a copilot cplt nav-pilot");
      expect(result.code).toContain(NAV_PILOT_INSTALL_SCRIPT);
      expect(result.code).not.toContain("apt");
      expect(result.code).toContain("nav-pilot install nav-pilot");
      expect(result.code).toContain('export PATH="$HOME/.local/bin:$PATH"');
    });

    it("generates WSL instructions for OpenCode", () => {
      const result = generateSetupScript(os, "opencode");
      expect(result.code).toContain("WSL2-terminalen");
      expect(result.code).toContain("mise x node@24 -- mise use -g opencode@2.1.4");
      expect(result.code).toContain("https://mise.jdx.dev");
      expect(result.code).not.toContain("npm i -g");
      expect(result.code).not.toContain("opencode.ai/install");
      expect(result.code).toContain("# nav-pilot config set client opencode");
      expect(result.code).toContain("nav-pilot install nav-pilot");
      expect(result.code).toContain('export PATH="$HOME/.local/bin:$PATH"');
      expect(result.code).toContain("which -a opencode cplt nav-pilot");
      expect(result.code).not.toContain("npm install");
    });
  });
});
