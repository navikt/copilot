import { render, screen } from "@testing-library/react";
import McpPage from "./page";

vi.mock("next/navigation", () => ({ usePathname: () => "/mcp" }));
vi.mock("@/lib/mcp-registry", () => ({ getMcpServers: async () => [] }));

describe("MCP i Nav", () => {
  it("renders the summary first and links to the next steps", async () => {
    render(await McpPage());
    const h2 = screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent);
    expect(h2.indexOf("Hvorfor det betyr noe")).toBeLessThan(h2.indexOf("Mer detaljer"));
    expect(h2).toEqual(
      expect.arrayContaining([
        "Slik virker det",
        "Gjør dette",
        "Slik er det sikret",
        "Et blikk fremover: MCP-utvidelser",
      ])
    );
    expect(screen.getByText("Fleet: Av i fleet-gateway")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Bruke MCP" })).toHaveAttribute("href", "/mcp/bruke");
    expect(screen.getByRole("link", { name: "Tilby en MCP-server" })).toHaveAttribute("href", "/mcp/tilby-server");
    expect(screen.getByText(/lest 9\. desember 2026/)).toBeInTheDocument();
  });
});
