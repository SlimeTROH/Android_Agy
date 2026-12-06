package com.androidagy.app.ui.attachments

import android.content.ContentResolver
import android.content.Context
import android.net.Uri
import android.os.Bundle
import android.provider.OpenableColumns
import android.webkit.MimeTypeMap
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.Saver
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import com.androidagy.app.data.network.UploadSource
import com.androidagy.app.data.protocol.AttachmentRef
import com.androidagy.app.data.protocol.Wire
import java.io.File
import java.io.IOException
import java.util.Locale
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.withContext

internal const val photoDirectory = "attachment-photos"

typealias AttachmentUploader = suspend (UploadSource, (Long, Long?) -> Unit) -> AttachmentRef

internal data class DraftFile(
    val uri: Uri,
    val name: String,
    val mime: String,
    val bytes: Long?,
    val captureName: String? = null,
) {
    val isImage: Boolean get() = mime.startsWith("image/", ignoreCase = true)
}

internal data class UploadProgress(
    val sent: Long = 0,
    val total: Long? = null,
    val staged: Boolean = false,
    val error: String? = null,
)

@Stable
internal class AttachmentDraft(initialFiles: List<DraftFile> = emptyList()) {
    var files by mutableStateOf(initialFiles)
        private set
    var issue by mutableStateOf<String?>(null)
    var loading by mutableStateOf(false)
        private set
    var uploading by mutableStateOf(false)
        private set

    private val currentProgress = MutableStateFlow<Map<Uri, UploadProgress>>(emptyMap())
    val progress = currentProgress.asStateFlow()

    suspend fun add(context: Context, uris: List<Uri>, captureName: String? = null, truncatedPhotos: Boolean = false) {
        if (uris.isEmpty()) return
        loading = true
        issue = null
        try {
            val newFiles = withContext(Dispatchers.IO) {
                uris.distinct().map { uri ->
                    runCatching {
                        require(uri.scheme == ContentResolver.SCHEME_CONTENT)
                        readMetadata(context.contentResolver, uri, captureName)
                    }
                }
            }
            val problems = mutableListOf<String>()
            for (result in newFiles) {
                val file = result.getOrNull()
                when {
                    file == null -> problems.add("无法读取所选文件，请重新选择")
                    (file.bytes ?: 0L) > Wire.MAX_ATTACHMENT_BYTES -> problems.add("${file.name} 超过 20 MiB")
                    files.none { it.uri == file.uri } -> files += file
                }
                if (captureName != null && (file == null || file !in files)) {
                    capturedPhoto(context, captureName).delete()
                }
            }
            if (truncatedPhotos) problems.add("每次最多选择 5 张图片")
            issue = problems.distinct().joinToString(" · ").takeIf(String::isNotBlank)
        } finally {
            loading = false
        }
    }

    fun remove(context: Context, file: DraftFile) {
        files = files.filterNot { it.uri == file.uri }
        currentProgress.update { it - file.uri }
        file.captureName?.let { capturedPhoto(context, it).delete() }
    }

    fun clear(context: Context) {
        files.forEach { file -> file.captureName?.let { capturedPhoto(context, it).delete() } }
        files = emptyList()
        currentProgress.value = emptyMap()
        issue = null
    }

    suspend fun upload(context: Context, uploader: AttachmentUploader): List<AttachmentRef>? {
        if (files.isEmpty()) return emptyList()
        issue = null
        uploading = true
        currentProgress.value = emptyMap()
        val attachments = ArrayList<AttachmentRef>(files.size)
        try {
            for (file in files) {
                report(file, UploadProgress(total = file.bytes))
                try {
                    val source = UploadSource(file.name, file.mime, file.bytes) {
                        context.contentResolver.openInputStream(file.uri) ?: throw IOException("无法打开文件")
                    }
                    attachments += uploader(source) { sent, total -> report(file, UploadProgress(sent, total)) }
                    report(file, UploadProgress(staged = true))
                } catch (cancelled: CancellationException) {
                    throw cancelled
                } catch (error: Exception) {
                    val detail = error.message?.take(160)?.takeIf(String::isNotBlank) ?: "上传失败，请重试"
                    report(file, UploadProgress(error = detail))
                    issue = "${file.name} 上传失败 · $detail"
                    return null
                }
            }
            return attachments
        } finally {
            uploading = false
        }
    }

    private fun report(file: DraftFile, value: UploadProgress) {
        currentProgress.update { it + (file.uri to value) }
    }
}

@Composable
internal fun rememberAttachmentDraft(key: String = ""): AttachmentDraft = rememberSaveable(key, saver = DraftSaver) { AttachmentDraft() }

private val DraftSaver = Saver<AttachmentDraft, ArrayList<Bundle>>(
    save = { draft ->
        ArrayList(draft.files.map { file ->
            Bundle().apply {
                putString("uri", file.uri.toString())
                putString("name", file.name)
                putString("mime", file.mime)
                putLong("bytes", file.bytes ?: -1)
                putString("capture", file.captureName)
            }
        })
    },
    restore = { bundles ->
        AttachmentDraft(bundles.mapNotNull { bundle ->
            val uri = bundle.getString("uri") ?: return@mapNotNull null
            val name = bundle.getString("name") ?: return@mapNotNull null
            DraftFile(Uri.parse(uri), name, bundle.getString("mime") ?: "application/octet-stream",
                bundle.getLong("bytes", -1).takeIf { it >= 0 }, bundle.getString("capture"))
        })
    },
)

private fun readMetadata(resolver: ContentResolver, uri: Uri, captureName: String?): DraftFile {
    var name = ""
    var size: Long? = null
    resolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE), null, null, null)?.use { rows ->
        if (rows.moveToFirst()) {
            val nameIndex = rows.getColumnIndex(OpenableColumns.DISPLAY_NAME)
            val sizeIndex = rows.getColumnIndex(OpenableColumns.SIZE)
            if (nameIndex >= 0 && !rows.isNull(nameIndex)) name = rows.getString(nameIndex)
            if (sizeIndex >= 0 && !rows.isNull(sizeIndex)) size = rows.getLong(sizeIndex).takeIf { it >= 0 }
        }
    }
    if (name.isBlank()) name = captureName ?: "附件"
    val extension = name.substringAfterLast('.', "").lowercase(Locale.ROOT)
    val mime = resolver.getType(uri)?.takeIf(String::isNotBlank)
        ?: MimeTypeMap.getSingleton().getMimeTypeFromExtension(extension)
        ?: "application/octet-stream"
    return DraftFile(uri, name, mime, size, captureName)
}

internal fun capturedPhoto(context: Context, name: String): File = File(File(context.cacheDir, photoDirectory), File(name).name)

internal fun attachmentSize(bytes: Long?): String = when {
    bytes == null -> "大小未知"
    bytes >= 1024 * 1024 -> String.format(Locale.ROOT, "%.1f MiB", bytes / (1024.0 * 1024))
    bytes >= 1024 -> String.format(Locale.ROOT, "%.1f KiB", bytes / 1024.0)
    else -> "$bytes B"
}
