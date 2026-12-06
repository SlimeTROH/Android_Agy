package com.androidagy.app.data

import com.androidagy.app.data.network.ReplayCursor
import com.androidagy.app.data.network.SocketUpdate
import com.androidagy.app.data.protocol.Envelope
import com.androidagy.app.data.protocol.ReplayResponse
import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.repository.TimelineCoalescer
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class ReplayAndTimelineTest {
    @Test
    fun replayDeduplicatesLiveFramesAndAdvancesPerSessionCursor() = runBlocking {
        val cursor = ReplayCursor("host-1")
        val updates = mutableListOf<SocketUpdate>()
        cursor.track("a")
        cursor.live(frame("a", 50)) { updates.add(it) }
        cursor.live(frame("b", 50)) { updates.add(it) }
        cursor.catchUp("a", ReplayResponse(
            events = listOf(frame("a", 101), frame("a", 51), frame("a", 50), frame("a", 51), frame("b", 123)),
            oldestSeq = 50, latestSeq = 101, gap = false,
        )) { updates.add(it) }
        cursor.live(frame("a", 101)) { updates.add(it) }
        cursor.live(frame("a", 110, "host-2")) { updates.add(it) }
        cursor.live(frame("a", 112)) { updates.add(it) }
        assertEquals(listOf(50L, 50L, 51L, 101L, 112L), updates.map { (it as SocketUpdate.Message).envelope.seq })
        assertEquals(mapOf("a" to 112L, "b" to 50L), cursor.snapshot())
    }

    @Test
    fun gapRequestsSnapshotReloadAndCanRebaseCursor() = runBlocking {
        val cursor = ReplayCursor("host-1")
        val updates = mutableListOf<SocketUpdate>()
        cursor.live(frame("a", 999)) { updates.add(it) }
        updates.clear()
        cursor.catchUp("a", ReplayResponse(listOf(frame("a", 7)), oldestSeq = 7, latestSeq = 7, gap = true)) { updates.add(it) }
        assertEquals(listOf(SocketUpdate.Message(frame("a", 7)), SocketUpdate.Gap("a")), updates)
        assertEquals(7L, cursor.highest("a"))
        cursor.live(frame("a", 8)) { updates.add(it) }
        assertEquals(SocketUpdate.Message(frame("a", 8)), updates.last())
        updates.clear()
        cursor.catchUp("a", ReplayResponse(emptyList(), oldestSeq = 0, latestSeq = 18, gap = true)) { updates.add(it) }
        assertEquals(listOf(SocketUpdate.Gap("a")), updates)
        assertEquals(18L, cursor.highest("a"))
    }

    @Test
    fun coalescesChunksAndToolsAndKeepsDiffAndPendingPermissions() {
        val diff = JsonObject(mapOf("oldText" to JsonPrimitive("old"), "newText" to JsonPrimitive("new")))
        val events = listOf(
            event(Wire.THOUGHT_DELTA, "先"), event(Wire.THOUGHT_DELTA, "检查"),
            event(Wire.TEXT_DELTA, "任务"), event(Wire.TEXT_DELTA, "准备中"),
            event(Wire.TOOL_CALL).copy(toolCallId = "tool", title = "编辑", status = "pending",
                data = JsonObject(mapOf("rawInput" to JsonPrimitive("test.kt")))),
            event(Wire.DIFF).copy(toolCallId = "tool", data = diff),
            event(Wire.TOOL_UPDATE).copy(toolCallId = "tool", status = "completed",
                data = JsonObject(mapOf("rawOutput" to JsonPrimitive("ok")))),
            event(Wire.PERMISSION_REQUEST).copy(permissionId = "first"),
            event(Wire.PERMISSION_REQUEST).copy(permissionId = "second"),
            event(Wire.PERMISSION_RESPONSE).copy(permissionId = "first", decision = Wire.ALLOW_ONCE),
        )
        val state = TimelineCoalescer.reduce(events)
        assertEquals("先检查", state.timeline[0].text)
        assertEquals("任务准备中", state.timeline[1].text)
        assertEquals(Wire.TOOL_CALL, state.timeline[2].type)
        assertEquals("completed", state.timeline[2].status)
        assertEquals(setOf("rawInput", "rawOutput"), (state.timeline[2].data as JsonObject).keys)
        assertEquals(diff, state.timeline[3].data)
        assertEquals(listOf("second"), state.pending.map(TimelineEvent::permissionId))
        assertTrue(TimelineCoalescer.append(state, event(Wire.DONE)).pending.isEmpty())
    }

    private fun frame(session: String, seq: Long, host: String = "host-1") =
        Envelope(Wire.VERSION, Wire.EVENT, Wire.TIMELINE_EVENT, hostId = host, sessionId = session, seq = seq)

    private fun event(type: String, text: String? = null) = TimelineEvent(type, "session", Wire.ACP, text = text)
}
