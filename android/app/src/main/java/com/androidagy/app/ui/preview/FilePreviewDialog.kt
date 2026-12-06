package com.androidagy.app.ui.preview

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.pdf.PdfRenderer
import android.os.ParcelFileDescriptor
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.gestures.detectTransformGestures
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.systemBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import com.androidagy.app.data.protocol.AttachmentRef
import com.androidagy.app.ui.attachments.attachmentSize
import com.androidagy.app.ui.session.Markdown
import java.io.File
import kotlin.math.roundToInt
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

internal enum class FilePreviewMode { IMAGE, PDF, MARKDOWN, TEXT, UNSUPPORTED }

private const val TEXT_LIMIT = 512 * 1024
private const val SNIFF_LIMIT = 256 * 1024
private const val IMAGE_MAX_EDGE = 2048
private const val PDF_MAX_EDGE = 2560
private val imageExtensions = setOf("png", "jpg", "jpeg", "webp", "gif", "bmp")
private val textExtensions = setOf(
    "txt", "log", "json", "xml", "yaml", "yml", "toml", "ini", "conf", "csv", "tsv",
    "html", "htm", "css", "js", "ts", "tsx", "jsx", "kt", "kts", "java", "go", "py",
    "rs", "c", "cpp", "h", "hpp", "sh", "ps1", "bat", "sql", "gradle", "properties", "env", "gitignore",
)

internal fun classifyFilePreview(
    name: String,
    mimeType: String,
    size: Long,
    containsNul: () -> Boolean = { true },
): FilePreviewMode {
    val extension = name.substringAfterLast('.', "").lowercase()
    val mime = mimeType.substringBefore(';').trim().lowercase()
    return when {
        mime.startsWith("image/") || extension in imageExtensions -> FilePreviewMode.IMAGE
        mime == "application/pdf" || extension == "pdf" -> FilePreviewMode.PDF
        mime == "text/markdown" || extension == "md" || extension == "markdown" -> FilePreviewMode.MARKDOWN
        mime.startsWith("text/") || mime == "application/json" || mime == "application/xml" ||
            mime == "application/javascript" || extension in textExtensions -> FilePreviewMode.TEXT
        size in 0L..SNIFF_LIMIT.toLong() && !containsNul() -> FilePreviewMode.TEXT
        else -> FilePreviewMode.UNSUPPORTED
    }
}

private sealed interface PreviewContent {
    data class Image(val bitmap: Bitmap) : PreviewContent
    data class Document(val text: String, val markdown: Boolean, val truncated: Boolean) : PreviewContent
    data object Pdf : PreviewContent
    data object Unsupported : PreviewContent
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun FilePreviewDialog(
    file: File,
    attachment: AttachmentRef,
    onDismiss: () -> Unit,
    onOpen: (() -> Unit)?,
    onSave: (() -> Unit)?,
    onShare: () -> Unit,
    actionsEnabled: Boolean = true,
    status: @Composable () -> Unit = {},
) {
    val result by produceState<Result<PreviewContent>?>(null, file, attachment.name, attachment.mimeType) {
        value = withContext(Dispatchers.IO) { runCatching { loadPreview(file, attachment) } }
    }
    val preview = result?.getOrNull()
    val document = preview as? PreviewContent.Document
    val clipboard = LocalClipboardManager.current
    var copyFailed by remember(file) { mutableStateOf(false) }
    Dialog(
        onDismissRequest = onDismiss,
        properties = DialogProperties(usePlatformDefaultWidth = false, decorFitsSystemWindows = false),
    ) {
        Surface(Modifier.fillMaxSize(), color = MaterialTheme.colorScheme.surface) {
            Column(Modifier.fillMaxSize().systemBarsPadding()) {
                Row(Modifier.fillMaxWidth().padding(start = 16.dp, end = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text(attachment.name, Modifier.weight(1f), style = MaterialTheme.typography.titleMedium,
                        maxLines = 2, overflow = TextOverflow.Ellipsis)
                    IconButton(onClick = onDismiss) {
                        Icon(Icons.Outlined.Close, contentDescription = "关闭预览")
                    }
                }
                FlowRow(
                    Modifier.fillMaxWidth().padding(horizontal = 8.dp),
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    if (onOpen != null) TextButton(onClick = onOpen, enabled = actionsEnabled) { Text("用其他应用打开") }
                    if (onSave != null) TextButton(onClick = onSave, enabled = actionsEnabled) { Text("保存到手机") }
                    TextButton(onClick = onShare, enabled = actionsEnabled) { Text("分享") }
                    if (document != null) {
                        TextButton(onClick = {
                            copyFailed = runCatching { clipboard.setText(AnnotatedString(document.text)) }.isFailure
                        }) { Text("复制") }
                    }
                }
                Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp)) {
                    status()
                    if (copyFailed) Text("无法复制全部文本，可选中部分内容后复制", color = MaterialTheme.colorScheme.error)
                }
                HorizontalDivider()
                Box(Modifier.weight(1f).fillMaxWidth()) {
                    when {
                        result == null -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                            CircularProgressIndicator()
                        }
                        preview is PreviewContent.Image -> ZoomableImage(preview.bitmap, attachment.name)
                        preview is PreviewContent.Document -> DocumentPreview(preview)
                        preview == PreviewContent.Pdf -> PdfPreview(file, onOpen, actionsEnabled)
                        else -> PreviewInfo(
                            attachment = attachment,
                            title = if (preview == PreviewContent.Unsupported) "暂不支持应用内预览该格式" else "无法预览此文件",
                            onOpen = onOpen,
                            actionsEnabled = actionsEnabled,
                        )
                    }
                }
            }
        }
    }
}

