package com.androidagy.app.ui.session

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.os.Build
import androidx.compose.foundation.Image
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.systemBarsPadding
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import com.androidagy.app.data.files.FileDownloadHelper
import com.androidagy.app.data.protocol.AttachmentRef
import com.androidagy.app.ui.attachments.attachmentSize
import java.io.File
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

private enum class FileAction(val pendingLabel: String) {
    PREVIEW("正在准备预览…"), SAVE("正在保存…"), SHARE("正在准备分享…"), OPEN("正在打开文件…")
}

private data class FileProgress(val received: Long, val total: Long?)

@OptIn(ExperimentalMaterial3Api::class, ExperimentalLayoutApi::class)
@Composable
internal fun FileTransferSheet(
    path: String,
    stageFile: suspend (String) -> AttachmentRef,
    download: suspend (AttachmentRef, File, (Long, Long?) -> Unit) -> Unit,
    onDismiss: () -> Unit,
) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var staged by remember(path) { mutableStateOf<AttachmentRef?>(null) }
    var cached by remember(path) { mutableStateOf<File?>(null) }
    var action by remember(path) { mutableStateOf<FileAction?>(null) }
    var preview by remember(path) { mutableStateOf(false) }
    var error by remember(path) { mutableStateOf<String?>(null) }
    var saved by remember(path) { mutableStateOf<String?>(null) }
    val updates = remember(path) { MutableStateFlow<FileProgress?>(null) }
    val progress by updates.collectAsState()

    fun perform(next: FileAction) {
        if (action != null) return
        action = next
        error = null
        saved = null
        updates.value = null
        scope.launch {
            try {
                val attachment = staged ?: stageFile(path).also { staged = it }
                val file = cached?.takeIf { it.isFile && it.length() == attachment.size } ?: run {
                    val destination = FileDownloadHelper.cacheFile(context, attachment)
                    updates.value = FileProgress(0, attachment.size)
                    try {
                        download(attachment, destination) { received, total ->
                            updates.value = FileProgress(received, total ?: attachment.size)
                        }
                    } catch (failure: Exception) {
                        // A later action can stage the path again if the relay copy expired.
                        staged = null
                        throw failure
                    }
                    updates.value = null
                    cached = destination
                    destination
                }
                when (next) {
                    FileAction.PREVIEW -> if (attachment.kind == "image" || attachment.mimeType.startsWith("image/")) {
                        preview = true
                    } else {
                        FileDownloadHelper.open(context, file, attachment)
                    }
                    FileAction.SAVE -> {
                        FileDownloadHelper.save(context, file, attachment)
                        saved = if (Build.VERSION.SDK_INT >= 29) "已保存到 Downloads/AndroidAgy/" else "已保存到应用下载目录"
                    }
                    FileAction.SHARE -> FileDownloadHelper.share(context, file, attachment)
                    FileAction.OPEN -> FileDownloadHelper.open(context, file, attachment)
                }
            } catch (cancelled: CancellationException) {
                throw cancelled
            } catch (failure: Exception) {
                error = failure.message?.takeIf(String::isNotBlank) ?: "文件操作失败"
            } finally {
                action = null
                updates.value = null
            }
        }
    }

    val attachment = staged
    val name = attachment?.name ?: path.replace('\\', '/').substringAfterLast('/').ifBlank { "文件" }
    val enabled = action == null
    ModalBottomSheet(onDismissRequest = onDismiss) {
        Column(
            Modifier.fillMaxWidth().padding(start = 20.dp, end = 20.dp, bottom = 24.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(name, Modifier.weight(1f), style = MaterialTheme.typography.titleLarge,
                    maxLines = 2, overflow = TextOverflow.Ellipsis)
                IconButton(onClick = onDismiss) {
                    Icon(Icons.Outlined.Close, contentDescription = "关闭")
                }
            }
            if (attachment != null) {
                Text("${attachmentSize(attachment.size)} · ${attachment.mimeType}",
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            FileTransferStatus(action, progress, error, saved)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                OutlinedButton(enabled = enabled, onClick = { perform(FileAction.PREVIEW) }) { Text("预览") }
                Button(enabled = enabled, onClick = { perform(FileAction.SAVE) }) { Text("保存到手机") }
                OutlinedButton(enabled = enabled, onClick = { perform(FileAction.SHARE) }) { Text("分享") }
            }
        }
    }

    val file = cached
    if (preview && file != null) {
        FileImagePreview(
            file = file, name = name, enabled = enabled,
            onClose = { preview = false }, onSave = { perform(FileAction.SAVE) },
            onShare = { perform(FileAction.SHARE) }, onOpen = { perform(FileAction.OPEN) },
            status = { FileTransferStatus(action, progress, error, saved) },
        )
    }
}

