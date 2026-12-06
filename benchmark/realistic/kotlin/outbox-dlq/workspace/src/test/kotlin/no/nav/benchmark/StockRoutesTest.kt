package no.nav.benchmark

import io.ktor.client.request.get
import io.ktor.client.request.post
import io.ktor.client.statement.bodyAsText
import io.ktor.http.HttpStatusCode
import io.ktor.server.testing.testApplication
import kotlin.test.Test
import kotlin.test.assertEquals

class StockRoutesTest {
    @Test
    fun adjustmentChangesStock() = testApplication {
        application { stockModule() }
        assertEquals(HttpStatusCode.NoContent, client.post("/events/receipt-1?sku=paper&delta=4").status)
        assertEquals("paper:14", client.get("/stock/paper").bodyAsText())
    }

    @Test
    fun invalidQuantityIsBadRequest() = testApplication {
        application { stockModule() }
        assertEquals(HttpStatusCode.BadRequest, client.post("/events/receipt-1?sku=paper&delta=0").status)
        assertEquals("paper:10", client.get("/stock/paper").bodyAsText())
    }
}
