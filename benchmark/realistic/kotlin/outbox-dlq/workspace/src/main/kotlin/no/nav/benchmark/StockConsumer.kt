package no.nav.benchmark

import java.time.Instant

sealed interface Delivery {
    data object Acknowledge : Delivery
    data object Rejected : Delivery
}

class StockConsumer(
    private val store: StockStore,
    private val now: () -> Instant = Instant::now,
) {
    fun consume(event: StockAdjusted): Delivery = store.transaction {
        if (adjust(event) == null) Delivery.Rejected else Delivery.Acknowledge
    }
}
