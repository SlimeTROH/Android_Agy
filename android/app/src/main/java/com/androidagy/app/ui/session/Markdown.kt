package com.androidagy.app.ui.session

import android.content.ClipData
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.ColorScheme
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.ClipEntry
import androidx.compose.ui.platform.LocalClipboard
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLinkStyles
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.withLink
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import org.commonmark.node.BlockQuote
import org.commonmark.node.Code
import org.commonmark.node.Emphasis
import org.commonmark.node.FencedCodeBlock
import org.commonmark.node.HardLineBreak
import org.commonmark.node.Heading
import org.commonmark.node.HtmlBlock
import org.commonmark.node.HtmlInline
import org.commonmark.node.IndentedCodeBlock
import org.commonmark.node.ListBlock
import org.commonmark.node.Link
import org.commonmark.node.Node
import org.commonmark.node.OrderedList
import org.commonmark.node.Paragraph
import org.commonmark.node.SoftLineBreak
import org.commonmark.node.StrongEmphasis
import org.commonmark.node.Text as MarkdownText
import org.commonmark.node.ThematicBreak
import org.commonmark.parser.Parser

private val markdownParser = Parser.builder().build()

internal fun inlineCodeStyle(colors: ColorScheme): SpanStyle = SpanStyle(
    fontFamily = FontFamily.Monospace,
    color = colors.onSecondaryContainer,
    background = colors.secondary.copy(alpha = 0.16f),
)

@Composable
internal fun Markdown(content: String, onFile: ((String) -> Unit)? = null) {
    val parsed = remember(content) { markdownParser.parse(content) }
    Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        parsed.children().forEach { MarkdownBlock(it, onFile) }
    }
}

@Composable
private fun MarkdownBlock(node: Node, onFile: ((String) -> Unit)?) {
    val colors = MaterialTheme.colorScheme
    val typography = MaterialTheme.typography
    val codeStyle = inlineCodeStyle(colors)
    val links = TextLinkStyles(style = SpanStyle(color = colors.primary, textDecoration = TextDecoration.Underline))
    when (node) {
        is Heading -> MarkdownTextBlock(
            node.inlineText(codeStyle, links, onFile),
            style = when (node.level) {
                1 -> typography.headlineSmall
                2 -> typography.titleLarge
                else -> typography.titleMedium
            },
            fontWeight = FontWeight.SemiBold,
        )
        is Paragraph -> MarkdownTextBlock(node.inlineText(codeStyle, links, onFile), style = typography.bodyLarge)
        is FencedCodeBlock -> CodePanel(node.info?.substringBefore(' ')?.ifBlank { "代码" } ?: "代码", node.literal)
        is IndentedCodeBlock -> CodePanel("代码", node.literal)
        is HtmlBlock -> CodePanel("HTML", node.literal)
        is ThematicBreak -> HorizontalDivider()
        is ListBlock -> MarkdownList(node, onFile)
        is BlockQuote -> {
            Surface(
                Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(8.dp),
                color = colors.surfaceContainer,
            ) {
                Column(Modifier.padding(horizontal = 12.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    node.children().forEach { MarkdownBlock(it, onFile) }
                }
            }
        }
        else -> node.children().forEach { MarkdownBlock(it, onFile) }
    }
}

@Composable
private fun MarkdownTextBlock(text: AnnotatedString, style: TextStyle, fontWeight: FontWeight? = null) {
    if (text.getLinkAnnotations(0, text.length).isEmpty()) {
        SelectionContainer { Text(text, style = style, fontWeight = fontWeight) }
    } else {
        Text(text, style = style, fontWeight = fontWeight)
    }
}

@Composable
private fun MarkdownList(list: ListBlock, onFile: ((String) -> Unit)?) {
    val start = (list as? OrderedList)?.markerStartNumber ?: 1
    Column(verticalArrangement = Arrangement.spacedBy(if (list.isTight) 4.dp else 8.dp)) {
        list.children().forEachIndexed { index, item ->
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(
                    if (list is OrderedList) "${start + index}." else "•",
                    color = MaterialTheme.colorScheme.primary,
                    style = MaterialTheme.typography.bodyLarge,
                )
                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    item.children().forEach { MarkdownBlock(it, onFile) }
                }
            }
        }
    }
}

private fun Node.children(): Sequence<Node> = generateSequence(firstChild) { it.next }

private fun Node.inlineText(codeStyle: SpanStyle, links: TextLinkStyles, onFile: ((String) -> Unit)?): AnnotatedString = buildAnnotatedString {
    children().forEach { appendInline(it, codeStyle, links, onFile) }
}

private fun AnnotatedString.Builder.appendInline(node: Node, codeStyle: SpanStyle, links: TextLinkStyles, onFile: ((String) -> Unit)?) {
    fun children() = node.children().forEach { appendInline(it, codeStyle, links, onFile) }
    when (node) {
        is MarkdownText -> append(node.literal)
        is Code -> withStyle(codeStyle) { append(node.literal) }
        is StrongEmphasis -> withStyle(SpanStyle(fontWeight = FontWeight.Bold)) {
            children()
        }
        is Emphasis -> withStyle(SpanStyle(fontStyle = FontStyle.Italic)) {
            children()
        }
        is Link -> {
            val destination = node.destination
            val path = filePath(destination)
            when {
                path != null && onFile != null -> withLink(LinkAnnotation.Clickable(destination, links) { onFile(path) }) { children() }
                destination.startsWith("https://", true) || destination.startsWith("http://", true) ->
                    withLink(LinkAnnotation.Url(destination, links)) { children() }
                else -> children()
            }
        }
        is SoftLineBreak -> append(' ')
        is HardLineBreak -> append('\n')
        is HtmlInline -> append(node.literal)
        else -> children()
    }
}

@Composable
internal fun CodePanel(title: String, source: String) {
    val colors = MaterialTheme.colorScheme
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
                Text(title, Modifier.weight(1f), style = MaterialTheme.typography.labelMedium, fontFamily = FontFamily.Monospace)
                CopyButton(title, source)
            }
            HorizontalDivider()
            SelectionContainer {
                Text(
                    source.removeSuffix("\n"),
                    Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(12.dp),
                    style = MaterialTheme.typography.bodySmall,
                    fontFamily = FontFamily.Monospace,
                    softWrap = false,
                )
            }
        }
    }
}

@Composable
internal fun CopyButton(label: String, source: String) {
    val clipboard = LocalClipboard.current
    val scope = rememberCoroutineScope()
    var copied by remember(source) { mutableStateOf(false) }
    TextButton(
        onClick = {
            scope.launch {
                clipboard.setClipEntry(ClipEntry(ClipData.newPlainText(label, source)))
                copied = true
                delay(1600)
                copied = false
            }
        },
        enabled = !copied,
    ) { Text(if (copied) "已复制" else "复制") }
}
