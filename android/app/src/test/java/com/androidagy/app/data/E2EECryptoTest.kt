package com.androidagy.app.data

import com.androidagy.app.data.network.E2EECrypto
import com.androidagy.app.data.network.EncryptedInner
import com.androidagy.app.data.network.ReplayCursor
import com.androidagy.app.data.network.SocketUpdate
import com.androidagy.app.data.protocol.ProtocolJson
import com.androidagy.app.data.protocol.ReplayResponse
import com.androidagy.app.data.protocol.Wire
import java.io.IOException
import java.util.Base64
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test

class E2EECryptoTest {
    private val key = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
    private val crypto = E2EECrypto(key, "host-vector")
    private val nonce = ByteArray(12) { it.toByte() }
    private val request = EncryptedInner("sessions.send", "private-session", "req-1", E2EECrypto.C2H,
        ProtocolJson.parseToJsonElement("""{"text":"hello"}"""))

    @Test
    fun frameAndBucketMatchGoVectors() {
        assertEquals("630DCD29", crypto.fingerprint())
        assertEquals("b_D5TWah4xl7mtfjzZP3qJKA", crypto.sessionBucket("private-session"))
        assertEquals("", crypto.sessionBucket(""))
        assertThrows(IllegalArgumentException::class.java) { E2EECrypto.validateKey("$key=") }
        val frame = crypto.sealFrame(Wire.REQUEST, request, nonce)
        assertEquals("PCC7frGNrX-ve7X41JoLBOy49BqDHjEYGkvH9ngac9tufueYjfsw6AbNCYz84gVLiyoT5DW4gfYd5U9oUYfX1NJOowv-4ARNPjDDHM21LIsK4utOVAcyHJzfpLdahNz1v9pjxMwkpHbxPkPPTCGwBu2QpxOkC9iXJdkHlw",
            frame.data!!.jsonObject.getValue("ct").jsonPrimitive.content)
        assertEquals(request, crypto.openFrame(frame.copy(id = "relay-assigned", seq = 13)))
        val body = frame.data.jsonObject
        val tampered = buildJsonObject {
            body.forEach { (name, value) -> put(name, if (name == "ct") JsonPrimitive("Q" + value.jsonPrimitive.content.drop(1)) else value) }
        }
        for (bad in listOf(frame.copy(sessionId = "b_wrong"), frame.copy(hostId = "host-other"),
            frame.copy(type = Wire.EVENT), frame.copy(data = tampered))
        ) assertThrows(IOException::class.java) { crypto.openFrame(bad) }
        val response = crypto.sealFrame(Wire.RESPONSE, request.copy(dir = E2EECrypto.H2C))
        assertThrows(IOException::class.java) { crypto.openFrame(response, "wrong-id") }
        assertEquals("req-1", crypto.openFrame(response, "req-1").reqId)
    }

    @Test
    fun attachmentMatchesGoVectorAndRejectsWrongDirectionOrTampering() {
        val bytes = "hello file".toByteArray()
        val blob = crypto.sealBlob(bytes, E2EECrypto.H2C, nonce)
        assertEquals("QUdZRQEAAQIDBAUGBwgJCgsvZ7p3qsWkcuEky4yAe48Pv4J8Dkjb8ENV4Q",
            Base64.getUrlEncoder().withoutPadding().encodeToString(blob))
        assertArrayEquals(bytes, crypto.openBlob(blob, E2EECrypto.H2C))
        assertThrows(IOException::class.java) { crypto.openBlob(blob, E2EECrypto.C2H) }
        val corrupt = blob.copyOf()
        corrupt[corrupt.lastIndex] = corrupt.last().inc()
        assertThrows(IOException::class.java) { crypto.openBlob(corrupt, E2EECrypto.H2C) }
    }

    @Test
    fun replayUsesOpaqueBucketAndEmitsOnlyAuthenticatedSessionIds() = runBlocking {
        val cursor = ReplayCursor("host-vector", crypto)
        cursor.track("private-session")
        val bucket = crypto.sessionBucket("private-session")
        assertEquals(setOf(bucket), cursor.snapshot().keys)
        val event = crypto.sealFrame(Wire.EVENT,
            EncryptedInner(Wire.TIMELINE_EVENT, "private-session", dir = E2EECrypto.H2C)).copy(seq = 8)
        val updates = mutableListOf<SocketUpdate>()
        cursor.catchUp(bucket, ReplayResponse(listOf(event), oldestSeq = 8, latestSeq = 8, gap = true)) { updates += it }
        cursor.live(event) { updates += it }
        assertEquals(2, updates.size)
        assertEquals("private-session", (updates[0] as SocketUpdate.Message).envelope.sessionId)
        assertEquals(SocketUpdate.Gap("private-session"), updates[1])
        val rejected = runCatching { cursor.live(event.copy(method = Wire.TIMELINE_EVENT, seq = 9)) { updates += it } }
        assertEquals(true, rejected.isFailure)
        assertEquals(8L, cursor.snapshot()[bucket])
    }
}
