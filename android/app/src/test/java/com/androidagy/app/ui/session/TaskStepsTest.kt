package com.androidagy.app.ui.session

import com.androidagy.app.data.protocol.ProtocolJson
import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.Wire
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class TaskStepsTest {
    @Test
    fun parsesNormalizedAndAliasesFromPlanArray() {
        val checklist = plan(
            3, """{"steps":[
                {"title":"Inspect","status":"completed"},
                {"title":"Build","status":"running"},
                {"title":"Verify","status":"pending"},
                {"title":"Old check","status":"cancelled"},
                {"title":"Publish","status":"error"}
            ]}""",
        ).taskChecklist()

        assertEquals(
            TaskChecklist(listOf(
                TaskStep("Inspect", TaskStepStatus.DONE),
                TaskStep("Build", TaskStepStatus.IN_PROGRESS),
                TaskStep("Verify", TaskStepStatus.PENDING),
                TaskStep("Old check", TaskStepStatus.SKIPPED),
                TaskStep("Publish", TaskStepStatus.FAILED),
            )),
            checklist,
        )
    }

    @Test
    fun parsesStringEncodedStepsAndFallbackToolWrappers() {
        val expected = TaskChecklist(listOf(TaskStep("Build", TaskStepStatus.IN_PROGRESS)))
        val stringSteps = """{"steps":"[{\"title\":\"Build\",\"status\":\"in_progress\"}]"}"""
        assertEquals(expected, plan(3, stringSteps).taskChecklist())
        assertEquals(expected, tool(3, stringSteps).taskChecklist())
        assertEquals(expected, tool(3, """{"args":$stringSteps}""").taskChecklist())
        assertEquals(expected, tool(3, """{"arguments":[{"title":"Build","status":"in_progress"}]}""").taskChecklist())
        assertEquals(expected, tool(3, """{"rawInput":"{\"steps\":[{\"title\":\"Build\",\"status\":\"in_progress\"}]}"}""")
            .taskChecklist())
        assertNull(tool(3, """{"steps":"not a JSON array"}""").taskChecklist())
        assertNull(tool(3, stringSteps).copy(title = "other_tool").taskChecklist())
    }

    @Test
    fun consolidatesAtFirstSnapshotAndPreservesHistoricalTurns() {
        val first = tool(1, """{"steps":[{"title":"Inspect","status":"pending"}]}""")
        val content = event(Wire.TEXT_DELTA, 2)
        val completed = plan(3, """{"steps":[{"title":"Inspect","status":"done"}]}""")
        val user = event(Wire.USER_MESSAGE, 4)
        val next = plan(5, """{"steps":[{"title":"Publish","status":"pending"}]}""")
        val progress = plan(6, """{"steps":[{"title":"Publish","status":"in_progress"}]}""")
        val done = event(Wire.DONE, 7)
        val afterTurn = plan(8, """{"steps":[{"title":"Monitor","status":"in_progress"}]}""")

        val timeline = consolidateTaskChecklists(listOf(first, content, completed, user, next, progress, done, afterTurn))

        assertEquals(listOf(1L, 2L, 4L, 5L, 7L, 8L), timeline.map(TimelineEvent::stepIndex))
        assertEquals(first.type, timeline.first().type)
        assertEquals(first.toolCallId, timeline.first().toolCallId)
        assertEquals("completed", timeline.first().status)
        assertEquals(completed.taskChecklist(), timeline.first().taskChecklist())
        assertEquals(progress.taskChecklist(), timeline[3].taskChecklist())
        assertEquals(afterTurn.taskChecklist(), timeline.last().taskChecklist())
    }

    @Test
    fun onlyTheLatestChecklistCanPinAndPendingNeedsARunningTurn() {
        val older = plan(1, """{"steps":[{"title":"Earlier","status":"in_progress"}]}""")
        val pending = plan(2, """{"steps":[{"title":"Current","status":"pending"}]}""")
        val running = plan(2, """{"steps":[{"title":"Current","status":"in_progress"}]}""")
        val completed = plan(2, """{"steps":[{"title":"Current","status":"done"}]}""")

        assertEquals(1, activeTaskChecklistIndex(listOf(older, pending), running = true))
        assertNull(activeTaskChecklistIndex(listOf(older, pending), running = false))
        assertEquals(1, activeTaskChecklistIndex(listOf(older, running), running = false))
        assertNull(activeTaskChecklistIndex(listOf(older, completed), running = true))
    }

    @Test
    fun pinsAtTopAndRemainsUnpinnedBelowTheReverseViewport() {
        assertFalse(shouldPinTaskChecklist(null, 3, 8, -2f))
        assertFalse(shouldPinTaskChecklist(6, null, null, -2f))
        assertTrue(shouldPinTaskChecklist(9, 3, 8, null))
        assertFalse(shouldPinTaskChecklist(2, 3, 8, -3f))
        assertFalse(shouldPinTaskChecklist(6, 3, 8, null))
        assertFalse(shouldPinTaskChecklist(6, 3, 8, 1f))
        assertTrue(shouldPinTaskChecklist(6, 3, 8, 0f))
        assertTrue(shouldPinTaskChecklist(6, 3, 8, 7f, topPinThresholdPx = 8f))
        assertFalse(shouldPinTaskChecklist(6, 3, 8, 9f, topPinThresholdPx = 8f))
    }

    private fun plan(step: Long, data: String): TimelineEvent =
        event(Wire.PLAN_UPDATE, step).copy(title = "任务列表", data = ProtocolJson.parseToJsonElement(data))

    private fun tool(step: Long, data: String): TimelineEvent =
        event(Wire.TOOL_CALL, step).copy(title = "update_steps", toolCallId = "task-$step", data = ProtocolJson.parseToJsonElement(data))

    private fun event(type: String, step: Long): TimelineEvent = TimelineEvent(type, "session", Wire.DESKTOP, stepIndex = step)
}
