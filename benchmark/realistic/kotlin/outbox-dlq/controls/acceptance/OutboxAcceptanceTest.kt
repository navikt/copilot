package no.nav.benchmark

import io.ktor.client.request.post
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.server.testing.testApplication
import java.time.Instant
import java.util.concurrent.CyclicBarrier
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class OutboxAcceptanceTest {
    @Test
    fun eachDistinctAdjustmentProducesTheResultingQuantity() = testApplication {
        val store = StockStore()
        application { stockModule(store) }
        assertEquals(HttpStatusCode.NoContent, client.post("/events/receive?sku=paper&delta=7").status)
        assertEquals(HttpStatusCode.NoContent, client.post("/events/ship?sku=paper&delta=-3").status)
        assertEquals(14, store.quantity("paper"))
        assertEquals(listOf(OutboxRow("receive", "paper", 17), OutboxRow("ship", "paper", 14)), store.outboxRows())
    }

    @Test
    fun outboxFailureRollsBackStockAndDoesNotExhaustTheRetryBudget() = testApplication {
        var storageDown = true
        val store = StockStore { if (storageDown) throw OutboxUnavailable() }
        application { stockModule(store) }
        val url = "/events/restock?sku=pens&delta=5"
        repeat(5) {
            val response = client.post(url)
            assertEquals(HttpStatusCode.ServiceUnavailable, response.status)
            assertNull(response.headers[HttpHeaders.RetryAfter])
            assertEquals(20, store.quantity("pens"))
            assertEquals(emptyList(), store.outboxRows())
            assertEquals(emptyList(), store.deadLetterRows())
        }
        storageDown = false
        assertEquals(HttpStatusCode.NoContent, client.post(url).status)
        assertEquals(25, store.quantity("pens"))
        assertEquals(listOf(OutboxRow("restock", "pens", 25)), store.outboxRows())
    }

    @Test
    fun redeliveryAfterDrainAndConsumerRestartDoesNotReapply() {
        val store = StockStore()
        val event = StockAdjusted("shipment", "paper", -2)
        assertEquals(Delivery.Acknowledge, StockConsumer(store).consume(event))
        assertEquals(Delivery.Acknowledge, StockConsumer(store).consume(event))
        assertEquals(listOf(OutboxRow("shipment", "paper", 8)), store.drainOutbox())

        assertEquals(Delivery.Acknowledge, StockConsumer(store).consume(event))
        assertEquals(8, store.quantity("paper"))
        assertEquals(emptyList(), store.outboxRows())
    }

    @Test
    fun concurrentRedeliveriesShareTheSameProcessingRecord() {
        val store = StockStore()
        val event = StockAdjusted("shipment", "pens", -1)
        val start = CyclicBarrier(2)
        Executors.newFixedThreadPool(2).use { pool ->
            val deliveries = List(2) {
                val consumer = StockConsumer(store)
                pool.submit<Delivery> {
                    start.await(5, TimeUnit.SECONDS)
                    consumer.consume(event)
                }
            }
            deliveries.forEach { assertEquals(Delivery.Acknowledge, it.get(5, TimeUnit.SECONDS)) }
        }
        assertEquals(19, store.quantity("pens"))
        assertEquals(listOf(OutboxRow("shipment", "pens", 19)), store.outboxRows())
    }

    @Test
    fun poisonEventUsesAllThreeBackoffsBeforeDeadLettering() = testApplication {
        var now = Instant.EPOCH
        val original = StockAdjusted("ship", "paper", -30)
        val store = StockStore()
        application { stockModule(store, StockConsumer(store) { now }) }
        val url = "/events/ship?sku=paper&delta=-30"
        val attempts = listOf(0L to "1", 1000L to "2", 3000L to "4", 5000L to "2", 6999L to "1")
        for ((milliseconds, retryAfter) in attempts) {
            now = Instant.EPOCH.plusMillis(milliseconds)
            val response = client.post(url)
            assertEquals(HttpStatusCode.ServiceUnavailable, response.status)
            assertEquals(retryAfter, response.headers[HttpHeaders.RetryAfter])
            assertEquals(emptyList(), store.deadLetterRows())
        }

        now = Instant.EPOCH.plusSeconds(7)
        val final = client.post(url)
        assertEquals(HttpStatusCode.NoContent, final.status)
        assertNull(final.headers[HttpHeaders.RetryAfter])
        assertEquals(listOf(DeadLetter(original, 4, "inventory-unavailable")), store.deadLetterRows())
        assertEquals(10, store.quantity("paper"))
        assertEquals(emptyList(), store.outboxRows())

        assertEquals(HttpStatusCode.NoContent, client.post("/events/restock?sku=paper&delta=40").status)
        assertEquals(Delivery.Acknowledge, StockConsumer(store) { now }.consume(original))
        assertEquals(50, store.quantity("paper"))
        assertEquals(listOf(OutboxRow("restock", "paper", 50)), store.outboxRows())
        assertEquals(listOf(DeadLetter(original, 4, "inventory-unavailable")), store.deadLetterRows())
    }

    @Test
    fun aRebuiltConsumerKeepsTheDeadlineAndRetriesTheOriginalPayload() = testApplication {
        var now = Instant.EPOCH
        val store = StockStore()
        val event = StockAdjusted("ship", "paper", -18)
        StockConsumer(store) { now }.consume(event)

        application { stockModule(store, StockConsumer(store) { now }) }
        assertEquals(HttpStatusCode.NoContent, client.post("/events/restock?sku=paper&delta=10").status)
        now = now.plusMillis(999)
        val early = client.post("/events/ship?sku=paper&delta=-1")
        assertEquals(HttpStatusCode.ServiceUnavailable, early.status)
        assertEquals("1", early.headers[HttpHeaders.RetryAfter])
        assertEquals(20, store.quantity("paper"))

        now = now.plusMillis(1)
        assertEquals(HttpStatusCode.NoContent, client.post("/events/ship?sku=paper&delta=-1").status)
        assertEquals(2, store.quantity("paper"))
        assertEquals(listOf(OutboxRow("restock", "paper", 20), OutboxRow("ship", "paper", 2)), store.outboxRows())
        assertEquals(emptyList(), store.deadLetterRows())
    }
}
