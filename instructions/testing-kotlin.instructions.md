---
name: Kotlin Testing
description: "Kotlin-spesifikke testmønstre for Nav: Kotest-matchers, TestRapid, Testcontainers og MockOAuth2Server."
applyTo: "**/*Test.kt,**/src/test/**/*.kt"
---

# Kotlin testing

Follow the test libraries and runner the repo already uses. Check its build files and existing tests. Nav has no default Kotlin test library. For a new service, choose with the team. JUnit 5, Kotest and MockK are options.

Longer examples are in the `ktor-scaffold` skill: `references/kotlin-testing-examples.md`.

## Test naming and structure

- Name tests after the behavior and, where relevant, the condition: `should create user when valid data provided`, `should throw exception when email is invalid`, `should publish event after successful processing`. Avoid `test1`, `createUserTest` and `testValidation`.
- Arrange inputs, exercise the behavior, then assert the result and any relevant status. Use the repo's assertions for equality, nulls, collection size and membership, exceptions and numeric bounds.

## Test strategy

| What to test | Test type | Tool examples, if used by the repo |
|---|---|---|
| Pure functions, utilities, business logic, data transformations and formatting | Unit | Repo's test runner (e.g. Kotest) |
| Controller and validation | Slice | Spring `@WebMvcTest` with `@MockkBean` |
| Repository and SQL | Slice | Spring `@DataJpaTest` with Testcontainers |
| Full API flow, including auth, multiple layers and a real database | Integration | Spring `@SpringBootTest` with Testcontainers |

Slice tests exercise one layer and run faster than full integration tests.

- For Rapids & Rivers handlers, send a representative event and assert the number, type and payload of published events. `TestRapid` provides an inspector for this.
- Test repository SQL against a real database, for example PostgreSQL with Testcontainers. Run the repo's migrations before testing, then verify that a saved record can be read back with its expected values.
- Exercise authentication through a protected endpoint with a test-issued bearer token. For example, use `MockOAuth2Server` with the expected issuer, subject and claims, assert the success status, and shut down the server after the test if the fixture does not manage it.

## Run tests

Use the repo's test command, for example `./gradlew test` for a Gradle repo.
