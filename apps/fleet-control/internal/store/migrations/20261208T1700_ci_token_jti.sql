-- fleet-ci (#3598): a GitHub OIDC token's jti is spent once, across all
-- replicas. Rows outlive the token and are pruned on insert.
CREATE TABLE ci_token_jti (
    jti        TEXT        PRIMARY KEY CHECK (length(jti) BETWEEN 1 AND 256),
    expires_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX ci_token_jti_expires_at ON ci_token_jti (expires_at);
