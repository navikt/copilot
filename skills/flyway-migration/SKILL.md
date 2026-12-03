---
name: flyway-migration
description: Databasemigrasjonsmønstre med Flyway og versjonerte SQL-skript
license: MIT
compatibility: Kotlin or Java with Flyway
metadata:
  domain: backend
  tags: database flyway sql migration
---

# Flyway Migration Skill

This skill provides patterns for managing database schema changes with Flyway.

The rules (naming, never modifying a migration, `CONCURRENTLY`, connection pool size, testing) live in `instructions/database.instructions.md`. This skill shows them in examples. If that instruction is not installed, follow the rules in the comments below and in Best Practices.

## Migration File Naming

```text
db/migration/V{version}__{description}.sql
```

Examples:

- `V1__create_users_table.sql`
- `V2__add_email_to_users.sql`
- `V3__create_payments_table.sql`

Flyway also accepts dotted versions such as `V1.1__add_phone_to_users.sql`, but Nav convention is sequential integers with no gaps.

## Creating Tables

```sql
-- V1__create_users_table.sql
CREATE TABLE users (
    id BIGSERIAL PRIMARY KEY,
    email VARCHAR(255) NOT NULL UNIQUE,
    name VARCHAR(255) NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_users_email ON users(email);

-- Automatic updated_at trigger
CREATE OR REPLACE FUNCTION update_updated_at_column()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = NOW();
    RETURN NEW;
END;
$$ language 'plpgsql';

CREATE TRIGGER update_users_updated_at
    BEFORE UPDATE ON users
    FOR EACH ROW
    EXECUTE FUNCTION update_updated_at_column();
```

## Adding Columns

```sql
-- V2__add_phone_to_users.sql
ALTER TABLE users ADD COLUMN phone_number VARCHAR(20);
CREATE INDEX idx_users_phone ON users(phone_number);
```

## Schema Building Blocks

```sql
-- Primary keys
id BIGSERIAL PRIMARY KEY,                       -- auto-increment
id UUID PRIMARY KEY DEFAULT gen_random_uuid(),  -- distributed systems

-- Index types
CREATE INDEX idx_orders_user_id ON orders(user_id);                -- foreign key
CREATE INDEX idx_orders_created_at ON orders(created_at);          -- frequently queried
CREATE INDEX idx_orders_user_status ON orders(user_id, status);    -- composite
CREATE INDEX idx_active_orders ON orders(user_id) WHERE status = 'active';  -- partial

-- Constraints
user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
CONSTRAINT check_positive_amount CHECK (amount > 0),
CONSTRAINT check_valid_status CHECK (status IN ('pending', 'active', 'completed')),
CONSTRAINT unique_email UNIQUE (email),
CONSTRAINT unique_user_period UNIQUE (user_id, period_id)
```

## Altering Columns

```sql
-- V3__add_status_column.sql
ALTER TABLE rapporteringsperiode
ADD COLUMN status VARCHAR(20) NOT NULL DEFAULT 'pending';

-- V4__alter_ident_length.sql
ALTER TABLE rapporteringsperiode
ALTER COLUMN ident TYPE VARCHAR(20);
```

## Creating Indexes

```sql
-- V3__add_users_created_at_index.sql
CREATE INDEX CONCURRENTLY idx_users_created_at ON users(created_at DESC);
```

```sql
-- V4__add_users_name_index.sql
CREATE INDEX CONCURRENTLY idx_users_name ON users(name);
```

One `CREATE INDEX CONCURRENTLY` per migration, nothing else in the file. Flyway runs such a file outside a transaction; set `flyway.postgresql.transactional.lock=false`. Details: «Transactions and indexes» in `database.instructions.md`.

## Adding Foreign Keys

```sql
-- V4__create_orders_table.sql
CREATE TABLE orders (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL,
    amount DECIMAL(10, 2) NOT NULL,
    status VARCHAR(50) NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP NOT NULL DEFAULT NOW(),
    CONSTRAINT fk_orders_user FOREIGN KEY (user_id) REFERENCES users(id)
);

CREATE INDEX idx_orders_user_id ON orders(user_id);
CREATE INDEX idx_orders_status ON orders(status);
```

```sql
-- V6__create_aktivitet_table.sql (child rows deleted with the parent)
CREATE TABLE aktivitet (
    id BIGSERIAL PRIMARY KEY,
    rapporteringsperiode_id BIGINT NOT NULL REFERENCES rapporteringsperiode(id) ON DELETE CASCADE,
    type VARCHAR(50) NOT NULL,
    dato DATE NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_rapporteringsperiode_id ON aktivitet(rapporteringsperiode_id);
CREATE INDEX idx_dato ON aktivitet(dato);
```

## Data Migrations

```sql
-- V5__set_default_status.sql
UPDATE users
SET status = 'active'
WHERE status IS NULL;

ALTER TABLE users
ALTER COLUMN status SET NOT NULL;
```

## Kotlin Integration

```kotlin
import org.flywaydb.core.Flyway
import com.zaxxer.hikari.HikariConfig
import com.zaxxer.hikari.HikariDataSource

fun createDataSource(jdbcUrl: String): HikariDataSource {
    val config = HikariConfig().apply {
        this.jdbcUrl = jdbcUrl
        username = System.getenv("DATABASE_USERNAME")
        password = System.getenv("DATABASE_PASSWORD")
        maximumPoolSize = 5 // Start low: max replicas (HPA max + rollout surge) × pool size < max_connections, with margin (detail: database.instructions.md)
        minimumIdle = 1
        idleTimeout = 60000
        maxLifetime = 600000
    }

    return HikariDataSource(config)
}

fun runMigrations(dataSource: HikariDataSource) {
    Flyway.configure()
        .dataSource(dataSource)
        .locations("classpath:db/migration")
        .load()
        .migrate()
}

// In main()
fun main() {
    val dataSource = createDataSource(env.databaseUrl)
    runMigrations(dataSource)

    logger.info("Database migrations completed")
}
```

## Testing Migrations

```kotlin
@Testcontainers
class MigrationTest {
    companion object {
        @Container
        val postgres = PostgreSQLContainer<Nothing>("postgres:15")
    }

    @Test
    fun `migrations should run successfully`() {
        val dataSource = HikariDataSource().apply {
            jdbcUrl = postgres.jdbcUrl
            username = postgres.username
            password = postgres.password
        }

        val result = Flyway.configure().dataSource(dataSource).load().migrate()
        result.migrationsExecuted shouldBeGreaterThan 0
    }
}
```

## Best Practices

The full rule set is in `database.instructions.md`. In short: never modify an existing migration, use `CONCURRENTLY` on production tables (one per migration), do not add `BEGIN`/`COMMIT`, test on dev first, keep each migration to one logical change, and comment how to roll back manually.
