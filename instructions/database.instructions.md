---
name: Database Migration Standards
description: "Standarder for databasemigrasjoner med Flyway (db/migration) og Go-migreringer (migrations): navnekonvensjoner, sikre endringer og idempotente skript."
applyTo: "**/db/migration/**,**/migrations/**/*.sql"
---

# Database Migration Standards

The single source for database rules. The `flyway-migration` and `postgresql-review` skills hold the examples and point here for the rules.

## Tool

Use versioned SQL migrations with the tool the repository already uses (Flyway in `db/migration`, or the Go project's migration tool in `migrations`). Do not switch tools. For a new service, choose with the team.

## Naming (Flyway)

- Name files `V{version}__{description}.sql`, for example `V2__add_status_column.sql`.
- Version numbers are sequential. Do not skip numbers.
- Use a double underscore `__` between version and description.
- Write the description in lowercase with underscores.

## Changing migrations

- **Never modify an existing migration.** Always add a new one.
- Keep each migration small: one logical change.
- Do not add `BEGIN`/`COMMIT`. Flyway wraps each migration in a transaction.
- Add a comment on how to roll back by hand when the change is not trivial.

## Schema

- Include `created_at` and `updated_at` timestamps (`TIMESTAMP NOT NULL DEFAULT NOW()`), with a trigger that sets `updated_at`.
- Index every foreign key column.
- Index columns used often in `WHERE`, `JOIN` or `ORDER BY`, checked with `EXPLAIN`.
- Use the most specific data type: `NUMERIC(10,2)` for money, `DATE` for dates only, `JSONB` (not `JSON`) for structured data, `UUID` or `BIGSERIAL` for keys.

## Indexes on live tables

- Use `CREATE INDEX CONCURRENTLY` on tables in production use, so the table is not locked.
- Put each `CREATE INDEX CONCURRENTLY` in its own migration with no other statements. It cannot run inside a transaction.
- Flyway detects `CREATE|DROP [UNIQUE] INDEX CONCURRENTLY` and runs such a file outside a transaction, so `executeInTransaction=false` is not needed.
- Flyway's default transactional lock can block `CONCURRENTLY`; set `flyway.postgresql.transactional.lock=false`.
- A failed run leaves an invalid index. Drop it before a retry.
- On large tables, adding a column with a default is instant in PostgreSQL 11+. Update existing rows in batches from application code, not in one long transaction.

## Queries

Start with plain `EXPLAIN` on new or changed queries. PostgreSQL's [`EXPLAIN ANALYZE`](https://www.postgresql.org/docs/current/sql-explain.html) executes the statement even when it discards the output. Check for writes and side effects, including writable CTEs, triggers and side-effecting functions called from `SELECT`.

Measure writes and other side effects with `EXPLAIN (ANALYZE, BUFFERS)` only on an isolated copy with representative data. `ROLLBACK` does not undo sequence increments or external effects. The agent must not authorize a production execution.

Red flags: `Seq Scan` on a large table, `Sort` with `external merge`, and a large gap between estimated and actual rows. The `postgresql-review` skill has the full table, index strategies, JSONB, window functions and anti-patterns.

## Connection pool size

Size the pool from a rule, not a fixed number:

```text
max replicas × pool size < max_connections, with a margin for reserved connections
```

- **Max replicas** is the HPA maximum (`replicas.max`) plus the extra pods that run during a rollout (surge).
- **`max_connections`** depends on the Cloud SQL tier. The smallest tier defaults to 25, and some connections are reserved. See [Nais: database max connections](https://doc.nais.io/persistence/cloudsql/reference/#database-max-connections).
- Count every pool that connects to the same Cloud SQL instance, including jobs and other apps.
- Start low and raise the pool only when metrics show waiting for connections.

## Testing

- Run every migration against a real PostgreSQL in a test, and in dev, before production.
- Never deploy or commit an untested migration.

## Boundaries

### Ask first

- Schema changes affecting multiple tables
- Dropping columns or tables
- Changing primary keys
- Large data migrations

### Never

- Modify existing migration files
- Skip version numbers or use a single underscore in names
- Deploy untested migrations to production

## Examples

Table creation, triggers, constraints, foreign keys, data migrations, Kotlin startup and a migration test: see the `flyway-migration` skill and its `references/schema-patterns.md`. If the skill is missing, install it with `nav-pilot install flyway-migration`; the rules above still apply. Cloud SQL configuration in Nais manifests: `$nais`.
