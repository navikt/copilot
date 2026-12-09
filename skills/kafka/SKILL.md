---
name: kafka
description: 'Rapids & Rivers, hendelsesdrevet arkitektur (event-driven), Kafka-mønstre og skjemadesign for Nav-applikasjoner. Bruk når du skal produsere eller konsumere Kafka-meldinger, lage en river eller designe hendelser og topics.'
license: MIT
compatibility: Kotlin/JVM application with Kafka on Nais
metadata:
  domain: backend
  tags: kafka rapids-rivers events event-driven nais
---

# Kafka & Rapids & Rivers Skill

Patterns, templates, and procedures for building event-driven systems with Kafka on Nais. Covers Rapids & Rivers framework, event schema design, and consumer/producer patterns.

## When to Use

- Setting up Kafka in a Nais application
- Implementing a Rapids & Rivers consumer (River)
- Designing event schemas
- Testing event-driven code with TestRapid
- Troubleshooting Kafka connectivity or consumer lag

## Commands

```bash
# Nav images are minimal (Chainguard/distroless) and usually have no shell, env or ls,
# so read from the pod spec and the secret instead of exec'ing into the container.

# Find the Kafka secret the pod uses (env comes from it via envFrom)
kubectl get pod <pod> -n <namespace> \
  -o jsonpath='{range .spec.containers[*].envFrom[*]}{.secretRef.name}{"\n"}{end}'

# List the secret's key names only, never values
kubectl get secret <secret> -n <namespace> \
  -o go-template='{{range $k, $v := .data}}{{$k}}{{"\n"}}{{end}}' | grep '^KAFKA'

# Verify Kafka credentials are mounted (see Volumes and Mounts)
kubectl describe pod <pod> -n <namespace> | grep -i -A2 kafka

# View pod logs for Kafka events
kubectl logs -n <namespace> <pod> --tail=50 | grep -i "event\|kafka\|river"
```

`kafka-console-consumer` and `kafka-topics` are not in the pod. Install the Kafka CLI tools locally to use them.

## Setting Up Kafka

### Nais Manifest

```yaml
apiVersion: nais.io/v1alpha1
kind: Application
metadata:
  name: my-app
spec:
  kafka:
    pool: nav-dev # or nav-prod
```

This automatically:

- Creates Kafka credentials
- Mounts credentials in `/var/run/secrets/nais.io/kafka/`
- Provides environment variables

### Configuration

```kotlin
// Environment variables automatically set by Nais
val kafkaConfig = mapOf(
    "KAFKA_BROKERS" to System.getenv("KAFKA_BROKERS"),
    "KAFKA_TRUSTSTORE_PATH" to System.getenv("KAFKA_TRUSTSTORE_PATH"),
    "KAFKA_CREDSTORE_PASSWORD" to System.getenv("KAFKA_CREDSTORE_PASSWORD"),
    "KAFKA_KEYSTORE_PATH" to System.getenv("KAFKA_KEYSTORE_PATH"),
    "KAFKA_CONSUMER_GROUP_ID" to "my-app-v1",
    "KAFKA_RAPID_TOPIC" to "teamname.rapid-v1"
)
```

## Rapids & Rivers

### Core Concepts

- **Rapid**: The Kafka topic where all events flow
- **River**: A consumer that listens to specific event types
- **Need**: A request for data/action
- **Demand**: Required fields in an event
- **Require**: Required values in an event
- **Reject**: Conditions that exclude an event
- **Interested In**: Optional fields to capture

### Application Setup

```kotlin
import no.nav.helse.rapids_rivers.RapidApplication
import no.nav.helse.rapids_rivers.RapidsConnection

fun main() {
    val env = System.getenv()

    RapidApplication.create(env).apply {
        UserCreatedRiver(this, userRepository)
        PaymentProcessedRiver(this, paymentService)
    }.start()
}
```

### Creating a River

