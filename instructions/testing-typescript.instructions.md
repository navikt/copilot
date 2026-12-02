---
name: TypeScript Testing
description: "TypeScript-spesifikke testmønstre for Nav: mocking, async og React-komponenttesting, med Vitest og Testing Library som eksempler."
applyTo: "**/*.test.ts,**/*.test.tsx,**/*.spec.ts,**/*.spec.tsx"
---

# TypeScript Testing

TypeScript-specific test patterns for Nav: mocking, async, and React component testing. The examples use Vitest and Testing Library.

## Libraries

Follow the libraries the repo already uses (`package.json`). Nav has no standard for test tools or package manager. Detect the package manager from the lockfile and the test runner from `package.json` scripts and config. For a new service, choose with the team. Do not add or swap a library beyond the task.

The examples below use Vitest and Testing Library. With Jest, replace `vi` with `jest` and keep the structure; the patterns are the same.

## Test Naming and Strategy

Name tests after behavior: `should format numbers with Norwegian locale`, not `test1`.

| What to test | Test type | Tools |
|---|---|---|
| Pure functions, utils | Unit test | The repo's test runner (Vitest in the examples) |
| React components | Component test | The test runner + Testing Library |
| User workflows, accessibility (axe-core) | E2E test | Playwright, see `$playwright-testing` |

## Test Structure

```typescript
import { formatNumber } from "./format";

describe("formatNumber", () => {
  it("should format numbers with Norwegian locale", () => {
    expect(formatNumber(151354)).toBe("151 354");
  });

  it("should handle decimal numbers", () => {
    expect(formatNumber(1234.56)).toBe("1 234,56");
  });

  it("should handle negative numbers", () => {
    expect(formatNumber(-1000)).toBe("-1 000");
  });
});
```

## Testing Async Functions

```typescript
describe("fetchData", () => {
  it("should fetch data successfully", async () => {
    const result = await fetchData("test-id");

    expect(result).toBeDefined();
    expect(result.id).toBe("test-id");
  });

  it("should handle errors", async () => {
    await expect(fetchData("invalid")).rejects.toThrow("Not found");
  });
});
```

## Mocking

```typescript
import { vi } from "vitest";

// Mock external module
vi.mock("./cached-bigquery", () => ({
  getCachedBigQueryUsage: vi.fn(),
}));

import { getCachedBigQueryUsage } from "./cached-bigquery";

describe("API route", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("should return usage data", async () => {
    vi.mocked(getCachedBigQueryUsage).mockResolvedValue({
      usage: [{ date: "2025-01-01", total_active_users: 100 }],
      error: null,
    });

    const response = await GET();
    const data = await response.json();

    expect(data.usage).toHaveLength(1);
  });
});
```

## Testing React Components

```typescript
import { render, screen } from "@testing-library/react";
import { MetricCard } from "./metric-card";

describe("MetricCard", () => {
  it("should render title and value", () => {
    render(<MetricCard title="Total Users" value={100} icon={UserIcon} />);

    expect(screen.getByText("Total Users")).toBeInTheDocument();
    expect(screen.getByText("100")).toBeInTheDocument();
  });
});
```

## Run Tests

Use the repo's own `test` script, with the package manager the lockfile shows. Use `run`, because `bun test` starts Bun's own runner and ignores the script. npm needs `--` before arguments:

```bash
pnpm test --coverage
yarn test --coverage
npm test -- --coverage
bun run test --coverage
```
