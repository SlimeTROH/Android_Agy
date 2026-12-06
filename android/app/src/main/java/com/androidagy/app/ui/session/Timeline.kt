package com.androidagy.app.ui.session

import androidx.compose.foundation.clickable
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.Build
import androidx.compose.material.icons.rounded.ExpandLess
import androidx.compose.material.icons.rounded.ExpandMore
import androidx.compose.material.icons.rounded.Psychology
import androidx.compose.material.icons.rounded.Schedule
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.androidagy.app.data.protocol.ProtocolJson
import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.UsageDisplay
import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.repository.cleanUserPrompt
import com.androidagy.app.data.repository.approvalDetails
import com.androidagy.app.data.repository.isUnconfirmedUserMessage
import com.androidagy.app.ui.attachments.SentAttachment
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.longOrNull

private const val ErrorSummaryLimit = 240
private const val ExpandedDetailLimit = 8_000
private val detailWhitespace = Regex("[\\s\\p{Z}]+")

internal fun summarizeErrorDetail(raw: String): String {
    val body = raw.trimStart()
    val json = if (body.startsWith('{')) {
        runCatching { ProtocolJson.parseToJsonElement(body) as? JsonObject }.getOrNull()
    } else null
    val message = sequenceOf("error", "message").mapNotNull { key ->
        (json?.get(key) as? JsonPrimitive)?.takeIf { it.isString }?.content?.takeIf(String::isNotBlank)
    }.firstOrNull() ?: body.lineSequence().firstOrNull(String::isNotBlank).orEmpty()
    val compact = message.replace(detailWhitespace, " ").trim()
    return if (compact.length > ErrorSummaryLimit) compact.take(ErrorSummaryLimit - 1).trimEnd() + "…" else compact
}

internal fun TimelineEvent.isVisibleInTimeline(): Boolean = when (type) {
    Wire.USAGE_UPDATE -> false
    Wire.STATUS_CHANGE -> !title.isNullOrBlank()
    Wire.PLAN_UPDATE -> taskChecklist() != null
    else -> true
}

private val toolProgressEvents = setOf(Wire.USER_MESSAGE, Wire.DONE, Wire.TEXT_DELTA, Wire.PLAN_UPDATE)

private fun TimelineEvent.toolKey() = Triple(sessionId, engine, toolCallId)

private fun TimelineEvent.isWorkingTool() = status == "pending" || status == "in_progress"

private fun TimelineEvent.isFailedTool() = type == Wire.ERROR || status.equals("failed", true) || status.equals("error", true)

internal fun reconcileToolCallStatuses(timeline: List<TimelineEvent>, running: Boolean): List<TimelineEvent> {
    val updates = timeline.withIndex().filter { it.value.type == Wire.TOOL_UPDATE }
    val keyedStatuses = updates.filter { !it.value.toolCallId.isNullOrBlank() && !it.value.status.isNullOrBlank() }
        .associateBy { it.value.toolKey() }
    val resultSteps = updates.mapNotNull { (_, event) ->
        event.stepIndex?.let { Triple(event.sessionId, event.engine, it) }
    }.toHashSet()
    val assignedResults = hashSetOf<Int>()

    return timeline.mapIndexed { index, call ->
        if (call.type != Wire.TOOL_CALL || !call.isWorkingTool()) return@mapIndexed call

        val update = keyedStatuses[call.toolKey()]?.takeIf { it.index > index }
        if (update != null) return@mapIndexed call.copy(status = update.value.status)

        // Desktop only keeps stepIndex on the first tool call in a planner batch.
        val step = call.stepIndex ?: call.toolCallId?.takeIf { call.engine == Wire.DESKTOP }
            ?.substringBeforeLast('.', missingDelimiterValue = "")?.toLongOrNull()
        var advanced = false
        var failed = false
        for (nextIndex in index + 1 until timeline.size) {
            val next = timeline[nextIndex]
            if (next.sessionId != call.sessionId || step != null && step == next.stepIndex && next.engine == call.engine) continue
            if (next.type in toolProgressEvents && !next.isUnconfirmedUserMessage()) {
                advanced = true
                break
            }
            if (next.type == Wire.TOOL_UPDATE) advanced = true
            if (next.engine != call.engine || (next.type != Wire.TOOL_UPDATE && next.type != Wire.ERROR)) continue

            // A Desktop failure can be reported both as a tool result and as an error card.
            if (next.type == Wire.ERROR && next.stepIndex?.let { Triple(next.sessionId, next.engine, it) in resultSteps } == true) continue
            val matches = if (next.toolCallId.isNullOrBlank()) {
                next.title.isNullOrBlank() || next.title == call.title
            } else next.toolCallId == call.toolCallId
            if (!matches || next.isWorkingTool() || !assignedResults.add(nextIndex)) continue

            // Unkeyed results follow their planner calls in order. Assign each
            // only once so a failed result doesn't mark every sibling as failed.
            advanced = true
            failed = next.isFailedTool()
            break
        }

        val status = when {
            failed -> "failed"
            advanced || !running -> "completed"
            else -> call.status
        }
        if (status == call.status) call else call.copy(status = status)
    }
}

