package com.androidagy.app.data.network

import com.androidagy.app.data.protocol.Envelope
import com.androidagy.app.data.protocol.ProtocolJson
import com.androidagy.app.data.protocol.ReplayRequest
import com.androidagy.app.data.protocol.ReplayResponse
import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.protocol.WireError
import java.io.IOException
import java.util.UUID
import java.util.concurrent.atomic.AtomicReference
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.TimeoutCancellationException
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.receiveAsFlow
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.decodeFromString
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.encodeToJsonElement
import okhttp3.OkHttpClient
import okhttp3.HttpUrl
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okio.ByteString

enum class SocketState { DISCONNECTED, CONNECTING, RECOVERING, CONNECTED, UNAUTHORIZED }

data class SocketStatus(val state: SocketState, val detail: String? = null)

class RelaySocketManager(
    private val hostId: String,
    wsUrl: String,
    token: String,
    scope: CoroutineScope,
    private val client: OkHttpClient = newRelayTransport(),
    pinnedOrigin: HttpUrl? = null,
    e2eeKey: String? = null,
) : AutoCloseable {
    private val crypto = e2eeKey?.let { E2EECrypto(it, hostId) }
    private val upgrade = Request.Builder()
        .url(RelayAddresses.socket(wsUrl, pinnedOrigin))
        .header("Authorization", "Bearer $token")
        .build()
    private val enabled = MutableStateFlow(false)
    private val reconnectBackoff = ReconnectBackoff()
    private val active = AtomicReference<Connection?>()
    private val replay = ReplayCursor(hostId, crypto)
    private val updates = Channel<SocketUpdate>(64)
    private val _status = MutableStateFlow(SocketStatus(SocketState.DISCONNECTED))
    val status = _status.asStateFlow()
    val events = updates.receiveAsFlow()

    private val runner = scope.launch {
        try {
            enabled.collectLatest { monitoring ->
                if (monitoring) reconnect() else _status.value = SocketStatus(SocketState.DISCONNECTED)
            }
        } finally {
            updates.close()
        }
    }

    fun setEnabled(value: Boolean) {
        enabled.value = value
    }

    fun retryNow() {
        if (enabled.value) reconnectBackoff.retryNow()
    }

    fun trackSession(sessionId: String) = replay.track(sessionId)

    override fun close() {
        runner.cancel()
    }

    suspend inline fun <reified T> request(method: String, sessionId: String? = null, data: JsonElement? = null): T =
        ProtocolJson.decodeFromJsonElement(requestData(method, sessionId, data))

    suspend fun requestData(method: String, sessionId: String? = null, data: JsonElement? = null): JsonElement {
        val connection = active.get() ?: withTimeout(15_000) {
            status.first { it.state == SocketState.CONNECTED || it.state == SocketState.UNAUTHORIZED }
            active.get() ?: throw IOException("Relay 会话未连接，请检查配对或网络")
        }
        val wireSession = if (method == Wire.EVENTS_REPLAY && crypto != null) crypto.sessionBucket(sessionId).ifEmpty { null } else sessionId
        return exchange(connection, method, wireSession, data)
    }

    private suspend fun reconnect() {
        var waitMillis = 1_000L
        while (currentCoroutineContext().isActive) {
            val connection = Connection()
            _status.value = SocketStatus(SocketState.CONNECTING)
            val socket = client.newWebSocket(upgrade, listener(connection))
            try {
                connection.opened.await()
                active.set(connection)
                _status.value = SocketStatus(SocketState.RECOVERING)
                recover(connection)
                _status.value = SocketStatus(SocketState.CONNECTED)
                waitMillis = 1_000L
                for (frame in connection.frames) replay.live(frame, updates::send)
            } catch (error: Exception) {
                if (error is CancellationException && error !is TimeoutCancellationException) throw error
                if (error is RelayException && error.httpStatus == 401) {
                    _status.value = SocketStatus(SocketState.UNAUTHORIZED, "设备 Token 已失效，请重新配对")
                    return
                }
                _status.value = SocketStatus(SocketState.DISCONNECTED, error.message ?: "Relay 连接已断开")
            } finally {
                active.compareAndSet(connection, null)
                connection.finish(IOException("Relay 连接已断开"))
                socket.cancel()
            }
            waitMillis = if (reconnectBackoff.waitForRetry(waitMillis)) 1_000L
                else (waitMillis * 2).coerceAtMost(30_000L)
        }
    }

    private suspend fun recover(connection: Connection) {
        // Live frames are queued until the replay replies are applied. The cursor
        // discards any queued duplicates after the window has been delivered.
        for ((sessionId, afterSeq) in replay.snapshot()) {
            val data = exchange(connection, Wire.EVENTS_REPLAY, sessionId, ProtocolJson.encodeToJsonElement(ReplayRequest(afterSeq)))
            val response = ProtocolJson.decodeFromJsonElement<ReplayResponse>(data)
            replay.catchUp(sessionId, response, updates::send)
        }
    }

    private suspend fun exchange(connection: Connection, method: String, sessionId: String?, data: JsonElement?): JsonElement {
        val id = UUID.randomUUID().toString()
        val plain = Envelope(v = Wire.VERSION, type = Wire.REQUEST, method = method, id = id,
            hostId = hostId, sessionId = sessionId, data = data)
        val encrypted = crypto != null && method != Wire.EVENTS_REPLAY
        val request = if (encrypted) requireNotNull(crypto).sealFrame(Wire.REQUEST,
            EncryptedInner(method, sessionId, id, E2EECrypto.C2H, data)).copy(id = id) else plain
        val encoded = ProtocolJson.encodeToString(request)
        require(encoded.toByteArray(Charsets.UTF_8).size <= Wire.MAX_FRAME_BYTES) { "请求超过 Relay 消息大小限制" }
        val pending = connection.reserve(request)
        try {
            if (!connection.opened.await().send(encoded)) throw IOException("发送 Relay 请求时连接已关闭")
            val outer = withTimeout(55_000) { pending.await() }
            val response = if (encrypted) {
                if (outer.error != null && outer.data == null && outer.method == Wire.ENCRYPTED_FRAME) {
                    // Relay routing failures can stop a request but cannot supply a plaintext result.
                    throw IOException("加密请求未送达主机（${outer.error.code}）")
                }
                val inner = requireNotNull(crypto).openFrame(outer, id)
                if (inner.method != method || inner.sessionId.orEmpty() != sessionId.orEmpty()) throw IOException("加密响应与请求不匹配")
                outer.copy(data = inner.data, error = inner.error)
            } else {
                if (outer.method == Wire.ENCRYPTED_FRAME ||
                    outer.error?.let { it.code == "forbidden" && it.message == "end-to-end encryption is required" } == true
                ) throw IOException(E2EECrypto.PAIR_AGAIN)
                outer
            }
            response.error?.let { throw RelayException(it) }
            return response.data ?: throw IOException("Relay 回应缺少 data")
        } finally {
            connection.remove(id)
        }
    }

    private fun listener(connection: Connection): WebSocketListener = object : WebSocketListener() {
        override fun onOpen(webSocket: WebSocket, response: Response) {
            connection.opened.complete(webSocket)
        }

        override fun onMessage(webSocket: WebSocket, text: String) {
            val frame = runCatching {
                require(text.toByteArray(Charsets.UTF_8).size <= Wire.MAX_FRAME_BYTES)
                ProtocolJson.decodeFromString<Envelope>(text).also { require(it.v == Wire.VERSION) }
            }.getOrElse {
                connection.finish(IOException("Relay 消息格式或协议版本无效"))
                webSocket.cancel()
                return
            }
            if (frame.hostId != null && frame.hostId != hostId) return
            when (frame.type) {
                Wire.RESPONSE -> connection.complete(frame)
                Wire.EVENT -> if (connection.frames.trySend(frame).isFailure) {
                    connection.finish(IOException("消息积压，正在重新同步会话"))
                    webSocket.cancel()
                }
            }
        }

        override fun onMessage(webSocket: WebSocket, bytes: ByteString) {
            connection.finish(IOException("协议 v1 仅支持 JSON 文本消息"))
            webSocket.cancel()
        }

        override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
            webSocket.close(1000, null)
            connection.finish(IOException("Relay 已关闭连接（$code）"))
        }

        override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
            connection.finish(IOException("Relay 已关闭连接（$code）"))
        }

        override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
            val error = response?.let {
                RelayException(WireError("http_${it.code}", "WebSocket HTTP ${it.code}"), it.code)
            } ?: IOException(t.message ?: "WebSocket 连接失败", t)
            connection.finish(error)
        }
    }

    private class Connection {
        val opened = CompletableDeferred<WebSocket>()
        val frames = Channel<Envelope>(128)
        private val pending = mutableMapOf<String, Pending>()
        private var closed: IOException? = null

        @Synchronized
        fun reserve(request: Envelope): CompletableDeferred<Envelope> {
            closed?.let { throw it }
            if (pending.size >= 64) throw RelayException(WireError("busy", "待处理请求已达 64 个"))
            val result = CompletableDeferred<Envelope>()
            pending[requireNotNull(request.id)] = Pending(request, result)
            return result
        }

        @Synchronized
        fun remove(id: String) {
            pending.remove(id)
        }

        @Synchronized
        fun complete(frame: Envelope) {
            val waiting = pending[frame.id ?: return] ?: return
            if (frame.method == Wire.ENCRYPTED_FRAME && waiting.request.method != Wire.EVENTS_REPLAY ||
                frame.method == waiting.request.method && frame.sessionId == waiting.request.sessionId
            ) {
                waiting.result.complete(frame)
            } else {
                waiting.result.completeExceptionally(IOException("Relay 回应与请求不匹配"))
            }
        }

        @Synchronized
        fun finish(error: IOException) {
            if (closed != null) return
            closed = error
            val waiting = pending.values.toList()
            pending.clear()
            opened.completeExceptionally(error)
            frames.close(error)
            for (request in waiting) request.result.completeExceptionally(error)
        }

        private data class Pending(val request: Envelope, val result: CompletableDeferred<Envelope>)
    }
}
