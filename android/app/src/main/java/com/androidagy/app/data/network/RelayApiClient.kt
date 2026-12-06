package com.androidagy.app.data.network

import com.androidagy.app.data.protocol.AttachmentRef
import com.androidagy.app.data.protocol.ErrorResponse
import com.androidagy.app.data.protocol.HealthResponse
import com.androidagy.app.data.protocol.HostInfo
import com.androidagy.app.data.protocol.HostsList
import com.androidagy.app.data.protocol.PairClaimRequest
import com.androidagy.app.data.protocol.PairClaimResponse
import com.androidagy.app.data.protocol.ProtocolJson
import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.protocol.WireError
import java.io.File
import java.io.IOException
import java.nio.file.Files
import java.nio.file.StandardCopyOption
import java.util.concurrent.TimeUnit
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import kotlinx.serialization.SerializationException
import kotlinx.serialization.decodeFromString
import kotlinx.serialization.encodeToString
import okhttp3.Call
import okhttp3.Callback
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.MediaType.Companion.toMediaTypeOrNull
import okhttp3.MultipartBody
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response

class RelayException(val wireError: WireError, val httpStatus: Int? = null) : IOException(wireError.message)

fun newRelayTransport(): OkHttpClient = OkHttpClient.Builder()
    .connectTimeout(8, TimeUnit.SECONDS)
    .readTimeout(25, TimeUnit.SECONDS)
    .pingInterval(25, TimeUnit.SECONDS)
    .followRedirects(false)
    .followSslRedirects(false)
    .build()

object RelayAddresses {
    fun origin(raw: String, tlsPin: String? = null): HttpUrl {
        val value = raw.trim().toHttpUrlOrNull()
        require(value != null && value.encodedPath == "/" && value.encodedQuery == null &&
            value.encodedFragment == null && value.username.isEmpty() && value.password.isEmpty()
        ) { "请输入完整的 Relay 或局域网地址，不含路径" }
        validateTransport(value)
        if (tlsPin != null) {
            TlsPinning.validate(tlsPin)
            require(value.isHttps) { "TLS 证书指纹需要 HTTPS / WSS" }
        }
        return value
    }

    fun socket(wsUrl: String, pinnedOrigin: HttpUrl? = null): HttpUrl {
        val transport = when {
            wsUrl.startsWith("wss://", ignoreCase = true) -> "https://" + wsUrl.substring(6)
            wsUrl.startsWith("ws://", ignoreCase = true) -> "http://" + wsUrl.substring(5)
            else -> null
        }
        val socket = transport?.toHttpUrlOrNull()
        require(socket != null && socket.encodedPath == "/ws/client" && socket.encodedQuery == null &&
            socket.encodedFragment == null && socket.username.isEmpty() && socket.password.isEmpty()
        ) { "Relay 返回了无效的 WebSocket 地址" }
        validateTransport(socket)
        require(pinnedOrigin == null || TlsPinning.matchesOrigin(pinnedOrigin, socket)) {
            "Relay 返回的 WebSocket 地址与固定证书的 HTTPS 地址不一致"
        }
        return socket
    }

    private fun validateTransport(url: HttpUrl) {
        require(url.isHttps || cleartextAddress(url.host)) { "域名 Relay 需使用 HTTPS 或 WSS，IPv4 地址可使用 HTTP 或 WS" }
    }

    private fun cleartextAddress(host: String): Boolean {
        if (host == "localhost" || host == "::1") return true
        if (host.contains(':')) {
            val prefix = host.substringBefore(':').toIntOrNull(16) ?: return false
            return prefix and 0xFE00 == 0xFC00 || prefix and 0xFFC0 == 0xFE80
        }
        return host.isIpv4Literal()
    }
}

internal fun String.isIpv4Literal(): Boolean {
    val parts = split('.')
    return parts.size == 4 && parts.all { octet ->
        octet.length in 1..3 && (octet.length == 1 || octet[0] != '0') &&
            octet.all { it in '0'..'9' } && octet.toInt() <= 255
    }
}

