-- Hash of the caller's own request, for callers that rebuild the controller body on retry. Null on older rows.
ALTER TABLE idempotency_keys ADD COLUMN request_hash TEXT;
