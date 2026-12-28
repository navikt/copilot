---
applyTo: "**"
---

# cplt Sandbox

Applies only when `$__CPLT_WRAPPED` is set. Otherwise skip this section.

- Create worktrees only when `$CPLT_WORKTREE_SOCKET` is set; otherwise ask the user to prepare a worktree outside cplt. Never fall back to scratch.
- `cplt worktree add <name> <branch>` checks out an existing local branch; `cplt worktree add <name> <ref> -b <new-branch>` creates one. No `git switch` step.
- Never run plain `git worktree add`. It aborts mid-checkout on protected files and can land in scratch.
- Scratch and `$TMPDIR` are deleted when the session ends. Use them for helpers only, never for worktrees or unfinished work.
- `git clone` or `git init` inside the project fails, because cplt protects new `.git` config and hooks. For a read-only copy, clone into `$TMPDIR`. For a repo to work in, ask the user to clone it outside cplt and start a session there.
- When cplt refuses a command, build or test, use the command it suggests, or report the refusal and fix, then stop. Never route around it, e.g. `gh api` after a refused `git push`.
- MockK and Mockito need `sandbox.allow_jvm_attach`, Gradle `sandbox.allow_localhost_any`. Only the user sets these.