private fun loadPreview(file: File, attachment: AttachmentRef): PreviewContent {
    val mode = classifyFilePreview(attachment.name, attachment.mimeType, file.length()) {
        readBounded(file, SNIFF_LIMIT).any { it == 0.toByte() }
    }
    return when (mode) {
        FilePreviewMode.IMAGE -> PreviewContent.Image(decodeImage(file) ?: error("无法读取图片"))
        FilePreviewMode.PDF -> PreviewContent.Pdf
        FilePreviewMode.MARKDOWN, FilePreviewMode.TEXT -> {
            val bytes = readBounded(file, TEXT_LIMIT + 1)
            PreviewContent.Document(
                bytes.decodeToString(endIndex = minOf(bytes.size, TEXT_LIMIT)),
                markdown = mode == FilePreviewMode.MARKDOWN,
                truncated = bytes.size > TEXT_LIMIT,
            )
        }
        FilePreviewMode.UNSUPPORTED -> PreviewContent.Unsupported
    }
}

private fun readBounded(file: File, limit: Int): ByteArray = file.inputStream().use { input ->
    val bytes = ByteArray(limit)
    var length = 0
    while (length < limit) {
        val count = input.read(bytes, length, limit - length)
        if (count < 0) break
        length += count
    }
    if (length == limit) bytes else bytes.copyOf(length)
}

private fun decodeImage(file: File): Bitmap? {
    val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    BitmapFactory.decodeFile(file.path, bounds)
    if (bounds.outWidth <= 0 || bounds.outHeight <= 0) return null
    var sample = 1
    val dimension = maxOf(bounds.outWidth, bounds.outHeight)
    while (dimension > IMAGE_MAX_EDGE.toLong() * sample) sample *= 2
    return BitmapFactory.decodeFile(file.path, BitmapFactory.Options().apply { inSampleSize = sample })
}

@Composable
internal fun ZoomableImage(bitmap: Bitmap, name: String) {
    var scale by remember(bitmap) { mutableFloatStateOf(1f) }
    var offset by remember(bitmap) { mutableStateOf(Offset.Zero) }

    fun transform(size: IntSize, focal: Offset, zoom: Float, pan: Offset) {
        val nextScale = (scale * zoom).coerceIn(1f, 5f)
        val center = Offset(size.width / 2f, size.height / 2f)
        val focus = focal - center
        val nextOffset = (offset - focus) * (nextScale / scale) + focus + pan
        val fit = minOf(size.width.toFloat() / bitmap.width, size.height.toFloat() / bitmap.height)
        val maxX = ((bitmap.width * fit * nextScale - size.width) / 2f).coerceAtLeast(0f)
        val maxY = ((bitmap.height * fit * nextScale - size.height) / 2f).coerceAtLeast(0f)
        offset = Offset(nextOffset.x.coerceIn(-maxX, maxX), nextOffset.y.coerceIn(-maxY, maxY))
        scale = nextScale
    }

    Image(
        bitmap = bitmap.asImageBitmap(),
        contentDescription = name,
        contentScale = ContentScale.Fit,
        modifier = Modifier.fillMaxSize().clipToBounds()
            .pointerInput(bitmap) {
                detectTransformGestures { focus, pan, zoom, _ -> transform(size, focus, zoom, pan) }
            }
            .pointerInput(bitmap) {
                detectTapGestures(onDoubleTap = { focus ->
                    if (scale > 1f) {
                        scale = 1f
                        offset = Offset.Zero
                    } else transform(size, focus, 2.5f, Offset.Zero)
                })
            }
            .graphicsLayer {
                scaleX = scale
                scaleY = scale
                translationX = offset.x
                translationY = offset.y
            },
    )
}

@Composable
private fun DocumentPreview(document: PreviewContent.Document) {
    Column(
        Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        if (document.truncated) Text("仅显示前 512 KB", color = MaterialTheme.colorScheme.tertiary)
        if (document.markdown) {
            Markdown(document.text)
        } else {
            SelectionContainer {
                Text(document.text, style = MaterialTheme.typography.bodyMedium, fontFamily = FontFamily.Monospace)
            }
        }
    }
}

