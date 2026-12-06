package com.androidagy.app.data.repository

import com.androidagy.app.data.protocol.SessionSummary
import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.Wire
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull

internal enum class TaskAlertKind(val title: String) {
    APPROVAL("需要审批"),
    CHOICE("需要选择"),
    COMPLETION("任务完成"),
}

internal data class AlertDisplay(val title: String, val detail: String)

internal fun formatAlertDisplay(
    kind: TaskAlertKind,
    summary: SessionSummary?,
    event: TimelineEvent? = null,
): AlertDisplay {
    val conversation = approvalConversationName(summary)
    if (kind == TaskAlertKind.COMPLETION) return AlertDisplay(kind.title, "对话：$conversation")
    val details = event?.approvalDetails()
    val prefix = when {
        kind == TaskAlertKind.CHOICE -> "问题"
        details?.command != null -> "命令"
        details?.path != null -> "文件"
        else -> "操作"
    }
    return AlertDisplay("${kind.title} · $conversation", "${prefix}：${details?.summary ?: "请求未提供操作详情"}")
}

internal data class AlertSession(val hostId: String, val sessionId: String)

internal fun AlertSession?.matchesConversation(hostId: String, sessionId: String): Boolean =
    this != null && this.hostId == hostId && this.sessionId == sessionId

internal data class PendingAlertKey(val session: AlertSession, val permissionId: String)

internal fun PendingApproval.alertKey(): PendingAlertKey? =
    event.permissionId?.takeIf(String::isNotBlank)?.let { PendingAlertKey(AlertSession(hostId, event.sessionId), it) }

internal fun TimelineEvent.alertKind(): TaskAlertKind? = when {
    isTerminalFailureOrCancel() -> null
    type == Wire.PERMISSION_REQUEST -> if (alertData("interactionKind") == "ask_question") {
        TaskAlertKind.CHOICE
    } else {
        TaskAlertKind.APPROVAL
    }
    type == Wire.DONE || desktopFinished() -> TaskAlertKind.COMPLETION
    else -> null
}

private fun TimelineEvent.alertData(key: String): String? =
    ((data as? JsonObject)?.get(key) as? JsonPrimitive)?.contentOrNull

private val unsuccessful = setOf(Wire.FAILED, "failed", "cancelled", "canceled")

private fun TimelineEvent.isTerminalFailureOrCancel(): Boolean =
    (type == Wire.DONE || desktopFinished()) &&
        (status?.lowercase() in unsuccessful || alertData("stopReason")?.lowercase() in unsuccessful)

private fun TimelineEvent.desktopFinished(): Boolean =
    engine == Wire.DESKTOP && type == Wire.STATUS_CHANGE &&
        alertData("previousRunState") == "RUN_STATE_RUNNING" &&
        (alertData("runState")?.let { it == "RUN_STATE_IDLE" } ?: (status == Wire.IDLE))

internal class CompletionAlerts {
    private val completedAt = mutableMapOf<AlertSession, Long>()
    private val interrupted = mutableSetOf<AlertSession>()

    fun accept(update: HostEvent, nowMillis: Long): Boolean {
        val event = update.event
        val session = AlertSession(update.hostId, event.sessionId)
        if (event.type == Wire.STATUS_CHANGE && event.status == Wire.RUNNING) interrupted.remove(session)
        if (event.isTerminalFailureOrCancel()) interrupted.add(session)
        if (session in interrupted || event.alertKind() != TaskAlertKind.COMPLETION) return false
        completedAt.entries.removeAll { (_, time) -> nowMillis - time >= 5_000L }
        if (session in completedAt) return false
        completedAt[session] = nowMillis
        return true
    }
}
