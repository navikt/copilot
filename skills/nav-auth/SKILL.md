---
name: nav-auth
description: 'Oversikt over Entra ID, ID-porten og Maskinporten i Nais, tokenvalidering via Texas og autorisering av bruker- og M2M-tokener. Bruk når du setter opp innlogging eller tokenvalidering (authentication, authorization). Bruk tokenx-auth for TokenX.'
license: MIT
compatibility: Applikasjon på Nais med behov for autentisering
metadata:
  domain: auth
  tags: azure-ad tokenx id-porten maskinporten jwt auth oasis
---

# Nav Authentication Skill

Patterns for authentication and authorization in Nav applications. Covers Entra ID, TokenX, ID-porten, Maskinporten, and JWT validation.

## When to Use

- Adding authentication to a Nais application
- Choosing an identity provider (for TokenX details use `tokenx-auth`)
- Validating JWT tokens (Entra ID, ID-porten)
- Setting up machine-to-machine auth with Maskinporten
- Debugging auth failures

## Commands

```bash
# Fetch Entra ID OpenID config
curl -s "https://login.microsoftonline.com/nav.no/.well-known/openid-configuration" | jq .

# Check auth env var names in pod (works with distroless/Chainguard, values hidden)
kubectl get pod <pod> -n <namespace> -o jsonpath='{range .spec.containers[0].env[*]}{.name}{"\n"}{end}' | grep -E 'AZURE|TOKEN_X|IDPORTEN'
# Or use Nais Console: https://console.nav.cloud.nais.io -> App -> Env vars
```

## Authentication Types

### 1. Entra ID (Internal Nav Users)

**Use when**: Internal Nav employees need to access the application.

**Nais Configuration**:

```yaml
azure:
  application:
    enabled: true
    tenant: nav.no
```

**Environment Variables** (auto-injected): `AZURE_APP_CLIENT_ID`, `AZURE_APP_PRE_AUTHORIZED_APPS`, plus the Texas endpoints `NAIS_TOKEN_ENDPOINT`, `NAIS_TOKEN_EXCHANGE_ENDPOINT`, `NAIS_TOKEN_INTROSPECTION_ENDPOINT`. Never read `AZURE_APP_CLIENT_SECRET` or JWKS yourself.

