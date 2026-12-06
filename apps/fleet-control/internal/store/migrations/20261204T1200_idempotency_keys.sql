CREATE TABLE idempotency_keys (
    environment TEXT NOT NULL,
    actor_oid UUID NOT NULL,
    method TEXT NOT NULL,
    path TEXT NOT NULL,
    key TEXT NOT NULL,
    body_hash TEXT NOT NULL,
    status INT NOT NULL,
    response TEXT NOT NULL,
    etag TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    expires_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp() + interval '24 hours',
    PRIMARY KEY (environment, actor_oid, method, path, key)
);

CREATE INDEX idempotency_keys_expires_at ON idempotency_keys (expires_at);
