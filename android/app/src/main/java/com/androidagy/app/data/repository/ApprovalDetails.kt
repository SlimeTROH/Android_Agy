package com.androidagy.app.data.repository

import com.androidagy.app.data.protocol.ProtocolJson
import com.androidagy.app.data.protocol.SessionSummary
import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.Wire
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull

internal data class ApprovalDetails(
    val kind: String?,
    val summary: String,
    val command: String?,
    val cwd: String?,
    val bypassSandbox: Boolean?,
    val path: String?,
    val action: String?,
    val target: String?,
    val description: String?,
    val arguments: JsonElement?,
    val canAllowOnce: Boolean,
    val canDeny: Boolean,
) {
    val isQuestion: Boolean get() = kind == "ask_question"
    val heading: String get() = when {
        isQuestion -> "等待选择"
        command != null || kind == "run_command" -> "运行命令审批"
        path != null || kind == "file_permission" -> "文件访问审批"
        else -> "工具调用待审批"
    }
}

private fun JsonObject?.field(vararg names: String): JsonElement? {
    for (name in names) {
        val value = this?.entries?.firstOrNull { it.key.equals(name, ignoreCase = true) }?.value
        if (value != null && value != JsonNull) return value
    }
    return null
}

private fun JsonObject?.text(vararg names: String): String? = names.firstNotNullOfOrNull { name ->
    (field(name) as? JsonPrimitive)?.takeIf { it.isString }?.content?.takeIf(String::isNotBlank)
}

private fun JsonElement?.objectValue(): JsonObject? = when (this) {
    is JsonObject -> this
    is JsonPrimitive -> if (isString) runCatching { ProtocolJson.parseToJsonElement(content) as? JsonObject }.getOrNull() else null
    else -> null
}

private val genericApprovalTitles = setOf("Antigravity 正在等待回复", "正等待用户回复", "工具审批请求", "工具调用审批", "工具调用")

internal fun TimelineEvent.approvalDetails(): ApprovalDetails {
    val data = this.data as? JsonObject
    val kind = data.text("interactionKind")
    val tool = data.field("toolCall") as? JsonObject
    val arguments = tool.field("rawInput", "args", "arguments", "argumentsJson")
    val args = arguments.objectValue()
    val resource = data.field("resource") as? JsonObject
    val command = data.text("commandLine", "proposedCommandLine", "submittedCommandLine") ?:
        args.text("commandLine", "command")
    val path = data.text("absolutePathUri", "path") ?: args.text("absolutePathUri", "path", "filePath", "absolutePath")
    val action = resource.text("action")
    val target = resource.text("target") ?: data.text("target") ?: args.text("target")
    val description = listOf(data.text("actionDescription"), data.text("toolSummary"), args.text("actionDescription", "toolSummary"))
        .firstOrNull { it != null && it.trim() !in genericApprovalTitles }
    val question = (data.field("questions") as? JsonArray).orEmpty().firstNotNullOfOrNull { (it as? JsonObject).text("question") }
    val operation = listOfNotNull(action, target).joinToString(" · ").takeIf { target != null }
    val eventTitle = title?.trim()?.takeIf { it.isNotEmpty() && it !in genericApprovalTitles }
    val toolLabel = tool.text("title", "name", "kind")
    val argumentSummary = arguments?.let { if (it is JsonPrimitive && it.isString) it.content else it.toString() }
        ?.takeUnless { it.isBlank() || it == "{}" || it == "[]" }
    val summary = question.takeIf { kind == "ask_question" } ?: command ?: path ?: operation ?: description ?:
        listOfNotNull(eventTitle ?: toolLabel, argumentSummary).joinToString(" · ").ifBlank { "请求未提供操作详情" }
    val options = data.field("options") as? JsonArray
    fun supports(decision: String) = options == null || options.any { (it as? JsonObject).text("kind") == decision }
    return ApprovalDetails(
        kind, summary, command, data.text("cwd", "workingDirectory") ?: args.text("cwd", "workingDirectory"),
        ((data.field("bypassSandbox") ?: args.field("bypassSandbox")) as? JsonPrimitive)?.booleanOrNull,
        path, action, target, description, arguments, supports(Wire.ALLOW_ONCE), engine != Wire.DESKTOP || supports(Wire.DENY),
    )
}

internal fun approvalConversationName(summary: SessionSummary?): String =
    summary?.title?.takeIf(String::isNotBlank) ?: summary?.projectName?.takeIf(String::isNotBlank) ?: "新对话"
