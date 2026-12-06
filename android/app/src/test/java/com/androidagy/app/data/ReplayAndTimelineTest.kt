package com.androidagy.app.data

import com.androidagy.app.data.network.ReplayCursor
import com.androidagy.app.data.network.SocketUpdate
import com.androidagy.app.data.protocol.AttachmentRef
import com.androidagy.app.data.protocol.Envelope
import com.androidagy.app.data.protocol.ProtocolJson
import com.androidagy.app.data.protocol.ReplayResponse
import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.repository.TimelineCoalescer
import com.androidagy.app.data.repository.mergeTimelineHistory
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.encodeToJsonElement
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

    @Test
    fun ignoresMirroredUserPromptAfterAnAssistantEvent() {
        val reply = event(Wire.TEXT_DELTA, "你好！").copy(engine = Wire.DESKTOP)
        val state = TimelineCoalescer.reduce(listOf(desktopHello, reply))

        assertEquals(state, TimelineCoalescer.append(state, acpHello))
    }

    @Test
    fun ignoresMirroredUserPromptWithoutATimestamp() {
        val state = TimelineCoalescer.reduce(listOf(acpHello, desktopHello.copy(timestamp = null)))

        assertEquals(listOf(acpHello), state.timeline)
    }

    @Test
    fun keepsDistinctUserPromptsWithIdenticalText() {
        val first = desktopHello.withAttachment("first")
        val candidates = listOf(
            acpHello.withAttachment("first").copy(engine = Wire.DESKTOP),
            acpHello.withAttachment("first").copy(sessionId = "another-session"),
            acpHello.withAttachment("second"),
            acpHello.withAttachment("first").copy(timestamp = "2026-12-06T06:25:21.914Z"),
        )
        for (candidate in candidates) {
            assertEquals(listOf(first, candidate), TimelineCoalescer.reduce(listOf(first, candidate)).timeline)
        }
    }

    @Test
    fun snapshotMergeDropsMirroredPromptWithoutLosingNewEvents() {
        val attached = acpHello.withAttachment("new").copy(timestamp = "2026-12-06T06:25:07Z")
        val reply = event(Wire.TEXT_DELTA, "收到").copy(timestamp = "2026-12-06T06:25:08Z")

        val merged = mergeTimelineHistory(
            history = listOf(desktopHello),
            recent = listOf(acpHello, attached, reply),
            revision = 4L,
            loadedRevision = 1L,
            afterGap = false,
        )

        assertEquals(listOf(desktopHello, attached, reply), merged)
    }

    @Test
    fun desktopRewriteDoesNotAppendAnExistingStepOrARepeatedPromptAtTheSameTime() {
        val prompt = desktopHello.copy(stepIndex = 0)
        val reply = event(Wire.TEXT_DELTA, "收到").copy(engine = Wire.DESKTOP, stepIndex = 1)
        val nextPrompt = prompt.copy(stepIndex = 2, timestamp = "2026-12-06T06:25:09Z")
        val history = listOf(prompt, reply)
        val rewrittenStep = prompt.copy(timestamp = "2026-12-06T06:25:07Z")
        val repeatedReply = reply.copy(text = "duplicate")
        val promptWithoutIndex = prompt.copy(stepIndex = null, text = "你好")
        val recent = listOf(rewrittenStep, repeatedReply, promptWithoutIndex, nextPrompt)

        assertEquals(history + nextPrompt, TimelineCoalescer.reduce(history + recent).timeline)
        assertEquals(history + nextPrompt, mergeTimelineHistory(history, recent, 6L, 2L, false))
    }

    private val desktopHello = event(
        Wire.USER_MESSAGE,
        "<USER_REQUEST>\n你好\n</USER_REQUEST>\n<ADDITIONAL_METADATA>Workspace: sample</ADDITIONAL_METADATA>",
    ).copy(engine = Wire.DESKTOP, timestamp = "2026-12-06T06:25:06Z")

    private val acpHello = event(Wire.USER_MESSAGE, "你好").copy(timestamp = "2026-12-06T06:25:06.914Z")

    private fun TimelineEvent.withAttachment(id: String): TimelineEvent {
        val attachment = AttachmentRef(id, "note.txt", "text/plain", 8L, "file")
        val attachments = JsonArray(listOf(ProtocolJson.encodeToJsonElement(attachment)))
        return copy(data = JsonObject(mapOf("attachments" to attachments)))
    }

    private fun frame(session: String, seq: Long, host: String = "host-1") =
        Envelope(Wire.VERSION, Wire.EVENT, Wire.TIMELINE_EVENT, hostId = host, sessionId = session, seq = seq)

    private fun event(type: String, text: String? = null) = TimelineEvent(type, "session", Wire.ACP, text = text)
}
