package com.androidagy.app.data

import com.androidagy.app.data.protocol.SessionDetail
import com.androidagy.app.data.protocol.SessionSummary
import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.repository.HostState
import com.androidagy.app.data.repository.RepositoryState
import com.androidagy.app.data.repository.SessionState
import com.androidagy.app.data.repository.TimelineCoalescer
import com.androidagy.app.data.repository.pendingFromSnapshot
import com.androidagy.app.data.repository.withSummary
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class PendingApprovalTest {
    private val running = SessionSummary("s", Wire.DESKTOP, Wire.RUNNING)
    private val old = request("old")
    private val live = request("live")

    @Test
    fun historySnapshotReplacesTheQueueAndIgnoresHistoricalRequests() {
        val state = SessionState(running, pending = listOf(old), revision = 1)
        val detail = SessionDetail(running, listOf(old), pendingPermissions = listOf(live, live))
        assertEquals(listOf(live), state.pendingFromSnapshot(detail, running, state))
        assertTrue(state.pendingFromSnapshot(detail.copy(pendingPermissions = emptyList()), running, state).isEmpty())
    }

    @Test
    fun snapshotRetainsNewApprovalsAndDropsDecisionsMadeDuringLoad() {
        val before = SessionState(running, pending = listOf(old, live), revision = 2)
        val new = request("new")
        val current = before.copy(pending = listOf(old, new), revision = 4, recent = listOf(old, live, old, new))
        val detail = SessionDetail(running, listOf(old), pendingPermissions = listOf(live))
        assertEquals(listOf(new), current.pendingFromSnapshot(detail, running, before))
    }

    @Test
    fun terminalAndArchivedSessionsClearAndDashboardCountsOnlyTheSelectedHost() {
        val active = SessionState(running, pending = listOf(live, live))
        val deleted = active.copy(summary = running.copy(status = Wire.DELETED))
        val archived = active.copy(summary = running.copy(archived = true))
        val idle = active.copy(summary = running.copy(status = Wire.IDLE))
        val state = RepositoryState(activeHostId = "selected", hostStates = mapOf(
            "selected" to HostState(sessions = mapOf("s" to active, "deleted" to deleted, "archive" to archived, "idle" to idle)),
            "other" to HostState(sessions = mapOf("s" to active)),
        ))
        assertEquals(2, state.pendingApprovals.size)
        assertEquals(listOf("selected"), state.activePendingApprovals.map { it.hostId })
        for (summary in listOf(running.copy(status = "paused"), running.copy(status = Wire.DELETED), running.copy(archived = true))) {
            assertTrue(active.withSummary(summary).pending.isEmpty())
        }
    }

    @Test
    fun historicalReplayCannotReopenAResolvedApproval() {
        val resolution = live.copy(type = Wire.PERMISSION_RESPONSE)
        val paused = TimelineEvent(Wire.STATUS_CHANGE, "s", Wire.DESKTOP, status = "paused")
        assertTrue(TimelineCoalescer.reduce(listOf(live, resolution, live)).pending.isEmpty())
        assertTrue(TimelineCoalescer.reduce(listOf(live, paused, live)).pending.isEmpty())
    }

    private fun request(id: String) = TimelineEvent(Wire.PERMISSION_REQUEST, "s", Wire.DESKTOP, permissionId = id)
}
