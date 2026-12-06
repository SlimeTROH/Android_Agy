package com.androidagy.app.data.repository

import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.Wire
import java.time.Duration
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull

private val userPromptMetadata = Regex(
    """<(ADDITIONAL_METADATA|USER_SETTINGS_CHANGE|SYSTEM_MESSAGE|CONTEXT_SUMMARY)>.*?</\1>""",
    RegexOption.DOT_MATCHES_ALL,
)
private val mirroredPromptWindow = Duration.ofSeconds(15)
private val legacyAttachmentTail = Regex(
    """(?:^|(?:\r?\n){2})\s*AndroidAgy attachments \(saved on this PC\):\r?\n\s*\{.*\}\s*$""",
    RegexOption.DOT_MATCHES_ALL,
)
private val desktopAttachmentTail = Regex(
    """(?:^|(?:\r?\n){2})\s*(?:\[附件: [^\r\n]+] (?:[A-Za-z]:[\\/]|\\\\|/)[^\r\n]+(?:\r?\n|$))+\s*$""",
)

internal fun String.cleanUserPrompt(): String {
    val open = "<USER_REQUEST>"
    val start = indexOf(open)
    val end = lastIndexOf("</USER_REQUEST>")
    val prompt = if (start >= 0 && end >= start + open.length) {
        substring(start + open.length, end)
    } else {
        replace(userPromptMetadata, "")
    }
    return prompt.replace(legacyAttachmentTail, "").replace(desktopAttachmentTail, "").trim()
}

private fun TimelineEvent.promptText(): String =
    (text?.takeIf(String::isNotEmpty) ?: (data as? JsonPrimitive)?.contentOrNull).orEmpty().cleanUserPrompt()

private data class StepKey(val sessionId: String, val engine: String, val type: String, val index: Long)

private fun TimelineEvent.stepKey(): StepKey? = stepIndex?.let { StepKey(sessionId, engine, type, it) }

internal fun prependTimelineHistory(older: List<TimelineEvent>, newer: List<TimelineEvent>): List<TimelineEvent> {
    val known = newer.toHashSet()
    val steps = newer.mapNotNull(TimelineEvent::stepKey).toHashSet()
    return older.filterNot { it in known || it.stepKey() in steps } + newer
}

internal fun earlierHistoryPrefix(
    current: List<TimelineEvent>,
    currentStart: Int,
    latest: List<TimelineEvent>,
    latestStart: Int?,
): List<TimelineEvent> {
    val anchor = latestStart?.minus(currentStart) ?: return emptyList()
    if (anchor !in 1 until current.size) return emptyList()
    val first = latest.firstOrNull() ?: return emptyList()
    val matching = current[anchor]
    if (matching == first || first.stepKey()?.let { it == matching.stepKey() } == true) {
        return current.take(anchor)
    }
    return emptyList()
}

private fun TimelineEvent.duplicatesUserMessage(other: TimelineEvent, allowUntimedMirror: Boolean): Boolean {
    if (sessionId != other.sessionId) return false
    val time = timestamp(timestamp)
    val otherTime = timestamp(other.timestamp)
    val matchTime = when {
        engine == other.engine -> time != null && time == otherTime
        time == null || otherTime == null -> allowUntimedMirror
        else -> Duration.between(time, otherTime).abs() <= mirroredPromptWindow
    }
    return matchTime && promptText() == other.promptText() &&
        attachments.map { it.id } == other.attachments.map { it.id }
}

internal fun mergeTimelineHistory(
    history: List<TimelineEvent>,
    recent: List<TimelineEvent>,
    revision: Long,
    loadedRevision: Long,
    afterGap: Boolean,
): List<TimelineEvent> {
    val known = history.toHashSet()
    val steps = history.mapNotNull(TimelineEvent::stepKey).toHashSet()
    val newest = history.mapNotNull { timestamp(it.timestamp) }.maxOrNull()
    val historyPrompts = history.filter { it.type == Wire.USER_MESSAGE }
    val recentStart = revision - recent.size + 1L
    val tail = recent.filterIndexed { index, event ->
        if (event in known || event.stepKey() in steps) return@filterIndexed false
        val time = timestamp(event.timestamp)
        val keep = when {
            history.isEmpty() && !afterGap -> true
            newest != null && time != null -> time > newest
            else -> recentStart + index > loadedRevision
        }
        keep && (event.type != Wire.USER_MESSAGE ||
            historyPrompts.none { event.duplicatesUserMessage(it, allowUntimedMirror = false) })
    }
    return history + tail
}

