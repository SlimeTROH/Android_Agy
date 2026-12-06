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
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.androidagy.app.data.files.DownloadTaskStatus
import com.androidagy.app.data.files.FileDownloadHelper
import com.androidagy.app.data.files.FileDownloadManager
import com.androidagy.app.data.protocol.AttachmentRef
import com.androidagy.app.ui.attachments.attachmentSize
import com.androidagy.app.ui.downloads.DownloadProgress
import com.androidagy.app.ui.downloads.isInProgress
import java.io.File
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

private enum class FileAction(val pendingLabel: String) {
    PREVIEW("正在准备预览…"), SAVE("正在保存…"), SHARE("正在准备分享…"), OPEN("正在打开文件…")
}

@OptIn(ExperimentalMaterial3Api::class, ExperimentalLayoutApi::class)
@Composable
internal fun FileTransferSheet(
    hostId: String,
    sessionId: String,
    path: String,
    manager: FileDownloadManager,
    stageFile: suspend (String) -> AttachmentRef,
    download: suspend (AttachmentRef, File, (Long, Long?) -> Unit) -> Unit,
    onDownloads: () -> Unit,
    onDismiss: () -> Unit,
) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val tasks by manager.tasks.collectAsStateWithLifecycle()
    val task = tasks.firstOrNull { it.hostId == hostId && it.sessionId == sessionId && it.remotePath == path }
    var action by remember(path) { mutableStateOf<FileAction?>(null) }
    var preview by remember(path) { mutableStateOf(false) }
    var error by remember(path) { mutableStateOf<String?>(null) }
    var saved by remember(path) { mutableStateOf<String?>(null) }

    fun startOrRetry(): String {
        val existing = manager.tasks.value.firstOrNull { it.hostId == hostId && it.sessionId == sessionId && it.remotePath == path }
        if (existing == null) return manager.startDownload(hostId, sessionId, path, stageFile, download)
        if (existing.status == DownloadTaskStatus.FAILED || existing.status == DownloadTaskStatus.CANCELED) {
            manager.retry(existing.id, stageFile, download)
        }
        return existing.id
    }

    fun perform(next: FileAction?) {
        if (action != null || task?.isInProgress == true) return
        action = next
        error = null
        saved = null
        scope.launch {
            try {
                val id = startOrRetry()
                if (next == null) return@launch
                val completed = manager.tasks.first { list -> list.none { it.id == id && it.isInProgress } }
                    .firstOrNull { it.id == id && it.status == DownloadTaskStatus.COMPLETED } ?: return@launch
                val attachment = completed.attachment()
                val file = completed.localPath?.let(::File)?.takeIf { it.isFile }
                    ?: throw IllegalStateException("本地文件已不存在")
                when (next) {
                    FileAction.PREVIEW -> if (attachment.kind == "image" || attachment.mimeType.startsWith("image/")) {
                        preview = true
                    } else {
                        FileDownloadHelper.open(context, file, attachment)
                    }
                    FileAction.SAVE -> {
                        FileDownloadHelper.save(context, file, attachment)
                        manager.markSavedToSystemDownloads(id)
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
            }
        }
    }

    val name = task?.fileName ?: path.replace('\\', '/').substringAfterLast('/').ifBlank { "文件" }
    val completed = task?.takeIf { it.status == DownloadTaskStatus.COMPLETED }
    val enabled = action == null && task?.isInProgress != true
    val canPreview = completed == null || completed.kind == "image" || completed.mimeType.startsWith("image/")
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
            if (completed != null) {
                Text("${attachmentSize(completed.totalBytes ?: completed.downloadedBytes)} · ${completed.mimeType}",
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            if (task?.isInProgress == true) DownloadProgress(task)
            else if (task != null && (task.status == DownloadTaskStatus.FAILED || task.status == DownloadTaskStatus.CANCELED)) {
                Text(task.error ?: if (task.status == DownloadTaskStatus.FAILED) "下载失败" else "下载已停止",
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            FileTransferStatus(action.takeUnless { task?.isInProgress == true }, error, saved)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                if (task?.isInProgress == true) {
                    Button(onClick = { manager.cancel(task.id) }) { Text("停止下载") }
                } else {
                    if (completed == null) Button(enabled = enabled, onClick = { perform(null) }) { Text("下载") }
                    if (canPreview) OutlinedButton(enabled = enabled, onClick = { perform(FileAction.PREVIEW) }) { Text("预览") }
                    OutlinedButton(enabled = enabled, onClick = { perform(FileAction.OPEN) }) { Text("用其他应用打开") }
                    OutlinedButton(enabled = enabled && task?.savedToSystemDownloads != true, onClick = { perform(FileAction.SAVE) }) {
                        Text(if (task?.savedToSystemDownloads == true) "已保存到手机" else "保存到手机")
                    }
                    OutlinedButton(enabled = enabled, onClick = { perform(FileAction.SHARE) }) { Text("分享") }
                }
                TextButton(onClick = onDownloads) { Text("查看全部下载") }
            }
        }
    }

    val file = completed?.localPath?.let(::File)
    if (preview && file != null) {
        FileImagePreview(
            file = file, name = name, enabled = enabled,
            onClose = { preview = false }, onSave = { perform(FileAction.SAVE) },
            onShare = { perform(FileAction.SHARE) }, onOpen = { perform(FileAction.OPEN) },
            status = { FileTransferStatus(action, error, saved) },
        )
    }
}

@Composable
private fun FileTransferStatus(action: FileAction?, error: String?, saved: String?) {
    if (action != null) {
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
