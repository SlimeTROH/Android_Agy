package com.androidagy.app.data

import com.androidagy.app.data.network.RelayAddresses
import com.androidagy.app.data.network.RelayApiClient
import com.androidagy.app.data.network.RelaySocketManager
import com.androidagy.app.data.network.SocketState
import com.androidagy.app.data.network.TlsPinning
import com.androidagy.app.data.network.newRelayTransport
import com.androidagy.app.data.protocol.PairClaimRequest
import java.io.Closeable
import java.io.File
import java.io.IOException
import java.net.InetAddress
import java.net.Proxy
import java.nio.file.Files
import java.security.KeyStore
import java.security.MessageDigest
import java.security.cert.CertificateException
import java.security.cert.CertificateExpiredException
import java.security.cert.X509Certificate
import java.util.Base64
import java.util.Locale
import java.util.concurrent.CompletableFuture
import java.util.concurrent.TimeUnit
import javax.net.ssl.KeyManagerFactory
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLException
import javax.net.ssl.SSLServerSocket
import javax.net.ssl.SSLSocket
import kotlin.concurrent.thread
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class TlsPinningTest {
    private val transport = newRelayTransport().newBuilder().proxy(Proxy.NO_PROXY).build()

    @Test
    fun matchingPinCompletesRealHttpsPairingAndWssUpgrade() = runBlocking {
        RelayTlsFixture(validCertificate).use { server ->
            val origin = RelayAddresses.origin(server.origin, validCertificate.pin)
            val api = RelayApiClient.pinned(transport, origin, validCertificate.pin)
            assertEquals("ok", api.health(server.origin).status)
            val claim = api.claim(server.origin, PairClaimRequest(pairCode = "123456", deviceName = "fixture"))
            assertEquals(server.socketUrl, claim.wsUrl)
            RelaySocketManager(claim.hostId, claim.wsUrl, claim.deviceToken, this, api.client, api.pinnedOrigin).use {
                it.setEnabled(true)
                withTimeout(5_000) { it.status.first { state -> state.state == SocketState.CONNECTED } }
            }
            assertEquals("TLSv1.3", server.negotiatedProtocol)
        }
    }

    @Test
    fun wrongPinRejectsHttpsAndWss() = assertRejected(validCertificate, wrongSanCertificate.pin, "pin")

    @Test
    fun wrongIpSanRejectsHttpsAndWssDespiteMatchingPin() =
        assertRejected(wrongSanCertificate, wrongSanCertificate.pin, "SAN")

    @Test
    fun expiredLeafRejectsHttpsAndWssDespiteMatchingPin() =
        assertRejected(expiredCertificate, expiredCertificate.pin, expectedCause = CertificateExpiredException::class.java)

    @Test
    fun pairingRejectsNonPinnedSocketOrigin() = runBlocking {
        for (reply in listOf("ws://127.0.0.1/ws/client", "wss://127.0.0.2/ws/client", "wss://127.0.0.1:9/ws/client")) {
            RelayTlsFixture(validCertificate, pairSocket = reply).use { server ->
                val api = RelayApiClient.pinned(transport, RelayAddresses.origin(server.origin), validCertificate.pin)
                val failure = runCatching {
                    api.claim(server.origin, PairClaimRequest(pairCode = "123456", deviceName = "fixture"))
                }.exceptionOrNull()
                assertTrue("accepted socket $reply: $failure", failure is IllegalArgumentException)
            }
        }
    }

    private fun assertRejected(
        material: CertificateMaterial,
        pin: String,
        expected: String = "",
        expectedCause: Class<out CertificateException> = CertificateException::class.java,
    ) = runBlocking {
        RelayTlsFixture(material).use { server ->
            val api = RelayApiClient.pinned(transport, RelayAddresses.origin(server.origin), pin)
            val httpsError = runCatching { api.health(server.origin) }.exceptionOrNull()
            checkTlsFailure(httpsError, expected, expectedCause)

            val result = CompletableFuture<Throwable?>()
            val socket = api.client.newWebSocket(Request.Builder().url(server.socketUrl).build(),
                object : WebSocketListener() {
                    override fun onOpen(webSocket: WebSocket, response: Response) {
                        result.complete(null)
                    }

                    override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
                        result.complete(t)
                    }
                },
            )
            try {
                checkTlsFailure(result.get(5, TimeUnit.SECONDS), expected, expectedCause)
            } finally {
                socket.cancel()
            }
        }
    }

    private fun checkTlsFailure(failure: Throwable?, expected: String, expectedCause: Class<out CertificateException>) {
        assertTrue("expected TLS handshake failure: $failure", failure is SSLException)
        val causes = generateSequence(failure) { it.cause }.toList()
        assertTrue("expected ${expectedCause.simpleName} in $causes", causes.any(expectedCause::isInstance))
        val messages = causes.joinToString(" ") { it.message.orEmpty() }
        assertTrue("expected $expected in $messages", messages.contains(expected, ignoreCase = true))
    }

    private companion object {
        val validCertificate by lazy { certificate("127.0.0.1") }
        val wrongSanCertificate by lazy { certificate("127.0.0.2") }
        val expiredCertificate by lazy { certificate("127.0.0.1", expired = true) }
    }
}

