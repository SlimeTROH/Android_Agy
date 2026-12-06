package com.androidagy.app.ui.session

import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.Wire
import org.junit.Assert.assertEquals
import org.junit.Test

class ToolCallStatusesTest {
    @Test
    fun idleSessionSettlesPendingAndInProgressCalls() {
        val pending = call()
        val inProgress = call("8.1", step = null, status = "in_progress")

        assertEquals(listOf("completed", "completed"), statuses(pending, inProgress, running = false))
        assertEquals("pending", pending.status)
        assertEquals("in_progress", inProgress.status)
    }

    @Test
    fun samePlannerStepAndOtherSessionsDoNotSettleTrailingCalls() {
        val first = call()
        val sibling = call("8.1", step = null, status = "in_progress")
        val sameStep = event(Wire.PLAN_UPDATE, step = 8)
        val anotherSession = event(Wire.TEXT_DELTA).copy(sessionId = "another")

        assertEquals(listOf("pending", "in_progress"), statuses(first, sibling, sameStep, anotherSession))
    }

    @Test
    fun eventsAfterThePlannerBatchSettleItsCalls() {
        for (type in listOf(Wire.TEXT_DELTA, Wire.TOOL_UPDATE, Wire.DONE, Wire.USER_MESSAGE, Wire.PLAN_UPDATE)) {
            val events = listOf(call(), event(type), call("10.0", step = 10))

            assertEquals(type, listOf("completed", "pending"), statuses(*events.toTypedArray()))
        }
    }

    @Test
    fun latestNonBlankKeyedStatusWinsOverFallback() {
        val first = event(Wire.TOOL_UPDATE).copy(toolCallId = "8.0", status = "in_progress")
        val complete = first.copy(stepIndex = 10, status = "completed")
        val blank = first.copy(stepIndex = 11, status = " ")
        val unrelatedFailure = event(Wire.TOOL_UPDATE).copy(toolCallId = "9.0", status = "failed")

        assertEquals(listOf("in_progress"), statuses(call(), first))
        assertEquals(listOf("in_progress"), statuses(call(), first, event(Wire.TEXT_DELTA, step = 10)))
        assertEquals(listOf("completed"), statuses(call(), unrelatedFailure, first, complete, blank))
        assertEquals(listOf("failed"), statuses(call(), first.copy(status = "failed"), event(Wire.DONE)))
    }

    @Test
    fun unkeyedResultsSettleParallelCallsInOrderWithoutRepeatingFailures() {
        val first = call()
        val second = call("8.1", step = null)
        val errorResult = event(Wire.TOOL_UPDATE).copy(status = "failed")
        val errorCardFromSameResult = event(Wire.ERROR)
        val doneResult = event(Wire.TOOL_UPDATE, step = 10).copy(status = "completed")

        assertEquals(listOf("failed", "completed"), statuses(first, second, errorResult, errorCardFromSameResult))
        assertEquals(listOf("completed", "failed"), statuses(first, second, doneResult, errorResult.copy(stepIndex = 11)))
    }

    @Test
    fun namedErrorOnlyFailsTheCorrespondingCall() {
        val first = call().copy(title = "read_file")
        val second = call("8.1", step = null).copy(title = "edit_file")
        val error = event(Wire.ERROR).copy(title = "edit_file")

        assertEquals(listOf("completed", "failed"), statuses(first, second, error, event(Wire.DONE, step = 10)))
    }

    private fun statuses(vararg events: TimelineEvent, running: Boolean = true): List<String?> =
        reconcileToolCallStatuses(events.toList(), running).filter { it.type == Wire.TOOL_CALL }.map { it.status }

    private fun call(id: String = "8.0", step: Long? = 8, status: String = "pending") =
        event(Wire.TOOL_CALL, step).copy(toolCallId = id, status = status)

    private fun event(type: String, step: Long? = 9) =
        TimelineEvent(type = type, sessionId = "session", engine = Wire.DESKTOP, stepIndex = step)
}
