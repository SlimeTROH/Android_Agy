package com.androidagy.app.data.repository

import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.Wire
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject

data class TimelineState(
    val timeline: List<TimelineEvent> = emptyList(),
    val pending: List<TimelineEvent> = emptyList(),
)

object TimelineCoalescer {
    fun reduce(events: Iterable<TimelineEvent>): TimelineState = events.fold(TimelineState(), ::append)

    fun append(state: TimelineState, event: TimelineEvent): TimelineState {
        if (event.type == Wire.USAGE_UPDATE) return state
        val items = state.timeline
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
