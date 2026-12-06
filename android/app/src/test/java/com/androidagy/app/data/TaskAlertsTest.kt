package com.androidagy.app.data

import com.androidagy.app.data.protocol.SessionSummary
import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.repository.AlertDisplay
import com.androidagy.app.data.repository.AlertSession
import com.androidagy.app.data.repository.CompletionAlerts
import com.androidagy.app.data.repository.HostEvent
import com.androidagy.app.data.repository.TaskAlertKind
import com.androidagy.app.data.repository.alertKind
import com.androidagy.app.data.repository.formatAlertDisplay
import com.androidagy.app.data.repository.matchesConversation
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class TaskAlertsTest {
    @Test
    fun foregroundSuppressionRequiresBothTheHostAndConversation() {
        val foreground = AlertSession("host-a", "conversation")
        assertTrue(foreground.matchesConversation("host-a", "conversation"))
        assertFalse(foreground.matchesConversation("host-b", "conversation"))
        assertFalse(foreground.matchesConversation("host-a", "other"))
        val background: AlertSession? = null
        assertFalse(background.matchesConversation("host-a", "conversation"))
    }

    @Test
    fun approvalDisplayNamesTheConversationWithoutToolDetails() {
        val summary = SessionSummary("session", Wire.DESKTOP, Wire.RUNNING, title = "部署助手")
        assertEquals(
            AlertDisplay("需要审批", "对话：部署助手"),
            formatAlertDisplay(TaskAlertKind.APPROVAL, summary.id, summary, "run_command"),
        )
    }

    @Test
    fun allAlertKindsUseThePlainTitleAndTheConversationNameOnly() {
        val summary = SessionSummary("session", Wire.DESKTOP, Wire.IDLE, title = "发布检查", projectName = "AndroidAgy")
        assertEquals(
            AlertDisplay("需要审批", "对话：发布检查"),
            formatAlertDisplay(TaskAlertKind.APPROVAL, summary.id, summary, " "),
        )
        assertEquals(
            AlertDisplay("需要选择", "对话：发布检查"),
            formatAlertDisplay(TaskAlertKind.CHOICE, summary.id, summary, "选择设备"),
        )
        assertEquals(
            AlertDisplay("任务完成", "对话：发布检查"),
            formatAlertDisplay(TaskAlertKind.COMPLETION, summary.id, summary, "忽略完成事件标题"),
        )
    }

    @Test
    fun untitledConversationUsesTheProjectOrTheNewConversationLabel() {
        val summary = SessionSummary("1234567890", Wire.DESKTOP, Wire.IDLE, title = " ", projectName = "工作台")
        assertEquals(
            AlertDisplay("需要选择", "对话：工作台"),
            formatAlertDisplay(TaskAlertKind.CHOICE, summary.id, summary, null),
        )
        assertEquals(
            AlertDisplay("任务完成", "对话：新对话"),
            formatAlertDisplay(TaskAlertKind.COMPLETION, summary.id, summary.copy(projectName = " "), null),
        )
        assertEquals(
            AlertDisplay("需要审批", "对话：新对话"),
            formatAlertDisplay(TaskAlertKind.APPROVAL, summary.id, null, null),
        )
    }

    @Test
    fun onlyPendingInteractionsAndCleanCompletionsAreAlerts() {
        assertEquals(TaskAlertKind.APPROVAL, event(Wire.PERMISSION_REQUEST).alertKind())
        assertEquals(TaskAlertKind.APPROVAL, event(Wire.PERMISSION_REQUEST, details = mapOf("interactionKind" to "file_permission")).alertKind())
        assertEquals(TaskAlertKind.CHOICE, event(Wire.PERMISSION_REQUEST, details = mapOf("interactionKind" to "ask_question")).alertKind())
        assertEquals(TaskAlertKind.COMPLETION, event(Wire.DONE, Wire.IDLE).alertKind())
        assertEquals(TaskAlertKind.COMPLETION, desktopFinish.alertKind())
        assertNull(event(Wire.PERMISSION_RESPONSE).alertKind())
        assertNull(event(Wire.TEXT_DELTA).alertKind())
        assertNull(event(Wire.PLAN_UPDATE, "completed").alertKind())
        assertNull(event(Wire.STATUS_CHANGE, Wire.RUNNING).alertKind())
        assertNull(desktopFinish.copy(engine = Wire.ACP).alertKind())
        assertNull(desktopFinish.copy(data = null).alertKind())
    }

    @Test
    fun failuresAndBothCancellationSpellingsAreSilent() {
        assertNull(event(Wire.ERROR).alertKind())
        assertNull(event(Wire.DONE, Wire.FAILED).alertKind())
        assertNull(desktopFinish.copy(status = "failed").alertKind())
        for (reason in listOf("cancelled", "canceled", "error", "failed")) {
            assertNull(event(Wire.DONE, Wire.IDLE, mapOf("stopReason" to reason)).alertKind())
            assertNull(desktopFinish.copy(data = details(
                "previousRunState" to "RUN_STATE_RUNNING", "stopReason" to reason,
            )).alertKind())
        }
    }

    @Test
    fun desktopIdleAndDoneShareACompletionWindowPerHostAndSession() {
        val tracker = CompletionAlerts()
        val done = desktopFinish.copy(type = Wire.DONE)
        assertTrue(tracker.accept(HostEvent("host-a", desktopFinish), 100))
        assertFalse(tracker.accept(HostEvent("host-a", done), 101))
        assertTrue(tracker.accept(HostEvent("host-b", done), 102))
        assertTrue(tracker.accept(HostEvent("host-a", done.copy(sessionId = "other")), 103))
        assertFalse(tracker.accept(HostEvent("host-a", done), 5_099))
        assertTrue(tracker.accept(HostEvent("host-a", done), 5_100))
    }

    @Test
    fun failedToolsAndTransientErrorsDoNotSuppressCleanCompletion() {
        val intermediateEvents = listOf(event(Wire.TOOL_UPDATE, "failed"), event(Wire.ERROR, Wire.FAILED))
        for (intermediate in intermediateEvents) {
            val tracker = CompletionAlerts()
            val done = event(Wire.DONE, Wire.IDLE)
            assertFalse(tracker.accept(HostEvent("host", intermediate), 100))
            assertEquals(TaskAlertKind.COMPLETION, done.alertKind())
            assertTrue(tracker.accept(HostEvent("host", done), 101))
        }
    }

    @Test
    fun terminalFailureAndCancellationSuppressFinishUntilANewRunStarts() {
        val terminalEvents = listOf(
            event(Wire.DONE, Wire.FAILED),
            event(Wire.DONE, Wire.IDLE, mapOf("stopReason" to "cancelled")),
            desktopFinish.copy(status = Wire.FAILED, data = details(
                "previousRunState" to "RUN_STATE_RUNNING", "runState" to "RUN_STATE_IDLE",
            )),
        )
        for (terminal in terminalEvents) {
            val tracker = CompletionAlerts()
            assertFalse(tracker.accept(HostEvent("host", terminal), 100))
            assertFalse(tracker.accept(HostEvent("host", desktopFinish), 101))
            assertFalse(tracker.accept(HostEvent("host", event(Wire.STATUS_CHANGE, Wire.RUNNING)), 102))
            assertTrue(tracker.accept(HostEvent("host", desktopFinish), 103))
        }
    }

    private val desktopFinish = event(Wire.STATUS_CHANGE, Wire.IDLE, mapOf("previousRunState" to "RUN_STATE_RUNNING"))

    private fun event(type: String, status: String? = null, details: Map<String, String> = emptyMap()) =
        TimelineEvent(type = type, engine = Wire.DESKTOP, sessionId = "session", status = status,
            data = JsonObject(details.mapValues { JsonPrimitive(it.value) }))

    private fun details(vararg fields: Pair<String, String>) =
        JsonObject(fields.toMap().mapValues { JsonPrimitive(it.value) })
}
