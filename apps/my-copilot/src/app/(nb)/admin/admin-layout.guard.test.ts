import fs from "node:fs";
import path from "node:path";
import { createElement } from "react";
import { fireEvent, render, screen } from "@testing-library/react";
import ts from "typescript";
import { describe, expect, it, vi } from "vitest";
import { AdminFilters, filterHref, searchFilterChip } from "@/components/admin/admin-filters";
import { periodFilterChips, queryFilterChip } from "@/components/admin/period-picker";
import { countActiveFilters, removeFilterValue } from "@/lib/admin-helpers";

vi.mock("next/navigation", () => ({ useRouter: () => ({ replace: vi.fn() }) }));

describe("responsive filters", () => {
  it("counts the selected values, excluding empty single filters", () => {
    expect(countActiveFilters([], null, "")).toBe(0);
    expect(countActiveFilters(["agent", "mcp"], "frontend", "aksel")).toBe(4);
  });

  it("removes only the selected chip without mutating other values", () => {
    const filters = ["agent", "skill", "mcp"];
    expect(removeFilterValue(filters, "skill")).toEqual(["agent", "mcp"]);
    expect(removeFilterValue(filters, "prompt")).toEqual(filters);
    expect(filters).toEqual(["agent", "skill", "mcp"]);
  });
});

const insightPageExceptions = new Map([["kostnad/rapport/page.tsx", "utskriftsside"]]);

function parse(file: string, source: string) {
  return ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true);
}

function* descendants(node: ts.Node): Generator<ts.Node> {
  yield node;
  for (const child of node.getChildren()) yield* descendants(child);
}

function spacingClasses(source: ts.SourceFile) {
  const classes = new Set<string>();
  for (const node of descendants(source)) {
    if (!ts.isJsxAttribute(node) && !ts.isPropertyAssignment(node)) continue;
    if ((!ts.isIdentifier(node.name) && !ts.isStringLiteral(node.name)) || node.name.text !== "className") continue;
    if (!node.initializer) continue;
    for (const value of descendants(node.initializer)) {
      if (!ts.isStringLiteralLike(value) && !ts.isTemplateLiteralToken(value)) continue;
      for (const token of value.text.split(/\s+/)) {
        if (/^(?:(?:[^:[\]]|\[[^\]]*\])+:)*!?-?[pm][xytblrse]?-.+/.test(token)) classes.add(token);
      }
    }
  }
  return [...classes];
}

function ungroupedStatCards(source: ts.SourceFile) {
  return [...descendants(source)].flatMap((node) => {
    if (!ts.isJsxOpeningElement(node) && !ts.isJsxSelfClosingElement(node)) return [];
    const tag = node.tagName.getText();
    if (!tag.endsWith("StatCard")) return [];
    for (let parent: ts.Node | undefined = node.parent; parent; parent = parent.parent) {
      if (ts.isJsxElement(parent) && parent.openingElement.tagName.getText() === "StatStrip") return [];
      if (tag === "StatCard" && ts.isFunctionDeclaration(parent) && parent.name?.text.endsWith("StatCard")) return [];
    }
    return [tag];
  });
}

function componentBody(source: ts.SourceFile, name: string): ts.ConciseBody | undefined {
  for (const statement of source.statements) {
    if (ts.isFunctionDeclaration(statement)) {
      const isDefault = statement.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.DefaultKeyword);
      if (name === (isDefault ? "default" : statement.name?.text)) return statement.body;
    }
    const expression =
      ts.isExportAssignment(statement) && name === "default"
        ? statement.expression
        : ts.isVariableStatement(statement)
          ? statement.declarationList.declarations.find((declaration) => declaration.name.getText() === name)
              ?.initializer
          : undefined;
    if (expression && (ts.isArrowFunction(expression) || ts.isFunctionExpression(expression))) return expression.body;
    if (expression && ts.isIdentifier(expression) && name === "default") return componentBody(source, expression.text);
  }
}

function returnValues(node: ts.Node): ts.Expression[] {
  if (ts.isFunctionLike(node)) return [];
  if (ts.isReturnStatement(node)) return node.expression ? [node.expression] : [];
  return node.getChildren().flatMap(returnValues);
}

function renderedValues(body: ts.ConciseBody | undefined) {
  return !body ? [] : ts.isBlock(body) ? returnValues(body) : [body];
}

function rendersInsightPage(values: ts.Expression[]) {
  return values.some((value) =>
    [...descendants(value)].some(
      (node) =>
        (ts.isJsxOpeningElement(node) || ts.isJsxSelfClosingElement(node)) && node.tagName.getText() === "InsightPage"
    )
  );
}

function usesInsightPage(source: ts.SourceFile) {
  const values = renderedValues(componentBody(source, "default"));
  return rendersInsightPage(values) || values.some((view) => delegatesToInsightPage(source, view));
}

