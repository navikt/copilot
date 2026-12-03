import { fireEvent, render, screen, within } from "@testing-library/react";
import ArticlePage from "@/app/(nb)/nyheter/[slug]/page";
import { getArticle } from "@/lib/news";
import { ArticleView } from "./article-view";

vi.mock("react-chartjs-2", () => ({ Chart: () => <canvas /> }));

const slug = "copilot-bruk-hosten-2026";

describe("article charts", () => {
  it("renders all four charts on the news article page with their data and source", async () => {
    render(await ArticlePage({ params: Promise.resolve({ slug }) }));

    expect(screen.getAllByRole("figure")).toHaveLength(4);
    expect(screen.getAllByText("Kilde: Navs egne målinger, se «Slik måler vi»")).toHaveLength(4);
    const cost = screen.getByRole("table", { name: /Kostnad per måned/ });
    expect(within(cost).getByRole("rowheader", { name: "november" })).toBeInTheDocument();
    expect(within(cost).getByRole("cell", { name: "82000 USD" })).toBeInTheDocument();
    expect(screen.getByRole("table", { name: /Brukere per funksjon/ })).toBeInTheDocument();
    expect(screen.getByRole("table", { name: /Sesjoner gjennom nav-pilot/ })).toBeInTheDocument();
    expect(screen.getByRole("table", { name: /Repoer med Copilot-oppsett/ })).toBeInTheDocument();

    const series = screen.getByRole("checkbox", { name: "Agentmodus i chat" });
    expect(series).toBeChecked();
    fireEvent.click(series);
    expect(series).not.toBeChecked();
    fireEvent.click(series);
    expect(series).toBeChecked();
  });

  it("renders malformed chart fences and ordinary code as plain code", () => {
    const article = getArticle(slug)!;
    render(
      <ArticleView
        article={{ ...article, content: "```chart\ninvalid JSON\n```\n\n```ts\nconst x = 1;\n```\n\n`inline`" }}
        lang="nb"
        labels={{ backToIndex: "Nyheter", backToIndexHref: "/", backToAll: "Alle nyheter", backToAllHref: "/" }}
      />
    );

    expect(screen.getByText("invalid JSON").closest("pre")).toBeInTheDocument();
    expect(screen.getByText("const x = 1;")).toHaveClass("language-ts");
    expect(screen.getByText("inline").closest("pre")).toBeNull();
    expect(screen.queryByRole("figure")).not.toBeInTheDocument();
  });
});