@Composable
internal fun TimelineEntry(
    event: TimelineEvent,
    onFile: (String) -> Unit,
    revealedLength: Int? = null,
    isStreaming: Boolean = false,
    pendingPermission: TimelineEvent? = null,
    canAct: Boolean = false,
    onOpenPermission: (String) -> Unit = {},
    onQuickPermissionDecision: (String, String) -> Unit = { _, _ -> },
) {
    when (event.type) {
        Wire.USER_MESSAGE -> UserMessage(event, onFile)
        Wire.THOUGHT_DELTA -> {
            val rendered = event.visibleBodyText(revealedLength, isStreaming)
            ExpandableEntry(
                title = if (isStreaming) "正在思考…" else "思考过程",
                icon = Icons.Rounded.Psychology,
            ) { Markdown(rendered) }
        }
        Wire.TEXT_DELTA -> {
            val rendered = event.visibleBodyText(revealedLength, isStreaming)
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Markdown(rendered, onFile)
                if (!isStreaming) {
                    TimelineFileChips(event, onFile)
                    TokenStats(event)
                }
            }
        }
        Wire.TOOL_CALL, Wire.TOOL_UPDATE -> Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            ToolEntry(event)
            TimelineFileChips(event, onFile)
        }
        Wire.DIFF -> {
            val patch = remember(event.text, event.data) { readDiff(event.text, event.data) }
            if (patch != null) DiffPanel(patch, title = event.title)
            else if (event.bodyText().isNotBlank()) CodePanel(event.title ?: "Diff", event.bodyText())
        }
        Wire.PERMISSION_REQUEST -> if (pendingPermission != null) {
            PendingPermissionCard(pendingPermission, canAct, onOpenPermission, onQuickPermissionDecision)
        } else {
            val details = remember(event) { event.approvalDetails() }
            TimelineNote(if (details.isQuestion) "选择请求" else "工具审批请求", event, details = details.summary)
        }
        Wire.PERMISSION_RESPONSE -> TimelineNote("审批 · ${event.decision.permissionLabel()}", event, details = event.approvalReason())
        Wire.STATUS_CHANGE -> if (event.isVisibleInTimeline()) TimelineNote(event.status.statusLabel(), event, details = event.title)
        Wire.USAGE_UPDATE -> Unit
        Wire.ERROR -> TimelineNote("错误", event, details = event.bodyText().takeIf(String::isNotBlank), error = true)
        Wire.DONE -> {
            val reason = (event.data as? JsonObject).string("stopReason")
            val label = when {
                event.status == Wire.FAILED -> "任务失败"
                reason == "cancelled" || reason == "canceled" -> "任务已停止"
                else -> "任务完成"
            }
            TimelineNote(label, event, details = reason.stopReasonLabel(), error = event.status == Wire.FAILED)
        }
        else -> if (event.bodyText().isNotBlank()) TimelineNote(event.type, event, details = event.bodyText())
    }
}

