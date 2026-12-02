# Rapids & Rivers patterns

## Event enrichment

Read an event, add data from another source and publish a new event.

```kotlin
class UserCreatedRiver(
    rapidsConnection: RapidsConnection,
    private val permissionService: PermissionService
) : River.PacketListener {

    override fun onPacket(packet: JsonMessage, context: MessageContext) {
        val userId = packet["user_id"].asText()
        val permissions = permissionService.getPermissions(userId)

        context.publish(
            JsonMessage.newMessage(
                packet.toMap() + mapOf(
                    "@event_name" to "user_created_with_permissions",
                    "permissions" to permissions
                )
            ).toJson()
        )
    }
}
```

## Event aggregation

Keep state per key and publish an event when a threshold is reached.

```kotlin
class PaymentAggregatorRiver(
    rapidsConnection: RapidsConnection,
    private val aggregationRepository: AggregationRepository
) : River.PacketListener {

    override fun onPacket(packet: JsonMessage, context: MessageContext) {
        val eventId = packet["@id"].asText()
        val userId = packet["user_id"].asText()
        val amount = packet["amount"].asDouble()

        // Store the event id with the payment in one transaction; returns null if already counted
        val totalAmount = aggregationRepository.addPaymentOnce(eventId, userId, amount) ?: return

        if (totalAmount > 10000) {
            context.publish(
                JsonMessage.newMessage(
                    mapOf(
                        "@event_name" to "high_value_customer",
                        "user_id" to userId,
                        "total_amount" to totalAmount
                    )
                ).toJson()
            )
        }
    }
}
```

**Idempotency caveat.** After a restart the pod re-reads messages, so a plain `addPayment(userId, amount)` counts the same payment twice. Record `@id` in the same transaction as the sum. The threshold event can still be published twice if the pod stops between the database write and the publish, so consumers of `high_value_customer` must be idempotent too.
