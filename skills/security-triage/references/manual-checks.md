# Check a control independently of the scanners

Choose a control that matters for what the service does. Follow one real
path in the authorized code, configuration, tests or delivery records.
Record the asset, revision and environment the evidence covers. A narrow
request about an alert queue can stop at that queue.

| Question | Evidence to inspect |
|---|---|
| Can a caller read or change another person's record? | Trace one protected operation to its resource-level authorization decision. Look for existing tests showing both permitted access and denial to a different owner. |
| Where can a sensitive field end up? | Follow the field through validation, formatting and configured log or telemetry destinations. Use source, configuration or a synthetic test. Record where the field can flow. Actual disclosure requires separate evidence. |
| Who can publish, deploy or call this service? | Read the effective caller and callee rules, job permissions, secret binding names and deployment configuration. Verify the consumers of a shared workflow or a service proposed for retirement. |
| Could the team detect a problem and recover? | Use a dated, masked summary of an alert-delivery check, incident exercise or restore test. Record which outcome was verified. A configured backup schedule establishes only that backups were planned. |

Use existing evidence. Keep live probes, production log searches and
credential checks outside triage. If an artifact is unavailable, name the
smallest safe observation the owner can supply. Report controls that held,
unresolved questions and the limits of the sample. For a service that
handles personal data, unchecked access control or unchecked logging of
personal data becomes an action of its own, with the smallest check that
can settle it. For a deeper investigation of one claim, use `appsec-advisory`
on the same scope and revision.

[Nav Golden Path](https://sikkerhet.nav.no/docs/goldenpath/) · [OWASP ASVS](https://asvs.owasp.org/)