@Composable
private fun UserMessage(event: TimelineEvent, onFile: (String) -> Unit) {
    val colors = MaterialTheme.colorScheme
    val attachments = remember(event.data) { event.attachments }
    val waiting = event.status == "pending" || event.status == "queued"
    Row(Modifier.fillMaxWidth().padding(start = 48.dp), horizontalArrangement = Arrangement.End) {
        Surface(
            shape = RoundedCornerShape(topStart = 20.dp, topEnd = 20.dp, bottomStart = 20.dp, bottomEnd = 6.dp),
            color = colors.primaryContainer,
            contentColor = colors.onPrimaryContainer,
        ) {
            Column(Modifier.padding(horizontal = 14.dp, vertical = 10.dp), verticalArrangement = Arrangement.spacedBy(7.dp)) {
                val text = (if (attachments.isEmpty()) event.bodyText() else event.text.orEmpty()).cleanUserPrompt()
                if (text.isNotBlank()) SelectionContainer {
                    Text(text, style = MaterialTheme.typography.bodyLarge)
                }
                attachments.forEach { SentAttachment(it, onFile) }
                if (waiting) {
                    val tint = colors.onPrimaryContainer.copy(alpha = 0.72f)
                    Row(Modifier.align(Alignment.End), horizontalArrangement = Arrangement.spacedBy(4.dp),
                        verticalAlignment = Alignment.CenterVertically) {
                        Icon(Icons.Rounded.Schedule, contentDescription = null, modifier = Modifier.size(12.dp), tint = tint)
                        Text("等待中", color = tint, style = MaterialTheme.typography.labelSmall)
                    }
                } else if (event.status == "failed") {
                    Text("发送失败", Modifier.align(Alignment.End), color = colors.error, style = MaterialTheme.typography.labelSmall)
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun PendingPermissionCard(
    event: TimelineEvent,
    canAct: Boolean,
    onOpen: (String) -> Unit,
    onDecision: (String, String) -> Unit,
) {
    val id = event.permissionId ?: return
    val details = remember(event) { event.approvalDetails() }
    val colors = MaterialTheme.colorScheme
    Surface(
        onClick = { onOpen(id) },
        modifier = Modifier.fillMaxWidth(),
        shape = RoundedCornerShape(12.dp),
        color = colors.tertiaryContainer,
        contentColor = colors.onTertiaryContainer,
        border = BorderStroke(1.dp, colors.tertiary.copy(alpha = 0.35f)),
    ) {
        Column(Modifier.padding(horizontal = 12.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text(details.heading, style = MaterialTheme.typography.labelLarge)
            Text(details.summary, style = MaterialTheme.typography.bodyMedium,
                fontFamily = if (details.command != null || details.path != null) FontFamily.Monospace else FontFamily.Default,
                maxLines = 4, overflow = TextOverflow.Ellipsis)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                if (!details.isQuestion) {
                    TextButton(enabled = canAct && details.canAllowOnce, onClick = { onDecision(id, Wire.ALLOW_ONCE) }) { Text("允许一次") }
                    TextButton(enabled = canAct && details.canDeny, onClick = { onDecision(id, Wire.DENY) }) { Text("拒绝") }
                }
                TextButton(onClick = { onOpen(id) }) { Text(if (details.isQuestion) "去选择" else "详情") }
            }
        }
    }
}

@Composable
private fun ToolEntry(event: TimelineEvent) {
    val objectData = event.data as? JsonObject
    val arguments = objectData?.get("rawInput") ?: objectData?.get("arguments") ?: objectData?.get("args")
    val output = objectData?.get("rawOutput") ?: objectData?.get("output") ?: objectData?.get("content")
    val dataWithoutNativeFrame = event.data.takeUnless { objectData.string("sessionUpdate") != null }
    val title = event.title?.takeIf(String::isNotBlank) ?: objectData.string("title") ?: objectData.string("name") ?: "工具调用"
    ExpandableEntry(title, event.status?.takeIf(String::isNotBlank)?.statusLabel(), icon = Icons.Rounded.Build) {
        val input = arguments ?: dataWithoutNativeFrame.takeIf { event.type == Wire.TOOL_CALL }
        val result = output ?: dataWithoutNativeFrame.takeIf { event.type == Wire.TOOL_UPDATE }
        if (input != null && input != JsonNull) CodePanel("参数", input.displayText())
        if (!event.text.isNullOrBlank()) CodePanel("输出", event.text)
        if (result != null && result != JsonNull) {
            val withoutDiff = if (result is JsonArray) JsonArray(result.filter { (it as? JsonObject).string("type") != Wire.DIFF }) else result
            if (withoutDiff !is JsonArray || withoutDiff.isNotEmpty()) CodePanel("结果", withoutDiff.displayText())
        }
        TokenStats(event)
    }
}

@Composable
private fun ExpandableEntry(
    title: String,
    badge: String? = null,
    icon: ImageVector? = null,
    body: @Composable () -> Unit,
) {
    var expanded by rememberSaveable { mutableStateOf(false) }
    val colors = MaterialTheme.colorScheme
    Surface(
        Modifier.fillMaxWidth()
            .clickable(role = Role.Button, onClickLabel = if (expanded) "收起" else "展开") { expanded = !expanded },
        shape = RoundedCornerShape(12.dp),
        color = colors.surfaceContainerLow,
    ) {
        Column {
            Row(
                Modifier
                    .fillMaxWidth()
                    .heightIn(min = 38.dp)
                    .padding(horizontal = 12.dp, vertical = 7.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(7.dp),
            ) {
                if (icon != null) {
                    Icon(icon, contentDescription = null, tint = colors.onSurfaceVariant, modifier = Modifier.size(15.dp))
                }
                Text(
                    title,
                    Modifier.weight(1f),
                    maxLines = if (expanded) 3 else 1,
                    overflow = TextOverflow.Ellipsis,
                    style = MaterialTheme.typography.labelLarge,
                    color = colors.onSurface,
                )
                if (badge != null) SessionTag(badge)
                Icon(
                    if (expanded) Icons.Rounded.ExpandLess else Icons.Rounded.ExpandMore,
                    contentDescription = if (expanded) "收起" else "展开",
                    tint = colors.onSurfaceVariant,
                    modifier = Modifier.size(18.dp),
                )
            }
            if (expanded) {
                HorizontalDivider(color = colors.outlineVariant, thickness = 0.5.dp)
                Column(Modifier.padding(12.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) { body() }
            }
        }
    }
}

@Composable
private fun TimelineNote(label: String, event: TimelineEvent, details: String? = null, error: Boolean = false) {
    val colors = MaterialTheme.colorScheme
    val foreground = if (error) colors.onErrorContainer else colors.onSurfaceVariant
    val detail = details?.takeIf(String::isNotBlank)
    val collapsible = detail != null && (error || detail.length > 180 || detail.count { it == '\n' } >= 3)
    var expanded by rememberSaveable(detail) { mutableStateOf(false) }
    Surface(
        Modifier.fillMaxWidth().then(
            if (collapsible) Modifier.clickable(role = Role.Button, onClickLabel = if (expanded) "收起" else "展开详情") {
                expanded = !expanded
            } else Modifier
        ),
        shape = RoundedCornerShape(10.dp),
        color = if (error) colors.errorContainer else colors.surfaceContainerLow,
        contentColor = foreground,
    ) {
        Column(Modifier.padding(horizontal = 12.dp, vertical = 7.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Row(
                Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                SessionTag(
                    label,
                    container = if (error) colors.error else colors.surfaceContainerHigh,
                    foreground = if (error) colors.onError else foreground,
                )
                if (error && !event.errorCode.isNullOrBlank()) {
                    Text(
                        event.errorCode,
                        Modifier.weight(1f, fill = collapsible),
                        style = MaterialTheme.typography.labelSmall,
                        fontFamily = FontFamily.Monospace,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                } else if (collapsible) {
                    Spacer(Modifier.weight(1f))
                }
                if (collapsible && detail != null) {
                    TextButton(
                        onClick = { expanded = !expanded },
                        contentPadding = PaddingValues(horizontal = 8.dp, vertical = 2.dp),
                    ) { Text(if (expanded) "收起" else "展开详情") }
                    if (expanded) CopyButton(label, detail)
                }
            }
            if (detail != null) {
                if (collapsible && !expanded) {
                    val preview = remember(detail) { summarizeErrorDetail(detail) }
                    Text(
                        preview,
                        style = MaterialTheme.typography.bodySmall,
                        maxLines = 3,
                        overflow = TextOverflow.Ellipsis,
                    )
                } else {
                    val truncated = detail.length > ExpandedDetailLimit
                    val body = remember(detail) {
                        detail.take(ExpandedDetailLimit).let { visible ->
                            if (truncated && visible.last().isHighSurrogate()) visible.dropLast(1) else visible
                        }
                    }
                    SelectionContainer(
                        modifier = if (collapsible) Modifier.heightIn(max = 320.dp).verticalScroll(rememberScrollState())
                            else Modifier,
                    ) { Text(body, style = MaterialTheme.typography.bodySmall) }
                    if (truncated) {
                        Text(
                            "…（内容过长已截断，共 ${detail.length} 字符，可点复制获取完整内容）",
                            style = MaterialTheme.typography.labelSmall,
                            color = foreground.copy(alpha = 0.8f),
                        )
                    }
                }
            }
            TokenStats(event, color = foreground)
        }
    }
}

@Composable
private fun TokenStats(event: TimelineEvent, color: Color = MaterialTheme.colorScheme.onSurfaceVariant) {
    val measured = UsageDisplay.footer(event.usage)
    if (measured != null) {
        Text(measured, color = color, style = MaterialTheme.typography.labelSmall)
        return
    }
    val usage = (event.data as? JsonObject)?.get("usage") as? JsonObject
    val input = event.inputTokens ?: (usage?.get("inputTokens") as? JsonPrimitive)?.longOrNull
    val output = event.outputTokens ?: (usage?.get("outputTokens") as? JsonPrimitive)?.longOrNull
    if (input != null || output != null) {
        val counters = listOfNotNull(input?.let { "输入 $it" }, output?.let { "输出 $it" })
        Text("Token · ${counters.joinToString(" · ")}", color = color, style = MaterialTheme.typography.labelSmall)
    }
}

internal fun TimelineEvent.bodyText() = text?.takeIf(String::isNotEmpty) ?: data?.displayText().orEmpty()

private fun TimelineEvent.visibleBodyText(revealedLength: Int?, isStreaming: Boolean): String {
    val full = bodyText()
    if (revealedLength == null || revealedLength >= full.length) {
        return if (isStreaming && full.isNotEmpty()) "$full ▍" else full
    }
    val safeEnd = revealedLength.coerceIn(0, full.length)
    return full.substring(0, safeEnd) + "▍"
}

private fun String?.permissionLabel() = when (this) {
    Wire.ALLOW_ONCE -> "允许一次"
    Wire.ALLOW_SESSION -> "本会话自动放行"
    Wire.DENY -> "已拒绝"
    null, "" -> "已处理"
    else -> this
}

private fun TimelineEvent.approvalReason(): String? {
    val message = (data as? JsonObject)?.string("reason") ?: text
    return message?.takeIf(String::isNotBlank)
}

private fun String?.stopReasonLabel(): String? = when (this) {
    null, "", "end_turn", "cancelled", "canceled" -> null
    "max_tokens" -> "已达到输出长度上限"
    "refusal" -> "模型拒绝了该请求"
    else -> this
}
