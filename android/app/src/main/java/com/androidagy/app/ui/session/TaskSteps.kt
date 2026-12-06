package com.androidagy.app.ui.session

import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.CheckCircle
import androidx.compose.material.icons.rounded.Checklist
import androidx.compose.material.icons.rounded.ErrorOutline
import androidx.compose.material.icons.rounded.ExpandLess
import androidx.compose.material.icons.rounded.ExpandMore
import androidx.compose.material.icons.rounded.RadioButtonUnchecked
import androidx.compose.material.icons.rounded.RemoveCircleOutline
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.androidagy.app.data.protocol.ProtocolJson
import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.repository.isUnconfirmedUserMessage
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive

internal enum class TaskStepStatus(val wireName: String) {
    PENDING("pending"), IN_PROGRESS("in_progress"), DONE("done"), FAILED("failed"), SKIPPED("skipped")
}

internal data class TaskStep(val title: String, val status: TaskStepStatus)

internal data class TaskChecklist(val steps: List<TaskStep>) {
    fun isActive(running: Boolean): Boolean =
        steps.any { it.status == TaskStepStatus.IN_PROGRESS || (running && it.status == TaskStepStatus.PENDING) }
}

private fun parseStepStatus(value: String?): TaskStepStatus = when (value?.trim()?.lowercase()) {
    "in_progress", "running" -> TaskStepStatus.IN_PROGRESS
    "done", "completed" -> TaskStepStatus.DONE
    "failed", "error" -> TaskStepStatus.FAILED
    "skipped", "canceled", "cancelled" -> TaskStepStatus.SKIPPED
    else -> TaskStepStatus.PENDING
}

private fun JsonElement?.decoded(): JsonElement? = if (this is JsonPrimitive && isString) {
    runCatching { ProtocolJson.parseToJsonElement(content) }.getOrNull()
} else this

private fun JsonObject.stringValue(key: String): String? =
    (this[key] as? JsonPrimitive)?.takeIf { it.isString }?.content

private fun JsonElement?.stepArray(): JsonArray? = when (val value = decoded()) {
    is JsonObject -> value["steps"].decoded() as? JsonArray
    is JsonArray -> value
    else -> null
}

internal fun TimelineEvent.taskChecklist(): TaskChecklist? {
    if (type != Wire.PLAN_UPDATE && (type != Wire.TOOL_CALL || title != "update_steps")) return null
    val payload = data.decoded()
    val steps = payload.stepArray() ?: (payload as? JsonObject)?.let { obj ->
        sequenceOf("args", "arguments", "rawInput").firstNotNullOfOrNull { obj[it].stepArray() }
    } ?: return null
    return TaskChecklist(steps.mapNotNull { element ->
        val step = element as? JsonObject ?: return@mapNotNull null
        val title = step.stringValue("title")?.takeIf(String::isNotBlank) ?: return@mapNotNull null
        TaskStep(title, parseStepStatus(step.stringValue("status")))
    })
}

internal fun consolidateTaskChecklists(timeline: List<TimelineEvent>): List<TimelineEvent> {
    val consolidated = mutableListOf<TimelineEvent>()
    var anchor: Int? = null
    var sessionId: String? = null
    for (event in timeline) {
        val startedTurn = event.type == Wire.USER_MESSAGE && !event.isUnconfirmedUserMessage()
        if (event.sessionId != sessionId || startedTurn || event.type == Wire.DONE) {
            anchor = null
            sessionId = event.sessionId
        }
        val checklist = event.taskChecklist()
        if (checklist == null) {
            consolidated += event
            continue
        }
        val existing = anchor
        val identity = existing?.let(consolidated::get) ?: event
        val latest = identity.copy(
            status = if (checklist.isActive(running = true)) "in_progress" else "completed",
            data = JsonObject(mapOf("steps" to JsonArray(checklist.steps.map { step ->
                JsonObject(mapOf("title" to JsonPrimitive(step.title), "status" to JsonPrimitive(step.status.wireName)))
            }))),
        )
        if (existing == null) {
            anchor = consolidated.size
            consolidated += latest
        } else {
            consolidated[existing] = latest
        }
    }
    return consolidated
}

internal fun activeTaskChecklistIndex(timeline: List<TimelineEvent>, running: Boolean): Int? {
    for (index in timeline.indices.reversed()) {
        val checklist = timeline[index].taskChecklist() ?: continue
        return index.takeIf { checklist.isActive(running) }
    }
    return null
}

internal fun shouldPinTaskChecklist(
    activeLazyIndex: Int?,
    minVisibleIndex: Int?,
    maxVisibleIndex: Int?,
    inlineTopY: Float?,
    topPinThresholdPx: Float = 0f,
): Boolean {
    if (activeLazyIndex == null || minVisibleIndex == null || maxVisibleIndex == null) return false
    return when {
        activeLazyIndex > maxVisibleIndex -> true
        activeLazyIndex < minVisibleIndex -> false
        else -> inlineTopY != null && inlineTopY <= topPinThresholdPx
    }
}