data class TimelineState(
    val timeline: List<TimelineEvent> = emptyList(),
    val pending: List<TimelineEvent> = emptyList(),
)

object TimelineCoalescer {
    fun reduce(events: Iterable<TimelineEvent>): TimelineState = events.fold(TimelineState(), ::append)

    fun append(state: TimelineState, event: TimelineEvent): TimelineState {
        if (event.type == Wire.USAGE_UPDATE) return state
        val items = state.timeline
        val step = event.stepKey()
        if (step != null && items.any { it.stepKey() == step }) return state
        if (event.type == Wire.PERMISSION_REQUEST && event.permissionId != null &&
            state.pending.any { it.sessionId == event.sessionId && it.permissionId == event.permissionId }
        ) return state
        if (event.type == Wire.USER_MESSAGE) {
            val lastPrompt = items.lastOrNull { it.type == Wire.USER_MESSAGE && it.sessionId == event.sessionId }
            if (lastPrompt?.duplicatesUserMessage(event, allowUntimedMirror = true) == true) return state
        }
        val previous = items.lastOrNull()
        val timeline = when {
            previous != null && mergesText(previous, event) ->
                items.dropLast(1) + previous.copy(
                    text = previous.text.orEmpty() + event.text.orEmpty(),
                    inputTokens = event.inputTokens ?: previous.inputTokens,
                    outputTokens = event.outputTokens ?: previous.outputTokens,
                    usage = event.usage ?: previous.usage,
                )
            event.type == Wire.TOOL_CALL || event.type == Wire.TOOL_UPDATE -> updateTool(items, event)
            else -> items + event
        }
        val pending = when {
            event.type == Wire.PERMISSION_REQUEST && !event.permissionId.isNullOrBlank() ->
                state.pending.filterNot { it.permissionId == event.permissionId } + event
            event.type == Wire.PERMISSION_RESPONSE -> state.pending.filterNot { it.permissionId == event.permissionId }
            event.type == Wire.DONE || event.type == Wire.STATUS_CHANGE && event.status == Wire.IDLE -> emptyList()
            else -> state.pending
        }
        return TimelineState(timeline, pending)
    }

    private fun mergesText(previous: TimelineEvent, next: TimelineEvent): Boolean =
        (next.type == Wire.THOUGHT_DELTA || next.type == Wire.TEXT_DELTA) && previous.type == next.type &&
            previous.sessionId == next.sessionId && previous.engine == next.engine &&
            previous.text != null && next.text != null && previous.data == null && next.data == null

    private fun updateTool(items: List<TimelineEvent>, event: TimelineEvent): List<TimelineEvent> {
        if (event.toolCallId.isNullOrBlank()) return items + event
        val index = items.indexOfLast { item ->
            item.sessionId == event.sessionId && item.toolCallId == event.toolCallId &&
                (item.type == Wire.TOOL_CALL || item.type == Wire.TOOL_UPDATE)
        }
        if (index == -1) return items + event
        val previous = items[index]
        return items.toMutableList().apply {
            this[index] = previous.copy(
                type = if (previous.type == Wire.TOOL_CALL || event.type == Wire.TOOL_CALL) Wire.TOOL_CALL else Wire.TOOL_UPDATE,
                text = event.text ?: previous.text,
                title = event.title ?: previous.title,
                status = event.status ?: previous.status,
                model = event.model ?: previous.model,
                inputTokens = event.inputTokens ?: previous.inputTokens,
                outputTokens = event.outputTokens ?: previous.outputTokens,
                usage = event.usage ?: previous.usage,
                data = mergeData(previous.data, event.data),
            )
        }
    }

    private fun mergeData(previous: JsonElement?, next: JsonElement?): JsonElement? =
        if (previous is JsonObject && next is JsonObject) JsonObject(previous + next) else next ?: previous
}
