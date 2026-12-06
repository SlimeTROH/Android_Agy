package com.androidagy.app.ui.session

import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.luminance
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull

internal enum class DiffTone { Addition, Deletion, Context, Header }

internal data class DiffLine(val text: String, val tone: DiffTone)

internal data class DiffContent(val path: String?, val lines: List<DiffLine>) {
    val added = lines.count { it.tone == DiffTone.Addition }
    val removed = lines.count { it.tone == DiffTone.Deletion }
    val text = lines.joinToString("\n") { it.text }
}

private val prettyJson = Json { prettyPrint = true }

internal fun JsonObject?.string(name: String): String? =
    (this?.get(name) as? JsonPrimitive)?.contentOrNull

internal fun JsonElement.displayText(): String = when (this) {
    is JsonPrimitive -> contentOrNull.orEmpty()
    else -> prettyJson.encodeToString(JsonElement.serializer(), this)
}

internal fun readDiff(text: String?, data: JsonElement?): DiffContent? {
    val obj = data as? JsonObject
    val path = obj.string("path")
    val oldText = obj.string("oldText")
    val newText = obj.string("newText")
    if (oldText != null || newText != null) return makeDiff(path, oldText.orEmpty(), newText.orEmpty())

    val patch = text?.takeIf(String::isNotBlank) ?: obj.string("diff") ?: (data as? JsonPrimitive)?.contentOrNull
    if (patch.isNullOrBlank()) return null
    var inHunk = false
    val lines = patch.trimEnd('\n').lineSequence().map { line ->
        val tone = when {
            line.startsWith("@@") -> DiffTone.Header.also { inHunk = true }
            line.startsWith("diff --git ") -> DiffTone.Header.also { inHunk = false }
            !inHunk && (line.startsWith("+++ ") || line.startsWith("--- ") || line.startsWith("index ")) -> DiffTone.Header
            line.startsWith('+') -> DiffTone.Addition
            line.startsWith('-') -> DiffTone.Deletion
            line.startsWith("\\ No newline") -> DiffTone.Header
            else -> DiffTone.Context
        }
        DiffLine(line, tone)
    }.toList()
    return DiffContent(path, lines)
}

private data class SourceLine(val text: String, val terminated: Boolean)

private fun String.diffLines(): List<SourceLine> {
    if (isEmpty()) return emptyList()
    val parts = replace("\r\n", "\n").split('\n')
    return parts.mapIndexedNotNull { index, part ->
        when {
            index < parts.lastIndex -> SourceLine(part, true)
            part.isNotEmpty() -> SourceLine(part, false)
            else -> null
        }
    }
}

private fun makeDiff(path: String?, before: String, after: String): DiffContent {
    val old = before.diffLines()
    val new = after.diffLines()
    val sharedSize = minOf(old.size, new.size)
    var prefix = 0
    while (prefix < sharedSize && old[prefix] == new[prefix]) prefix++
    if (prefix == old.size && prefix == new.size) return DiffContent(path, emptyList())

    var suffix = 0
    while (prefix + suffix < sharedSize && old[old.lastIndex - suffix] == new[new.lastIndex - suffix]) suffix++
    val from = (prefix - 3).coerceAtLeast(0)
    val contextEnd = minOf(suffix, 3)
    val oldEnd = old.size - suffix
    val newEnd = new.size - suffix
    val oldCount = oldEnd + contextEnd - from
    val newCount = newEnd + contextEnd - from
    val oldStart = from + if (oldCount == 0) 0 else 1
    val newStart = from + if (newCount == 0) 0 else 1
    val file = path ?: "文件"
    val lines = buildList {
        add(DiffLine("--- ${if (old.isEmpty()) "/dev/null" else file}", DiffTone.Header))
        add(DiffLine("+++ ${if (new.isEmpty()) "/dev/null" else file}", DiffTone.Header))
        add(DiffLine("@@ -$oldStart,$oldCount +$newStart,$newCount @@", DiffTone.Header))
        old.subList(from, prefix).forEach { appendSource(it, DiffTone.Context) }
        appendChanges(old.subList(prefix, oldEnd), new.subList(prefix, newEnd))
        new.subList(newEnd, newEnd + contextEnd).forEach { appendSource(it, DiffTone.Context) }
    }
    return DiffContent(path, lines)
}