@Composable
internal fun TaskChecklistCard(
    checklist: TaskChecklist,
    expanded: Boolean,
    onToggle: () -> Unit,
    modifier: Modifier = Modifier,
    running: Boolean = false,
    scrollState: ScrollState = rememberScrollState(),
) {
    val colors = MaterialTheme.colorScheme
    val active = checklist.isActive(running)
    val failed = checklist.steps.any { it.status == TaskStepStatus.FAILED }
    val finished = checklist.steps.count { it.status != TaskStepStatus.PENDING && it.status != TaskStepStatus.IN_PROGRESS }
    val activeStep = checklist.steps.firstOrNull { it.status == TaskStepStatus.IN_PROGRESS }
        ?: checklist.steps.firstOrNull { running && it.status == TaskStepStatus.PENDING }
    val statusLabel = when {
        active -> "进行中"
        failed -> "失败"
        else -> "已完成"
    }
    val statusColor = when {
        active -> colors.tertiary
        failed -> colors.error
        else -> colors.onSurfaceVariant
    }
    Surface(
        onClick = onToggle,
        modifier = modifier.fillMaxWidth(),
        shape = RoundedCornerShape(12.dp),
        color = colors.surfaceContainer,
        shadowElevation = 2.dp,
    ) {
        Column {
            Row(
                Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 9.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(7.dp),
            ) {
                Icon(Icons.Rounded.Checklist, contentDescription = null, tint = colors.primary, modifier = Modifier.size(20.dp))
                Text("任务列表", style = MaterialTheme.typography.titleSmall, maxLines = 1)
                Text("$finished/${checklist.steps.size}", style = MaterialTheme.typography.labelSmall, color = colors.onSurfaceVariant)
                if (!expanded && activeStep != null) {
                    Text(activeStep.title, Modifier.weight(1f), style = MaterialTheme.typography.labelMedium,
                        maxLines = 1, overflow = TextOverflow.Ellipsis)
                } else {
                    Spacer(Modifier.weight(1f))
                }
                Surface(shape = RoundedCornerShape(5.dp), color = statusColor.copy(alpha = 0.12f)) {
                    Text(statusLabel, Modifier.padding(horizontal = 5.dp, vertical = 2.dp),
                        style = MaterialTheme.typography.labelSmall, color = statusColor, maxLines = 1)
                }
                Icon(
                    if (expanded) Icons.Rounded.ExpandLess else Icons.Rounded.ExpandMore,
                    contentDescription = if (expanded) "收起任务列表" else "展开任务列表",
                    tint = colors.onSurfaceVariant,
                    modifier = Modifier.size(18.dp),
                )
            }
            if (expanded && checklist.steps.isNotEmpty()) {
                HorizontalDivider(color = colors.outlineVariant)
                Column(
                    Modifier.fillMaxWidth().heightIn(max = 220.dp).verticalScroll(scrollState)
                        .padding(horizontal = 12.dp, vertical = 10.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    checklist.steps.forEach { step -> TaskStepRow(step) }
                }
            }
            HorizontalDivider(color = colors.outlineVariant)
        }
    }
}

@Composable
private fun TaskStepRow(step: TaskStep) {
    val colors = MaterialTheme.colorScheme
    val inProgress = step.status == TaskStepStatus.IN_PROGRESS
    val textColor = when (step.status) {
        TaskStepStatus.DONE, TaskStepStatus.SKIPPED -> colors.onSurfaceVariant
        TaskStepStatus.FAILED -> colors.error
        else -> colors.onSurface
    }
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        val iconSize = Modifier.size(16.dp)
        when (step.status) {
            TaskStepStatus.IN_PROGRESS -> CircularProgressIndicator(iconSize, color = colors.tertiary, strokeWidth = 2.dp)
            TaskStepStatus.DONE -> Icon(Icons.Rounded.CheckCircle, "已完成", iconSize, tint = colors.primary)
            TaskStepStatus.PENDING -> Icon(Icons.Rounded.RadioButtonUnchecked, "待处理", iconSize, tint = colors.onSurfaceVariant)
            TaskStepStatus.FAILED -> Icon(Icons.Rounded.ErrorOutline, "失败", iconSize, tint = colors.error)
            TaskStepStatus.SKIPPED -> Icon(Icons.Rounded.RemoveCircleOutline, "已跳过", iconSize, tint = colors.onSurfaceVariant)
        }
        Text(
            step.title,
            style = MaterialTheme.typography.bodySmall,
            color = textColor,
            fontWeight = if (inProgress) FontWeight.SemiBold else null,
            textDecoration = if (step.status == TaskStepStatus.SKIPPED) TextDecoration.LineThrough else null,
        )
    }
}
