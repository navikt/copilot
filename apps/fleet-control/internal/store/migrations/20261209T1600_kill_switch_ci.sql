-- Scope ci stops applysets (Git deploy) without stopping kjøringer (#3601).
-- Widening only: every existing row still passes.
ALTER TABLE runtime_kill_switches DROP CONSTRAINT runtime_kill_switches_scope_check;
ALTER TABLE runtime_kill_switches ADD CONSTRAINT runtime_kill_switches_scope_check
    CHECK (scope IN ('global', 'ci') OR scope LIKE 'team:%');
