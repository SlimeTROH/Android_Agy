package com.androidagy.app.data.files

import android.content.Context
import com.androidagy.app.data.protocol.AttachmentRef
import com.androidagy.app.data.protocol.ProtocolJson
import java.io.File
import java.io.IOException
import java.nio.file.Files
import java.nio.file.StandardCopyOption
import java.util.UUID
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.decodeFromString
import kotlinx.serialization.encodeToString

@Serializable
enum class DownloadTaskStatus {
    STAGING, DOWNLOADING, COMPLETED, CANCELED, FAILED;

    val active: Boolean get() = this == STAGING || this == DOWNLOADING
}

@Serializable
data class DownloadTask(
    val id: String,
    val hostId: String,
    val sessionId: String,
    val remotePath: String,
    val fileName: String,
    val mimeType: String = "application/octet-stream",
    val kind: String = "file",
    val totalBytes: Long? = null,
    val downloadedBytes: Long = 0,
    val status: DownloadTaskStatus = DownloadTaskStatus.STAGING,
    val localPath: String? = null,
    val savedToSystemDownloads: Boolean = false,
    val error: String? = null,
    val createdAt: Long,
    val updatedAt: Long,
) {
    fun attachment(): AttachmentRef = AttachmentRef(id, fileName, mimeType, totalBytes ?: downloadedBytes, kind)
}

