package com.androidagy.app.service

import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.repository.TaskAlertKind

internal const val ACTION_APPROVAL_DECISION = "com.androidagy.app.action.APPROVAL_DECISION"
internal const val EXTRA_HOST_ID = "hostId"
internal const val EXTRA_SESSION_ID = "sessionId"
internal const val EXTRA_PERMISSION_ID = "permissionId"
internal const val EXTRA_DECISION = "decision"
internal const val EXTRA_NOTIFICATION_TAG = "notificationTag"

internal data class ApprovalNotificationKey(val hostId: String, val sessionId: String, val permissionId: String) {
    val tag: String get() = "approval/$hostId/$sessionId/$permissionId"
}

internal enum class QuickApprovalDecision(val label: String, val value: String, val suffix: String) {
    ALLOW("允许", Wire.ALLOW_ONCE, "allow"),
    DENY("拒绝", Wire.DENY, "deny"),
}

internal data class ApprovalNotificationAction(val key: ApprovalNotificationKey, val decision: QuickApprovalDecision) {
    val requestCode: Int get() = "${key.tag}:${decision.suffix}".hashCode()

    fun extras(): Map<String, String> = mapOf(
        EXTRA_HOST_ID to key.hostId,
        EXTRA_SESSION_ID to key.sessionId,
        EXTRA_PERMISSION_ID to key.permissionId,
        EXTRA_DECISION to decision.value,
        EXTRA_NOTIFICATION_TAG to key.tag,
    )
}

internal fun quickApprovalDecisions(kind: TaskAlertKind): List<QuickApprovalDecision> =
    if (kind == TaskAlertKind.APPROVAL) QuickApprovalDecision.entries else emptyList()

internal fun parseApprovalNotificationAction(
    action: String?,
    getExtra: (String) -> String?,
): ApprovalNotificationAction? {
    if (action != ACTION_APPROVAL_DECISION) return null
    val host = getExtra(EXTRA_HOST_ID)?.takeIf(String::isNotBlank) ?: return null
    val session = getExtra(EXTRA_SESSION_ID)?.takeIf(String::isNotBlank) ?: return null
    val permission = getExtra(EXTRA_PERMISSION_ID)?.takeIf(String::isNotBlank) ?: return null
    val decision = getExtra(EXTRA_DECISION)
    val quickDecision = QuickApprovalDecision.entries.firstOrNull { it.value == decision } ?: return null
    val key = ApprovalNotificationKey(host, session, permission)
    if (getExtra(EXTRA_NOTIFICATION_TAG) != key.tag) return null
    return ApprovalNotificationAction(key, quickDecision)
}
