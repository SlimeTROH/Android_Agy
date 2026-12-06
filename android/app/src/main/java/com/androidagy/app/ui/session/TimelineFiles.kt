package com.androidagy.app.ui.session

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.widthIn
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Download
import androidx.compose.material3.AssistChip
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.androidagy.app.data.protocol.ProtocolJson
import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.Wire
import java.net.URI
import java.util.Locale
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull
import org.commonmark.node.AbstractVisitor
import org.commonmark.node.Link
import org.commonmark.parser.Parser

private val markdown = Parser.builder().build()
private val bareFileUri = Regex("""(?i)file:///[^\s<>()"'`\[\]]+""")
private val fileWriter = Regex("""(?i)\b(?:write_file|write_to_file|create_file)\b""")
private val windowsDrive = Regex("""^/[A-Za-z]:[/\\]""")
private val outputPathKeys = setOf("path", "filepath", "targetfile", "targetpath", "file")
private val unfinished = setOf("pending", "in_progress", "running", "failed", "cancelled", "canceled", "rejected")

internal fun timelineFilePaths(event: TimelineEvent): List<String> = when (event.type) {
    Wire.TEXT_DELTA -> textFilePaths(event.text.orEmpty())
    Wire.TOOL_CALL, Wire.TOOL_UPDATE -> listOfNotNull(artifactPath(event))
    else -> emptyList()
}

private fun textFilePaths(text: String): List<String> {
    if (!text.contains("file:///", ignoreCase = true)) return emptyList()
    val paths = linkedSetOf<String>()
    markdown.parse(text).accept(object : AbstractVisitor() {
        override fun visit(link: Link) {
            filePath(link.destination)?.let(paths::add)
            visitChildren(link)
        }
    })
    bareFileUri.findAll(text).forEach { match ->
        filePath(match.value.trimEnd('.', ',', ';', '。', '，', '；'))?.let(paths::add)
    }
    return paths.toList()
}

private fun artifactPath(event: TimelineEvent): String? {
    if (event.status?.lowercase(Locale.ROOT) in unfinished) return null
    val data = event.data as? JsonObject ?: return null
    val identifiers = listOf(event.title, data.text("name"), data.text("toolName"), data.text("tool_name"), data.text("title"))
    if (identifiers.none { it != null && fileWriter.containsMatchIn(it) }) return null
    val containers = listOf("rawInput", "input", "arguments", "args").mapNotNull { data[it]?.asObject() } + data
    for (container in containers) {
        for ((key, value) in container) {
            val normalized = key.lowercase(Locale.ROOT).replace("_", "").replace("-", "")
            if (normalized !in outputPathKeys) continue
            val raw = (value as? JsonPrimitive)?.contentOrNull?.takeIf { it.isNotBlank() && '\u0000' !in it } ?: continue
            return if (raw.startsWith("file:", ignoreCase = true)) filePath(raw) else raw
        }
    }
    return null
}

private fun JsonObject.text(key: String): String? = (get(key) as? JsonPrimitive)?.contentOrNull

private fun JsonElement.asObject(): JsonObject? = when (this) {
    is JsonObject -> this
    is JsonPrimitive -> if (isString) runCatching { ProtocolJson.parseToJsonElement(content) as? JsonObject }.getOrNull() else null
    else -> null
}

internal fun filePath(link: String): String? {
    if (!link.startsWith("file:///", ignoreCase = true)) return null
    val uri = runCatching { URI(link) }.getOrNull() ?: return null
    val path = uri.path?.takeIf { it.isNotBlank() && '\u0000' !in it } ?: return null
    return if (windowsDrive.containsMatchIn(path)) path.drop(1) else path
}

internal fun workspaceFileName(path: String): String = path.substringAfterLast('/').substringAfterLast('\\').ifBlank { "文件" }

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun TimelineFileChips(event: TimelineEvent, onSelect: (String) -> Unit) {
    val paths = remember(event) { timelineFilePaths(event) }
    if (paths.isEmpty()) return
    FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
        paths.forEach { path ->
            AssistChip(
                onClick = { onSelect(path) },
                leadingIcon = { Icon(Icons.Outlined.Download, contentDescription = null) },
                label = {
                    Column(Modifier.widthIn(max = 240.dp)) {
                        Text(workspaceFileName(path), maxLines = 1, overflow = TextOverflow.Ellipsis)
                        Text("下载 / 预览", style = MaterialTheme.typography.labelSmall)
                    }
                },
            )
        }
    }
}
