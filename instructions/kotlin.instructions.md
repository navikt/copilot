---
name: Kotlin Backend Patterns
description: "Kotlin-backendmønstre for Nav: Ktor og Rapids & Rivers, Spring Boot, database, auth, testing og feilhåndtering."
applyTo: "**/*.kt"
---

Kotlin backend rules for Nav: Ktor and Rapids & Rivers, Spring Boot, database access, auth, testing, and error handling. The examples are in the `$kotlin-patterns` skill.

**Pick the framework from `build.gradle.kts`.**

- `io.ktor` in `build.gradle.kts` means Ktor (and Rapids & Rivers): follow the shared rules and the Ktor rules below, and read `references/ktor.md` in [$kotlin-patterns](../skills/kotlin-patterns/) before writing Ktor code.
- `org.springframework.boot` in `build.gradle.kts` means Spring Boot: follow the shared rules and the Spring rules below, and read `references/spring.md` in [$kotlin-patterns](../skills/kotlin-patterns/) before writing Spring code.
- No build file in reach? Decide from the code: `RapidApplication`, `routing`, `River`, `embeddedServer` means Ktor; `@RestController`, `@Service`, `@SpringBootApplication` means Spring Boot. Ignore the rules for the other framework.

If `$kotlin-patterns` is not installed, the rules below still apply, but the example code for application structure, configuration, database access, routing, shutdown, Rapids & Rivers, observability, Spring layers and testing is missing. Install it with `nav-pilot install` or from [ki-utvikling.nav.no/verktoy](https://ki-utvikling.nav.no/verktoy).

Ktor is the most widely used framework for new Kotlin backends in Nav, but Spring Boot is actively used by many teams, and teams choose for themselves. For migrating between them, see [$java-to-kotlin](../skills/java-to-kotlin/).

# Kotlin Backend Standards

## Ktor and Rapids & Rivers rules

- Use the ApplicationBuilder pattern for bootstrapping applications.
- Use sealed classes for environment-specific configuration with compile-time safety.
- Use Kotliquery with HikariCP connection pooling. This is Nav's standard — not JPA/Hibernate.
- Pool size: start low. Max replicas (HPA max + rollout surge) × pool size < max_connections, with margin.
- JDBC connections are thread-bound. `ThreadLocal` values do not propagate to new coroutines. Never use `launch`, `async`, or other coroutine builders inside a transaction block.
- Pass an explicit transaction parameter when the transaction spans multiple layers. A ThreadLocal-based transaction only works when all code in the transaction block runs on the same thread without suspend calls.
- For small apps, constructor injection without a framework is simplest. For larger apps, Koin keeps the wiring manageable; swap the modules for fakes in tests and call `stopKoin()` afterwards.
- Arrow-kt: use it when the project already depends on it, and do not introduce it elsewhere without discussion.
- Structure routes using extension functions on `Application`.
- Graceful shutdown: NAIS injects a `sleep 5` preStop hook before SIGTERM, after the load balancer has stopped routing new traffic. Do not set `/isready` to 503 on SIGTERM and do not add a preStop hook. `server.stop(gracePeriod, timeout)` drains in-flight requests; `RapidApplication` handles shutdown automatically.
- Use the Rapids & Rivers pattern for event-driven architecture.
- Implement Prometheus metrics using Micrometer, and log with KotlinLogging.
- Testing: use Kotest for test structure and assertions and `TestRapid` for rivers. Use `testApplication` with the same modules as production. Use Testcontainers for database integration tests. See [testing-kotlin.instructions.md](testing-kotlin.instructions.md).

### Ktor boundaries

**✅ Always**

- Use sealed classes for state and configuration
- Implement Repository pattern for database access
- Add Prometheus metrics for business operations
- Implement all three health endpoints

**⚠️ Ask First**

- Modifying Kafka event schemas
- Adding new Rapids & Rivers dependencies

**🚫 Never**

- Use `!!` without a null check

## Spring Boot rules

- Check existing repository implementations in the codebase before adding database access — patterns vary (`CrudRepository` or `NamedParameterJdbcTemplate`).
- Protect endpoints with `token-validation-spring` (`@ProtectedWithClaims`); the filter validates the token.
- Use `application.yml` / `application-{profile}.yml` for Spring configuration, and bind typed configuration with `@ConfigurationProperties`.
- Logging: match the established pattern in the repo. SLF4J placeholders are always available; use `kv(...)` only if logstash-logback-encoder is on the classpath.
- Map errors to `ProblemDetail` in a `@RestControllerAdvice`.
- Testing: use `@SpringBootTest` with Testcontainers and MockOAuth2Server for full integration tests. Prefer test slices (`@WebMvcTest`, `@DataJpaTest`) when the whole context is not needed. `@MockkBean` needs `com.ninja-squad:springmockk` — verify it is in `build.gradle.kts` before using it.

### Spring boundaries

**✅ Always**

- Use constructor injection, never field injection (`@Autowired` on fields)
- Annotate transactional boundaries explicitly, on the service layer and not the controller
- Follow the existing repository pattern in the codebase — don't mix Spring Data JPA and JDBC in the same layer

**⚠️ Ask First**

- Introducing new Spring modules or starters
- Changing transaction isolation levels

**🚫 Never**

- Put business logic in controllers

## Boundaries for both

### ✅ Always

- Use Flyway for database migrations, with versioned scripts
- Preserve existing code structure when making targeted fixes — don't rename, restructure, or refactor working code beyond the task at hand

### ⚠️ Ask First

- Changing database schema
- Changing authentication configuration

### 🚫 Never

- Skip database migration versioning
- Bypass authentication checks
- Commit configuration secrets

## Related

| Type | Name | When to use |
|------|------|-------------|
| Skill | [$kotlin-patterns](../skills/kotlin-patterns/) | Ktor and Spring Boot example code (`references/ktor.md`, `references/spring.md`) |
| Skill | [$kotlin-app-config](../skills/kotlin-app-config/) | Sealed class configuration pattern (Dev/Prod/Local) |
| Skill | [$ktor-scaffold](../skills/ktor-scaffold/) | Scaffolding a new Ktor service with full stack |
| Skill | [$spring-boot-scaffold](../skills/spring-boot-scaffold/) | Scaffolding a new Spring Boot Kotlin project |
| Skill | [$java-to-kotlin](../skills/java-to-kotlin/) | Migrating Java or Spring Boot code to Kotlin |
| Skill | [$flyway-migration](../skills/flyway-migration/) | Database migration patterns |
| Skill | [$nav-auth](../skills/nav-auth/) | JWT validation, TokenX, ID-porten, Azure AD |
| Skill | [$nais](../skills/nais/) | Nais manifest, accessPolicy, secrets |
| Skill | [$observability-setup](../skills/observability-setup/) | Prometheus metrics, Grafana, tracing |
| Skill | [$api-design](../skills/api-design/) | REST API conventions (RFC 7807, versioning) |