```kotlin
import no.nav.helse.rapids_rivers.*

class UserCreatedRiver(
    rapidsConnection: RapidsConnection,
    private val userRepository: UserRepository
) : River.PacketListener {

    init {
        River(rapidsConnection).apply {
            precondition { it.requireValue("@event_name", "user_created") }
            validate { it.requireKey("user_id", "email", "name") }
            validate { it.require("@created_at", JsonNode::asLocalDateTime) }
            validate { it.interestedIn("phone_number") }
        }.register(this)
    }

    override fun onPacket(packet: JsonMessage, context: MessageContext) {
        val userId = packet["user_id"].asText()
        val email = packet["email"].asText()
        val name = packet["name"].asText()
        val createdAt = packet["@created_at"].asLocalDateTime()

        userRepository.save(User(id = userId, email = email, name = name, createdAt = createdAt))
    }

    override fun onError(problems: MessageProblems, context: MessageContext) {
        logger.error("Failed to validate message: ${problems.toExtendedReport()}")
    }

    companion object {
        private val logger = KotlinLogging.logger {}
    }
}
```

### Validation Options

```kotlin
// Preconditions — "does this message concern me at all?"
// Failures → onPreconditionError() (silent, not logged — high volume)
precondition { packet ->
    packet.requireValue("@event_name", "payment_processed")
    packet.forbid("@cancelled")
    packet.forbidValue("status", "cancelled")
}

// Validations — "is the message I care about well-formed?"
// Failures → onError() (logged — indicates contract violation)
validate { packet ->
    packet.requireKey("transaction_id", "amount")
    packet.require("amount", JsonNode::asDouble)
    packet.require("processed_at", JsonNode::asLocalDateTime)
    packet.requireKey("user_id", "first_name", "last_name") // every key must exist
    packet.requireAny("channel", listOf("web", "app")) // value must be one of these
    packet.requireAll("roles", listOf("reader", "writer")) // array must contain every value
    packet.interestedIn("metadata", "correlation_id")
}
```

## Publishing Events

```kotlin
fun publishUserCreatedEvent(user: User, context: MessageContext) {
    val event = JsonMessage.newMessage(
        mapOf(
            "@event_name" to "user_created",
            "@id" to UUID.randomUUID().toString(),
            "@created_at" to LocalDateTime.now(),
            "@produced_by" to "my-service",
            "user_id" to user.id,
            "email" to user.email,
            "name" to user.name
        )
    )
    context.publish(event.toJson())
}
```

### Sending a Need

A Need asks other services on the rapid to answer with data. A service that can solve the need adds the answer and publishes the message again. `newNeed` sets `@event_name` to `behov` and the needs to `@behov`, so do not put `@event_name` in the map.

```kotlin
context.publish(
    JsonMessage.newNeed(
        listOf("user_permissions"),
        mapOf(
            "user_id" to userId
        )
    ).toJson()
)
```

### Event Metadata

Always include standard metadata:

```kotlin
"@event_name" to "payment_processed",  // Event type
"@id" to UUID.randomUUID().toString(), // Unique event ID
"@created_at" to LocalDateTime.now(),  // When event was created
"@produced_by" to "payment-service",   // Service that created it
"@correlation_id" to correlationId     // Request correlation ID (optional)
```

## Event Schema Design

```kotlin
// ✅ Good - past tense, specific, immutable facts
"user_created", "payment_processed", "application_approved"

// ❌ Bad - imperative, vague
"create_user", "process", "handle_application"
```

### Event Versioning

```kotlin
// Option 1: Version in event name
"@event_name" to "user_created_v2"

// Option 2: Version field
"@event_name" to "user_created",
"@version" to 2

// Accept both versions while consumers migrate
precondition { packet ->
    packet.requireAny("@event_name", listOf("user_created", "user_created_v2"))
}
```

## Testing with TestRapid