class RelayApiClient internal constructor(
    internal val client: OkHttpClient,
    internal val pinnedOrigin: HttpUrl?,
) {
    constructor(client: OkHttpClient = newRelayTransport()) : this(client, null)

    private val uploadClient by lazy { client.newBuilder().retryOnConnectionFailure(false).build() }

    companion object {
        internal fun pinned(base: OkHttpClient, origin: HttpUrl, tlsPin: String): RelayApiClient =
            RelayApiClient(TlsPinning.transport(base, origin, tlsPin), origin)
    }

    suspend fun health(relayUrl: String): HealthResponse = get(relayUrl, "api/v1/health")

    suspend fun hosts(relayUrl: String, deviceToken: String): List<HostInfo> =
        get<HostsList>(relayUrl, "api/v1/hosts", deviceToken).hosts

    suspend fun claim(relayUrl: String, body: PairClaimRequest): PairClaimResponse {
        val hasCode = body.pairCode != null
        require(hasCode.xor(body.pairToken != null) && body.deviceName.isNotBlank()) { "请输入配对凭证和设备名称" }
        if (hasCode) require(body.pairCode!!.matches(Regex("[0-9]{6}"))) { "配对码须为 6 位数字" }
        if (!hasCode) require(!body.pairToken.isNullOrBlank()) { "配对 Token 不能为空" }
        val origin = RelayAddresses.origin(relayUrl)
        val request = Request.Builder()
            .url(origin.newBuilder().addPathSegments("api/v1/pair/claim").build())
            .post(ProtocolJson.encodeToString(body).toRequestBody("application/json".toMediaType()))
            .build()
        val result: PairClaimResponse = read(request)
        val socket = RelayAddresses.socket(result.wsUrl, pinnedOrigin)
        require(!origin.isHttps || socket.isHttps) { "Relay 返回了未加密的 WebSocket 地址" }
        require(result.deviceToken.isNotBlank() && result.hostId.isNotBlank() && result.deviceId.isNotBlank()) {
            "Relay 返回了不完整的配对结果"
        }
        return result
    }

    /** Progress is reported from OkHttp's upload worker. */
    suspend fun uploadAttachment(
        relayUrl: String,
        deviceToken: String,
        source: UploadSource,
        crypto: E2EECrypto? = null,
        onProgress: (uploaded: Long, total: Long?) -> Unit = { _, _ -> },
    ): AttachmentRef {
        val builder = Request.Builder()
            .url(RelayAddresses.origin(relayUrl).newBuilder().addPathSegments("api/v1/attachments").build())
            .header("Authorization", "Bearer $deviceToken")
        var sealed: ByteArray? = null
        if (crypto != null) {
            val blob = withContext(Dispatchers.IO) {
                val context = currentCoroutineContext()
                val plain = source.readForEncryption { context.ensureActive() }
                try {
                    crypto.sealBlob(plain, E2EECrypto.C2H)
                } finally {
                    plain.fill(0)
                }
            }
            sealed = blob
            val size = blob.size.toLong() - E2EECrypto.BLOB_OVERHEAD
            val opaque = UploadSource(E2EECrypto.ENCRYPTED_NAME, E2EECrypto.ENCRYPTED_MIME, blob.size.toLong()) { blob.inputStream() }
            val body = AttachmentUploadBody(opaque, Wire.MAX_ATTACHMENT_BYTES + E2EECrypto.BLOB_OVERHEAD) { sent, _ ->
                onProgress((sent - E2EECrypto.BLOB_OVERHEAD).coerceIn(0, size), size)
            }
            builder.header("X-AGY-Filename", E2EECrypto.ENCRYPTED_NAME).post(body)
        } else {
            val file = AttachmentUploadBody(source, onProgress = onProgress)
            builder.post(MultipartBody.Builder().setType(MultipartBody.FORM).addFormDataPart("file", source.name, file).build())
        }
        return try {
            val staged = read<AttachmentRef>(builder.build(), uploadClient)
            if (sealed == null) staged else {
                require(staged.id.isNotBlank() && staged.size == sealed.size.toLong()) { "Relay 返回了无效的加密附件编号" }
                val mediaType = source.mimeType.toMediaTypeOrNull()?.toString() ?: E2EECrypto.ENCRYPTED_MIME
                AttachmentRef(staged.id, source.name, mediaType, sealed.size.toLong() - E2EECrypto.BLOB_OVERHEAD,
                    if (mediaType.startsWith("image/")) "image" else "file", ciphertextSha256 = E2EECrypto.blobDigest(sealed))
            }
        } catch (error: RelayException) {
            if (error.httpStatus == 413) throw RelayException(error.wireError.copy(message = ATTACHMENT_SIZE_ERROR), 413)
            throw error
        }
    }

    /** Streams a staged file to disk. Progress is reported from OkHttp's download worker. */
    suspend fun downloadClientAttachment(
        relayUrl: String,
        deviceToken: String,
        attachmentId: String,
        destFile: File,
        crypto: E2EECrypto? = null,
        reference: AttachmentRef? = null,
        onProgress: (downloaded: Long, total: Long?) -> Unit = { _, _ -> },
    ) {
        require(attachmentId.isNotEmpty() && attachmentId.all { it in 'a'..'z' || it in 'A'..'Z' || it in '0'..'9' || it == '-' || it == '_' }) {
            "无效的附件编号"
        }
        val request = Request.Builder()
            .url(RelayAddresses.origin(relayUrl).newBuilder()
                .addPathSegments("api/v1/client/attachments").addPathSegment(attachmentId).build())
            .header("Authorization", "Bearer $deviceToken")
            .get()
            .build()
        val context = currentCoroutineContext()
        context.ensureActive()
        require(crypto == null || (reference?.id == attachmentId && !reference.ciphertextSha256.isNullOrBlank())) {
            "缺少加密附件的验证信息"
        }
        val limit = Wire.MAX_ATTACHMENT_BYTES + if (crypto == null) 0 else E2EECrypto.BLOB_OVERHEAD
        fun progress(received: Long, knownTotal: Long?) {
            if (crypto == null) onProgress(received, knownTotal)
            else {
                val size = requireNotNull(reference).size
                onProgress((received - E2EECrypto.BLOB_OVERHEAD).coerceIn(0, size), size)
            }
        }
        val destination = destFile.absoluteFile.toPath()
        val partial = Files.createTempFile(destination.parent, ".download-", ".part")
        val workerDone = CompletableDeferred<Unit>()
        try {
            consumeResponse(request, client, onFinished = { workerDone.complete(Unit) }) { reply ->
                if (!reply.isSuccessful) reply.readResponseText()
                val body = reply.body ?: throw IOException("Relay 未返回附件内容")
                val total = body.contentLength().takeIf { it >= 0 }
                if (total != null && total > limit) throw IOException(ATTACHMENT_SIZE_ERROR)
                var received = 0L
                var reported = 0L
                progress(received, total)
                body.byteStream().use { input ->
                    Files.newOutputStream(partial).use { output ->
                        val buffer = ByteArray(8192)
                        while (true) {
                            context.ensureActive()
                            val count = input.read(buffer)
                            if (count == -1) break
                            received += count
                            if (received > limit) throw IOException(ATTACHMENT_SIZE_ERROR)
                            output.write(buffer, 0, count)
                            if (received - reported >= 64L * 1024) {
                                progress(received, total)
                                reported = received
                            }
                        }
                    }
                }
                if (total != null && total != received) throw IOException("附件内容不完整，请重新下载")
                if (received != reported) progress(received, total)
            }
            context.ensureActive()
            if (crypto != null) withContext(Dispatchers.IO) {
                val ciphertext = Files.readAllBytes(partial)
                if (E2EECrypto.blobDigest(ciphertext) != reference?.ciphertextSha256) {
                    throw IOException("加密附件与原始文件引用不匹配")
                }
                val plain = crypto.openBlob(ciphertext, E2EECrypto.H2C)
                try {
                    if (plain.size.toLong() != requireNotNull(reference).size) throw IOException("加密附件大小不匹配")
                    context.ensureActive()
                    Files.write(partial, plain)
                } finally {
                    plain.fill(0)
                }
            }
            context.ensureActive()
            Files.move(partial, destination, StandardCopyOption.REPLACE_EXISTING)
        } catch (canceled: CancellationException) {
            // The cancellation handler closes the HTTP call. Wait for its worker to close
            // the file before removing the partial, including on filesystems that lock it.
            withContext(NonCancellable) { workerDone.await() }
            throw canceled
        } finally {
            Files.deleteIfExists(partial)
        }
    }

    private suspend inline fun <reified T> get(relayUrl: String, path: String, token: String? = null): T {
        val url = RelayAddresses.origin(relayUrl).newBuilder().addPathSegments(path).build()
        val builder = Request.Builder().url(url)
        if (token != null) builder.header("Authorization", "Bearer $token")
        return read(builder.build())
    }

    private suspend inline fun <reified T> read(request: Request, transport: OkHttpClient = client): T {
        val text = consumeResponse(request, transport) { it.readResponseText() }
        return try {
            ProtocolJson.decodeFromString(text)
        } catch (_: SerializationException) {
            throw IOException("Relay 返回了格式无效的响应")
        }
    }

    private fun Response.readResponseText(): String {
        val source = body?.source()
        if (source?.request(Wire.MAX_FRAME_BYTES.toLong() + 1) == true) {
            throw IOException("Relay 响应超过大小限制")
        }
        val text = source?.readUtf8().orEmpty()
        if (!isSuccessful) {
            val error = runCatching { ProtocolJson.decodeFromString<ErrorResponse>(text).error }
                .getOrElse { WireError("http_$code", "Relay HTTP $code") }
            throw RelayException(error, code)
        }
        return text
    }

    private suspend fun <T> consumeResponse(
        request: Request,
        transport: OkHttpClient,
        onFinished: (() -> Unit)? = null,
        consume: (Response) -> T,
    ): T = suspendCancellableCoroutine { continuation ->
        val call = transport.newCall(request)
        continuation.invokeOnCancellation { call.cancel() }
        call.enqueue(object : Callback {
            override fun onFailure(call: Call, e: IOException) {
                onFinished?.invoke()
                continuation.resumeWithException(e)
            }

            override fun onResponse(call: Call, response: Response) {
                val body = runCatching { response.use(consume) }
                onFinished?.invoke()
                body.onSuccess { continuation.resume(it) }.onFailure { continuation.resumeWithException(it) }
            }
        })
    }
}
