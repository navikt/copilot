# Schema patterns

Examples for the rules in `instructions/database.instructions.md`.

## Primary keys

```sql
-- Auto-incrementing key
id BIGSERIAL PRIMARY KEY,

-- UUID for distributed systems
id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
```

## Constraints

```sql
-- Foreign key with ON DELETE CASCADE
user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,

-- Check constraints
CONSTRAINT check_positive_amount CHECK (amount > 0),
CONSTRAINT check_valid_status CHECK (status IN ('pending', 'active', 'completed')),

-- Unique constraints
CONSTRAINT unique_email UNIQUE (email),
CONSTRAINT unique_user_period UNIQUE (user_id, period_id)
```

## Data types

```sql
VARCHAR(n)      -- Strings with known max length
TEXT            -- Strings with unknown length
BIGINT          -- Large numbers
NUMERIC(10,2)   -- Decimal numbers (money)
TIMESTAMP       -- Date and time
DATE            -- Dates only
BOOLEAN         -- True/false
UUID            -- Unique identifiers
JSONB           -- Structured JSON data
```

## Indexes

```sql
-- Composite index for multi-column queries
CREATE INDEX idx_user_status ON orders(user_id, status);

-- Partial index for filtered queries
CREATE INDEX idx_active_orders ON orders(user_id)
WHERE status = 'active';
```

## Altering a column

```sql
-- V4__alter_ident_length.sql
ALTER TABLE rapporteringsperiode
ALTER COLUMN ident TYPE VARCHAR(20);
```

## Migration test

Uses Testcontainers as an example; use the test setup the repository already has.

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

        val flyway = Flyway.configure()
            .dataSource(dataSource)
            .load()

        val result = flyway.migrate()
        result.migrationsExecuted shouldBeGreaterThan 0
    }
}
```
