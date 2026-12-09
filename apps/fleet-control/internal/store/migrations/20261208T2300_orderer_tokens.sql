-- The person's token for MCP in an agent job (#3744, MCP pilot phase 1). fleet-control gets an
-- OBO token for fleet-gateway when the job is ordered and stores it sealed by Cloud KMS with
-- AAD = job, oid and attempt. Only attempt 1 gets one; the sweeper deletes the row once it has
-- expired or the attempt-1 lease is no longer live. Plaintext is never stored.
CREATE TABLE runtime_orderer_tokens (
    job_id BIGINT PRIMARY KEY REFERENCES runtime_jobs (id),
    attempt INT NOT NULL CHECK (attempt = 1),
    sealed BYTEA NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL CHECK (expires_at = date_trunc('second', expires_at)),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- What the job status says about MCP: until when it has a token, or why it has none.
ALTER TABLE runtime_jobs ADD COLUMN mcp_until TIMESTAMPTZ, ADD COLUMN mcp_reason TEXT
    CHECK (mcp_reason IN ('obo_failed', 'kms_failed', 'token_invalid'));
