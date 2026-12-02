---
name: nav-auth
description: Oversikt over Entra ID, ID-porten og Maskinporten i Nais, tokenvalidering via Texas og autorisering av bruker- og M2M-tokener. Bruk tokenx-auth for TokenX.
license: MIT
compatibility: Application on Nais with authentication needs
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
# Decode JWT token payload (without verification — note: uses tr for base64url)
echo "<token>" | cut -d'.' -f2 | tr '_-' '/+' | base64 -d 2>/dev/null | jq .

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

**TypeScript/Next.js with `@navikt/oasis`**:

```typescript
import { validateAzureToken } from "@navikt/oasis";

export async function GET(request: Request) {
  const token = getBearerToken(request);
  if (!token) return new Response("Unauthorized", { status: 401 });

  // Checks signature, issuer, audience and expiry against Entra ID's JWKS
  const validation = await validateAzureToken(token);
  if (!validation.ok) return new Response("Unauthorized", { status: 401 });

  // User endpoint: reject app (M2M) tokens
  if (validation.payload.idtyp === "app") return new Response("Forbidden", { status: 403 });
  const navIdent = validation.payload.NAVident;
  if (typeof navIdent !== "string") return new Response("Forbidden", { status: 403 });

  return Response.json({ userId: navIdent });
}

function getBearerToken(request: Request): string | null {
  const match = request.headers.get("Authorization")?.match(/^Bearer (\S+)$/);
  return match?.[1] ?? null;
}
```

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

Exchange and validation go through [Texas](https://doc.nais.io/auth/reference/#texas), the Nais token sidecar. Do not sign client assertions or verify TokenX tokens yourself. The `tokenx-auth` skill owns the TokenX details: request bodies, Ktor client, inbound validation and tests. In short:

- Exchange: POST `{"identity_provider": "tokenx", "target": "<cluster>:<namespace>:<app>", "user_token": "<token>"}` to `NAIS_TOKEN_EXCHANGE_ENDPOINT`.
- Validate inbound: POST `{"identity_provider": "tokenx", "token": "<token>"}` to `NAIS_TOKEN_INTROSPECTION_ENDPOINT` and accept only `active: true`.
- `target` comes from your code or config, never from the request.
- A Texas error or outage fails the request with 5xx; never let the call through.

**TypeScript with `@navikt/oasis`** (calls Texas for you):

```typescript
import { requestOboToken, getToken } from "@navikt/oasis";

export async function GET(request: Request) {
  const token = getToken(request);
  if (!token) return new Response("Unauthorized", { status: 401 });

  // TokenX target: "<cluster>:<namespace>:<app>", fixed in code
  const obo = await requestOboToken(token, "dev-gcp:team-namespace:downstream-service");
  // Texas error or outage: 5xx, not 403
  if (!obo.ok) return new Response("Token exchange failed", { status: 502 });

  // Service-to-service calls within the cluster use HTTP (internal traffic never leaves the mesh)
  const response = await fetch("http://downstream-service/api/data", {
    headers: { Authorization: `Bearer ${obo.token}` },
  });
  return Response.json(await response.json());
}
```

> **Note**: Texas caches exchanged tokens. Entra ID OBO also goes through `NAIS_TOKEN_EXCHANGE_ENDPOINT` with `identity_provider: "entra_id"` and target `"<cluster>:<namespace>:<app>"`. The older form `"api://<cluster>.<namespace>.<app>/.default"` also works ([docs](https://doc.nais.io/auth/entra-id/how-to/consume-obo/)).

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

Validate inbound tokens through Texas ([reference](https://doc.nais.io/auth/reference/#texas)). Texas handles JWKS rotation. If you use a local validator instead (`@navikt/oasis`, `token-support`), it must support key rotation. Never write your own.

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
    return result.takeIf { it["active"] == true } // active: false gives 401
}
```

- For a valid or invalid token Texas answers 200: `active: true` with the claims, or `active: false` with `error`. 400 means a bad request and 500 a Texas failure; with `expectSuccess = true` both throw.
- Texas checks the signature and standard claims. Your app still authorizes: see below, and `scope` for Maskinporten.
- Never log the token, the whole response, or claims that identify a person (`NAVident`, `name`, `pid`). Log `error`.

Machine tokens for outbound calls come from `NAIS_TOKEN_ENDPOINT`: `identity_provider: "entra_id"` with target `"<cluster>:<namespace>:<app>"` ([docs](https://doc.nais.io/auth/entra-id/how-to/consume-m2m/)), or `identity_provider: "maskinporten"` with target set to the scope ([docs](https://doc.nais.io/auth/maskinporten/how-to/consume/)).

**TypeScript/Next.js with `@navikt/oasis`**: oasis validates locally against the provider's JWKS, not through Texas. Validate first, then read claims. `parseAzureUserToken` only decodes the token and must never be the only check.

```typescript
import { validateAzureToken, parseAzureUserToken } from "@navikt/oasis";

const validation = await validateAzureToken(token);
if (!validation.ok) return new Response("Unauthorized", { status: 401 });

// Safe to parse only after validation succeeded
const user = parseAzureUserToken(token);
if (!user.ok) return new Response("Forbidden", { status: 403 }); // not a user token
```

## Authorization

Entra ID issues two kinds of tokens ([claims](https://doc.nais.io/auth/entra-id/reference/#claims)):

- **User token** (OBO or login): has `NAVident` and `groups`. Has no `roles`.
- **App token** (M2M): has `idtyp == "app"` and `roles`. Has no `NAVident`.

Decide per endpoint which kind it accepts, and reject the other:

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

```typescript
import { vi, describe, it, expect } from "vitest";
import { validateAzureToken } from "@navikt/oasis";

vi.mock("@navikt/oasis", () => ({
  validateAzureToken: vi.fn(),
  requestOboToken: vi.fn(),
  getToken: vi.fn(),
}));

describe("auth middleware", () => {
  it("should accept valid Azure token", async () => {
    vi.mocked(validateAzureToken).mockResolvedValue({
      ok: true,
      payload: { sub: "user-123", aud: "client-id", NAVident: "Z999999" },
    });

    const response = await GET(mockRequest("valid-token"));
    expect(response.status).toBe(200);
  });

  it("should reject invalid token", async () => {
    vi.mocked(validateAzureToken).mockResolvedValue({
      ok: false,
      error: new Error("Invalid signature"),
      errorType: "unknown",
    });

    const response = await GET(mockRequest("invalid-token"));
    expect(response.status).toBe(401);
  });
});
```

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
- Never log tokens or claims that identify a person (`NAVident`, `name`, `pid`); log only non-personal claims such as `azp` or `error`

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
