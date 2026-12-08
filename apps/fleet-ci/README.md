# fleet-ci

Public adapter between GitHub Actions and fleet-control's `applysets` route (#3600). The contract is in the PR body of #3751.

- Port 8080: only `POST /apis/fleet.nav.no/v1alpha1/applysets`. Everything else gives 404.
- Port 8081: `/health`, `/ready`, `/metrics`. Never exposed through the ingress.
- Dev only: `https://fleet-deploy.ekstern.dev.nav.no`.

## Before prod

- **Verify the X-Forwarded-For chain on `fleet-deploy.ekstern.dev.nav.no`.** fleet-ci limits per IP on the rightmost XFF entry, and trusts XFF only from a private-range peer. If a proxy in front of the ingress appends its own address, every caller shares one bucket. The per-IP key relies on the ingress appending the client IP as the rightmost X-Forwarded-For entry. Check `fleet_ci_xff_hops` in dev with a controlled runner call before prod. Raw client addresses are never logged.
- fleet-control must list `fleet-ci` in `accessPolicy.inbound`, after the core's route-table test (#3598).

## Metrics

- `fleet_ci_requests_total{verdict,reason}`: one per request. `ip_limit_saturated` means the per-IP limiter hit its key cap, not one IP's limit.
- `fleet_ci_xff_hops`: XFF entries per request from the ingress.

## Timeouts

Read 20 s, JWKS fetch 5 s, Texas and core 30 s, margin 5 s: `WriteTimeout` is 60 s, so fleet-ci always writes its own 503 first.
