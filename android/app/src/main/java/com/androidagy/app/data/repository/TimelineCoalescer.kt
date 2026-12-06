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
private val queuedPromptWindow = Duration.ofMinutes(10)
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

internal fun TimelineEvent.isUnconfirmedUserMessage(): Boolean =
    type == Wire.USER_MESSAGE && (awaitingUserEcho || status in setOf("pending", "queued", "failed"))

private fun TimelineEvent.matchesUserEcho(other: TimelineEvent): Boolean {
    if (type != Wire.USER_MESSAGE || other.type != Wire.USER_MESSAGE || sessionId != other.sessionId) return false
    if (stepKey()?.let { it == other.stepKey() } == true) return true
    val first = timestamp(timestamp) ?: return false
    val second = timestamp(other.timestamp) ?: return false
    if (Duration.between(first, second).abs() > queuedPromptWindow || promptText() != other.promptText()) return false
    val sent = attachments
    val echoed = other.attachments
    if (sent.map { it.id } == echoed.map { it.id }) return true
    // Native Desktop assigns new media IDs when it writes the transcript.
    return sent.size == echoed.size && sent.zip(echoed).all { (a, b) ->
        if (a.id == b.id) return@all true
        val native = listOf(a, b).firstOrNull { it.id.startsWith("desktop-media-") || it.id.startsWith("desktop-file-") }
            ?: return@all false
        a.kind == b.kind && a.mimeType.substringBefore(';') == b.mimeType.substringBefore(';') &&
            (a.name == b.name || native.name in setOf("image", "attachment"))
    }
}

private fun TimelineEvent.withUserMessageIdentity(previous: TimelineEvent): TimelineEvent =
    copy(localSendId = previous.localSendId ?: localSendId, data = data ?: previous.data)

private fun MutableList<TimelineEvent>.appendUserMessage(event: TimelineEvent): Boolean {
    val step = event.stepKey()
    val stepMatch = if (step == null) -1 else indexOfLast { it.stepKey() == step }
    val confirmed = !event.isUnconfirmedUserMessage()
    if (stepMatch >= 0 && !this[stepMatch].isUnconfirmedUserMessage()) return false
    if (!confirmed && event.localSendId != null) {
        if (any { it.localSendId == event.localSendId }) return false
        val queued = indexOfFirst { it.status == "queued" && it.localSendId == null && it.matchesUserEcho(event) }
        if (queued >= 0) {
            this[queued] = this[queued].withUserMessageIdentity(event).copy(awaitingUserEcho = true)
            return true
        }
    }

    val replace = when {
        confirmed || event.status == "queued" && event.localSendId == null -> {
            if (stepMatch >= 0) stepMatch else indexOfFirst {
                it.isUnconfirmedUserMessage() && (confirmed || it.localSendId != null && it.stepIndex == null) &&
                    it.matchesUserEcho(event)
            }
        }
        else -> -1
    }
    if (replace >= 0) {
        val old = this[replace]
        this[replace] = event.withUserMessageIdentity(old).copy(awaitingUserEcho = !confirmed && old.awaitingUserEcho)
        return true
    }
    if (stepMatch >= 0 || event.localSendId != null && any { it.localSendId == event.localSendId }) return false
    val previous = lastOrNull { it.type == Wire.USER_MESSAGE && it.sessionId == event.sessionId }
    if (confirmed && previous?.isUnconfirmedUserMessage() == false && previous.duplicatesUserMessage(event, true)) return false
    return add(event)
}

internal fun prependTimelineHistory(older: List<TimelineEvent>, newer: List<TimelineEvent>): List<TimelineEvent> {
    val known = newer.toHashSet()
    val steps = newer.mapNotNull(TimelineEvent::stepKey).toHashSet()
    val confirmedSteps = newer.filterNot(TimelineEvent::isUnconfirmedUserMessage).mapNotNull(TimelineEvent::stepKey).toHashSet()
    return older.filterNot { it in known || it.stepKey() in steps &&
        (it.isUnconfirmedUserMessage() || it.stepKey() in confirmedSteps) } + newer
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
    unconfirmed: List<TimelineEvent> = emptyList(),
): List<TimelineEvent> {
    val known = history.toHashSet()
    val persisted = history.filterNot(TimelineEvent::isUnconfirmedUserMessage)
    val steps = persisted.mapNotNull(TimelineEvent::stepKey).toHashSet()
    val newest = persisted.mapNotNull { timestamp(it.timestamp) }.maxOrNull()
    val historyPrompts = persisted.filter { it.type == Wire.USER_MESSAGE }
    val recentStart = revision - recent.size + 1L
    val tail = recent.filterIndexed { index, event ->
        if (event.isUnconfirmedUserMessage() || event in known || event.stepKey() in steps) return@filterIndexed false
        val time = timestamp(event.timestamp)
        val keep = when {
            history.isEmpty() && !afterGap -> true
            newest != null && time != null && time <= newest &&
                event.type == Wire.USER_MESSAGE && history.any { it.isUnconfirmedUserMessage() && it.matchesUserEcho(event) } -> true
            newest != null && time != null -> time > newest
            else -> recentStart + index > loadedRevision
        }
        keep && (event.type != Wire.USER_MESSAGE ||
            historyPrompts.none { event.duplicatesUserMessage(it, allowUntimedMirror = false) })
    }
    val combined = mutableListOf<TimelineEvent>()
    for (event in history + tail) {
        if (event.type == Wire.USER_MESSAGE) combined.appendUserMessage(event)
        else combined.add(event)
    }
    val inFlight = mutableListOf<TimelineEvent>()
    for (event in recent.filter(TimelineEvent::isUnconfirmedUserMessage) + unconfirmed) {
        inFlight.appendUserMessage(event)
    }
    val matched = mutableSetOf<Int>()
    for (message in inFlight) {
        val index = combined.indices.firstOrNull { i ->
            val real = combined[i]
            val requested = timestamp(message.timestamp)
            val received = timestamp(real.timestamp)
            i !in matched && !real.isUnconfirmedUserMessage() && message.matchesUserEcho(real) &&
                (message.stepKey()?.let { it == real.stepKey() } == true || requested == null || received == null ||
                    received >= requested.minus(mirroredPromptWindow))
        }
        if (index != null) {
            matched += index
            combined[index] = combined[index].withUserMessageIdentity(message)
        } else {
            combined.appendUserMessage(message)
        }
    }
    return combined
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
        if (event.type == Wire.USER_MESSAGE) {
            val timeline = items.toMutableList()
            return if (timeline.appendUserMessage(event)) state.copy(timeline = timeline) else state
        }
        val step = event.stepKey()
        if (step != null && items.any { it.stepKey() == step }) return state
        if (event.type == Wire.PERMISSION_REQUEST && event.permissionId != null) {
            if (items.any { it.type == Wire.PERMISSION_RESPONSE && it.sessionId == event.sessionId && it.permissionId == event.permissionId }) {
                return state
            }
            val index = items.indexOfLast { it.type == Wire.PERMISSION_REQUEST && it.sessionId == event.sessionId && it.permissionId == event.permissionId }
            if (index >= 0) {
                val updated = items.toMutableList().apply { this[index] = event }
                // Replayed requests that already left the queue remain historical.
                val pending = if (state.pending.any { it.sessionId == event.sessionId && it.permissionId == event.permissionId })
                    reducePendingApprovals(state.pending, event) else state.pending
                return state.copy(timeline = updated, pending = pending)
            }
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
        return TimelineState(timeline, reducePendingApprovals(state.pending, event))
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