private fun MutableList<DiffLine>.appendSource(line: SourceLine, tone: DiffTone) {
    val prefix = when (tone) {
        DiffTone.Addition -> '+'
        DiffTone.Deletion -> '-'
        else -> ' '
    }
    add(DiffLine("$prefix${line.text}", tone))
    if (!line.terminated) add(DiffLine("\\ No newline at end of file", DiffTone.Header))
}

private fun MutableList<DiffLine>.appendChanges(old: List<SourceLine>, new: List<SourceLine>) {
    val cellCount = (old.size.toLong() + 1) * (new.size.toLong() + 1)
    if (old.isEmpty() || new.isEmpty() || cellCount > 1_000_000) {
        old.forEach { appendSource(it, DiffTone.Deletion) }
        new.forEach { appendSource(it, DiffTone.Addition) }
        return
    }

    val width = new.size + 1
    val common = IntArray(cellCount.toInt())
    for (i in old.indices.reversed()) {
        for (j in new.indices.reversed()) {
            common[i * width + j] = if (old[i] == new[j]) {
                1 + common[(i + 1) * width + j + 1]
            } else {
                maxOf(common[(i + 1) * width + j], common[i * width + j + 1])
            }
        }
    }
    var i = 0
    var j = 0
    while (i < old.size || j < new.size) {
        when {
            i < old.size && j < new.size && old[i] == new[j] -> {
                appendSource(old[i++], DiffTone.Context)
                j++
            }
            j == new.size || i < old.size && common[(i + 1) * width + j] >= common[i * width + j + 1] ->
                appendSource(old[i++], DiffTone.Deletion)
            else -> appendSource(new[j++], DiffTone.Addition)
        }
    }
}

@Composable
internal fun DiffPanel(diff: DiffContent, title: String? = null) {
    val colors = MaterialTheme.colorScheme
    val dark = colors.surface.luminance() < 0.45
    val addition = if (dark) SpanStyle(color = Color(0xFF9DE6B8), background = Color(0xFF173323).copy(alpha = 0.5f))
    else SpanStyle(color = Color(0xFF195E35), background = Color(0xFFE0F5E7).copy(alpha = 0.5f))
    val deletion = if (dark) SpanStyle(color = Color(0xFFFFAAA8), background = Color(0xFF3A2127).copy(alpha = 0.5f))
    else SpanStyle(color = Color(0xFF942B39), background = Color(0xFFFFE9EA).copy(alpha = 0.5f))
    val headerColor = colors.primary
    val rendered = remember(diff, dark, headerColor) {
        buildAnnotatedString {
            diff.lines.forEachIndexed { index, line ->
                val style = when (line.tone) {
                    DiffTone.Addition -> addition
                    DiffTone.Deletion -> deletion
                    DiffTone.Header -> SpanStyle(color = headerColor)
                    DiffTone.Context -> SpanStyle()
                }
                withStyle(style) { append(line.text) }
                if (index != diff.lines.lastIndex) append('\n')
            }
        }
    }
    val shape = RoundedCornerShape(10.dp)
    Surface(
        Modifier.fillMaxWidth().border(1.dp, colors.outlineVariant, shape),
        shape = shape,
        color = colors.surfaceContainerLow,
    ) {
        Column {
            Row(
                Modifier.fillMaxWidth().padding(start = 12.dp, end = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(Modifier.weight(1f).padding(vertical = 8.dp)) {
                    Text(
                        diff.path ?: title ?: "Diff",
                        fontFamily = FontFamily.Monospace,
                        style = MaterialTheme.typography.labelLarge,
                        overflow = TextOverflow.Ellipsis,
                        maxLines = 1,
                    )
                    Text("Diff  +${diff.added}  −${diff.removed}", color = colors.onSurfaceVariant, style = MaterialTheme.typography.labelSmall)
                }
                if (diff.lines.isNotEmpty()) CopyButton("Diff", diff.text)
            }
            HorizontalDivider()
            if (diff.lines.isEmpty()) {
                Text("无文本变更", Modifier.padding(12.dp), color = colors.onSurfaceVariant, style = MaterialTheme.typography.bodySmall)
            } else {
                SelectionContainer {
                    Text(
                        rendered,
                        Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(12.dp),
                        fontFamily = FontFamily.Monospace,
                        style = MaterialTheme.typography.bodySmall,
                        softWrap = false,
                    )
                }
            }
        }
    }
}