function delegatesToInsightPage(source: ts.SourceFile, view: ts.Expression) {
  while (ts.isParenthesizedExpression(view)) view = view.expression;
  const tag = ts.isJsxElement(view)
    ? view.openingElement.tagName
    : ts.isJsxSelfClosingElement(view)
      ? view.tagName
      : undefined;
  if (!tag || !ts.isIdentifier(tag)) return false;
  const localBody = componentBody(source, tag.text);
  if (localBody) return rendersInsightPage(renderedValues(localBody));

  for (const statement of source.statements) {
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteral(statement.moduleSpecifier)) continue;
    const { importClause } = statement;
    const bindings = importClause?.namedBindings;
    const named =
      bindings && ts.isNamedImports(bindings) && bindings.elements.find((element) => element.name.text === tag.text);
    const component =
      importClause?.name?.text === tag.text ? "default" : named && (named.propertyName ?? named.name).text;
    const specifier = statement.moduleSpecifier.text;
    if (!component || (!specifier.startsWith(".") && !specifier.startsWith("@/"))) continue;
    const { resolvedModule } = ts.resolveModuleName(
      specifier,
      source.fileName,
      {
        moduleResolution: ts.ModuleResolutionKind.Bundler,
        paths: { "@/*": [path.join(__dirname, "../../*")] },
      },
      ts.sys
    );
    if (resolvedModule) {
      const file = resolvedModule.resolvedFileName;
      const body = componentBody(parse(file, fs.readFileSync(file, "utf8")), component);
      return rendersInsightPage(renderedValues(body));
    }
  }
  return false;
}

describe("admin layout", () => {
  const files = fs
    .readdirSync(__dirname, { recursive: true, withFileTypes: true })
    .filter((entry) => entry.isFile())
    .map((entry) => path.join(entry.parentPath, entry.name))
    .sort();

  it("allows only the print page to omit InsightPage", () => {
    expect(Array.from(insightPageExceptions, ([path, reason]) => ({ path, reason }))).toEqual([
      { path: "kostnad/rapport/page.tsx", reason: "utskriftsside" },
    ]);
  });

  it("uses InsightPage on every admin page", () => {
    const offenders = files
      .filter((file) => path.basename(file) === "page.tsx")
      .flatMap((file) => {
        const relative = path.relative(__dirname, file);
        const usesLayout = usesInsightPage(parse(file, fs.readFileSync(file, "utf8")));
        return usesLayout || insightPageExceptions.has(relative) ? [] : [`admin/${relative}: must use InsightPage`];
      });
    expect(offenders).toEqual([]);
  });

  it("groups admin stat cards in StatStrip", () => {
    const components = path.join(__dirname, "../../../components");
    const statViews = ["admin-budget-overview.tsx", "cost-status-cards.tsx"].map((file) => path.join(components, file));
    const offenders = [...files, ...statViews]
      .filter((file) => file.endsWith(".tsx") && !file.endsWith(".test.tsx"))
      .flatMap((file) =>
        ungroupedStatCards(parse(file, fs.readFileSync(file, "utf8"))).map(
          (tag) => `${path.relative(__dirname, file)}: wrap ${tag} in StatStrip`
        )
      );
    expect(offenders).toEqual([]);
    expect(ungroupedStatCards(parse("page.tsx", "<HGrid><StatCard /><CountStatCard /></HGrid>"))).toEqual([
      "StatCard",
      "CountStatCard",
    ]);
  });

  it("avoids Tailwind padding and margin in responsive pages and admin helpers", () => {
    const helperDir = path.join(__dirname, "../../../components/admin");
    const helpers = fs.readdirSync(helperDir).map((file) => path.join(helperDir, file));
    const responsivePages = ["fleet", "modeller", "priser"].flatMap((segment) =>
      fs
        .readdirSync(path.join(__dirname, "..", segment), { recursive: true, withFileTypes: true })
        .filter((entry) => entry.isFile() && entry.name.endsWith(".tsx") && !entry.name.endsWith(".test.tsx"))
        .map((entry) => path.join(entry.parentPath, entry.name))
    );
    const offenders = [...files, ...helpers, ...responsivePages].flatMap((file) => {
      const source = fs.readFileSync(file, "utf8");
      const classes = source.includes("className") ? spacingClasses(parse(file, source)) : [];
      return classes.length
        ? [`admin/${path.relative(__dirname, file)}: Tailwind padding/margin in className: ${classes.join(", ")}`]
        : [];
    });
    expect(offenders).toEqual([]);
  });

  it("uses spacing tokens in the local-model charts", () => {
    const file = path.join(__dirname, "../../../components/nav-pilot/local-model-charts.tsx");
    expect(spacingClasses(parse(file, fs.readFileSync(file, "utf8")))).toEqual([]);
  });

  it("detects mutations that remove InsightPage or add Tailwind spacing", () => {
    expect(usesInsightPage(parse("page.tsx", "export default function Page() { return <main />; }"))).toBe(false);
    expect(spacingClasses(parse("component.tsx", '<div className="mx-auto" />'))).toEqual(["mx-auto"]);
    expect(
      spacingClasses(parse("component.tsx", '<div className={active ? "md:p-4 print:-mt-2" : `lg:pr-2 ${extra}`} />'))
    ).toEqual(["md:p-4", "print:-mt-2", "lg:pr-2"]);
    expect(spacingClasses(parse("component.tsx", '<div className="ms-2 md:-me-4 hover:ps-2 lg:pe-4" />'))).toEqual([
      "ms-2",
      "md:-me-4",
      "hover:ps-2",
      "lg:pe-4",
    ]);
  });

  it("accepts direct delegation, including after an early error return", () => {
    const component = "function Content() { return <InsightPage />; }";
    const page = (view: string) => parse("page.tsx", `${component} export default () => ${view};`);
    expect(usesInsightPage(page("<Content />"))).toBe(true);
    expect(usesInsightPage(page("{ if (!data) return <ErrorState />; return <Content />; }"))).toBe(true);
    expect(usesInsightPage(page("<main><Content /></main>"))).toBe(false);
    expect(usesInsightPage(page("<main />"))).toBe(false);
  });
});

