---
applyTo: "**"
---

# cplt Sandbox

Applies only when `$__CPLT_WRAPPED` is set. Otherwise ignore this file.

- Create worktrees only when `$CPLT_WORKTREE_SOCKET` is set; otherwise ask the user to prepare a worktree outside cplt. Never fall back to scratch.
- `cplt worktree add <name> <branch>` checks out an existing local branch; `cplt worktree add <name> <ref> -b <new-branch>` creates one. No `git switch` step.
- Never run plain `git worktree add`. It aborts mid-checkout on protected files and can land in scratch.
- Scratch and `$TMPDIR` are deleted when the session ends. Use them for helpers only, never for worktrees or unfinished work.
- `git clone` or `git init` inside the project fails in cplt, because cplt protects new `.git` config and hooks. For a read-only reference copy, clone into `$TMPDIR` (it is deleted when the session ends). For a repo you will work in, ask the user to clone it outside cplt and start a new session there.
- When cplt refuses a command, read the message, report what was refused and the fix it names. Do not route around it.
- When a build or test fails due to sandbox restrictions (blocked sockets, MockK/ByteBuddy self-attach, macOS `node_modules` in a Linux sandbox), stop and ask the user to run it instead of looping or working around the sandbox.
- When `git push` is gated, commit locally and stop — do not attempt API workarounds such as `gh api` git-data endpoints.
- For Gradle inside the sandbox, pass `--no-daemon` (a sandbox-started daemon persists across runs) and `--offline` if the JVM cannot reach the network through the proxy.
