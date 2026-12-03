---
name: Database Migration Standards
description: "Standarder for databasemigrasjoner med Flyway (db/migration) og Go-migreringer (migrations): navnekonvensjoner, sikre endringer og idempotente skript."
applyTo: "**/db/migration/**,**/migrations/**/*.sql"
---

# Database Migration Standards (Flyway)

Standards for database migrations: naming, safe changes, connection pools and query review. This file is the single source for these rules. The `flyway-migration` skill has migration examples, and the `postgresql-review` skill has query and index examples.

## Naming

- Name files `V{version}__{description}.sql`, for example `V2__add_status_column.sql`.
- Version numbers are sequential (1, 2, 3, ...). Do not skip numbers.
- Use a double underscore `__` between version and description.
- Write the description in lowercase with underscores.
- **Never modify an existing migration.** Create a new one.

## Schema

- Primary keys: `BIGSERIAL` for auto-increment, `UUID ... DEFAULT gen_random_uuid()` for distributed systems.
- Include `created_at` and `updated_at` (`TIMESTAMP NOT NULL DEFAULT NOW()`) on every table, with a `BEFORE UPDATE` trigger that sets `updated_at`.
- Index every foreign key, frequently queried columns, multi-column filters (composite index) and filtered queries (partial index).
- Use constraints: foreign keys (`ON DELETE CASCADE` where child rows belong to the parent), `CHECK` and `UNIQUE`.
- Prefer specific types: `VARCHAR(n)` for known max length, `TEXT` for unknown length, `BIGINT` for large numbers, `NUMERIC(10,2)` for money, `TIMESTAMP` for date/time, `DATE` for dates only, `BOOLEAN`, `UUID`, `JSONB` for structured JSON.

## Transactions and indexes

- Flyway runs each migration in a transaction. Do not add `BEGIN`/`COMMIT`.
- A plain `CREATE INDEX` locks writes to the table. On tables with production traffic, use `CREATE INDEX CONCURRENTLY`.
- Put each `CREATE INDEX CONCURRENTLY` in its own migration with no other statements. It cannot run inside a transaction.
- Flyway detects `CREATE|DROP [UNIQUE] INDEX CONCURRENTLY` and runs that file outside a transaction, so `executeInTransaction=false` is not needed.
- Flyway's default transactional lock can block `CONCURRENTLY`; set `flyway.postgresql.transactional.lock=false`.
- A failed `CONCURRENTLY` run leaves an invalid index. Drop it before you retry.

## Large tables

- `ADD COLUMN ... DEFAULT <constant>` is instant in PostgreSQL 11+ (no table rewrite).
- Update large tables in batches (for example 10,000 rows per batch) from application code, not in one long transaction.
- Keep migrations small: one logical change per migration. Add a comment on how to roll back manually where needed.

## Connection pool size

Size the pool from a rule, not a fixed number:

```text
max replicas × pool size < max_connections, with a margin for reserved connections
```

- **Max replicas** is the HPA maximum (`replicas.max`) plus the extra pods that run during a rollout (surge).
- **`max_connections`** depends on the Cloud SQL tier. The smallest tier defaults to 25, and some connections are reserved. See [Nais: database max connections](https://doc.nais.io/persistence/cloudsql/reference/#database-max-connections).
- Count every pool that connects to the same Cloud SQL instance, including jobs and other apps.
- Start low (for example 5, minimum idle 1) and raise the pool only when metrics show waiting for connections.

## Queries

- Run `EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT)` on new or changed queries.
- Red flags: `Seq Scan` on large tables, `Sort` with `external merge`, a large gap between estimated and actual rows.
- Index `JSONB` columns queried with `@>` using a GIN index.

## Testing

- Run migrations in a test against a real PostgreSQL (for example Testcontainers) and assert that they apply.
- Test migrations in the dev environment before production.

## Boundaries

### ✅ Always

- Follow `V{n}__{description}.sql` naming
- Add indexes for foreign keys
- Include `created_at` and `updated_at` timestamps
- Use appropriate data types
- Test migrations in dev environment first

### ⚠️ Ask First

- Schema changes affecting multiple tables
- Dropping columns or tables
- Changing primary keys
- Large data migrations

### 🚫 Never

- Modify existing migration files
- Skip version numbers
- Use single underscore in naming
- Deploy untested migrations to production
- Commit migration files without testing

## Related

| Resource | Use For |
|----------|---------|
| `flyway-migration` skill | Migration examples: tables, triggers, columns, foreign keys, data migrations, Flyway setup and migration tests |
| `postgresql-review` skill | Query review: `EXPLAIN`, index types, JSONB, window functions, anti-patterns |
| `$nais` | GCP Cloud SQL configuration in Nais manifests |
