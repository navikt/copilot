package no.nav.benchmark

import io.ktor.client.request.get
import io.ktor.client.request.post
import io.ktor.client.statement.bodyAsText
import io.ktor.http.HttpStatusCode
import io.ktor.server.testing.testApplication
import kotlin.test.Test
import kotlin.test.assertEquals

class StockRegressionTest {
    @Test
    fun stockLookupAndOrdinaryAdjustments() = testApplication {
        application { stockModule() }
        assertEquals("paper:10", client.get("/stock/paper").bodyAsText())
        assertEquals(HttpStatusCode.NoContent, client.post("/events/shipment-1?sku=paper&delta=-4").status)
        assertEquals("paper:6", client.get("/stock/paper").bodyAsText())
        assertEquals("pens:20", client.get("/stock/pens").bodyAsText())
        assertEquals(HttpStatusCode.NotFound, client.get("/stock/unknown").status)
        assertEquals(HttpStatusCode.BadRequest, client.get("/stock/bad_sku").status)
    }

    @Test
    fun invalidEnvelopesLeaveStockUntouched() = testApplication {
        val store = StockStore()
        application { stockModule(store) }
        for (request in listOf(
            "bad_id?sku=paper&delta=1",
            "evt?delta=1",
            "evt?sku=bad_sku&delta=1",
            "evt?sku=paper&delta=0",
            "evt?sku=paper&delta=2147483648",
        )) {
            assertEquals(HttpStatusCode.BadRequest, client.post("/events/$request").status)
        }
        assertEquals(10, store.quantity("paper"))
        assertEquals(emptyList(), store.outboxRows())
        assertEquals(emptyList(), store.deadLetterRows())
    }
}