class FileDownloadManager internal constructor(
    private val filesDir: File,
    private val scope: CoroutineScope = CoroutineScope(SupervisorJob() + Dispatchers.IO),
) {
    constructor(context: Context) : this(context.applicationContext.filesDir)

    private val downloads = File(filesDir, "downloads")
    private val index = File(filesDir, "downloads-index.json")
    private val lock = Any()
    private val jobs = mutableMapOf<String, Job>()
    private val indexChanges = Channel<Unit>(Channel.CONFLATED)
    private val currentTasks = MutableStateFlow<List<DownloadTask>>(emptyList())
    val tasks = currentTasks.asStateFlow()

    private val restored = scope.launch {
        val loaded = if (index.isFile) {
            runCatching { ProtocolJson.decodeFromString<List<DownloadTask>>(index.readText()) }.getOrDefault(emptyList())
        } else emptyList()
        downloads.listFiles()?.filter {
            it.name.endsWith(".part") && (it.name.startsWith(".download-") || it.nameWithoutExtension.matches(taskIdPattern))
        }?.forEach { it.delete() }
        val recovered = loaded.map { task ->
            if (task.status.active) {
                task.copy(status = DownloadTaskStatus.CANCELED, error = "下载中断", updatedAt = System.currentTimeMillis())
            } else task
        }
        synchronized(lock) { currentTasks.value = currentTasks.value + recovered }
        if (recovered != loaded) indexChanges.trySend(Unit)
    }

    init {
        scope.launch {
            restored.join()
            for (change in indexChanges) writeIndex(currentTasks.value)
        }
    }

    fun startDownload(
        hostId: String,
        sessionId: String,
        remotePath: String,
        stageFile: suspend (String) -> AttachmentRef,
        downloadFile: suspend (AttachmentRef, File, (Long, Long?) -> Unit) -> Unit,
    ): String = synchronized(lock) {
        val now = System.currentTimeMillis()
        val task = DownloadTask(
            id = UUID.randomUUID().toString(), hostId = hostId, sessionId = sessionId, remotePath = remotePath,
            fileName = safeName(remotePath), createdAt = now, updatedAt = now,
        )
        currentTasks.value = listOf(task) + currentTasks.value
        launchLocked(task, stageFile, downloadFile)
        task.id
    }

    fun cancel(taskId: String) {
        synchronized(lock) { jobs[taskId]?.cancel() }
    }

    fun retry(
        taskId: String,
        stageFile: suspend (String) -> AttachmentRef,
        downloadFile: suspend (AttachmentRef, File, (Long, Long?) -> Unit) -> Unit,
    ) {
        synchronized(lock) {
            val task = currentTasks.value.firstOrNull { it.id == taskId } ?: return
            if (task.status != DownloadTaskStatus.CANCELED && task.status != DownloadTaskStatus.FAILED) return
            changeLocked(taskId) {
                it.copy(
                    totalBytes = null, downloadedBytes = 0, status = DownloadTaskStatus.STAGING, localPath = null,
                    savedToSystemDownloads = false, error = null,
                )
            }
            launchLocked(task, stageFile, downloadFile)
        }
    }

    fun remove(taskId: String, deleteFile: Boolean = true) {
        scope.launch {
            synchronized(lock) {
                val task = currentTasks.value.firstOrNull { it.id == taskId } ?: return@synchronized
                val file = task.localPath?.let(::File)
                if (deleteFile && file != null && file.exists() && !file.delete()) {
                    changeLocked(taskId) { it.copy(error = "无法删除文件") }
                    return@synchronized
                }
                jobs.remove(taskId)?.cancel()
                currentTasks.value = currentTasks.value.filterNot { it.id == taskId }
                indexChanges.trySend(Unit)
            }
        }
    }

    fun markSavedToSystemDownloads(taskId: String) {
        synchronized(lock) {
            changeLocked(taskId) {
                if (it.status == DownloadTaskStatus.COMPLETED) it.copy(savedToSystemDownloads = true) else it
            }
        }
    }

    private fun launchLocked(
        task: DownloadTask,
        stageFile: suspend (String) -> AttachmentRef,
        downloadFile: suspend (AttachmentRef, File, (Long, Long?) -> Unit) -> Unit,
    ) {
        indexChanges.trySend(Unit)
        val job = scope.launch(start = CoroutineStart.LAZY) {
            try {
                restored.join()
                transfer(task, stageFile, downloadFile)
            } catch (canceled: CancellationException) {
                throw canceled
            } catch (error: Exception) {
                currentCoroutineContext().ensureActive()
                synchronized(lock) {
                    jobs.remove(task.id)
                    changeLocked(task.id) { it.copy(status = DownloadTaskStatus.FAILED, error = error.message ?: "下载失败") }
                }
            }
        }
        jobs[task.id] = job
        job.invokeOnCompletion { cause ->
            synchronized(lock) {
                if (jobs[task.id] !== job) return@synchronized
                jobs.remove(task.id)
                if (cause is CancellationException) {
                    changeLocked(task.id) {
                        if (it.status.active) it.copy(status = DownloadTaskStatus.CANCELED, error = null) else it
                    }
                }
            }
        }
        job.start()
    }

    private suspend fun transfer(
        task: DownloadTask,
        stageFile: suspend (String) -> AttachmentRef,
        downloadFile: suspend (AttachmentRef, File, (Long, Long?) -> Unit) -> Unit,
    ) {
        val context = currentCoroutineContext()
        val attachment = stageFile(task.remotePath)
        context.ensureActive()
        Files.createDirectories(downloads.toPath())
        val partial = File(downloads, "${task.id}.part")
        val fileName = safeName(attachment.name)
        val shortName = fileName.take(64).let { if (it.last().isHighSurrogate()) it.dropLast(1) else it }
        val destination = File(downloads, "${task.id}-$shortName")
        synchronized(lock) {
            context.ensureActive()
            changeLocked(task.id) {
                it.copy(
                    fileName = fileName, mimeType = attachment.mimeType, kind = attachment.kind,
                    totalBytes = attachment.size, status = DownloadTaskStatus.DOWNLOADING,
                )
            }
        }
        try {
            downloadFile(attachment, partial) { received, total ->
                synchronized(lock) {
                    if (context.isActive) {
                        changeLocked(task.id, persist = false) {
                            it.copy(downloadedBytes = received, totalBytes = total ?: it.totalBytes)
                        }
                    }
                }
            }
            synchronized(lock) {
                context.ensureActive()
                val size = partial.length()
                Files.move(partial.toPath(), destination.toPath(), StandardCopyOption.ATOMIC_MOVE)
                changeLocked(task.id) {
                    it.copy(
                        downloadedBytes = size, totalBytes = size, status = DownloadTaskStatus.COMPLETED,
                        localPath = destination.absolutePath,
                    )
                }
            }
        } finally {
            partial.delete()
        }
    }

    private fun changeLocked(id: String, persist: Boolean = true, change: (DownloadTask) -> DownloadTask) {
        currentTasks.value = currentTasks.value.map { if (it.id == id) change(it).copy(updatedAt = System.currentTimeMillis()) else it }
        if (persist) indexChanges.trySend(Unit)
    }

    private fun writeIndex(snapshot: List<DownloadTask>) {
        val temp = File(filesDir, "downloads-index.json.part")
        try {
            Files.createDirectories(filesDir.toPath())
            temp.writeText(ProtocolJson.encodeToString(snapshot))
            Files.move(temp.toPath(), index.toPath(), StandardCopyOption.ATOMIC_MOVE, StandardCopyOption.REPLACE_EXISTING)
        } catch (error: IOException) {
            // Keep the last durable index when disk writes fail.
        } finally {
            temp.delete()
        }
    }

    private fun safeName(path: String): String = path.substringAfterLast('/').substringAfterLast('\\')
        .map { if (it.isISOControl() || it in ":*?\"<>|") '_' else it }.joinToString("")
        .trim().trim('.').trim().ifEmpty { "attachment" }

    private companion object {
        val taskIdPattern = Regex("[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}")
    }
}
