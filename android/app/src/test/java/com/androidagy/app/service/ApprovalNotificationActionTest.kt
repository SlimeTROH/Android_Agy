package com.androidagy.app.service

import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.repository.TaskAlertKind
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class ApprovalNotificationActionTest {
    private val pending = ApprovalNotificationKey("pc", "session-2", "permission-1")

    @Test
    fun onlyApprovalAlertsAttachQuickDecisions() {
        val actions = quickApprovalDecisions(TaskAlertKind.APPROVAL)
        assertEquals(listOf("允许" to Wire.ALLOW_ONCE, "拒绝" to Wire.DENY), actions.map { it.label to it.value })
        assertTrue(quickApprovalDecisions(TaskAlertKind.CHOICE).isEmpty())
        assertTrue(quickApprovalDecisions(TaskAlertKind.COMPLETION).isEmpty())
    }

    @Test
    fun bothDecisionsRoundTripExtrasAndUseSeparateRequestCodes() {
        val allow = ApprovalNotificationAction(pending, QuickApprovalDecision.ALLOW)
        val deny = ApprovalNotificationAction(pending, QuickApprovalDecision.DENY)
        assertEquals("${pending.tag}:allow".hashCode(), allow.requestCode)
        assertEquals("${pending.tag}:deny".hashCode(), deny.requestCode)
        assertNotEquals(allow.requestCode, deny.requestCode)
        for (action in listOf(allow, deny)) {
            val extras = action.extras()
            assertEquals(pending.tag, extras[EXTRA_NOTIFICATION_TAG])
            assertEquals(action, parseApprovalNotificationAction(ACTION_APPROVAL_DECISION, extras::get))
        }
    }

    @Test
    fun unrelatedOrIncompleteIntentsCannotResolveAnApproval() {
        val extras = ApprovalNotificationAction(pending, QuickApprovalDecision.ALLOW).extras()
        assertNull(parseApprovalNotificationAction("other", extras::get))
        val invalidInputs = listOf(
            extras - EXTRA_PERMISSION_ID,
            extras + (EXTRA_HOST_ID to " "),
            extras + (EXTRA_DECISION to Wire.ALLOW_SESSION),
            extras + (EXTRA_NOTIFICATION_TAG to "approval/other/session-2/permission-1"),
        )
        for (invalid in invalidInputs) {
            assertNull(parseApprovalNotificationAction(ACTION_APPROVAL_DECISION, invalid::get))
        }
    }
}
