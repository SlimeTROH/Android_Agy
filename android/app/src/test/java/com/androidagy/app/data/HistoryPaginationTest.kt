package com.androidagy.app.data

import com.androidagy.app.data.protocol.ProtocolJson
import com.androidagy.app.data.protocol.SessionDetail
import com.androidagy.app.data.protocol.SessionGet
import com.androidagy.app.data.protocol.SessionSummary
import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.repository.SessionState
import com.androidagy.app.data.repository.applyTimelineEvent
import com.androidagy.app.data.repository.earlierHistoryPrefix
import com.androidagy.app.data.repository.prependTimelineHistory
import com.androidagy.app.ui.session.timelineItemKeys
import kotlinx.serialization.decodeFromString
import kotlinx.serialization.encodeToString
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class HistoryPaginationTest {
    @Test
    fun cursorFieldsRoundTripAndLegacyResponsesHaveNoCursor() {
        val request = SessionGet(historyLimit = 80, beforeIndex = 120)
        assertEquals("""{"historyLimit":80,"beforeIndex":120}""", ProtocolJson.encodeToString(request))
        assertEquals(request, ProtocolJson.decodeFromString<SessionGet>(ProtocolJson.encodeToString(request)))
        val detail = SessionDetail(
            session = SessionSummary("session", Wire.DESKTOP, Wire.IDLE),
            history = listOf(step(40)),
            historyTruncated = true,
            hasMoreHistory = true,
            nextBeforeIndex = 40,
        )
        assertEquals(detail, ProtocolJson.decodeFromString<SessionDetail>(ProtocolJson.encodeToString(detail)))
        val legacy = ProtocolJson.decodeFromString<SessionDetail>(
            """{"session":{"id":"session","engine":"desktop","status":"idle"},"history":[],"historyTruncated":true}""",
        )
        assertTrue(legacy.historyTruncated)
        assertNull(legacy.nextBeforeIndex)
    }

    @Test
    fun olderPageKeepsTheLatestVersionOfOverlappingEvents() {
        val older = listOf(step(1), step(2, "earlier rendering"))
        val latest = listOf(step(2, "complete rendering"), step(3))
        assertEquals(listOf(step(1)) + latest, prependTimelineHistory(older, latest))
    }

    @Test
    fun refreshPreservesTheEarlierPrefixOnlyAtAMatchingCursor() {
        val current = listOf(step(2), step(3), step(4))
        val latest = listOf(step(4, "expanded"), step(5))
        assertEquals(listOf(step(2), step(3)), earlierHistoryPrefix(current, 10, latest, 12))
        assertTrue(earlierHistoryPrefix(current, 10, latest, 11).isEmpty())
    }

    @Test
    fun prependingDoesNotChangeVisibleKeysEvenWithAnIdentityCollision() {
        val time = "2026-12-06T06:25:06Z"
        val first = step(1).copy(stepIndex = null, timestamp = time)
        val second = step(2).copy(stepIndex = null, timestamp = time)
        val visible = listOf(first, second, step(3))
        val prepended = listOf(first.copy(text = "Earlier row")) + visible

        assertEquals(timelineItemKeys(visible), timelineItemKeys(prepended).drop(1))
        assertEquals(timelineItemKeys(visible), timelineItemKeys(visible + step(4)).dropLast(1))
        assertEquals(prepended.size, timelineItemKeys(prepended).toSet().size)
    }

    @Test
    fun liveEventsStayAvailableForRebuildAfterTheReplayBufferRollsOver() {
        val live = (1L..260L).map { step(it) }
        val state = live.fold(SessionState(), SessionState::applyTimelineEvent)
        assertEquals(256, state.recent.size)
        assertEquals(listOf(step(0)) + live, prependTimelineHistory(listOf(step(0)), state.rawHistory))
    }

    private fun step(index: Long, text: String = "Step $index"): TimelineEvent =
        TimelineEvent(Wire.TEXT_DELTA, "session", Wire.DESKTOP, stepIndex = index, text = text)
}
