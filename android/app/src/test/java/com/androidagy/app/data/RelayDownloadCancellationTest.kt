package com.androidagy.app.data

import com.androidagy.app.data.network.RelayApiClient
import java.io.File
import java.net.InetAddress
import java.net.ServerSocket
import java.net.SocketException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder

class RelayDownloadCancellationTest {
    @get:Rule val folder = TemporaryFolder()

    @Test fun cancelClosesSocketWhileReadingBodyAndRemovesPartial() = runBlocking {
        ServerSocket(0, 1, InetAddress.getByName("127.0.0.1")).use { server ->
            server.soTimeout = 5000
            val closedByClient = CompletableDeferred<Boolean>()
            val served = launch(Dispatchers.IO) {
                server.accept().use { socket ->
                    socket.soTimeout = 5000
                    val input = socket.getInputStream().bufferedReader(Charsets.US_ASCII)
                    while (!input.readLine().isNullOrEmpty()) Unit
                    val output = socket.getOutputStream()
                    output.write("HTTP/1.1 200 OK\r\nContent-Length: 131072\r\n\r\n".toByteArray(Charsets.US_ASCII))
                    output.write(ByteArray(65536))
                    output.flush()
                    val closed = try {
                        input.read() == -1
                    } catch (_: SocketException) {
                        true
                    }
                    closedByClient.complete(closed)
                }
            }
            val bodyStarted = CompletableDeferred<Unit>()
            val destination = File(folder.root, "unfinished.part")
            val download = launch(Dispatchers.IO) {
                RelayApiClient().downloadClientAttachment(
                    "http://127.0.0.1:${server.localPort}", "token", "attachment", destination,
                ) { received, _ -> if (received > 0) bodyStarted.complete(Unit) }
            }
            withTimeout(3500) {
                bodyStarted.await()
                download.cancelAndJoin()
                assertTrue(closedByClient.await())
                served.join()
            }
            assertFalse(destination.exists())
            assertTrue(folder.root.listFiles().orEmpty().isEmpty())
        }
    }
}
