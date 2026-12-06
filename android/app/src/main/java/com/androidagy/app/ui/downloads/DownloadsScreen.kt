package com.androidagy.app.ui.downloads

import android.os.Build
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.outlined.Download
import androidx.compose.material3.Badge
import androidx.compose.material3.BadgedBox
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.androidagy.app.data.files.DownloadTask
import com.androidagy.app.data.files.DownloadTaskStatus
import com.androidagy.app.data.files.FileDownloadHelper
import com.androidagy.app.data.files.FileDownloadManager
import com.androidagy.app.data.protocol.AttachmentRef
import com.androidagy.app.ui.attachments.attachmentSize
import java.io.File
import java.io.IOException
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

internal val DownloadTask.isInProgress: Boolean
    get() = status == DownloadTaskStatus.STAGING || status == DownloadTaskStatus.DOWNLOADING

@Composable
internal fun DownloadsButton(onClick: () -> Unit, activeCount: Int = 0) {
    IconButton(onClick = onClick) {
        BadgedBox(badge = {
            if (activeCount > 0) Badge { Text(activeCount.toString()) }
        }) {
            Icon(Icons.Outlined.Download, contentDescription = if (activeCount > 0) "下载，$activeCount 项进行中" else "下载")
        }
    }
}

@Composable
internal fun DownloadProgress(task: DownloadTask) {
    val total = task.totalBytes?.takeIf { it > 0 }
    val received = attachmentSize(task.downloadedBytes)
    if (task.status == DownloadTaskStatus.STAGING || total == null) {
        Text(if (task.status == DownloadTaskStatus.STAGING) "正在准备下载…" else "已下载 $received",
            style = MaterialTheme.typography.bodySmall)
        LinearProgressIndicator(Modifier.fillMaxWidth())
    } else {
        val fraction = (task.downloadedBytes.toDouble() / total).coerceIn(0.0, 1.0).toFloat()
        Text("$received / ${attachmentSize(total)}", style = MaterialTheme.typography.bodySmall)
        LinearProgressIndicator(progress = { fraction }, modifier = Modifier.fillMaxWidth())
    }
}

@OptIn(ExperimentalMaterial3Api::class, ExperimentalLayoutApi::class)
@Composable
internal fun DownloadsScreen(manager: FileDownloadManager, onBack: () -> Unit, onRetry: (DownloadTask) -> Unit) {
    val tasks by manager.tasks.collectAsStateWithLifecycle()
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val snackbar = remember { SnackbarHostState() }
    val formatter = remember { DateTimeFormatter.ofPattern("yyyy-MM-dd HH:mm").withZone(ZoneId.systemDefault()) }
    var activeAction by remember { mutableStateOf<String?>(null) }

    fun fileAction(task: DownloadTask, perform: suspend (File, AttachmentRef) -> Unit) {
        if (activeAction != null) return
        activeAction = task.id
        scope.launch {
            try {
                val file = task.localPath?.let(::File)?.takeIf { it.isFile } ?: throw IOException("本地文件已不存在")
                perform(file, task.attachment())
            } catch (error: CancellationException) {
                throw error
            } catch (error: Exception) {
                snackbar.showSnackbar(error.message ?: "文件操作失败")
            } finally {
                activeAction = null
            }
        }
    }

    Scaffold(
        topBar = {
            TopAppBar(title = { Text("下载") }, navigationIcon = {
                IconButton(onClick = onBack) {
                    Icon(Icons.AutoMirrored.Rounded.ArrowBack, contentDescription = "返回")
                }
            })
        },
        snackbarHost = { SnackbarHost(snackbar) },
    ) { padding ->
        if (tasks.isEmpty()) {
            Box(Modifier.fillMaxSize().padding(padding), contentAlignment = Alignment.Center) {
                Text("暂无下载", color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        } else {
            val groups = listOf(
                "进行中" to tasks.filter { it.isInProgress },
                "已完成" to tasks.filter { it.status == DownloadTaskStatus.COMPLETED },
                "已停止或失败" to tasks.filter { it.status == DownloadTaskStatus.CANCELED || it.status == DownloadTaskStatus.FAILED },
            )
            LazyColumn(
                modifier = Modifier.fillMaxSize().padding(padding),
                contentPadding = PaddingValues(horizontal = 16.dp, vertical = 12.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                groups.filter { it.second.isNotEmpty() }.forEach { (title, downloads) ->
                    item { Text(title, style = MaterialTheme.typography.titleSmall) }
                    items(downloads, key = { it.id }) { task ->
                        Surface(shape = RoundedCornerShape(16.dp), color = MaterialTheme.colorScheme.surfaceContainerLow) {
                            Column(Modifier.fillMaxWidth().padding(12.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                                Text(task.fileName, maxLines = 2, overflow = TextOverflow.Ellipsis,
                                    style = MaterialTheme.typography.titleSmall)
                                when (task.status) {
                                    DownloadTaskStatus.STAGING, DownloadTaskStatus.DOWNLOADING -> {
                                        DownloadProgress(task)
                                        TextButton(onClick = { manager.cancel(task.id) }) { Text("停止") }
                                    }
                                    DownloadTaskStatus.COMPLETED -> {
                                        val time = formatter.format(Instant.ofEpochMilli(task.updatedAt))
                                        Text("${attachmentSize(task.totalBytes ?: task.downloadedBytes)} · ${task.mimeType} · $time",
                                            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                                        val available = activeAction == null
                                        FlowRow(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                                            TextButton(enabled = available, onClick = {
                                                fileAction(task) { file, ref -> FileDownloadHelper.open(context, file, ref) }
                                            }) { Text("打开") }
                                            TextButton(enabled = available, onClick = {
                                                fileAction(task) { file, ref -> FileDownloadHelper.share(context, file, ref) }
                                            }) { Text("分享") }
                                            TextButton(enabled = available && !task.savedToSystemDownloads, onClick = {
                                                fileAction(task) { file, ref ->
                                                    FileDownloadHelper.save(context, file, ref)
                                                    manager.markSavedToSystemDownloads(task.id)
                                                    snackbar.showSnackbar(if (Build.VERSION.SDK_INT >= 29) "已保存到系统下载" else "已保存到应用下载目录")
                                                }
                                            }) { Text(if (task.savedToSystemDownloads) "已保存" else "存到系统下载") }
                                            TextButton(enabled = available, onClick = { manager.remove(task.id) }) { Text("删除") }
                                        }
                                    }
                                    DownloadTaskStatus.CANCELED, DownloadTaskStatus.FAILED -> {
                                        val failed = task.status == DownloadTaskStatus.FAILED
                                        Text(task.error ?: if (failed) "下载失败" else "下载已停止",
                                            color = if (failed) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant,
                                            style = MaterialTheme.typography.bodySmall)
                                        FlowRow(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                                            TextButton(onClick = { onRetry(task) }) { Text("重试") }
                                            TextButton(onClick = { manager.remove(task.id) }) { Text("移除") }
                                        }
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}
