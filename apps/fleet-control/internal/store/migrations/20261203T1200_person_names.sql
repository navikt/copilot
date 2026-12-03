-- Display names for the people in version, grant and audit rows, so the UI
-- can show a name instead of a NAVident. Keyed on
-- NAVident and written from the name claim of the caller's own token on every
-- authenticated write, never from a request body. Rows written before this
-- migration, or by people who have not written since, fall back to the ident.
CREATE TABLE person_names (
    ident TEXT PRIMARY KEY,
    name TEXT NOT NULL CHECK (name <> '' AND length(name) <= 200),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
