import { render, screen } from "@testing-library/react";
import FleetGatewayPage from "./page";
import RetningslinjerPage from "../tilby-server/retningslinjer/page";
import { PILOT_SERVERS } from "@/components/mcp/servers";

vi.mock("next/navigation", () => ({ usePathname: () => "/mcp/fleet-gateway" }));

describe("Servere i piloten", () => {
  it.each(PILOT_SERVERS)("$id has a gateway route of the form /mcp/<team>/<name>", (server) => {
    expect(server.route).toMatch(/^\/mcp\/[a-z0-9-]+\/[a-z0-9-]+$/);
  });

  it("renders a card with command and collapsed setup per server", () => {
    const { container } = render(<FleetGatewayPage />);
    for (const s of PILOT_SERVERS) {
      expect(screen.getByRole("heading", { level: 3, name: s.title })).toBeInTheDocument();
      expect(container.textContent).toContain(`nav-pilot mcp enable ${s.id.split("/")[1]}`);
      expect(container.textContent).toContain(s.codeLabel);
    }
    for (const s of PILOT_SERVERS)
      expect(screen.getByRole("button", { name: `Oppsett for ${s.title}` })).toBeInTheDocument();
  });
});

describe("Retningslinjer", () => {
  const ids = [
    "token",
    "lesing-forst",
    "verktoylister",
    "grenser",
    "hoder",
    "logging",
    "beskrivelser",
    "metrikker",
    "svar",
    "data",
    "negative-tester",
    "ros",
    "eksempler",
    "kilder",
  ];

  it("keeps every section anchor, and every Kort fortalt link hits one", () => {
    const { container } = render(<RetningslinjerPage />);
    for (const id of ids) expect(container.querySelector(`#${id}`)).not.toBeNull();
    const summary = container.querySelector("#kort-fortalt")!.closest("div")!;
    const links = [...summary.querySelectorAll("ul a")].map((a) => a.getAttribute("href")!);
    expect(links.length).toBeGreaterThanOrEqual(6);
    expect(links.length).toBeLessThanOrEqual(8);
    for (const href of links) expect(container.querySelector(href)).not.toBeNull();
  });

  it("renders the collapsed details, so the facts stay on the page", () => {
    const { container } = render(<RetningslinjerPage />);
    const names = screen.getAllByRole("button", { name: /^Detaljer: / }).map((b) => b.textContent);
    expect(names).toHaveLength(12);
    expect(new Set(names).size).toBe(12);
    for (const fact of [
      "AZURE_APP_PRE_AUTHORIZED_APPS",
      "introspection_failed",
      "-32020",
      "user_sse_cap",
      "MCP08",
      "structuredContent",
      "truncated",
    ])
      expect(container.textContent).toContain(fact);
  });
});
