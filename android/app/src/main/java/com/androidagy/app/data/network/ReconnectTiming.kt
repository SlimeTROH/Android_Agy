package com.androidagy.app.data.network

import java.util.concurrent.atomic.AtomicReference
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.withTimeoutOrNull

internal class ReconnectBackoff {
    private val sleeper = AtomicReference<CompletableDeferred<Unit>?>()

    suspend fun waitForRetry(millis: Long): Boolean {
        val wake = CompletableDeferred<Unit>()
        check(sleeper.compareAndSet(null, wake))
        return try {
            withTimeoutOrNull(millis) { wake.await(); true } ?: false
        } finally {
            sleeper.compareAndSet(wake, null)
        }
    }

    fun retryNow() {
        sleeper.get()?.complete(Unit)
    }
}

internal val SocketState.isReconnecting: Boolean
    get() = this == SocketState.CONNECTING || this == SocketState.RECOVERING || this == SocketState.DISCONNECTED

internal class ReconnectGrace(private val durationMillis: Long = 3_500L) {
    private var deadline: Long? = null

    fun remaining(state: SocketState, nowMillis: Long, resumed: Boolean = false): Long {
        if (!state.isReconnecting) {
            deadline = null
            return 0L
        }
        if (resumed || deadline == null) deadline = nowMillis + durationMillis
        return (checkNotNull(deadline) - nowMillis).coerceAtLeast(0L)
    }
}

internal fun hideReconnectNotice(state: SocketState, withinGrace: Boolean): Boolean =
    withinGrace && state.isReconnecting
