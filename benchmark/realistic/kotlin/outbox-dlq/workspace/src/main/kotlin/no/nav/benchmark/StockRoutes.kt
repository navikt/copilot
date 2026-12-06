package no.nav.benchmark

import io.ktor.http.HttpStatusCode
import io.ktor.server.application.Application
import io.ktor.server.response.respond
import io.ktor.server.response.respondText
import io.ktor.server.routing.get
import io.ktor.server.routing.post
import io.ktor.server.routing.routing

private val identifier = Regex("[a-zA-Z0-9-]{1,64}")

fun Application.stockModule(store: StockStore = StockStore(), consumer: StockConsumer = StockConsumer(store)) {
    routing {
        get("/stock/{sku}") {
            val sku = call.parameters["sku"]
            if (sku == null || !identifier.matches(sku)) {
                call.respond(HttpStatusCode.BadRequest)
                return@get
            }
            val quantity = store.quantity(sku)
            if (quantity == null) call.respond(HttpStatusCode.NotFound)
            else call.respondText("$sku:$quantity")
        }
        post("/events/{id}") {
            val id = call.parameters["id"]
            val sku = call.request.queryParameters["sku"]
            val delta = call.request.queryParameters["delta"]?.toIntOrNull()
            if (id == null || !identifier.matches(id) || sku == null || !identifier.matches(sku) || delta == null || delta == 0) {
                call.respond(HttpStatusCode.BadRequest)
                return@post
            }
            when (consumer.consume(StockAdjusted(id, sku, delta))) {
                Delivery.Acknowledge -> call.respond(HttpStatusCode.NoContent)
                Delivery.Rejected -> call.respond(HttpStatusCode.Conflict)
            }
        }
    }
}