@Composable
private fun PreviewInfo(attachment: AttachmentRef, title: String, onOpen: (() -> Unit)?, actionsEnabled: Boolean) {
    Box(Modifier.fillMaxSize().padding(20.dp), contentAlignment = Alignment.Center) {
        Surface(
            shape = MaterialTheme.shapes.large,
            color = MaterialTheme.colorScheme.surfaceContainer,
        ) {
            Column(Modifier.fillMaxWidth().padding(20.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(title, style = MaterialTheme.typography.titleMedium)
                Text(attachment.name, style = MaterialTheme.typography.bodyMedium)
                Text("${attachmentSize(attachment.size)} · ${attachment.mimeType.ifBlank { "未知格式" }}",
                    style = MaterialTheme.typography.bodySmall)
                if (onOpen != null) Button(onClick = onOpen, enabled = actionsEnabled) { Text("用其他应用打开") }
            }
        }
    }
}

private class PdfDocument(private val file: File) {
    private var renderer: PdfRenderer? = null
    private var closed = false

    private fun open(): PdfRenderer {
        check(!closed)
        renderer?.let { return it }
        val descriptor = ParcelFileDescriptor.open(file, ParcelFileDescriptor.MODE_READ_ONLY)
        return try {
            // PdfRenderer owns the descriptor after construction.
            PdfRenderer(descriptor).also { renderer = it }
        } catch (error: Exception) {
            runCatching { descriptor.close() }
            throw error
        }
    }

    @Synchronized
    fun pageCount(): Int = open().pageCount.also { check(it > 0) }

    @Synchronized
    fun render(index: Int, viewportWidth: Int): Bitmap = open().openPage(index).use { page ->
        val scale = minOf(viewportWidth.toDouble() / page.width, PDF_MAX_EDGE.toDouble() / maxOf(page.width, page.height))
        val width = (page.width * scale).roundToInt().coerceAtLeast(1)
        val height = (page.height * scale).roundToInt().coerceAtLeast(1)
        Bitmap.createBitmap(width, height, Bitmap.Config.ARGB_8888).apply {
            eraseColor(android.graphics.Color.WHITE)
            page.render(this, null, null, PdfRenderer.Page.RENDER_MODE_FOR_DISPLAY)
        }
    }

    @Synchronized
    fun close() {
        closed = true
        renderer?.close()
        renderer = null
    }
}

@Composable
private fun PdfPreview(file: File, onOpen: (() -> Unit)?, actionsEnabled: Boolean) {
    val document = remember(file) { PdfDocument(file) }
    DisposableEffect(document) {
        onDispose {
            // Close on IO after any page render that has the renderer lock.
            CoroutineScope(Dispatchers.IO).launch { document.close() }
        }
    }
    val pageCount by produceState<Result<Int>?>(null, document) {
        value = withContext(Dispatchers.IO) { runCatching { document.pageCount() } }
    }
    val count = pageCount?.getOrNull()
    val state = rememberLazyListState()
    var zoom by remember(file) { mutableFloatStateOf(1f) }
    when {
        pageCount == null -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) { CircularProgressIndicator() }
        count == null -> Column(Modifier.fillMaxWidth().padding(20.dp)) {
            Text("无法预览此 PDF", style = MaterialTheme.typography.titleMedium)
            if (onOpen != null) TextButton(onClick = onOpen, enabled = actionsEnabled) { Text("用其他应用打开") }
        }
        else -> Column(Modifier.fillMaxSize()) {
            Row(
                Modifier.fillMaxWidth().padding(horizontal = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text("第 ${state.firstVisibleItemIndex + 1} / $count 页", Modifier.weight(1f),
                    style = MaterialTheme.typography.bodyMedium)
                TextButton(onClick = { zoom = (zoom - 0.25f).coerceAtLeast(0.75f) }, enabled = zoom > 0.75f) { Text("−") }
                TextButton(onClick = { zoom = 1f }) { Text("${(zoom * 100).roundToInt()}%") }
                TextButton(onClick = { zoom = (zoom + 0.25f).coerceAtMost(2.5f) }, enabled = zoom < 2.5f) { Text("+") }
            }
            BoxWithConstraints(Modifier.weight(1f).fillMaxWidth()) {
                val pageWidth = maxWidth * zoom
                val pixelWidth = with(LocalDensity.current) { pageWidth.roundToPx().coerceAtLeast(1) }
                LazyColumn(Modifier.fillMaxSize(), state = state, verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    items(count, key = { it }) { index ->
                        val result by produceState<Result<Bitmap>?>(null, document, index, pixelWidth) {
                            value = withContext(Dispatchers.IO) { runCatching { document.render(index, pixelWidth) } }
                        }
                        val bitmap = result?.getOrNull()
                        when {
                            result == null -> Box(Modifier.fillMaxWidth().height(240.dp), contentAlignment = Alignment.Center) {
                                CircularProgressIndicator()
                            }
                            bitmap == null -> Text("无法加载第 ${index + 1} 页", Modifier.padding(16.dp))
                            else -> Box(
                                Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                                contentAlignment = Alignment.Center,
                            ) {
                                Image(bitmap.asImageBitmap(), contentDescription = "第 ${index + 1} 页",
                                    modifier = Modifier.width(pageWidth).aspectRatio(bitmap.width.toFloat() / bitmap.height)
                                        .background(Color.White), contentScale = ContentScale.FillWidth)
                            }
                        }
                    }
                }
            }
        }
    }
}
