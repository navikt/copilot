---
name: kotlin-patterns
description: Kodeeksempler for Kotlin-backend i Nav. Ktor og Rapids & Rivers står i references/ktor.md; Spring Boot står i references/spring.md.
license: MIT
compatibility: Kotlin/JVM backend with Ktor or Spring Boot
metadata:
  domain: backend
  tags: kotlin ktor rapids-rivers spring-boot backend
---

# Kotlin backend patterns

Example code for Kotlin backends in Nav. The hard rules stay in `kotlin.instructions.md`, which is scoped to `*.kt` files like before. This skill holds the longer examples.

## Which reference to read

Decide from imports in the file you are editing:

- `RapidApplication`, `River`, `embeddedServer`, `routing` in the code: read [references/ktor.md](references/ktor.md). Covers application structure, sealed-class configuration, Kotliquery, transactions, Koin, Arrow-kt, routing, graceful shutdown, Rapids & Rivers, observability and testing.
- `@RestController`, `@Service`, `@SpringBootApplication` in the code: read [references/spring.md](references/spring.md). Covers controller and service layers, database access, token-validation-spring, configuration, structured logging, ProblemDetail and test slices.

Read only the reference that matches. Follow the existing code in the repository when it differs from an example.
