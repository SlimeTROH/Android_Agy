package com.androidagy.app.data

import com.androidagy.app.data.protocol.AttachmentRef
import com.androidagy.app.data.protocol.ProtocolJson
import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.repository.SessionState
import com.androidagy.app.data.repository.TimelineCoalescer
import com.androidagy.app.data.repository.applyTimelineEvent
import com.androidagy.app.data.repository.finishLocalSend
import com.androidagy.app.data.repository.mergeTimelineHistory
import com.androidagy.app.ui.session.consolidateTaskChecklists
import com.androidagy.app.ui.session.reconcileToolCallStatuses
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.encodeToJsonElement
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Test

class QueuedMessagesTest {
    @Test
    fun optimisticQueueAndAuthoritativeEchoReplaceOneBubbleInPlace() {
        val pending = local()
        val reply = TimelineEvent(Wire.TEXT_DELTA, "s", Wire.DESKTOP, text = "正在运行")
        val queued = desktop(status = "queued", step = 18)
        val confirmed = desktop(step = 18)
        var state = SessionState().applyTimelineEvent(pending)
        assertEquals("pending", state.timeline.single().status)
        state = state.applyTimelineEvent(reply).finishLocalSend("mobile", "queued")
        assertEquals("queued", state.timeline.first().status)
        state = state.applyTimelineEvent(queued)
        assertEquals(2, state.timeline.size)
        assertEquals(18L, state.timeline.first().stepIndex)
        state = state.applyTimelineEvent(confirmed)
        assertEquals(listOf(confirmed.copy(localSendId = "mobile"), reply), state.timeline)
        assertEquals(state.timeline, state.finishLocalSend("mobile", "queued").timeline)
        assertEquals(state.timeline, state.applyTimelineEvent(queued).timeline)
    }

    @Test
    fun pcQueuedMessagePromotesByStepIndexEvenWhenPromptFormattingChanges() {
        val queued = desktop(status = "queued", step = 8)
        val persisted = desktop(step = 8).copy(text = "继续", timestamp = "2026-12-06T08:50:00Z")
        assertEquals(listOf(persisted), TimelineCoalescer.reduce(listOf(queued, persisted)).timeline)
        assertEquals(listOf(persisted), mergeTimelineHistory(listOf(queued), listOf(persisted), 1, 0, false))
    }

    @Test
    fun desktopMediaEchoCanReplaceAQueuedPhoneAttachment() {
        val optimistic = local().copy(engine = Wire.DESKTOP).attach("relay-id")
        val authoritative = desktop().attach("desktop-media-native-id")
        assertEquals(listOf(authoritative.copy(localSendId = "mobile")),
            TimelineCoalescer.reduce(listOf(optimistic, authoritative)).timeline)
    }

    @Test
    fun historyRetainsUnconfirmedSendsAndPromotesOnlyTheMatchingOccurrence() {
        val first = local()
        val second = local("second")
        val failed = local("failed").copy(text = "另一个消息", status = "failed")
        val queuedEcho = desktop(status = "queued", step = 8)
        val persisted = desktop(step = 8)
        val pending = mergeTimelineHistory(listOf(queuedEcho), listOf(first, failed), 2, 2, true)
        assertEquals(listOf("queued", "failed"), pending.map(TimelineEvent::status))
        assertEquals("mobile", pending.first().localSendId)
        val promoted = mergeTimelineHistory(listOf(persisted), listOf(first, second, failed, queuedEcho), 4, 4, true)
        assertEquals(listOf(null, "pending", "failed"), promoted.map(TimelineEvent::status))
        assertEquals(listOf("mobile", "second", "failed"), promoted.map(TimelineEvent::localSendId))
    }

    @Test
    fun failedOrIdleAcknowledgedSendDoesNotRegainItsWaitingBadge() {
        val sending = SessionState().applyTimelineEvent(local())
        val failed = sending.finishLocalSend("mobile", "failed")
        assertEquals("failed", failed.timeline.single().status)
        assertEquals("failed", failed.rawHistory.single().status)
        val acknowledged = sending.finishLocalSend("mobile", null)
        assertNull(acknowledged.timeline.single().status)
        val confirmed = acknowledged.applyTimelineEvent(desktop())
        assertEquals(1, confirmed.timeline.size)
        assertNull(confirmed.timeline.single().status)
        assertFalse(ProtocolJson.encodeToString(local()).contains("localSendId"))
        assertFalse(ProtocolJson.encodeToString(local()).contains("awaitingUserEcho"))
    }

    @Test
    fun queuedMessageDoesNotStartANewTurnOrCompleteTheActiveTool() {
        val queued = desktop(status = "queued", step = 2)
        val plan = TimelineEvent(Wire.PLAN_UPDATE, "s", Wire.DESKTOP, stepIndex = 1,
            data = ProtocolJson.parseToJsonElement("""{"steps":[{"title":"当前任务","status":"in_progress"}]}"""))
        val progress = plan.copy(stepIndex = 3,
            data = ProtocolJson.parseToJsonElement("""{"steps":[{"title":"当前任务","status":"done"}]}"""))
        assertEquals(listOf(1L, 2L), consolidateTaskChecklists(listOf(plan, queued, progress)).map(TimelineEvent::stepIndex))
        val tool = TimelineEvent(Wire.TOOL_CALL, "s", Wire.DESKTOP, status = "pending", stepIndex = 1)
        assertEquals(listOf(tool, queued), reconcileToolCallStatuses(listOf(tool, queued), running = true))
    }

    private fun local(id: String = "mobile") = TimelineEvent(Wire.USER_MESSAGE, "s", Wire.ACP,
        timestamp = "2026-12-06T08:00:01Z", text = "继续", status = "pending",
        localSendId = id, awaitingUserEcho = true)

    private fun desktop(status: String? = null, step: Long? = null) = TimelineEvent(Wire.USER_MESSAGE, "s", Wire.DESKTOP,
        timestamp = "2026-12-06T08:03:50Z", text = "<USER_REQUEST>继续</USER_REQUEST>", status = status, stepIndex = step)

    private fun TimelineEvent.attach(id: String) = copy(data = buildJsonObject {
        put("attachments", ProtocolJson.encodeToJsonElement(listOf(AttachmentRef(id, "figure.png", "image/png", 5L, "image"))))
    })
}
