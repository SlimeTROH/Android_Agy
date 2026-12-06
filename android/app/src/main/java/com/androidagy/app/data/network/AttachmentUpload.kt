package com.androidagy.app.data.network

import com.androidagy.app.data.protocol.Wire
import java.io.IOException
import java.io.InputStream
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.MediaType.Companion.toMediaTypeOrNull
import okhttp3.RequestBody
import okio.Buffer
import okio.BufferedSink
import okio.source

data class UploadSource(
    val name: String,
    val mimeType: String,
    val size: Long?,
    val open: () -> InputStream,
)

internal const val ATTACHMENT_SIZE_ERROR = "单个附件不能超过 20 MiB"

internal class AttachmentUploadBody(
    private val source: UploadSource,
    private val limit: Long = Wire.MAX_ATTACHMENT_BYTES,
    private val onProgress: (uploaded: Long, total: Long?) -> Unit,
) : RequestBody() {
    init {
        require(source.name.isNotBlank()) { "附件文件名不能为空" }
        require(source.size == null || source.size >= 0) { "附件大小无效" }
        if (source.size != null && source.size > limit) {
            throw IOException(ATTACHMENT_SIZE_ERROR)
        }
    }

    override fun contentType() =
        source.mimeType.toMediaTypeOrNull() ?: "application/octet-stream".toMediaType()

    override fun contentLength(): Long = source.size ?: -1L

    override fun isOneShot(): Boolean = true

    override fun writeTo(sink: BufferedSink) {
        val stream = try {
            source.open()
        } catch (error: SecurityException) {
            throw IOException("无法读取附件，请重新选择文件", error)
        }
        stream.source().use { input ->
            val buffer = Buffer()
            var sent = 0L
            var reported = 0L
            onProgress(0L, source.size)
            while (true) {
                val count = input.read(buffer, 8192L)
                if (count == -1L) break
                val next = sent + count
                if (next > limit) throw IOException(ATTACHMENT_SIZE_ERROR)
                if (source.size != null && next > source.size) throw IOException("附件大小已变化，请重新选择文件")
                sink.write(buffer, count)
                sent = next
                if (sent - reported >= 64L * 1024) {
                    onProgress(sent, source.size)
                    reported = sent
                }
            }
            if (source.size != null && sent != source.size) throw IOException("附件大小已变化，请重新选择文件")
            if (sent != reported) onProgress(sent, source.size)
        }
    }
}

internal fun UploadSource.readForEncryption(checkCanceled: () -> Unit): ByteArray {
    require(name.isNotBlank() && (size == null || size >= 0)) { "附件信息无效" }
    if (size != null && size > Wire.MAX_ATTACHMENT_BYTES) throw IOException(ATTACHMENT_SIZE_ERROR)
    val buffer = Buffer()
    try {
        open().source().use { input ->
            while (true) {
                checkCanceled()
                val count = input.read(buffer, 8192L)
                if (count == -1L) break
                if (buffer.size > Wire.MAX_ATTACHMENT_BYTES) throw IOException(ATTACHMENT_SIZE_ERROR)
                if (size != null && buffer.size > size) throw IOException("附件大小已变化，请重新选择文件")
            }
        }
    } catch (error: SecurityException) {
        throw IOException("无法读取附件，请重新选择文件", error)
    }
    if (size != null && buffer.size != size) throw IOException("附件大小已变化，请重新选择文件")
    return buffer.readByteArray()
}