describe("admin filters", () => {
  it("counts trimmed search once and removes it with the supplied clear action", () => {
    const clear = vi.fn();
    expect(searchFilterChip("  ", clear)).toEqual([]);
    render(createElement(AdminFilters, { chips: searchFilterChip("  test query  ", clear) }));
    expect(screen.getByRole("button", { name: "Filter (1)" })).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: /Søk: test query/ }));
    expect(clear).toHaveBeenCalledOnce();
  });

  it("sets or removes only the selected URL filter and preserves repeated parameters", () => {
    const path = "/fleet/godkjenning";
    const entries: [string, string][] = [
      ["vis", "a"],
      ["eier", "gammelt"],
      ["vis", "b"],
      ["eier", "annet"],
    ];
    expect(filterHref(path, entries, "eier", "team-nytt")).toBe(`${path}?vis=a&eier=team-nytt&vis=b`);
    expect(filterHref(path, entries, "eier")).toBe(`${path}?vis=a&vis=b`);
    expect(filterHref(path, [["eier", "gammelt"]], "eier")).toBe(path);
  });

  it("counts active chips and calls the corresponding removal handler", () => {
    const clearStatus = vi.fn();
    const clearTeam = vi.fn();
    const status = { id: "status", label: "Status: Søknad innvilget", onRemove: clearStatus };
    const team = { id: "team", label: "Team: eksempel", onRemove: clearTeam };
    const view = (chips: (typeof team)[]) => createElement(AdminFilters, { chips });
    const { rerender } = render(view([status, team]));
    expect(screen.getByRole("button", { name: "Filter (2)" })).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: /Team: eksempel/ }));
    expect(clearTeam).toHaveBeenCalledOnce();
    expect(clearStatus).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "Filter (2)" })).toHaveFocus();
    rerender(view([status]));
    expect(screen.getByRole("button", { name: "Filter (1)" })).toBeVisible();
    rerender(view([]));
    expect(screen.getByRole("button", { name: "Filter (0)" })).toBeVisible();
  });

  it("removes the chosen period and keeps unrelated repeated parameters", () => {
    const options = [
      { value: "2026-10", label: "oktober" },
      { value: "2026-11", label: "november" },
    ];
    const params = { month: "2026-11", view: ["a", "b"] };
    expect(periodFilterChips("/admin/tilbakemeldinger", "month", params, options, ["2026-11", ""], false)).toEqual([
      { id: "2026-11", label: "november", href: "/admin/tilbakemeldinger?view=a&view=b" },
    ]);
    expect(periodFilterChips("/sammenlign", "month", params, options, ["2026-11", "2026-10"], true)).toEqual([
      { id: "2026-11", label: "november", href: "/sammenlign?view=a&view=b&month=2026-10%2C" },
      { id: "2026-10", label: "oktober", href: "/sammenlign?view=a&view=b&month=2026-11%2C" },
    ]);
    expect(periodFilterChips("/sammenlign", "month", params, options, ["2026-11"], true)[0].href).toBe(
      "/sammenlign?view=a&view=b&month=%2C"
    );
  });

  it("removes an entire URL filter and keeps the other parameters in order", () => {
    const action = "/innsikt/trender";
    const params = { hendelser: ["alle", "annet"], periode: "6", visning: ["a+b", "c d"] };
    expect(queryFilterChip(action, params, "hendelser", "Alle hendelser")).toEqual({
      id: "hendelser",
      label: "Alle hendelser",
      href: `${action}?periode=6&visning=a%2Bb&visning=c+d`,
    });
    expect(queryFilterChip(action, { hendelser: "alle" }, "hendelser", "Alle hendelser").href).toBe(action);
    expect(params.hendelser).toEqual(["alle", "annet"]);
  });
});
