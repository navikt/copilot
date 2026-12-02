---
name: nav-auth
description: Oversikt over Entra ID, ID-porten og Maskinporten i Nais, tokenvalidering via Texas og M2M-sjekk av azp. Bruk tokenx-auth for TokenX.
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

# Test if JWKS endpoint is reachable
curl -s "$AZURE_OPENID_CONFIG_JWKS_URI" | jq '.keys | length'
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

**Kotlin/Ktor**: validate the token through Texas (see [Token Validation and Machine Tokens](#token-validation-and-machine-tokens)), then check `azp` and `roles`.

**TypeScript/Next.js with `@navikt/oasis`**:

```typescript
import { validateAzureToken } from "@navikt/oasis";

export async function GET(request: Request) {
  const token = getToken(request);
  if (!token) return new Response("Unauthorized", { status: 401 });

  const validation = await validateAzureToken(token);
  if (!validation.ok) return new Response("Forbidden", { status: 403 });

  const userId = validation.payload.sub;
  return Response.json({ userId });
}

function getToken(request: Request): string | null {
  const auth = request.headers.get("Authorization");
  return auth?.replace("Bearer ", "") ?? null;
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

  // TokenX target: "cluster:namespace:app-name", fixed in code
  const obo = await requestOboToken(token, "dev-gcp:team-namespace:downstream-service");
  if (!obo.ok) return new Response("Token exchange failed", { status: 403 });

  // Service-to-service calls within the cluster use HTTP (internal traffic never leaves the mesh)
  const response = await fetch("http://downstream-service/api/data", {
    headers: { Authorization: `Bearer ${obo.token}` },
  });
  return Response.json(await response.json());
}
```

> **Note**: Texas caches exchanged tokens. Entra ID OBO also goes through `NAIS_TOKEN_EXCHANGE_ENDPOINT` with `identity_provider: "entra_id"` and target `"api://dev-gcp.namespace.app-name/.default"` ([docs](https://doc.nais.io/auth/entra-id/how-to/consume-obo/)).

### 3. ID-porten (Citizens)

**Use when**: Norwegian citizens authenticate with BankID/MinID.

```yaml
idporten:
  enabled: true
  sidecar:
    enabled: true
    level: Level4 # or Level3
```

ID-porten sidecar handles authentication. Application receives validated JWT with fødselsnummer in claims.

### 4. Maskinporten (External Organizations)

**Use when**: External organizations need machine-to-machine access.

```yaml
maskinporten:
  enabled: true
  scopes:
    consumes:
      - name: "nav:example/scope"
```

## Token Validation and Machine Tokens

Validate inbound tokens through Texas instead of fetching JWKS and checking signatures yourself ([reference](https://doc.nais.io/auth/reference/#texas)):

```kotlin
// POST {"identity_provider": "entra_id", "token": token} to NAIS_TOKEN_INTROSPECTION_ENDPOINT.
// identity_provider is "tokenx", "idporten" or "entra_id" depending on who issued the token.
val result: Map<String, Any?> = httpClient.post(System.getenv("NAIS_TOKEN_INTROSPECTION_ENDPOINT")) {
    contentType(ContentType.Application.Json)
    setBody(mapOf("identity_provider" to "entra_id", "token" to token))
}.body() // expectSuccess = true: a Texas error throws and gives 5xx, never 401 or 200

if (result["active"] != true) return null // reject: expired, wrong issuer, bad signature
// The claims are in result; check azp and roles (below) before granting access.
```

- The response is always HTTP 200: `active: true` with the claims, or `active: false` with `error`.
- Texas checks the signature and standard claims. Your app still checks `azp`, `roles` or `groups`.
- Never log the token or the whole response. Log `error` and claims you need.

Machine tokens (no user) come from `NAIS_TOKEN_ENDPOINT`: `identity_provider: "entra_id"` with target `"api://<cluster>.<namespace>.<app>/.default"` ([docs](https://doc.nais.io/auth/entra-id/how-to/consume-m2m/)), or `identity_provider: "maskinporten"` with target set to the scope ([docs](https://doc.nais.io/auth/maskinporten/how-to/consume/)).

**TypeScript/Next.js with `@navikt/oasis`** (validates through Texas):

```typescript
import { validateToken, parseAzureUserToken } from "@navikt/oasis";

// Simple validation (any issuer configured in Nais)
const validation = await validateToken(token);
if (!validation.ok) {
  return new Response("Invalid token", { status: 401 });
}

// Azure-specific validation with user info parsing
const azure = await parseAzureUserToken(token);
if (!azure.ok) {
  return new Response("Invalid Azure token", { status: 401 });
}

const { name, NAVident, preferred_username } = azure;
console.log(`User: ${name} (${NAVident})`);
```

## Authorization Patterns

### Role-based access control

```kotlin
fun Route.requireRole(role: String, build: Route.() -> Unit): Route {
    val route = createChild(object : RouteSelector() {
        override fun evaluate(context: RoutingResolveContext, segmentIndex: Int) = RouteSelectorEvaluation.Constant
    })

    route.intercept(ApplicationCallPipeline.Features) {
        val principal = call.principal<JWTPrincipal>()
        val roles = principal?.payload?.getClaim("roles")?.asList(String::class.java) ?: emptyList()

        if (!roles.contains(role)) {
            call.respond(HttpStatusCode.Forbidden, "Missing required role: $role")
            finish()
        }
    }

    route.build()
    return route
}

// Usage
authenticate("azureAd") {
    requireRole("admin") {
        post("/api/admin/users") {
            // Only accessible with admin role
        }
    }
}
```

## Machine-to-Machine (M2M) Validation

When accepting Entra ID M2M tokens (`sub == oid`), always validate `azp` against `AZURE_APP_PRE_AUTHORIZED_APPS`:

```kotlin
// ✅ Correct — validate azp against pre-authorized apps
validate { credentials ->
    if (!erMaskinTilMaskin(credentials)) return@validate null

    val azpClaim = credentials.payload.getClaim("azp").asString()
    val preAuthorizedApp = preAuthorizedApps
        .firstOrNull { it.clientId == azpClaim }
        ?: return@validate null  // reject unknown callers

    JWTPrincipal(credentials.payload)
}

// ❌ Wrong — accepts ANY app in the Entra ID tenant
validate { credentials ->
    if (!erMaskinTilMaskin(credentials)) return@validate null
    JWTPrincipal(credentials.payload)  // no azp check!
}
```

Cross-check auth code against `.nais/nais.yaml` `accessPolicy.inbound.rules` — every app allowed at network level should also be validated at token level.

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
            claims = mapOf("preferred_username" to "test@nav.no", "roles" to listOf("user"))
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
      payload: { sub: "user-123", aud: "client-id" },
    });

    const response = await GET(mockRequest("valid-token"));
    expect(response.status).toBe(200);
  });

  it("should reject invalid token", async () => {
    vi.mocked(validateAzureToken).mockResolvedValue({
      ok: false,
      error: new Error("Invalid signature"),
      errorType: "token validation failed",
    });

    const response = await GET(mockRequest("invalid-token"));
    expect(response.status).toBe(403);
  });
});
```

## Common Issues

| Problem | Solution |
|---------|----------|
| "Invalid audience" | Verify `AZURE_APP_CLIENT_ID` matches expected audience |
| "Token expired" | Implement token refresh; check system time sync |
| TokenX exchange fails | Check access policies, that target has TokenX enabled, and that `target` is `cluster:namespace:app` |
| Texas returns 5xx or is unreachable | Fail the request with 5xx; never accept the token |

## Gotchas

- `accessPolicy` and auth validation must match — drift means dead code or missing rules
- Texas caches exchanged tokens — don't add your own cache layer
- Entra ID M2M tokens have `sub == oid` — detect this to apply `azp` validation
- TokenX audience format differs from Entra ID OBO (`cluster:ns:app` vs `api://.../.default`)
- Never log full JWT tokens — only log claims you need for debugging

## Boundaries

### ✅ Always

- Validate every inbound token through Texas introspection and accept only `active: true`
- Validate `azp` against pre-authorized apps for M2M tokens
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