```kotlin
import no.nav.helse.rapids_rivers.testsupport.TestRapid

class UserCreatedRiverTest {
    private lateinit var testRapid: TestRapid
    private lateinit var userRepository: UserRepository

    @BeforeEach
    fun setup() {
        testRapid = TestRapid()
        userRepository = InMemoryUserRepository()
        UserCreatedRiver(testRapid, userRepository)
    }

    @Test
    fun `processes user_created event`() {
        testRapid.sendTestMessage("""
            {
                "@event_name": "user_created",
                "@id": "550e8400-e29b-41d4-a716-446655440000",
                "@created_at": "2024-01-15T10:30:00",
                "user_id": "12345",
                "email": "user@nav.no",
                "name": "Test User"
            }
        """)

        val user = userRepository.findById("12345")
        assertEquals("user@nav.no", user.email)
    }

    @Test
    fun `ignores events without user_id`() {
        testRapid.sendTestMessage("""{"@event_name": "user_created", "email": "user@nav.no"}""")

        assertEquals(0, userRepository.count())
    }

    @Test
    fun `publishes need for user permissions`() {
        testRapid.sendTestMessage(/* valid user_created event as above */)

        val published = testRapid.inspektør.message(0)
        assertEquals("behov", published["@event_name"].asText())
        assertEquals("user_permissions", published["@behov"][0].asText())
        assertEquals("12345", published["user_id"].asText())
    }

    @Test
    fun `rethrows when the database fails`() {
        UserCreatedRiver(testRapid, FailingUserRepository())

        assertThrows<Exception> {
            testRapid.sendTestMessage(/* valid user_created event as above */)
        }
    }
}
```

## Error Handling

### Retries and DLQ

```kotlin
override fun onPacket(packet: JsonMessage, context: MessageContext) {
    try {
        processEvent(packet)
    } catch (e: TemporaryException) {
        throw e // Pod restarts and re-reads the message
    } catch (e: PermanentException) {
        logger.error("Permanent error processing event", e)
        dlqProducer.send(eventName = "user_created", originalMessage = packet.toJson(), error = e.message)
    }
}
```

Rapids & Rivers has no in-process retry. `River` catches only `MessageProblems.MessageException` (parse and validation errors); any other exception from `onPacket` propagates. `KafkaRapid` commits offsets up to the last successful record, rethrows, closes the consumer and stops the rapid. The pod restarts and re-reads the failed message.

- Temporary errors: rethrow. The pod restarts and re-reads, so handlers must be idempotent.
- Permanent errors: do not rethrow. Send to a DLQ, or log and skip. A message that always fails crash-loops the pod.

### Idempotency

```kotlin
override fun onPacket(packet: JsonMessage, context: MessageContext) {
    val eventId = packet["@id"].asText()
    if (eventRepository.exists(eventId)) {
        logger.info("Event $eventId already processed, skipping")
        return
    }
    processEvent(packet)
    eventRepository.markProcessed(eventId)
}
```

## Monitoring

```kotlin
private val eventsProcessed = meterRegistry.counter("events_processed_total", "event_name", "user_created")
private val processingDuration = meterRegistry.timer("event_processing_duration_seconds", "event_name", "user_created")

override fun onPacket(packet: JsonMessage, context: MessageContext) {
    processingDuration.record {
        processEvent(packet)
        eventsProcessed.increment()
    }
}
```

## Common Patterns

Enrichment (add data and publish a new event) and aggregation (publish when a threshold is reached): see [references/patterns.md](references/patterns.md).

## Gotchas

- Changing `KAFKA_CONSUMER_GROUP_ID` causes reprocessing of all messages
- `precondition` failures are silent (high volume) — use for event type filtering
- `validate` failures call `onError()` — use for schema validation
- Always include `@id` for idempotency
- Don't publish PII in event payloads without encryption
- Test with `TestRapid` — never mock Kafka directly

## Boundaries

### ✅ Always

- Use past tense for event names (`user_created`, not `create_user`)
- Include standard metadata (`@event_name`, `@id`, `@created_at`)
- Implement idempotency (check `@id` before processing)
- Write TestRapid tests for all Rivers
- Use `precondition` for event type filtering
- Log with `event_id` for traceability

### ⚠️ Ask First

- Creating new Kafka topics
- Changing consumer group IDs
- Publishing high-volume events (> 1000/sec)
- Modifying event schemas (breaking changes)
- Adding new fields to existing events

### 🚫 Never

- Use imperative event names
- Skip the `@id` field
- Change consumer group without migration plan
- Publish PII in event payloads without encryption
- Ignore `onError` handler in Rivers

## See Also

- `nais`: Kafka pool configuration in the Nais manifest
- `observability-setup`: consumer lag monitoring and event metrics
