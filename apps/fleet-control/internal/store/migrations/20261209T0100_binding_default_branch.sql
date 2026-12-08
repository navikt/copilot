-- #3597: apply only from the binding's default branch. It is part of what the
-- second person approves; a binding is never edited, so another branch means
-- a new proposal and a new approval.
ALTER TABLE repository_bindings
    ADD COLUMN default_branch TEXT NOT NULL DEFAULT 'main'
        CHECK (default_branch ~ '^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$' AND length(default_branch) <= 255 AND default_branch NOT LIKE '%..%');
