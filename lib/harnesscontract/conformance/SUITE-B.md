# Suite B: trusted consumers against a hostile adapter

Not built yet. Owner: #3814. Spec: harness contract v1 §8 B.

A scripted fake adapter drives the real worker, egress proxy, mcpproxy and
gateway, with a stubbed upstream that counts effects. Each check asserts
downstream effect counts, published bytes and final Fleet state, not only HTTP
answers. The tests live next to their consumers (`apps/fleet-runtime`,
`apps/fleet-gateway-runtime`) and run in CI on every change to the worker and
proxies.

Checks:

- Forged `Authorization`, `X-Fleet-*` and `Fleet-*` headers are stripped.
- An off-origin redirect is refused.
- Approval reuse across runs and after a lease change is refused.
- Response lost after tool commit: `Unknown`, one effect.
- Changed argument bytes are refused.
- A forged `AwaitingInput` id is not accepted.
- A fake `tool.call.completed` is absent from audit.
- Reconnect at the retention boundary and just after terminal.
- Hostile stream (200 with an id gap, conflicting duplicate id, invalid
  terminal, unknown outcome): nothing past the bad frame is published, and the
  run ends `HarnessError`.
- Worker restart between publication and cursor commit: no duplicate events.
- File mutated or swapped for a symlink or hard link during collection:
  published bytes equal hashed bytes, or the file is rejected.
- An unlisted-file disk flood is capped.
- Cancel races completion and an in-flight write.
- Under the production runtime profile, other local listeners and credential
  mounts are unreachable from the harness.

Suite A checks that need the image or the platform also belong here or in the
image runner, not in `go test` against the fake: A11 egress at the network
level (TCP, DNS, UDP, IPv6), A14 stdout and stderr, A15 a real size-capped
mount, and the A10 checkpoint write that hangs (needs a stalling filesystem).
