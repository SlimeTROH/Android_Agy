package com.androidagy.app.data.network

import com.androidagy.app.data.protocol.Envelope
import com.androidagy.app.data.protocol.ReplayResponse
import com.androidagy.app.data.protocol.Wire

sealed interface SocketUpdate {
    data class Message(val envelope: Envelope) : SocketUpdate
    data class Gap(val sessionId: String) : SocketUpdate
}

/** Applied sequence numbers are sparse and scoped to each session on this host. */
internal class ReplayCursor(private val hostId: String, private val crypto: E2EECrypto? = null) {
    private val cursors = mutableMapOf<String, Long>()
    private val realSessions = mutableMapOf<String, String>()

    @Synchronized
    fun track(sessionId: String) {
        if (sessionId.isEmpty()) return
        val bucket = crypto?.sessionBucket(sessionId) ?: sessionId
        realSessions[bucket] = sessionId
        cursors.putIfAbsent(bucket, 0L)
    }

    @Synchronized
    fun snapshot(): Map<String, Long> = cursors.toMap()

    @Synchronized
    fun highest(sessionId: String): Long = cursors[sessionId] ?: 0L

    @Synchronized
    private fun advance(bucket: String, realId: String, seq: Long) {
        realSessions[bucket] = realId
        cursors[bucket] = maxOf(seq, highest(bucket))
    }

    @Synchronized
    private fun realId(bucket: String): String? = realSessions[bucket]

    @Synchronized
    private fun reset(sessionId: String) {
        cursors[sessionId] = 0L
    }

    suspend fun live(frame: Envelope, apply: suspend (SocketUpdate) -> Unit) {
        if (frame.hostId != hostId || frame.v != Wire.VERSION || frame.type != Wire.EVENT) return
        if (frame.method == Wire.HOST_STATUS && frame.sessionId == null && frame.seq == 0L && frame.error == null) {
            apply(SocketUpdate.Message(frame))
            return
        }
        val plain = if (crypto != null) {
            val inner = crypto.openFrame(frame)
            require(inner.method == Wire.TIMELINE_EVENT || inner.method == Wire.SESSION_STATUS) { "无效的加密事件" }
            frame.copy(method = inner.method, sessionId = inner.sessionId, data = inner.data)
        } else {
            if (frame.method == Wire.ENCRYPTED_FRAME) throw java.io.IOException(E2EECrypto.PAIR_AGAIN)
            frame
        }
        val bucket = frame.sessionId
        val id = plain.sessionId
        if (bucket != null && id != null && frame.seq > highest(bucket)) {
            apply(SocketUpdate.Message(plain))
            advance(bucket, id, frame.seq)
        }
    }

    suspend fun catchUp(sessionId: String, response: ReplayResponse, apply: suspend (SocketUpdate) -> Unit) {
        if (response.gap && response.latestSeq < highest(sessionId)) reset(sessionId)
        for (frame in response.events.filter { it.sessionId == sessionId && it.seq > 0 }.sortedBy(Envelope::seq)) {
            live(frame, apply)
        }
        val id = realId(sessionId) ?: sessionId.takeIf { crypto == null } ?: return
        if (response.gap) apply(SocketUpdate.Gap(id))
        advance(sessionId, id, response.latestSeq)
    }
}
