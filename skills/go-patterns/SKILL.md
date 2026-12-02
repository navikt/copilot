---
name: go-patterns
description: Go-idiomer for Nav-tjenester på Nais, som feilhåndtering, navngiving, grensesnitt, context, samtidighet, tester og prosjektoppsett. Bruk når du skriver eller endrer Go-kode og trenger mønstre utover Nais-kravene
license: MIT
compatibility: Go application
metadata:
  domain: backend
  tags: go golang errors testing concurrency
---

# Go Patterns

Go idioms that back `golang.instructions.md`. The Nav platform rules (probes, logging, shutdown, secrets, images, migrations) live in that instruction file, not here. Follow the libraries the repo already uses (`go.mod`); for a new service, choose with the team.

## Router

| Task | Read |
|------|------|
| Errors, sentinel errors, `errors.Is`/`errors.As`, naming | `references/errors-and-naming.md` |
| Handlers, interfaces, test doubles, context propagation | `references/handlers-and-interfaces.md` |
| Concurrency, table-driven tests, config loading, project layout | `references/concurrency-testing-layout.md` |
