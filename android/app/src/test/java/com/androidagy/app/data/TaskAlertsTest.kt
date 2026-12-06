package com.androidagy.app.data

import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.repository.CompletionAlerts
import com.androidagy.app.data.repository.HostEvent
import com.androidagy.app.data.repository.TaskAlertKind
import com.androidagy.app.data.repository.alertKind
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class TaskAlertsTest {
    @Test
    fun onlyPendingInteractionsAndCleanCompletionsAreAlerts() {
        assertEquals(TaskAlertKind.APPROVAL, event(Wire.PERMISSION_REQUEST).alertKind())
        assertEquals(TaskAlertKind.APPROVAL, event(Wire.PERMISSION_REQUEST, details = mapOf("interactionKind" to "file_permission")).alertKind())
        assertEquals(TaskAlertKind.CHOICE, event(Wire.PERMISSION_REQUEST, details = mapOf("interactionKind" to "ask_question")).alertKind())
        assertEquals(TaskAlertKind.COMPLETION, event(Wire.DONE, Wire.IDLE).alertKind())
        assertEquals(TaskAlertKind.COMPLETION, desktopFinish.alertKind())
        assertNull(event(Wire.PERMISSION_RESPONSE).alertKind())
        assertNull(event(Wire.TEXT_DELTA).alertKind())
        assertNull(event(Wire.STATUS_CHANGE, Wire.RUNNING).alertKind())
        assertNull(desktopFinish.copy(engine = Wire.ACP).alertKind())
        assertNull(desktopFinish.copy(data = null).alertKind())
    }

    @Test
    fun failuresAndBothCancellationSpellingsAreSilent() {
        assertNull(event(Wire.ERROR).alertKind())
        assertNull(event(Wire.DONE, Wire.FAILED).alertKind())
        assertNull(desktopFinish.copy(status = "failed").alertKind())
        for (reason in listOf("cancelled", "canceled")) {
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
    fun aDesktopErrorSuppressesFinishUntilANewRunStarts() {
        val tracker = CompletionAlerts()
        assertFalse(tracker.accept(HostEvent("host", event(Wire.ERROR)), 100))
        assertFalse(tracker.accept(HostEvent("host", desktopFinish), 101))
        assertFalse(tracker.accept(HostEvent("host", desktopFinish.copy(type = Wire.DONE)), 102))
        assertFalse(tracker.accept(HostEvent("host", event(Wire.STATUS_CHANGE, Wire.RUNNING)), 103))
        assertTrue(tracker.accept(HostEvent("host", desktopFinish), 104))
    }

    private val desktopFinish = event(Wire.STATUS_CHANGE, Wire.IDLE, mapOf("previousRunState" to "RUN_STATE_RUNNING"))

    private fun event(type: String, status: String? = null, details: Map<String, String> = emptyMap()) =
        TimelineEvent(type = type, engine = Wire.DESKTOP, sessionId = "session", status = status,
            data = JsonObject(details.mapValues { JsonPrimitive(it.value) }))

    private fun details(vararg fields: Pair<String, String>) =
        JsonObject(fields.toMap().mapValues { JsonPrimitive(it.value) })
}
