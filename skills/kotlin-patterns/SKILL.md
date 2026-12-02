---
name: kotlin-patterns
description: Kodeeksempler for Kotlin-backend i Nav. Ktor og Rapids & Rivers (io.ktor i build.gradle.kts) står i references/ktor.md; Spring Boot (org.springframework.boot) står i references/spring.md.
license: MIT
compatibility: Kotlin/JVM backend with Ktor or Spring Boot
metadata:
  domain: backend
  tags: kotlin ktor rapids-rivers spring-boot backend
---

# Kotlin backend patterns

Example code for Kotlin backends in Nav. The hard rules stay in `kotlin.instructions.md`, which is always loaded for `*.kt` files. This skill holds the longer examples.

## Which reference to read

Check `build.gradle.kts` (or the module's build file) before writing code:

- `io.ktor` dependency, or `RapidApplication`, `River`, `embeddedServer`, `routing` in the code: read [references/ktor.md](references/ktor.md). Covers application structure, sealed-class configuration, Kotliquery, transactions, Koin, Arrow-kt, routing, graceful shutdown, Rapids & Rivers, observability and testing.
- `org.springframework.boot` plugin or dependency, or `@RestController`, `@Service`, `@SpringBootApplication` in the code: read [references/spring.md](references/spring.md). Covers controller and service layers, database access, token-validation-spring, configuration, structured logging, ProblemDetail and test slices.

Read only the reference that matches. Follow the existing code in the repository when it differs from an example.