**Kotlin/Ktor**: validate the token through Texas (see [Token Validation](#token-validation)), then authorize by token type (see [Authorization](#authorization)). A user endpoint requires a user token. An M2M endpoint requires an app token (`idtyp == "app"`), plus a `roles` check when only some pre-authorized apps may call it.

**TypeScript/Next.js**: use `validateAzureToken(token)` and authorize against `validation.payload` only after `validation.ok`. See the route example below for the order of these checks.

### 2. TokenX (Service-to-Service)

**Use when**: One Nav service calls another on behalf of a user.

**Nais Configuration**:

```yaml
tokenx:
  enabled: true

accessPolicy:
  inbound:
    rules:
      - application: calling-service
        namespace: team-calling
  outbound:
    rules:
      - application: downstream-service
        namespace: team-downstream
```

**Environment Variables** (Texas): `NAIS_TOKEN_EXCHANGE_ENDPOINT`, `NAIS_TOKEN_INTROSPECTION_ENDPOINT`

Use [Texas](https://doc.nais.io/auth/reference/#texas) for exchange and either Texas or Oasis for validation. Do not sign client assertions or verify TokenX tokens yourself. See `tokenx-auth` for request bodies, the Ktor client, inbound validation and tests. In short:

- Exchange: POST `{"identity_provider": "tokenx", "target": "<cluster>:<namespace>:<app>", "user_token": "<token>"}` to `NAIS_TOKEN_EXCHANGE_ENDPOINT`.
- Validate inbound: POST `{"identity_provider": "tokenx", "token": "<token>"}` to `NAIS_TOKEN_INTROSPECTION_ENDPOINT` and accept only `active: true`.
- `target` comes from your code or config, never from the request.
- An unavailable Texas endpoint or a malformed introspection response fails the request with 5xx. An explicit `active: false` means 401.

**Next.js route with `@navikt/oasis`**: pin the validator to the intended caller. Use `validateIdportenToken(token)` for ID-porten, `validateTokenxToken(token)` for TokenX and `validateAzureToken(token)` for Entra ID. Never select a validator from unverified claims.

The application owner decides which callers the route accepts, whether it accepts users or app-only callers, the required claims, how to check resource ownership, and which downstream service to call. The example illustrates a route that the owner has designated for TokenX user calls. Supply `route-policy` in your app: `authorizeUser` must check the validated claims and resource access, rejecting app-only tokens. `audience` and `downstreamUrl` must come from trusted server configuration for the same service, never from the request.

Implement `isCallerAuthRejection` using the downstream contract. It returns true only when a downstream 401 or 403 describes the delegated caller. Return false for rejected service credentials or when the contract cannot tell the two cases apart.

[Oasis v4.2.3](https://github.com/navikt/oasis/blob/v4.2.3/libs/oasis/src/token-validation/validate.ts#L36-L42) returns the original exception in `validation.error`. Check its JOSE `code`; `validation.errorType` is usually `"unknown"`. An unsupported critical header, for example, gives `ERR_JOSE_NOT_SUPPORTED` and must return 401, as must a token without `kid` that matches several keys during rotation (`ERR_JWKS_MULTIPLE_MATCHING_KEYS`). JWKS timeouts, malformed key sets and network failures return 5xx.

Before enabling trace export, suppress or remove Oasis exception events, including events for causes. Oasis [records them before returning](https://github.com/navikt/oasis/blob/v4.2.3/libs/oasis/src/lib/otel.ts#L32-L49), and a JOSE exception message can quote a caller-controlled header name. With the OpenTelemetry JS SDK and an async context manager registered in the Next.js Node runtime, the example suppresses tracing inside the Oasis calls. This drops the Oasis spans and any child spans that honor suppression, while keeping the request span. If you keep the Oasis spans, remove the exception events inside the app, before any exporter sends traces to a collector or backend. Verify the exported spans contain no raw exceptions, tokens or claims.

```typescript
import { requestOboToken, validateTokenxToken } from "@navikt/oasis";
import { context } from "@opentelemetry/api";
import { suppressTracing } from "@opentelemetry/core";
import { audience, authorizeUser, downstreamUrl, isCallerAuthRejection } from "./route-policy";

export const runtime = "nodejs";

const invalidCredentialCodes = new Set([
  "ERR_JWT_EXPIRED",
  "ERR_JWT_CLAIM_VALIDATION_FAILED",
  "ERR_JWT_INVALID",
  "ERR_JWS_INVALID",
  "ERR_JWS_SIGNATURE_VERIFICATION_FAILED",
  "ERR_JOSE_ALG_NOT_ALLOWED",
  "ERR_JOSE_NOT_SUPPORTED",
  "ERR_JWKS_NO_MATCHING_KEY",
  "ERR_JWKS_MULTIPLE_MATCHING_KEYS",
]);

export async function GET(request: Request) {
  const token = request.headers.get("Authorization")?.match(/^Bearer (\S+)$/i)?.[1];
  if (!token) return new Response("Unauthorized", { status: 401 });

  try {
    const suppressedContext = suppressTracing(context.active());
    const validation = await context.with(suppressedContext, () => validateTokenxToken(token));
    if (!validation.ok) {
      const { error } = validation;
      if ("code" in error && typeof error.code === "string" && invalidCredentialCodes.has(error.code)) {
        return new Response("Unauthorized", { status: 401 });
      }
      return new Response("Token validation unavailable", { status: 502 });
    }
    if (!(await authorizeUser(validation.payload, request))) {
      return new Response("Forbidden", { status: 403 });
    }

    const obo = await context.with(suppressedContext, () => requestOboToken(token, audience));
    if (!obo.ok) return new Response("Token exchange failed", { status: 502 });

    const response = await fetch(downstreamUrl, {
      headers: { Authorization: `Bearer ${obo.token}` },
      redirect: "error",
    });
    if ((response.status === 401 || response.status === 403) && (await isCallerAuthRejection(response))) {
      return new Response(null, { status: response.status });
    }
    if (!response.ok) return new Response("Downstream request failed", { status: 502 });

    const headers = new Headers();
    const contentType = response.headers.get("Content-Type");
    if (contentType) headers.set("Content-Type", contentType);
    // Fetch provides a null body for 204. Stream other successful bodies without assuming JSON.
    return new Response(response.body, { status: response.status, headers });
  } catch {
    return new Response("Dependency unavailable", { status: 502 });
  }
}
```

Oasis validates locally against the configured provider's JWKS and exchanges tokens through Texas. `requestOboToken(token, audience)` picks the exchange provider using `TOKEN_X_ISSUER` and `AZURE_OPENID_CONFIG_ISSUER`. It fails when both or neither are set. When both are enabled, use `requestTokenxOboToken(token, audience)` or `requestAzureOboToken(token, audience)` explicitly for the intended downstream flow. Never use user OBO for app-only tokens. The TokenX target is `"<cluster>:<namespace>:<app>"`. Entra OBO through Texas also accepts that form or `"api://<cluster>.<namespace>.<app>/.default"` ([docs](https://doc.nais.io/auth/entra-id/how-to/consume-obo/)).

### 3. ID-porten (Citizens)

**Use when**: Norwegian citizens authenticate with BankID/MinID.

```yaml
idporten:
  enabled: true
  sidecar:
    enabled: true
    level: Level4 # or Level3
```

The login proxy handles the login flow and forwards the user's token in the `Authorization` header. It does not validate the token for you: the app must validate every request through Texas introspection with `identity_provider: "idporten"`, or with `validateIdportenToken` from `@navikt/oasis` ([docs](https://doc.nais.io/auth/explanations/#login-proxy)). Check `acr` if you require a security level. `pid` is the fødselsnummer: never log it.

### 4. Maskinporten (External Organizations)

**Use when**: External organizations need machine-to-machine access.

```yaml
maskinporten:
  enabled: true
  scopes:
    consumes:
      - name: "nav:example/scope"
```

To expose an API to external organizations, validate the incoming token through Texas introspection with `identity_provider: "maskinporten"`. Texas checks the signature, issuer and expiry, not `scope` and not `aud`. The app must split `scope` on whitespace and check that the list contains the exact scope the endpoint requires (no substring match), and that `aud` matches if the API is audience-restricted ([docs](https://doc.nais.io/auth/maskinporten/how-to/secure/)).

## Token Validation

Validate inbound tokens through [Texas introspection](https://github.com/nais/doc/blob/main/docs/auth/partials/validate.md). Send the expected `identity_provider` and the incoming token from the app. Texas handles JWKS rotation. If you use a local validator instead (`@navikt/oasis`, `token-support`), it must support key rotation. Never write your own.

```kotlin
// One identity provider per route, hardcoded. Never take it from the request.
const val IDENTITY_PROVIDER = "entra_id" // "tokenx", "idporten" or "maskinporten" on other routes

// httpClient is created with expectSuccess = true: a Texas error (4xx, 5xx, network) throws and gives 5xx
suspend fun introspect(authorization: String?): Map<String, Any?>? {
    val token = authorization?.removePrefix("Bearer ")?.takeIf { authorization.startsWith("Bearer ") && it.isNotBlank() }
        ?: return null // missing or malformed header: 401, Texas is not called
    val result: Map<String, Any?> = httpClient.post(System.getenv("NAIS_TOKEN_INTROSPECTION_ENDPOINT")) {
        contentType(ContentType.Application.Json)
        setBody(mapOf("identity_provider" to IDENTITY_PROVIDER, "token" to token))
    }.body()
    val active = result["active"] as? Boolean ?: error("Malformed Texas introspection response")
    return if (active) result else null // active: false gives 401
}
```

- HTTP 200 can mean either valid or invalid. Require `active: true` before authorizing; `active: false` gives 401. Unavailable Texas, non-2xx responses, invalid JSON and missing or non-boolean `active` give 5xx and deny access.
- Texas checks the signature and standard claims. Your app still authorizes: see below, and `scope` for Maskinporten.
- Report only a sanitized category and the configured issuer and audience. Keep bearer tokens, claim dumps, `fnr`/`pid`, environment values and raw errors out of shell history, logs, traces and agent context. Apply the same rule to validator and HTTP client instrumentation before telemetry leaves the app. For Oasis, follow the trace suppression or filtering step in the Next.js example.

Machine tokens for outbound calls come from `NAIS_TOKEN_ENDPOINT`: `identity_provider: "entra_id"` with target `"<cluster>:<namespace>:<app>"` ([docs](https://doc.nais.io/auth/entra-id/how-to/consume-m2m/)), or `identity_provider: "maskinporten"` with target set to the scope ([docs](https://doc.nais.io/auth/maskinporten/how-to/consume/)).

## Authorization

Entra ID issues two kinds of tokens ([claims](https://doc.nais.io/auth/entra-id/reference/#claims)):

- **User token** (OBO or login): has `NAVident` and `groups`. Has no `roles`.
- **App token** (M2M): has `idtyp == "app"` and `roles`. Has no `NAVident`.

The application owner decides which kind each endpoint accepts. Authorize against the endpoint's requirements:

```kotlin
// claims = the map from introspect() above
fun isAppToken(claims: Map<String, Any?>) = claims["idtyp"] == "app"

// User endpoint: require a user token and check groups
fun authorizeUser(claims: Map<String, Any?>, requiredGroup: String): Boolean =
    !isAppToken(claims) &&
        claims["NAVident"] is String &&
        (claims["groups"] as? List<*>)?.contains(requiredGroup) == true

// M2M endpoint: require an app token and check roles when limited to some callers
fun authorizeApp(claims: Map<String, Any?>, requiredRole: String): Boolean =
    isAppToken(claims) &&
        (claims["roles"] as? List<*>)?.contains(requiredRole) == true
```

- When a user is present, use the user's token (OBO). Never fall back to an M2M token: that loses the user's access control.

## Machine-to-Machine (M2M) Validation

Entra ID only issues a token for your API to apps listed in your inbound `accessPolicy` ("Before issuing a token, Entra ID will check that the consumer is authorized to access your API application", [Nais docs](https://doc.nais.io/auth/entra-id/how-to/secure/#application-access)). Validating through Texas introspection (`active: true`) — or checking `iss`, `aud` (equal to `AZURE_APP_CLIENT_ID`), signature and expiry with a local validator — is therefore enough to know the caller is pre-authorized. Checking `azp` against `AZURE_APP_PRE_AUTHORIZED_APPS` repeats that check and is not required.

- **Detect M2M tokens with `idtyp`.** A token is machine-to-machine if and only if `idtyp == "app"` ([reference](https://doc.nais.io/auth/entra-id/reference/)).
- **Restrict endpoints with roles.** When only some pre-authorized apps may call an endpoint, grant a custom role in the inbound rule (`permissions.roles`) and check the `roles` claim on that endpoint.
- **Use `azp` for per-caller decisions.** Compare `azp` with a client ID from config when one specific app gets different behaviour (for example, trusting a header only from one caller). Compare exact client IDs, never names or prefixes.

```yaml
# .nais/nais.yaml
azure:
  application:
    enabled: true
accessPolicy:
  inbound:
    rules:
      - application: batch-job
        permissions:
          roles:
            - "vedtak:write"
```

```kotlin
// ✅ Endpoint limited to callers with the vedtak:write role (claims from introspect())
suspend fun ApplicationCall.requireRole(role: String) {
    val claims = introspect(request.headers[HttpHeaders.Authorization]) ?: throw UnauthorizedException()
    val isApp = claims["idtyp"] == "app"
    val roles = (claims["roles"] as? List<*>)?.filterIsInstance<String>().orEmpty()
    if (!isApp || role !in roles) throw ForbiddenException()
}
```

Cross-check auth code against `.nais/nais.yaml` `accessPolicy.inbound.rules`: every role or client ID the code checks must exist in the inbound rules, and an inbound rule nobody uses should be removed.

## Testing

### Kotlin with MockOAuth2Server

```kotlin
class AuthenticationTest {
    private val mockOAuth2Server = MockOAuth2Server()

    @BeforeEach fun setup() { mockOAuth2Server.start() }
    @AfterEach fun tearDown() { mockOAuth2Server.shutdown() }

    @Test
    fun `should authenticate with valid token`() {
        val token = mockOAuth2Server.issueToken(
            issuerId = "azuread",
            subject = "test-user",
            claims = mapOf("NAVident" to "Z999999", "groups" to listOf("test-group-id"))
        )

        val response = client.get("/api/protected") { bearerAuth(token.serialize()) }
        response.status shouldBe HttpStatusCode.OK
    }

    @Test
    fun `should reject invalid token`() {
        val response = client.get("/api/protected") { bearerAuth("invalid-token") }
        response.status shouldBe HttpStatusCode.Unauthorized
    }
}
```

### TypeScript with Vitest

Mock the pinned Oasis validator, the route policy, the exchange and `fetch`. Check that missing and invalid tokens give 401, denied callers give 403, and none reach OBO. Check that failed validation dependencies, exchange failures and rejected downstream service credentials give 5xx. Cover caller-specific downstream 401/403, a downstream 5xx, and a successful 204 or non-JSON body.

## Common Issues

| Problem | Solution |
|---------|----------|
| "Invalid audience" | Verify `AZURE_APP_CLIENT_ID` matches expected audience |
| "Token expired" | Implement token refresh; check system time sync |
| TokenX exchange fails | Check access policies, that target has TokenX enabled, and that `target` is `<cluster>:<namespace>:<app>` |
| Texas returns 5xx or is unreachable | Fail the request with 5xx; never accept the token |

## Gotchas

- `accessPolicy` and auth validation must match — drift means dead code or missing rules
- Texas caches exchanged tokens — don't add your own cache layer
- Entra ID M2M tokens have `idtyp == "app"` and `roles`; user tokens have `NAVident` and `groups`. Do not use `sub == oid` to tell them apart
- TokenX and Entra ID OBO both use target `<cluster>:<namespace>:<app>`; Entra ID also accepts `api://<cluster>.<namespace>.<app>/.default`

## Boundaries

### ✅ Always

- Validate every inbound token through Texas introspection and accept only `active: true` (or validate `iss`, `aud`, expiry, and signature with a local validator)
- Check `roles` (from `permissions.roles`) on endpoints that only some pre-authorized apps may call
- Reject app tokens on user endpoints and user tokens on M2M endpoints
- Check `scope` on Maskinporten tokens
- Texas handles JWKS rotation; local validators must support key rotation
- Cross-check auth code against `.nais/` accessPolicy inbound rules
- Use HTTPS only for token transmission
- Define explicit `accessPolicy` for authenticated services
- Keep token lifetimes short and refresh rather than extend
- Apply least privilege: minimal access policies and scopes
- Log authentication attempts for monitoring, failures with context
- Use environment variables from Nais (never hardcode)

### ⚠️ Ask First

- Changing access policies in production
- Modifying token validation rules
- Adding new OAuth scopes or permissions
- Changing audience claims
- Implementing custom token refresh logic

### 🚫 Never

- Hardcode client secrets or tokens
- Log full JWT tokens or credentials
- Bypass authentication requirements
- Store tokens in localStorage (use httpOnly cookies)
- Skip token validation "for testing"

## Reference

- [sikkerhet.nav.no Golden Path](https://sikkerhet.nav.no/docs/goldenpath/)
