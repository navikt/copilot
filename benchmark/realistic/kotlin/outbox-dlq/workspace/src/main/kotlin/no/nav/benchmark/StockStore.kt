package no.nav.benchmark

data class StockAdjusted(val id: String, val sku: String, val delta: Int)
data class OutboxRow(val eventId: String, val sku: String, val quantity: Int)
data class DeadLetter(val event: StockAdjusted, val attempts: Int, val reason: String)

class OutboxUnavailable : RuntimeException("Outbox storage unavailable")

class StockStore(private val beforeAppend: (OutboxRow) -> Unit = {}) {
    private var stock = mutableMapOf("paper" to 10, "pens" to 20)
    private var outbox = mutableListOf<OutboxRow>()
    private var deadLetters = mutableMapOf<String, DeadLetter>()

    // Work on copies so an exception discards all staged writes.
    @Synchronized
    fun <T> transaction(block: Transaction.() -> T): T {
        val tx = Transaction(stock.toMutableMap(), outbox.toMutableList(), deadLetters.toMutableMap())
        val result = tx.block()
        stock = tx.stock
        outbox = tx.outbox
        deadLetters = tx.deadLetters
        return result
    }

    inner class Transaction internal constructor(
        internal val stock: MutableMap<String, Int>,
        internal val outbox: MutableList<OutboxRow>,
        internal val deadLetters: MutableMap<String, DeadLetter>,
    ) {
        fun adjust(event: StockAdjusted): Int? {
            val current = stock[event.sku] ?: return null
            val updated = current.toLong() + event.delta
            if (updated !in 0L..Int.MAX_VALUE.toLong()) return null
            return updated.toInt().also { stock[event.sku] = it }
        }

        fun append(row: OutboxRow) {
            beforeAppend(row)
            outbox.add(row)
        }

        fun deadLetter(letter: DeadLetter) {
            deadLetters.putIfAbsent(letter.event.id, letter)
        }
    }

    @Synchronized
    fun quantity(sku: String): Int? = stock[sku]

    @Synchronized
    fun outboxRows(): List<OutboxRow> = outbox.toList()

    @Synchronized
    fun drainOutbox(): List<OutboxRow> = outbox.toList().also { outbox.clear() }

    @Synchronized
    fun deadLetterRows(): List<DeadLetter> = deadLetters.values.toList()
}
