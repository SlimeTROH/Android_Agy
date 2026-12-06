package com.androidagy.app.data

import com.androidagy.app.data.protocol.ModelInfo
import com.androidagy.app.data.protocol.ProtocolJson
import com.androidagy.app.data.protocol.SessionSummary
import com.androidagy.app.data.protocol.SessionUpdate
import com.androidagy.app.data.protocol.SessionUsage
import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.UsageMetrics
import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.repository.SessionState
import com.androidagy.app.data.repository.applyTimelineEvent
import com.androidagy.app.data.repository.preferLatest
import com.androidagy.app.data.repository.withSummary
import kotlinx.serialization.encodeToString
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class SessionUpdatesTest {
    @Test
    fun desktopStatusUpdatesModeAndApprovalWhileTheSessionIsRunning() {
        val initial = SessionSummary("s", Wire.DESKTOP, Wire.RUNNING, model = "model", mode = "default",
            approvalPolicy = "ask", updatedAt = at(1))
        val changed = SessionSummary("s", Wire.DESKTOP, Wire.RUNNING, mode = "auto",
            approvalPolicy = "auto", updatedAt = at(2))
        val state = SessionState(initial).withSummary(preferLatest(initial, changed, partial = true))
        assertEquals("auto", state.summary?.mode)
        assertEquals("auto", state.summary?.approvalPolicy)
        assertEquals(Wire.RUNNING, state.summary?.status)
        assertEquals("model", state.summary?.model)
        assertEquals(state.summary, preferLatest(state.summary, initial))

        val finished = SessionSummary("s", Wire.DESKTOP, Wire.IDLE, updatedAt = at(3))
        val latest = preferLatest(state.summary, finished, partial = true)
        assertEquals(Wire.IDLE, latest.status)
        assertEquals("auto", latest.mode)
        assertEquals("auto", latest.approvalPolicy)
    }

    @Test
    fun acknowledgedModelAndEffortWinOverStaleReloadAndSurvivePartialStatus() {
        val models = listOf(ModelInfo("gemini-4-neon-high", "Neon High", Wire.ACP), ModelInfo("gemini-4-carbon-low", "Carbon Low", Wire.ACP))
        val original = SessionSummary("s", Wire.ACP, Wire.IDLE, model = models[0].id, effort = "high", updatedAt = at(1))
        val request = SessionUpdate(model = models[1].id, mode = "plan", effort = "low", approvalPolicy = "ask")
        assertEquals("""{"model":"gemini-4-carbon-low","mode":"plan","effort":"low","approvalPolicy":"ask"}""", ProtocolJson.encodeToString(request))
        val acknowledged = original.copy(model = request.model, effort = request.effort, availableModels = models,
            mode = request.mode, approvalPolicy = request.approvalPolicy,
            availableModes = listOf("default", "plan"), availableEfforts = listOf("low", "medium", "high"), updatedAt = at(2))
        val state = preferLatest(original, acknowledged)
        assertEquals(acknowledged, state)
        assertEquals(acknowledged, preferLatest(state, original))

        val partial = SessionSummary("s", Wire.ACP, Wire.RUNNING, updatedAt = at(3))
        val fresh = preferLatest(state, partial, partial = true)
        assertEquals(Wire.RUNNING, fresh.status)
        assertEquals(models[1].id, fresh.model)
        assertEquals("low", fresh.effort)
        assertEquals(models, fresh.availableModels)
        assertEquals(request.mode, fresh.mode)
        assertEquals(request.approvalPolicy, fresh.approvalPolicy)
        assertEquals(listOf("default", "plan"), fresh.availableModes)
        assertEquals(listOf("low", "medium", "high"), fresh.availableEfforts)

        val noEffortOption = acknowledged.copy(effort = null, availableEfforts = null, updatedAt = at(4))
        assertNull(preferLatest(fresh, noEffortOption).availableEfforts)
        assertNull(preferLatest(fresh, noEffortOption).effort)
    }

    @Test
    fun desktopTurnTelemetryDoesNotReplaceTheNextTurnConfiguration() {
        val model = ModelInfo("gemini-4-neon-high", "Neon High", Wire.ACP)
        val summary = SessionSummary("s", Wire.DESKTOP, Wire.RUNNING, updatedAt = at(1),
            model = model.id, modelName = model.name, effort = "high", mode = "plan", availableModels = listOf(model))
        val desktopDone = TimelineEvent(Wire.DONE, "s", Wire.DESKTOP, timestamp = at(2), status = Wire.IDLE,
            model = "gemini-4-carbon-low", modelName = "Carbon Low", usage = UsageMetrics(outputTokens = 20))

        val updated = SessionState(summary).applyTimelineEvent(desktopDone).summary
        assertEquals(model.id, updated?.model)
        assertEquals(model.name, updated?.modelName)
        assertEquals("plan", updated?.mode)
        assertEquals(20L, updated?.usage?.latest?.outputTokens)
    }

    @Test
    fun turnSamplesPreserveKnownFieldsWithoutReplacingTotalsOrSplittingText() {
        val completed = SessionUsage(UsageMetrics(contextTokens = 1000), UsageMetrics(totalTokens = 1010), 1)
        val initial = SessionState(SessionSummary("s", Wire.ACP, Wire.IDLE, updatedAt = at(1), usage = completed))
        val started = initial.applyTimelineEvent(event(Wire.STATUS_CHANGE, 2, status = Wire.RUNNING))
        val first = started.applyTimelineEvent(event(Wire.USAGE_UPDATE, 3, usage = UsageMetrics(durationMs = 500)))
        assertNull(first.summary?.usage?.latest?.contextTokens)
        val streamed = first.applyTimelineEvent(event(Wire.TEXT_DELTA, 4, text = "Hello "))
            .applyTimelineEvent(event(Wire.USAGE_UPDATE, 5, usage = UsageMetrics(contextTokens = 800, contextWindow = 2000)))
            .applyTimelineEvent(event(Wire.TEXT_DELTA, 6, text = "world"))
            .applyTimelineEvent(event(Wire.USAGE_UPDATE, 7, usage = UsageMetrics(tokensPerSecond = 12.0)))
        assertEquals(500L, streamed.summary?.usage?.latest?.durationMs)
        assertEquals(800L, streamed.summary?.usage?.latest?.contextTokens)
        assertEquals(12.0, requireNotNull(streamed.summary?.usage?.latest?.tokensPerSecond), 0.0)
        assertEquals(completed.cumulative, streamed.summary?.usage?.cumulative)
        assertEquals(1, streamed.summary?.usage?.turnCount)
        assertEquals(listOf(Wire.STATUS_CHANGE, Wire.TEXT_DELTA), streamed.timeline.map(TimelineEvent::type))
        assertEquals("Hello world", streamed.timeline.last().text)
    }

    @Test
    fun staleHistoryCannotReplaceLatestUsageButCanSupplyCompletedTotals() {
        val current = UsageMetrics(contextTokens = 27000, durationMs = 500)
        val earlier = UsageMetrics(contextTokens = 1000, durationMs = 4000)
        val snapshot = SessionSummary("s", Wire.ACP, Wire.RUNNING, usage = SessionUsage(latest = current), updatedAt = at(5))
        val older = snapshot.copy(usage = SessionUsage(earlier, UsageMetrics(totalTokens = 1200), 1), updatedAt = at(3))
        val merged = preferLatest(snapshot, older)
        assertEquals(current, merged.usage?.latest)
        assertEquals(1200L, merged.usage?.cumulative?.totalTokens)
        val state = SessionState(merged)
        assertEquals(state, state.applyTimelineEvent(event(Wire.USAGE_UPDATE, 4, usage = earlier)))
        val finished = state.applyTimelineEvent(event(Wire.DONE, 6, usage = UsageMetrics(outputTokens = 33)))
        assertEquals(Wire.IDLE, finished.summary?.status)
        assertEquals(33L, finished.summary?.usage?.latest?.outputTokens)
    }

    private fun at(second: Int): String = "2026-12-06T00:00:0${second}Z"

    private fun event(type: String, second: Int, status: String? = null, usage: UsageMetrics? = null, text: String? = null) =
        TimelineEvent(type, "s", Wire.ACP, timestamp = at(second), status = status, usage = usage, text = text)
}
