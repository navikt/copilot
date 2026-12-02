---
name: Testing Standards
description: "Felles testprinsipper for Nav: dekningskrav, hva som skal testes og grenser. Språkspesifikke mønstre finnes i egne instruksjoner for Kotlin og TypeScript."
applyTo: "**/*Test.kt,**/src/test/**/*.kt,**/*.test.ts,**/*.test.tsx,**/*.spec.ts,**/*.spec.tsx"
---

# Testing Standards

Language-neutral testing principles for Nav. Patterns and examples live in [Kotlin](testing-kotlin.instructions.md) and [TypeScript](testing-typescript.instructions.md). For Playwright E2E and accessibility tests, use `$playwright-testing`.

## Test Coverage

- **Utilities in `lib/`**: 80%+ coverage required
- **Business logic**: 70%+ coverage required
- **API routes**: Test happy path + error cases
- **Repositories**: Test CRUD operations
- **Event handlers**: Test event processing + publishing
- **E2E** (Playwright): Critical user journeys, form submission, navigation

## Boundaries

### ✅ Always

- Write tests for new code before committing
- Test both success and error cases
- Use descriptive test names
- Clean up test data after each test
- Run full test suite before pushing

### ⚠️ Ask First

- Changing test framework or structure
- Adding complex test fixtures
- Modifying shared test utilities
- Disabling or skipping tests

### 🚫 Never

- Commit failing tests
- Skip tests without good reason
- Test implementation details
- Share mutable state between tests
- Commit without running tests
