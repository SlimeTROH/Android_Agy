package com.androidagy.app.data.network

import com.androidagy.app.data.protocol.Envelope
import com.androidagy.app.data.protocol.ReplayResponse
import com.androidagy.app.data.protocol.Wire

sealed interface SocketUpdate {
    data class Message(val envelope: Envelope) : SocketUpdate
    data class Gap(val sessionId: String) : SocketUpdate
}

/** Applied sequence numbers are sparse and scoped to each session on this host. */
internal class ReplayCursor(private val hostId: String) {
    private val cursors = mutableMapOf<String, Long>()

    @Synchronized
    fun track(sessionId: String) {
        cursors.putIfAbsent(sessionId, 0L)
    }

    @Synchronized
    fun snapshot(): Map<String, Long> = cursors.toMap()

    @Synchronized
    fun highest(sessionId: String): Long = cursors[sessionId] ?: 0L

    @Synchronized
    private fun advance(sessionId: String, seq: Long) {
        cursors[sessionId] = maxOf(seq, highest(sessionId))
    }

    @Synchronized
    private fun reset(sessionId: String) {
        cursors[sessionId] = 0L
    }

    suspend fun live(frame: Envelope, apply: suspend (SocketUpdate) -> Unit) {
        if (frame.hostId != hostId || frame.v != Wire.VERSION || frame.type != Wire.EVENT) return
        val sessionId = frame.sessionId
        if (sessionId != null && frame.seq > 0) {
            if (frame.seq <= highest(sessionId)) return
            apply(SocketUpdate.Message(frame))
            advance(sessionId, frame.seq)
        } else if (frame.method == Wire.HOST_STATUS) {
            apply(SocketUpdate.Message(frame))
        }
    }

    suspend fun catchUp(sessionId: String, response: ReplayResponse, apply: suspend (SocketUpdate) -> Unit) {
        if (response.gap && response.latestSeq < highest(sessionId)) reset(sessionId)
        for (frame in response.events.filter { it.sessionId == sessionId && it.seq > 0 }.sortedBy(Envelope::seq)) {
            live(frame, apply)
        }
        if (response.gap) apply(SocketUpdate.Gap(sessionId))
        advance(sessionId, response.latestSeq)
    }
}