@Composable
private fun FileTransferStatus(action: FileAction?, progress: FileProgress?, error: String?, saved: String?) {
    if (progress != null) {
        val total = progress.total?.takeIf { it > 0 }
        val current = attachmentSize(progress.received)
        val label = if (total == null) current else "$current / ${attachmentSize(total)}"
        Text("正在下载 · $label", style = MaterialTheme.typography.bodySmall)
        if (total != null) {
            val fraction = (progress.received.toDouble() / total).coerceIn(0.0, 1.0).toFloat()
            LinearProgressIndicator(progress = { fraction }, modifier = Modifier.fillMaxWidth())
        } else {
            LinearProgressIndicator(Modifier.fillMaxWidth())
        }
    } else if (action != null) {
        Text(action.pendingLabel, style = MaterialTheme.typography.bodySmall)
        LinearProgressIndicator(Modifier.fillMaxWidth())
    }
    error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodyMedium) }
    saved?.let { Text(it, color = MaterialTheme.colorScheme.primary, style = MaterialTheme.typography.bodyMedium) }
}

@Composable
private fun FileImagePreview(
    file: File,
    name: String,
    enabled: Boolean,
    onClose: () -> Unit,
    onSave: () -> Unit,
    onShare: () -> Unit,
    onOpen: () -> Unit,
    status: @Composable () -> Unit,
) {
    val image by produceState<Result<Bitmap?>?>(null, file) {
        value = withContext(Dispatchers.IO) { runCatching { loadPreview(file) } }
    }
    Dialog(onDismissRequest = onClose, properties = DialogProperties(usePlatformDefaultWidth = false, decorFitsSystemWindows = false)) {
        Surface(Modifier.fillMaxSize(), color = MaterialTheme.colorScheme.surface) {
            Column(Modifier.systemBarsPadding().padding(horizontal = 16.dp)) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(name, Modifier.weight(1f), style = MaterialTheme.typography.titleMedium,
                        maxLines = 2, overflow = TextOverflow.Ellipsis)
                    IconButton(onClick = onClose) {
                        Icon(Icons.Outlined.Close, contentDescription = "关闭预览")
                    }
                }
                Box(Modifier.weight(1f).fillMaxWidth(), contentAlignment = Alignment.Center) {
                    val bitmap = image?.getOrNull()
                    when {
                        image == null -> CircularProgressIndicator()
                        bitmap == null -> {
                            Column(horizontalAlignment = Alignment.CenterHorizontally) {
                                Text("无法在应用内预览这张图片")
                                TextButton(onClick = onOpen, enabled = enabled) { Text("使用其他应用打开") }
                            }
                        }
                        else -> Image(bitmap.asImageBitmap(), contentDescription = name,
                            modifier = Modifier.fillMaxSize(), contentScale = ContentScale.Fit)
                    }
                }
                Column(Modifier.padding(vertical = 12.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    status()
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        Button(onClick = onSave, enabled = enabled) { Text("保存到手机") }
                        OutlinedButton(onClick = onShare, enabled = enabled) { Text("分享") }
                    }
                }
            }
        }
    }
}

private fun loadPreview(file: File): Bitmap? {
    val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    BitmapFactory.decodeFile(file.path, bounds)
    if (bounds.outWidth <= 0 || bounds.outHeight <= 0) return null
    var sample = 1
    val dimension = maxOf(bounds.outWidth, bounds.outHeight)
    while (dimension / sample > 2048) sample *= 2
    val options = BitmapFactory.Options().apply { inSampleSize = sample }
    return BitmapFactory.decodeFile(file.path, options)
}
