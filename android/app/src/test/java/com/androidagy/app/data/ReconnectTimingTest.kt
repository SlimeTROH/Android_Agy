package com.androidagy.app.data

import com.androidagy.app.data.network.ReconnectBackoff
import com.androidagy.app.data.network.ReconnectGrace
import com.androidagy.app.data.network.SocketState
import com.androidagy.app.data.network.hideReconnectNotice
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.async
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class ReconnectTimingTest {
    @Test
    fun foregroundRetryInterruptsAWaitingBackoffImmediately() = runTest {
        val backoff = ReconnectBackoff()
        val first = async { backoff.waitForRetry(30_000L) }
        runCurrent()
        advanceTimeBy(250)
        backoff.retryNow()
        runCurrent()
        assertTrue(first.isCompleted)
        assertTrue(first.await())
        val next = async { backoff.waitForRetry(1_000L) }
        runCurrent()
        assertFalse(next.isCompleted)
        advanceTimeBy(1_000)
        runCurrent()
        assertFalse(next.await())
    }

    @Test
    fun graceCoversTransientTransitionsAndNeverHidesUnauthorizedOrConnectedOffline() {
        val grace = ReconnectGrace()
        assertEquals(3_500L, grace.remaining(SocketState.DISCONNECTED, 100))
        assertEquals(2_500L, grace.remaining(SocketState.CONNECTING, 1_100))
        assertEquals(1L, grace.remaining(SocketState.RECOVERING, 3_599))
        assertTrue(hideReconnectNotice(SocketState.RECOVERING, true))
        assertEquals(0L, grace.remaining(SocketState.DISCONNECTED, 3_600))
        assertFalse(hideReconnectNotice(SocketState.DISCONNECTED, false))
        assertEquals(3_500L, grace.remaining(SocketState.CONNECTING, 60_000, resumed = true))
        assertFalse(hideReconnectNotice(SocketState.UNAUTHORIZED, true))
        assertFalse(hideReconnectNotice(SocketState.CONNECTED, true))
        assertEquals(0L, grace.remaining(SocketState.CONNECTED, 60_001))
        assertEquals(3_500L, grace.remaining(SocketState.DISCONNECTED, 61_000))
    }
}