private data class CertificateMaterial(val context: SSLContext, val pin: String)

private fun certificate(ipSan: String, expired: Boolean = false): CertificateMaterial {
    val dir = Files.createTempDirectory("androidagy-test-tls").toFile()
    val store = File(dir, "relay.p12")
    dir.deleteOnExit()
    store.deleteOnExit()
    val exe = if (System.getProperty("os.name").orEmpty().lowercase(Locale.ROOT).startsWith("windows")) "keytool.exe" else "keytool"
    val keytool = File(System.getProperty("java.home"), "bin/$exe").absolutePath
    val password = "relay-fixture"
    val command = mutableListOf(
        keytool, "-genkeypair", "-alias", "relay", "-keyalg", "RSA", "-keysize", "2048",
        "-dname", "CN=unused.invalid", "-ext", "SAN=ip:$ipSan", "-validity", "1",
        "-keystore", store.absolutePath, "-storepass", password, "-storetype", "PKCS12", "-noprompt",
    )
    if (expired) command += listOf("-startdate", "2000/01/01 00:00:00")
    val process = ProcessBuilder(command).redirectErrorStream(true).start()
    val output = process.inputStream.bufferedReader().use { it.readText() }
    check(process.waitFor() == 0) { output }
    val keys = KeyStore.getInstance("PKCS12").apply {
        store.inputStream().use { load(it, password.toCharArray()) }
    }
    val keysFactory = KeyManagerFactory.getInstance(KeyManagerFactory.getDefaultAlgorithm()).apply {
        init(keys, password.toCharArray())
    }
    val context = SSLContext.getInstance("TLS").apply { init(keysFactory.keyManagers, null, null) }
    val leaf = keys.getCertificate("relay") as X509Certificate
    val spki = MessageDigest.getInstance("SHA-256").digest(leaf.publicKey.encoded)
    return CertificateMaterial(context, "sha256/" + Base64.getEncoder().encodeToString(spki))
}

private class RelayTlsFixture(material: CertificateMaterial, private val pairSocket: String? = null) : Closeable {
    private val server = (material.context.serverSocketFactory.createServerSocket(
        0, 8, InetAddress.getByAddress(byteArrayOf(127, 0, 0, 1)),
    ) as SSLServerSocket).apply { enabledProtocols = arrayOf("TLSv1.3") }
    val origin = "https://127.0.0.1:${server.localPort}"
    val socketUrl = "wss://127.0.0.1:${server.localPort}/ws/client"
    @Volatile var negotiatedProtocol = ""
        private set
    @Volatile private var active: SSLSocket? = null
    private val worker = thread(name = "relay-tls-fixture", isDaemon = true) {
        while (!server.isClosed) {
            val socket = try {
                server.accept() as SSLSocket
            } catch (_: IOException) {
                break
            }
            active = socket
            try {
                socket.use { serve(it) }
            } catch (_: IOException) {
                // TLS failures close the connection before a request arrives.
            } finally {
                active = null
            }
        }
    }

    private fun serve(socket: SSLSocket) {
        socket.soTimeout = 5_000
        val reader = socket.inputStream.bufferedReader(Charsets.US_ASCII)
        val request = reader.readLine() ?: return
        negotiatedProtocol = socket.session.protocol
        val headers = mutableMapOf<String, String>()
        while (true) {
            val line = reader.readLine() ?: return
            if (line.isEmpty()) break
            headers[line.substringBefore(':').lowercase(Locale.ROOT)] = line.substringAfter(':').trim()
        }
        repeat(headers["content-length"]?.toIntOrNull() ?: 0) { reader.read() }
        val response = if (request.startsWith("GET /ws/client ")) {
            val key = requireNotNull(headers["sec-websocket-key"]) + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
            val responseKey = Base64.getEncoder().encodeToString(MessageDigest.getInstance("SHA-1").digest(key.toByteArray()))
            "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: $responseKey\r\n\r\n"
        } else {
            val body = if (request.startsWith("POST /api/v1/pair/claim ")) {
                """{"hostId":"fixture","deviceId":"device","deviceToken":"test-token","wsUrl":"${pairSocket ?: socketUrl}","expiresAt":"2027-01-01T00:00:00Z"}"""
            } else {
                """{"status":"ok"}"""
            }
            "HTTP/1.1 200 OK\r\nContent-Length: ${body.toByteArray().size}\r\nConnection: close\r\n\r\n$body"
        }
        socket.outputStream.write(response.toByteArray())
        socket.outputStream.flush()
        if (request.startsWith("GET /ws/client ")) socket.inputStream.read()
    }

    override fun close() {
        server.close()
        active?.close()
        worker.join(5_000)
    }
}
