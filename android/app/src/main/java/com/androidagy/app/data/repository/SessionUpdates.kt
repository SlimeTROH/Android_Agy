package com.androidagy.app.data.repository

import com.androidagy.app.data.protocol.SessionSummary
import com.androidagy.app.data.protocol.SessionDetail
import com.androidagy.app.data.protocol.SessionUsage
import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.UsageMetrics
import com.androidagy.app.data.protocol.Wire
import java.time.Instant

internal fun timestamp(value: String?): Instant? = value?.let { runCatching { Instant.parse(it) }.getOrNull() }

internal fun preferLatest(current: SessionSummary?, next: SessionSummary, partial: Boolean = false): SessionSummary {
    if (current == null) return next
    val nextIsStale = olderThan(next.updatedAt, current.updatedAt)
    val preferred = if (nextIsStale) current else next
    val other = if (nextIsStale) next else current
    val usage = mergeUsage(preferred.usage, other.usage)
    val modelName = preferred.modelName ?: other.modelName.takeIf { preferred.model == null || preferred.model == other.model }
    if (!partial || nextIsStale) return preferred.copy(
        cwd = preferred.cwd ?: other.cwd,
        projectId = preferred.projectId ?: other.projectId,
        projectName = preferred.projectName ?: other.projectName,
        projectPath = preferred.projectPath ?: other.projectPath,
        modelName = modelName,
        usage = usage,
    )
    return preferred.copy(
        title = preferred.title ?: other.title,
        cwd = preferred.cwd ?: other.cwd,
        model = preferred.model ?: other.model,
        modelName = modelName,
        mode = preferred.mode ?: other.mode,
        effort = preferred.effort ?: other.effort,
        approvalPolicy = preferred.approvalPolicy ?: other.approvalPolicy,
        projectId = preferred.projectId ?: other.projectId,
        projectName = preferred.projectName ?: other.projectName,
        projectPath = preferred.projectPath ?: other.projectPath,
        createdAt = preferred.createdAt ?: other.createdAt,
        availableModels = preferred.availableModels ?: other.availableModels,
        availableEfforts = preferred.availableEfforts ?: other.availableEfforts,
        availableModes = preferred.availableModes ?: other.availableModes,
        usage = usage,
    )
}

private fun olderThan(value: String?, reference: String?): Boolean {
    val time = timestamp(value) ?: return false
    val known = timestamp(reference) ?: return false
    return time < known
}

private fun mergeUsage(preferred: SessionUsage?, other: SessionUsage?): SessionUsage? {
    if (preferred == null) return other
    if (other == null) return preferred
    val totals = when {
        preferred.turnCount > other.turnCount -> preferred
        other.turnCount > preferred.turnCount -> other
        preferred.cumulative != null -> preferred
        else -> other
    }
    return totals.copy(latest = preferred.latest ?: other.latest)
}

internal fun SessionState.withSummary(next: SessionSummary): SessionState {
    val finished = next.status in setOf(Wire.IDLE, Wire.DELETED, Wire.FAILED)
    val newTurn = summary?.status != next.status || next.usage?.turnCount != summary?.usage?.turnCount
    return copy(
        summary = next,
        pending = if (next.acceptsApprovals()) pending else emptyList(),
        liveUsage = if (finished || newTurn) null else liveUsage,
    )
}

internal fun SessionSummary.acceptsApprovals(): Boolean = status == Wire.RUNNING && !archived

internal fun SessionState.pendingFromSnapshot(detail: SessionDetail, summary: SessionSummary, before: SessionState?): List<TimelineEvent> {
    if (!summary.acceptsApprovals()) return emptyList()
    val live = detail.pendingPermissions ?: TimelineCoalescer.reduce(
        detail.history.filter { it.engine == summary.engine }
    ).pending
    val previouslyPending = before?.pending.orEmpty().mapNotNull(TimelineEvent::permissionId).toSet()
    val stillPending = pending.mapNotNull(TimelineEvent::permissionId).toSet()
    val answeredDuringLoad = previouslyPending - stillPending
    val arrived = recent.takeLast((revision - (before?.revision ?: 0)).coerceIn(0L, recent.size.toLong()).toInt())
    val approvals = live.filter { it.sessionId == summary.id && it.type == Wire.PERMISSION_REQUEST && !it.permissionId.isNullOrBlank() }
        .filterNot { it.permissionId in answeredDuringLoad }.distinctBy(TimelineEvent::permissionId)
    val liveIds = approvals.mapNotNull(TimelineEvent::permissionId).toSet()
    return arrived.filterNot { it.type == Wire.PERMISSION_REQUEST &&
        it.permissionId in previouslyPending && it.permissionId !in liveIds }
        .fold(approvals, ::reducePendingApprovals)
}

