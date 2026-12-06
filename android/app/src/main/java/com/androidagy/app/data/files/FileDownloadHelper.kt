package com.androidagy.app.data.files

import android.app.Activity
import android.content.ClipData
import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.os.Environment
import android.provider.MediaStore
import androidx.annotation.RequiresApi
import androidx.core.content.FileProvider
import com.androidagy.app.data.protocol.AttachmentRef
import java.io.File
import java.io.IOException
import java.nio.file.FileAlreadyExistsException
import java.nio.file.Files
import java.nio.file.StandardOpenOption
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

object FileDownloadHelper {
    fun cacheFile(context: Context, attachment: AttachmentRef): File {
        val root = File(context.cacheDir, "received-files").toPath()
        Files.createDirectories(root)
        val directory = Files.createTempDirectory(root, "file-")
        return directory.resolve(safeName(attachment.name)).toFile()
    }

    suspend fun save(context: Context, source: File, attachment: AttachmentRef): Uri = withContext(Dispatchers.IO) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            saveToMediaStore(context, source, attachment)
        } else {
            saveToExternalFiles(context, source, safeName(attachment.name))
        }
    }

    @RequiresApi(Build.VERSION_CODES.Q)
    private fun saveToMediaStore(context: Context, source: File, attachment: AttachmentRef): Uri {
        val resolver = context.contentResolver
        val values = ContentValues().apply {
            put(MediaStore.Downloads.DISPLAY_NAME, safeName(attachment.name))
            put(MediaStore.Downloads.MIME_TYPE, contentType(attachment))
            put(MediaStore.Downloads.RELATIVE_PATH, "${Environment.DIRECTORY_DOWNLOADS}/AndroidAgy/")
            put(MediaStore.Downloads.IS_PENDING, 1)
        }
        val uri = resolver.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, values)
            ?: throw IOException("无法在下载目录创建文件")
        try {
            val output = resolver.openOutputStream(uri) ?: throw IOException("无法写入下载目录")
            output.use { destination -> source.inputStream().use { input -> input.copyTo(destination) } }
            val updated = ContentValues().apply { put(MediaStore.Downloads.IS_PENDING, 0) }
            if (resolver.update(uri, updated, null, null) != 1) throw IOException("无法完成下载文件")
            return uri
        } catch (error: Exception) {
            try {
                resolver.delete(uri, null, null)
            } catch (cleanup: Exception) {
                error.addSuppressed(cleanup)
            }
            throw error
        }
    }

    private fun saveToExternalFiles(context: Context, source: File, name: String): Uri {
        val downloads = context.getExternalFilesDir(Environment.DIRECTORY_DOWNLOADS)
            ?: throw IOException("应用下载目录不可用")
        val directory = File(downloads, "AndroidAgy").toPath()
        Files.createDirectories(directory)
        val extensionOffset = name.lastIndexOf('.').takeIf { it > 0 } ?: name.length
        val base = name.substring(0, extensionOffset)
        val extension = name.substring(extensionOffset)
        var suffix = 0
        while (true) {
            val destination = directory.resolve(if (suffix == 0) name else "$base ($suffix)$extension")
            val output = try {
                Files.newOutputStream(destination, StandardOpenOption.CREATE_NEW, StandardOpenOption.WRITE)
            } catch (_: FileAlreadyExistsException) {
                suffix++
                continue
            }
            try {
                output.use { target -> source.inputStream().use { input -> input.copyTo(target) } }
                return Uri.fromFile(destination.toFile())
            } catch (error: Exception) {
                try {
                    Files.deleteIfExists(destination)
                } catch (cleanup: Exception) {
                    error.addSuppressed(cleanup)
                }
                throw error
            }
        }
    }

    fun share(context: Context, file: File, attachment: AttachmentRef) {
        val uri = contentUri(context, file)
        val intent = Intent(Intent.ACTION_SEND).apply {
            type = contentType(attachment)
            putExtra(Intent.EXTRA_STREAM, uri)
        }
        launch(context, intent, uri, attachment, "分享文件")
    }

    fun open(context: Context, file: File, attachment: AttachmentRef) {
        val uri = contentUri(context, file)
        val intent = Intent(Intent.ACTION_VIEW).setDataAndType(uri, contentType(attachment))
        launch(context, intent, uri, attachment, "打开方式")
    }

    private fun launch(context: Context, intent: Intent, uri: Uri, attachment: AttachmentRef, title: String) {
        intent.clipData = ClipData.newRawUri(attachment.name, uri)
        intent.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
        val chooser = Intent.createChooser(intent, title)
        if (context !is Activity) chooser.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        context.startActivity(chooser)
    }

    private fun contentUri(context: Context, file: File): Uri =
        FileProvider.getUriForFile(context, "${context.packageName}.attachments", file)

    private fun contentType(attachment: AttachmentRef): String =
        attachment.mimeType.substringBefore(';').trim().ifEmpty { "application/octet-stream" }

    private fun safeName(name: String): String = name.substringAfterLast('/').substringAfterLast('\\')
        .filterNot { it.isISOControl() }.trim().trim('.').trim().ifEmpty { "attachment" }
}