internal fun reducePendingApprovals(pending: List<TimelineEvent>, event: TimelineEvent): List<TimelineEvent> {
    val id = event.permissionId
    return when {
        event.type == Wire.PERMISSION_REQUEST && !id.isNullOrBlank() ->
            pending.filterNot { it.sessionId == event.sessionId && it.permissionId == id } + event
        event.type == Wire.PERMISSION_RESPONSE && !id.isNullOrBlank() ->
            pending.filterNot { it.sessionId == event.sessionId && it.permissionId == id }
        event.type == Wire.DONE || event.type == Wire.STATUS_CHANGE && event.status != null && event.status != Wire.RUNNING ->
            pending.filterNot { it.sessionId == event.sessionId }
        else -> pending
    }
}

internal fun SessionState.applyTimelineEvent(event: TimelineEvent): SessionState {
    val existing = summary ?: SessionSummary(event.sessionId, event.engine, Wire.IDLE)
    val stale = olderThan(event.timestamp, existing.updatedAt)
    val configured = existing.availableModels != null || existing.availableEfforts != null
    val observedModel = event.model?.takeIf { !configured && event.engine == Wire.DESKTOP && it.isNotBlank() } ?: existing.model
    val observedName = event.modelName.takeUnless { configured } ?: existing.modelName.takeIf { observedModel == existing.model }
    if (event.type == Wire.USAGE_UPDATE) {
        val report = event.usage ?: return this
        if (stale) return this
        val sample = if (event.engine == Wire.DESKTOP) report
            else mergeSample(liveUsage.takeIf { observedModel == existing.model }, report)
        val usage = (existing.usage ?: SessionUsage()).copy(latest = sample)
        return copy(summary = existing.copy(model = observedModel, modelName = observedName, usage = usage,
            updatedAt = event.timestamp ?: existing.updatedAt), liveUsage = sample)
    }

    val next = TimelineCoalescer.append(TimelineState(timeline, pending), event)
    val updated = if (stale) existing else when (event.type) {
        Wire.STATUS_CHANGE -> existing.copy(status = event.status ?: existing.status,
            title = event.title ?: existing.title, updatedAt = event.timestamp ?: existing.updatedAt)
        Wire.DONE -> existing.copy(status = event.status ?: Wire.IDLE, model = observedModel, modelName = observedName,
            updatedAt = event.timestamp ?: existing.updatedAt,
            usage = event.usage?.let { (existing.usage ?: SessionUsage()).copy(latest = it) } ?: existing.usage)
        else -> existing
    }
    val phaseChanged = !stale && (updated.status != existing.status || event.type == Wire.DONE)
    return copy(summary = updated, timeline = next.timeline, pending = if (updated.acceptsApprovals()) next.pending else emptyList(),
        rawHistory = rawHistory + event,
        recent = (recent + event).takeLast(256), revision = revision + 1L,
        liveUsage = if (phaseChanged) null else liveUsage)
}

internal fun SessionState.finishLocalSend(id: String, status: String?): SessionState {
    fun List<TimelineEvent>.update(): List<TimelineEvent> = map { event ->
        if (event.localSendId != id || !event.awaitingUserEcho || status == null && event.status == "queued") event
        else event.copy(status = status)
    }
    return copy(timeline = timeline.update(), rawHistory = rawHistory.update(), recent = recent.update())
}

// Preserve only fields already observed in the same live turn.
private fun mergeSample(previous: UsageMetrics?, next: UsageMetrics): UsageMetrics = if (previous == null) next else next.copy(
    inputTokens = next.inputTokens ?: previous.inputTokens,
    outputTokens = next.outputTokens ?: previous.outputTokens,
    cachedReadTokens = next.cachedReadTokens ?: previous.cachedReadTokens,
    cachedWriteTokens = next.cachedWriteTokens ?: previous.cachedWriteTokens,
    thoughtTokens = next.thoughtTokens ?: previous.thoughtTokens,
    totalTokens = next.totalTokens ?: previous.totalTokens,
    contextTokens = next.contextTokens ?: previous.contextTokens,
    contextWindow = next.contextWindow ?: previous.contextWindow,
    cacheHitPercent = next.cacheHitPercent ?: previous.cacheHitPercent,
    tokensPerSecond = next.tokensPerSecond ?: previous.tokensPerSecond,
    durationMs = next.durationMs ?: previous.durationMs,
)
